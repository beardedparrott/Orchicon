package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// countingTx wraps a pgx.Tx and counts the statements that actually hit the connection. It is how
// AC8 proves the snapshot's round-trip count does not grow with lane count.
type countingTx struct {
	pgx.Tx
	queries int
}

func (c *countingTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.queries++
	return c.Tx.Query(ctx, sql, args...)
}

func (c *countingTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.queries++
	return c.Tx.QueryRow(ctx, sql, args...)
}

func (c *countingTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.queries++
	return c.Tx.Exec(ctx, sql, args...)
}

// opsCallSnapshot invokes the handler the way the RPC does, returning the snapshot.
func opsCallSnapshot(t *testing.T, pool *db.Pool, tenantID string, req *apiv1.GetOpsSnapshotRequest) *apiv1.OpsSnapshot {
	t.Helper()
	ctx := tenant.WithID(context.Background(), tenantID)
	svc := New(pool, nil, nil)
	res, err := svc.GetOpsSnapshot(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatalf("GetOpsSnapshot: %v", err)
	}
	return res.Msg.GetSnapshot()
}

// opsLaneIDs lists the lane run ids, so an absence assertion can name what was actually returned.
func opsLaneIDs(snap *apiv1.OpsSnapshot) []string {
	out := make([]string, 0, len(snap.GetLanes()))
	for _, l := range snap.GetLanes() {
		out = append(out, l.GetRun().GetId())
	}
	return out
}

// opsFindLane returns the lane for a run id, or nil.
func opsFindLane(snap *apiv1.OpsSnapshot, runID string) *apiv1.OpsLane {
	for _, l := range snap.GetLanes() {
		if l.GetRun().GetId() == runID {
			return l
		}
	}
	return nil
}

// opsCrumbString renders a breadcrumb as "kind:title" pairs — the form the AC evidence quotes.
func opsCrumbString(crumbs []*apiv1.OpsCrumb) string {
	parts := make([]string, 0, len(crumbs))
	for _, c := range crumbs {
		parts = append(parts, c.GetKind()+":"+c.GetTitle())
	}
	return strings.Join(parts, " > ")
}

// --- AC3: lanes carry resolved names + the project › epic › feature › task breadcrumb --------

func TestOpsSnapshotLanes(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	snap := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{})

	ids := opsLaneIDs(snap)
	t.Logf("AC3 lanes returned: %v", ids)

	// Exactly the caller's tenant's live runs: both seeded runs, never the other tenant's.
	if len(snap.GetLanes()) != 2 {
		t.Fatalf("AC3 want 2 lanes (running + approval run), got %d: %v", len(snap.GetLanes()), ids)
	}
	for _, id := range ids {
		if id == "wfr_other_running" {
			t.Fatalf("AC3 the SECOND TENANT's run leaked into the snapshot: %v", ids)
		}
	}

	lane := opsFindLane(snap, f.runRunningID)
	if lane == nil {
		t.Fatalf("AC3 the running lane %s is missing from %v", f.runRunningID, ids)
	}
	if lane.GetProjectName() != "Ops Project A" {
		t.Errorf("AC3 project_name = %q, want %q", lane.GetProjectName(), "Ops Project A")
	}
	if lane.GetWorkflowName() != "Ops Workflow A" {
		t.Errorf("AC3 workflow_name = %q, want %q", lane.GetWorkflowName(), "Ops Workflow A")
	}

	got := opsCrumbString(lane.GetBreadcrumb())
	want := "project:Ops Project A > epic:Ops Epic > feature:Ops Feature > task:Ops Task"
	t.Logf("AC3 breadcrumb = %s", got)
	if got != want {
		t.Fatalf("AC3 breadcrumb = %q, want %q", got, want)
	}
}

// --- AC4: step beads follow the same ordering rules as headsUp.ts ---------------------------

func TestOpsSnapshotStepBeadsMatchHeadsUpRules(t *testing.T) {
	cases := []struct {
		name      string
		steps     []StepWire
		runs      []stepRunView
		wantOrder []string
		// wantStatus maps step id -> the status the bead must carry.
		wantStatus map[string]apiv1.StepRunStatus
	}{
		{
			name: "cycle guard: a dependency cycle is depth 0 and does not hang",
			steps: []StepWire{
				{ID: "a", DependsOn: []string{"b"}},
				{ID: "b", DependsOn: []string{"a"}},
				{ID: "c"},
			},
			runs:       nil,
			// headsUp.ts seeds the visited marker on "a", recurses into "b", hits the cycle back at
			// "a" (depth 0), so b=1, a=1 by memo; c is an independent depth 0 and sorts first.
			wantOrder:  []string{"c", "b", "a"},
			wantStatus: map[string]apiv1.StepRunStatus{},
		},
		{
			name: "unknown dependency is ignored, real depth still wins",
			steps: []StepWire{
				{ID: "a", DependsOn: []string{"nonexistent"}},
				{ID: "b", DependsOn: []string{"a"}},
			},
			runs:       nil,
			wantOrder:  []string{"a", "b"},
			wantStatus: map[string]apiv1.StepRunStatus{},
		},
		{
			name: "superseded iteration does not shadow the newer run",
			steps: []StepWire{
				{ID: "a"},
				{ID: "b", DependsOn: []string{"a"}},
			},
			runs: []stepRunView{
				// The old iteration FAILED and was superseded; the newer one succeeded.
				{ID: "r1", StepID: "a", Iteration: 1, SupersededBy: "r2",
					Status: apiv1.StepRunStatus_STEP_RUN_STATUS_FAILED},
				{ID: "r2", StepID: "a", Iteration: 2,
					Status: apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED},
				{ID: "r3", StepID: "b", Iteration: 1,
					Status: apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING},
			},
			wantOrder: []string{"a", "b"},
			wantStatus: map[string]apiv1.StepRunStatus{
				"a": apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED,
				"b": apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING,
			},
		},
		{
			name: "loop re-ask: the superseded iteration never wins on iteration number alone",
			steps: []StepWire{
				{ID: "ask"},
			},
			runs: []stepRunView{
				{ID: "r5", StepID: "ask", Iteration: 5, SupersededBy: "r6",
					Status: apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED},
				{ID: "r6", StepID: "ask", Iteration: 1,
					Status: apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING},
			},
			wantOrder: []string{"ask"},
			wantStatus: map[string]apiv1.StepRunStatus{
				"ask": apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			order := opsQueueOrder(tc.steps)
			if strings.Join(order, ",") != strings.Join(tc.wantOrder, ",") {
				t.Fatalf("queue order = %v, want %v", order, tc.wantOrder)
			}
			latest := opsLatestByStep(tc.runs)
			for stepID, wantStatus := range tc.wantStatus {
				got, ok := latest[stepID]
				if !ok {
					t.Fatalf("step %q has no bead run; want status %v", stepID, wantStatus)
				}
				if got.Status != wantStatus {
					t.Errorf("step %q bead status = %v, want %v (latest non-superseded run)",
						stepID, got.Status, wantStatus)
				}
			}
			t.Logf("AC4 %s: queue order %v, %d bead runs", tc.name, order, len(latest))
		})
	}
}

// TestOpsSnapshotBeadsFromFixture pins the same rules against a real lane: the fixture's workflow
// is plan → build, so queue_index must be 1 and 2 and the statuses must come from the seeded runs.
func TestOpsSnapshotBeadsFromFixture(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	snap := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{})
	lane := opsFindLane(snap, f.runRunningID)
	if lane == nil {
		t.Fatalf("AC4 lane %s missing", f.runRunningID)
	}
	if len(lane.GetSteps()) != 2 {
		t.Fatalf("AC4 want 2 beads, got %d", len(lane.GetSteps()))
	}
	plan, build := lane.GetSteps()[0], lane.GetSteps()[1]
	t.Logf("AC4 beads: [%d %s %v] [%d %s %v]",
		plan.GetQueueIndex(), plan.GetStepId(), plan.GetStatus(),
		build.GetQueueIndex(), build.GetStepId(), build.GetStatus())

	if plan.GetStepId() != "plan" || plan.GetQueueIndex() != 1 {
		t.Errorf("AC4 first bead = %s@%d, want plan@1", plan.GetStepId(), plan.GetQueueIndex())
	}
	if build.GetStepId() != "build" || build.GetQueueIndex() != 2 {
		t.Errorf("AC4 second bead = %s@%d, want build@2", build.GetStepId(), build.GetQueueIndex())
	}
	if plan.GetStatus() != apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED {
		t.Errorf("AC4 plan status = %v, want SUCCEEDED", plan.GetStatus())
	}
	if build.GetStatus() != apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING {
		t.Errorf("AC4 build status = %v, want RUNNING", build.GetStatus())
	}
}

// --- AC5: the running lane's active execution carries id, worker name and version ----------

func TestOpsSnapshotActiveWorker(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	snap := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{})
	lane := opsFindLane(snap, f.runRunningID)
	if lane == nil {
		t.Fatalf("AC5 lane %s missing", f.runRunningID)
	}
	if len(lane.GetActive()) != 1 {
		t.Fatalf("AC5 want exactly 1 active execution, got %d", len(lane.GetActive()))
	}
	a := lane.GetActive()[0]
	t.Logf("AC5 active[0]: execution_id=%s worker=%q v%d step_run=%s status=%s",
		a.GetExecutionId(), a.GetWorkerName(), a.GetWorkerVersion(), a.GetStepRunId(), a.GetStatus())

	if a.GetExecutionId() != f.execID {
		t.Errorf("AC5 execution_id = %q, want %q", a.GetExecutionId(), f.execID)
	}
	if a.GetWorkerName() != f.workerName {
		t.Errorf("AC5 worker_name = %q, want %q", a.GetWorkerName(), f.workerName)
	}
	if a.GetWorkerVersion() != 3 {
		t.Errorf("AC5 worker_version = %d, want 3", a.GetWorkerVersion())
	}
	if a.GetWorkerId() != f.workerID {
		t.Errorf("AC5 worker_id = %q, want %q", a.GetWorkerId(), f.workerID)
	}
}

// --- AC6: incoming window, clamping, and the ephemeral exclusion ---------------------------

func TestOpsSnapshotIncoming(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	// Default look-ahead (24h): the item 10 min ahead is scheduled; the 30h recurring is out.
	snap := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{})
	if snap.GetLookaheadSeconds() != 86400 {
		t.Errorf("AC6 default lookahead_seconds = %d, want 86400", snap.GetLookaheadSeconds())
	}
	scheduled := opsFindIncoming(snap, f.scheduledItemID)
	if scheduled == nil {
		t.Fatalf("AC6 item scheduled 10 min ahead is missing; incoming = %s", opsIncomingString(snap))
	}
	if scheduled.GetKind() != "scheduled" {
		t.Errorf("AC6 scheduled item kind = %q, want %q", scheduled.GetKind(), "scheduled")
	}
	t.Logf("AC6 default window: scheduled=%q recurring-present=%v ephemeral-present=%v incoming=[%s]",
		scheduled.GetKind(),
		opsFindIncoming(snap, f.recurringItemID) != nil,
		opsFindIncoming(snap, f.ephemeralItemID) != nil,
		opsIncomingString(snap))

	if opsFindIncoming(snap, f.recurringItemID) != nil {
		t.Errorf("AC6 the recurring item 30h ahead must be ABSENT at the default 24h look-ahead")
	}
	if opsFindIncoming(snap, f.ephemeralItemID) != nil {
		t.Errorf("AC6 the ephemeral (Quick Work) item must NEVER appear")
	}

	// A 7-day window brings the 30h recurring item in.
	wide := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{LookaheadSeconds: 604800})
	if wide.GetLookaheadSeconds() != 604800 {
		t.Errorf("AC6 wide lookahead_seconds = %d, want 604800", wide.GetLookaheadSeconds())
	}
	rec := opsFindIncoming(wide, f.recurringItemID)
	if rec == nil {
		t.Fatalf("AC6 the recurring item must be PRESENT with lookahead 604800; incoming = %s",
			opsIncomingString(wide))
	}
	if rec.GetKind() != "recurring" {
		t.Errorf("AC6 recurring item kind = %q, want %q", rec.GetKind(), "recurring")
	}
	t.Logf("AC6 7-day window: recurring kind=%q at=%v", rec.GetKind(), rec.GetAt().AsTime())
	if opsFindIncoming(wide, f.ephemeralItemID) != nil {
		t.Errorf("AC6 the ephemeral item must never appear even with a wide window")
	}

	// lookahead 10 is clamped up to the 1h floor.
	narrow := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{LookaheadSeconds: 10})
	t.Logf("AC6 lookahead_seconds=10 clamped to %d", narrow.GetLookaheadSeconds())
	if narrow.GetLookaheadSeconds() != 3600 {
		t.Errorf("AC6 lookahead 10 must clamp to 3600, got %d", narrow.GetLookaheadSeconds())
	}
}

// --- AC7: an approval_pending step raises a step_approval attention row --------------------

func TestOpsSnapshotAttentionStepApproval(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	snap := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{})
	var found *apiv1.OpsAttention
	for _, a := range snap.GetAttention() {
		if a.GetKind() == "step_approval" && a.GetStepRunId() == f.approvalStepRunID {
			found = a
			break
		}
	}
	if found == nil {
		t.Fatalf("AC7 no step_approval row for step run %s; attention = %s",
			f.approvalStepRunID, opsAttentionString(snap))
	}
	t.Logf("AC7 step_approval: step_run_id=%s run=%s severity=%d breadcrumb=%s",
		found.GetStepRunId(), found.GetWorkflowRunId(), found.GetSeverity(),
		opsCrumbString(found.GetBreadcrumb()))

	if found.GetWorkflowRunId() != f.runApprovalID {
		t.Errorf("AC7 workflow_run_id = %q, want %q", found.GetWorkflowRunId(), f.runApprovalID)
	}
	if found.GetSeverity() != 2 {
		t.Errorf("AC7 severity = %d, want 2 (approvals)", found.GetSeverity())
	}
	if got := found.GetBreadcrumb(); len(got) != 3 {
		t.Errorf("AC7 breadcrumb = %s, want project > epic > feature",
			opsCrumbString(got))
	} else if got[0].GetKind() != "project" || got[0].GetTitle() != "Ops Project B" {
		t.Errorf("AC7 breadcrumb root = %s:%s, want project:Ops Project B",
			got[0].GetKind(), got[0].GetTitle())
	}
}

// --- AC8: the round-trip count does not grow with lane count ------------------------------

func TestOpsSnapshotNoNPlusOne(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	small := opsQueryCount(t, pool, f.tenantID)
	t.Logf("AC8 query count with 2 seeded live runs: %d", small)

	// Seed 18 more live runs in the same tenant so the lane count is 20.
	for i := 0; i < 18; i++ {
		id := fmt.Sprintf("wfr_bulk_%02d", i)
		opsSeedRun(t, pool, f.tenantID, db.WorkflowRunRow{
			ID: id, TenantID: f.tenantID, WorkflowID: "wf_ops_a", WorkflowVersion: 1,
			ProjectID: f.projectA, Status: domain.WorkflowRunRunning,
			CurrentStep: "plan", RunContext: []byte("{}"), WorkItemID: f.taskItemID,
			RuntimeImage: "base", StartedAt: timePtr(time.Now().Add(-time.Duration(i+1) * time.Minute).UTC()),
		})
		opsSeedStepRun(t, pool, db.WorkflowStepRunRow{
			ID: "wsr_bulk_" + id, TenantID: f.tenantID, WorkflowRunID: id,
			StepID: "plan", StepName: "Plan", StepKind: domain.StepKindTask,
			Status: domain.StepRunSucceeded, Iteration: 1, Result: []byte("{}"),
		})
	}

	big := opsQueryCount(t, pool, f.tenantID)
	t.Logf("AC8 query count with 20 seeded live runs: %d", big)

	if small != big {
		t.Fatalf("AC8 query count grew from %d (2 runs) to %d (20 runs) — that is N+1",
			small, big)
	}
}

// opsFindIncoming returns the incoming row for a work item, or nil.
func opsFindIncoming(snap *apiv1.OpsSnapshot, workItemID string) *apiv1.OpsIncoming {
	for _, inc := range snap.GetIncoming() {
		if inc.GetWorkItemId() == workItemID {
			return inc
		}
	}
	return nil
}

// opsIncomingString renders the incoming rows for failure output.
func opsIncomingString(snap *apiv1.OpsSnapshot) string {
	parts := make([]string, 0, len(snap.GetIncoming()))
	for _, inc := range snap.GetIncoming() {
		parts = append(parts, inc.GetKind()+":"+inc.GetWorkItemId())
	}
	return strings.Join(parts, ", ")
}

// opsAttentionString renders the attention rows for failure output.
func opsAttentionString(snap *apiv1.OpsSnapshot) string {
	parts := make([]string, 0, len(snap.GetAttention()))
	for _, a := range snap.GetAttention() {
		parts = append(parts, a.GetKind()+"/"+a.GetStepRunId())
	}
	return strings.Join(parts, ", ")
}

// opsQueryCount runs the snapshot with a query-counting transaction and returns how many statements
// the assembly issued.
func opsQueryCount(t *testing.T, pool *db.Pool, tenantID string) int {
	t.Helper()
	ctx := tenant.WithID(context.Background(), tenantID)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	ctr := &countingTx{Tx: ttx.Tx}
	if _, err := assembleOpsSnapshot(ctx, ctr, tenantID, opsInput{
		lookahead: 86400,
		now:       time.Now().UTC(),
	}); err != nil {
		t.Fatalf("assembleOpsSnapshot: %v", err)
	}
	return ctr.queries
}

// --- AC9: the project filter narrows lanes, incoming and attention ------------------------

func TestOpsSnapshotProjectFilter(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	// Project A carries the running lane; project B carries the approval lane.
	snap := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{ProjectId: f.projectA})
	ids := opsLaneIDs(snap)
	t.Logf("AC9 filter=%s lanes=%v incoming=[%s] attention=%s",
		f.projectA, ids, opsIncomingString(snap), opsAttentionString(snap))

	if len(ids) != 1 || ids[0] != f.runRunningID {
		t.Fatalf("AC9 want only lane %s for project %s, got %v", f.runRunningID, f.projectA, ids)
	}
	for _, a := range snap.GetAttention() {
		if a.GetProjectId() != "" && a.GetProjectId() != f.projectA {
			t.Errorf("AC9 attention row %s carries project %q, want only %q",
				a.GetKind(), a.GetProjectId(), f.projectA)
		}
	}

	// The scheduled item lives in project A, so it must still be there.
	if opsFindIncoming(snap, f.scheduledItemID) == nil {
		t.Errorf("AC9 the project-A scheduled item must survive the filter")
	}

	// Project B: only the approval lane, and the step_approval row that belongs to it.
	snapB := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{ProjectId: f.projectB})
	idsB := opsLaneIDs(snapB)
	t.Logf("AC9 filter=%s lanes=%v incoming=[%s]", f.projectB, idsB, opsIncomingString(snapB))
	if len(idsB) != 1 || idsB[0] != f.runApprovalID {
		t.Fatalf("AC9 want only lane %s for project %s, got %v", f.runApprovalID, f.projectB, idsB)
	}
	if opsFindIncoming(snapB, f.scheduledItemID) != nil {
		t.Errorf("AC9 the project-A scheduled item must NOT appear under the project-B filter")
	}
}
