package workflow

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/speed/speedpb"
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
			runs: nil,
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
		parts = append(parts, a.GetKind()+"/step="+a.GetStepRunId()+"/exec="+a.GetExecutionId()+
			"/approval="+a.GetToolApprovalId()+"/project="+a.GetProjectId())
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

// --- AC3: the snapshot fills speed from usage records, and leaves it UNSET when there are none

// opsSnapshotWithResolver runs the snapshot with a per-adapter prefill resolver installed, the way
// api.go wires it in production (adapter.PerRequestTiming). Unit tests that want the WITHHELD branch
// call assembleOpsSnapshot directly with perRequest nil.
func opsSnapshotWithResolver(t *testing.T, pool *db.Pool, tenantID string,
	req *apiv1.GetOpsSnapshotRequest, perRequest func(kind string) bool) *apiv1.OpsSnapshot {
	t.Helper()
	ctx := tenant.WithID(context.Background(), tenantID)
	svc := New(pool, nil, nil)
	svc.SetSpeedPerRequest(perRequest)
	res, err := svc.GetOpsSnapshot(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatalf("GetOpsSnapshot: %v", err)
	}
	return res.Msg.GetSnapshot()
}

// opsSpeedString renders a SpeedSummary for failure output, naming the difference between an UNSET
// average and one measured as 0 — which is the whole distinction this AC turns on.
func opsSpeedString(s *apiv1.SpeedSummary) string {
	if s == nil {
		return "<unset>"
	}
	fmtOpt := func(v *float64) string {
		if v == nil {
			return "nil"
		}
		return fmt.Sprintf("%.2f", *v)
	}
	return fmt.Sprintf("decode=%s prefill=%s duration=%s samples=%d/%d/%d key=%s/%s/%s",
		fmtOpt(s.AvgDecodeTps), fmtOpt(s.AvgPrefillTps), fmtOpt(s.AvgDurationMs),
		s.GetSamples(), s.GetDecodeSamples(), s.GetPrefillSamples(),
		s.GetAdapterKind(), s.GetProvider(), s.GetModel())
}

// TestOpsSnapshotSpeed pins the AC3 read path: a lane whose execution has measured usage rows
// carries the shared helper's figure at BOTH scopes, and a lane whose execution has none carries
// UNSET — not 0, not an empty summary.
//
// The expected figure is reduced HERE through the same call the assembly makes
// (speed.Aggregate(samples, GroupAll) via speedpb.Fold), not typed in as a literal, so this test
// fails if the assembly stops consulting the helper rather than merely disagreeing with a constant.
func TestOpsSnapshotSpeed(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	// opencode declares PerRequest (internal/adapter/timing.go), so the resolver the production
	// wiring injects answers true and the prefill figure is computable.
	snap := opsSnapshotWithResolver(t, pool, f.tenantID,
		&apiv1.GetOpsSnapshotRequest{}, func(kind string) bool { return kind == "opencode" })

	want := speedpb.Fold(opsSpeedSamples(true))
	if want == nil {
		t.Fatalf("the shared helper folded nothing from %d seeded rows", len(opsSpeedRows))
	}
	t.Logf("AC3 expected fold = %s", opsSpeedString(want))

	laneA := opsFindLane(snap, f.runRunningID)
	if laneA == nil {
		t.Fatalf("AC3 lane A (%s) missing from %v", f.runRunningID, opsLaneIDs(snap))
	}
	if laneA.GetSpeed() == nil {
		t.Fatalf("AC3 lane A speed is UNSET but its execution has %d measured usage rows", len(opsSpeedRows))
	}
	t.Logf("AC3 lane A whole-run speed = %s", opsSpeedString(laneA.GetSpeed()))
	if got := laneA.GetSpeed().AvgDecodeTps; !near(got, want.AvgDecodeTps) {
		t.Errorf("AC3 lane decode tok/s = %v, want %v (the helper's figure for the seeded rows)",
			optF(got), optF(want.AvgDecodeTps))
	}
	if got := laneA.GetSpeed().AvgPrefillTps; !near(got, want.AvgPrefillTps) {
		t.Errorf("AC3 lane prefill tok/s = %v, want %v", optF(got), optF(want.AvgPrefillTps))
	}
	if got := laneA.GetSpeed().AvgDurationMs; !near(got, want.AvgDurationMs) {
		t.Errorf("AC3 lane avg completion = %vms, want %vms", optF(got), optF(want.AvgDurationMs))
	}
	if got := laneA.GetSpeed().GetSamples(); got != want.GetSamples() {
		t.Errorf("AC3 lane sample count = %d, want %d", got, want.GetSamples())
	}

	// THIS execution: the running step's execution has both rows, so the two scopes agree here.
	if len(laneA.GetActive()) != 1 {
		t.Fatalf("AC3 lane A has %d active executions, want 1: %+v", len(laneA.GetActive()), laneA.GetActive())
	}
	activeSpeed := laneA.GetActive()[0].GetSpeed()
	if activeSpeed == nil {
		t.Fatalf("AC3 lane A's active execution speed is UNSET but its execution has usage rows")
	}
	t.Logf("AC3 lane A this-execution speed = %s", opsSpeedString(activeSpeed))
	if !near(activeSpeed.AvgDecodeTps, want.AvgDecodeTps) {
		t.Errorf("AC3 this-execution decode tok/s = %v, want %v", optF(activeSpeed.AvgDecodeTps),
			optF(want.AvgDecodeTps))
	}

	// Lane B (project B, the approval run) has NO usage rows at all: its speed must be ABSENT. A zero
	// here would read as "instant" on every client, which is the opposite of "nothing recorded".
	laneB := opsFindLane(snap, f.runApprovalID)
	if laneB == nil {
		t.Fatalf("AC3 lane B (%s) missing from %v", f.runApprovalID, opsLaneIDs(snap))
	}
	if laneB.GetSpeed() != nil {
		t.Errorf("AC3 lane B has no usage rows but serialised speed = %s; want UNSET (nil), never 0",
			opsSpeedString(laneB.GetSpeed()))
	}
	if len(laneB.GetActive()) != 0 {
		t.Fatalf("AC3 lane B unexpectedly has %d active executions: %+v", len(laneB.GetActive()),
			laneB.GetActive())
	}
	t.Logf("AC3 lane B (no usage rows) speed = %s", opsSpeedString(laneB.GetSpeed()))

	// The withheld branch: a resolver that answers false for every kind must cost ONLY the prefill
	// figure. Completion time and decode do not depend on PerRequest, so dropping them as well would
	// hide a number the client can honestly show.
	withheld := speedpb.Fold(opsSpeedSamples(false))
	if withheld != nil && withheld.AvgPrefillTps != nil {
		t.Errorf("AC3 prefill computed (%v) with per-request timing disallowed; want nil",
			*withheld.AvgPrefillTps)
	}
	snapNil := opsSnapshotWithResolver(t, pool, f.tenantID,
		&apiv1.GetOpsSnapshotRequest{}, nil)
	laneA2 := opsFindLane(snapNil, f.runRunningID)
	if laneA2 == nil {
		t.Fatalf("AC3 lane A missing on the nil-resolver snapshot")
	}
	if laneA2.GetSpeed() == nil {
		t.Fatalf("AC3 a nil resolver must still fold completion time and decode, not blank the figure")
	}
	t.Logf("AC3 nil resolver: lane A speed = %s", opsSpeedString(laneA2.GetSpeed()))
	if laneA2.GetSpeed().AvgPrefillTps != nil {
		t.Errorf("AC3 nil resolver still produced a prefill figure (%v); want withheld",
			*laneA2.GetSpeed().AvgPrefillTps)
	}
	if laneA2.GetSpeed().GetDecodeSamples() == 0 {
		t.Errorf("AC3 nil resolver lost the decode samples: %s",
			opsSpeedString(laneA2.GetSpeed()))
	}
	if !near(laneA2.GetSpeed().AvgDecodeTps, want.AvgDecodeTps) {
		t.Errorf("AC3 nil resolver changed the decode figure: %v, want %v",
			optF(laneA2.GetSpeed().AvgDecodeTps), optF(want.AvgDecodeTps))
	}
}

// near compares two OPTIONAL floats: nil must match nil, and a nil never matches a number. Comparing
// the pointers (rather than GetAvg…Tps(), which collapses nil to 0) is what keeps "not measured"
// from being asserted equal to "measured as instant".
func near(got, want *float64) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return math.Abs(*got-*want) <= 1e-6*math.Max(1, math.Abs(*want))
}

// optF renders an optional figure for failure output without collapsing nil into 0.
func optF(v *float64) string {
	if v == nil {
		return "nil"
	}
	return fmt.Sprintf("%.3f", *v)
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

// --- AC7 (tool-approval half) + AC9: Tier-2 tool approvals are tenant- and project-scoped ----

// opsCallSnapshotWithApprovals drives the handler with the process-wide Tier-2 approval feed the
// way ExecutionService wiring does (Service.SetPendingApprovals). The feed carries no tenant and no
// project of its own — it is keyed by execution id alone — so the handler must resolve each row
// through the execution/run chain before emitting it.
func opsCallSnapshotWithApprovals(t *testing.T, pool *db.Pool, tenantID string,
	req *apiv1.GetOpsSnapshotRequest, approvals []*apiv1.ApprovalRequest) *apiv1.OpsSnapshot {
	t.Helper()
	ctx := tenant.WithID(context.Background(), tenantID)
	svc := New(pool, nil, nil)
	svc.SetPendingApprovals(func() []*apiv1.ApprovalRequest { return approvals })
	res, err := svc.GetOpsSnapshot(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatalf("GetOpsSnapshot (with approvals): %v", err)
	}
	return res.Msg.GetSnapshot()
}

// TestOpsSnapshotAttentionToolApproval pins the two things a Tier-2 tool approval must never get
// wrong: it belongs to the caller's tenant, and it respects project_id. The approval rows here are
// fed through the same process-wide store the real wiring uses, so a row naming another tenant's
// execution is present in the input and must still be absent from the output.
func TestOpsSnapshotAttentionToolApproval(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	requestedAt := time.Now().Add(-3 * time.Minute).UTC()
	approvals := []*apiv1.ApprovalRequest{
		{
			RequestId:    "apr_ops_own",
			ExecutionId:  f.approvalExecID, // project B, caller's tenant
			ToolCategory: "terminal",
			RequestedAt:  timestamppb.New(requestedAt),
		},
		{
			RequestId:    "apr_ops_other",
			ExecutionId:  f.otherExecID, // SECOND tenant — must never surface
			ToolCategory: "git",
			RequestedAt:  timestamppb.New(requestedAt),
		},
		{
			RequestId:    "apr_ops_orphan",
			ExecutionId:  "exec_does_not_exist",
			ToolCategory: "web_fetch",
			RequestedAt:  timestamppb.New(requestedAt),
		},
	}

	// Whole tenant: own approval present, other tenant's and the orphan absent.
	snap := opsCallSnapshotWithApprovals(t, pool, f.tenantID,
		&apiv1.GetOpsSnapshotRequest{}, approvals)

	var own *apiv1.OpsAttention
	for _, a := range snap.GetAttention() {
		if a.GetKind() != "tool_approval" {
			continue
		}
		switch a.GetToolApprovalId() {
		case "apr_ops_own":
			own = a
		case "apr_ops_other":
			t.Fatalf("AC7/AC9 the SECOND TENANT's tool approval leaked into the snapshot: "+
				"tool_approval_id=%s project=%s; attention = %s",
				a.GetToolApprovalId(), a.GetProjectId(), opsAttentionString(snap))
		case "apr_ops_orphan":
			t.Fatalf("AC7/AC9 an approval naming a nonexistent execution surfaced: %s",
				a.GetToolApprovalId())
		}
	}
	if own == nil {
		t.Fatalf("AC7 the caller's own tool approval (execution %s) is missing; attention = %s",
			f.approvalExecID, opsAttentionString(snap))
	}
	t.Logf("AC7 tool_approval: approval_id=%s execution_id=%s run=%s project=%s severity=%d breadcrumb=%s",
		own.GetToolApprovalId(), own.GetExecutionId(), own.GetWorkflowRunId(),
		own.GetProjectId(), own.GetSeverity(), opsCrumbString(own.GetBreadcrumb()))

	if own.GetExecutionId() != f.approvalExecID {
		t.Errorf("AC7 execution_id = %q, want %q", own.GetExecutionId(), f.approvalExecID)
	}
	if own.GetToolApprovalId() != "apr_ops_own" {
		t.Errorf("AC7 tool_approval_id = %q, want apr_ops_own", own.GetToolApprovalId())
	}
	if own.GetWorkflowRunId() != f.runApprovalID {
		t.Errorf("AC7 workflow_run_id = %q, want %q", own.GetWorkflowRunId(), f.runApprovalID)
	}
	if own.GetProjectId() != f.projectB {
		t.Errorf("AC7 project_id = %q, want %q", own.GetProjectId(), f.projectB)
	}
	if own.GetSeverity() != 2 {
		t.Errorf("AC7 severity = %d, want 2 (approvals)", own.GetSeverity())
	}
	// The approval step is bound to the feature work item, so the crumb chain is project > epic >
	// feature.
	gotCrumb := opsCrumbString(own.GetBreadcrumb())
	wantCrumb := "project:Ops Project B > epic:Ops Epic > feature:Ops Feature"
	if gotCrumb != wantCrumb {
		t.Errorf("AC7 breadcrumb = %q, want %q", gotCrumb, wantCrumb)
	}
	if own.GetCreatedAt() == nil || !own.GetCreatedAt().AsTime().Equal(requestedAt) {
		t.Errorf("AC7 created_at = %v, want requested_at %v", own.GetCreatedAt(), requestedAt)
	}

	// Project filter: the approval lives in project B. Filtering to project A must drop it, and
	// filtering to project B must keep it.
	snapA := opsCallSnapshotWithApprovals(t, pool, f.tenantID,
		&apiv1.GetOpsSnapshotRequest{ProjectId: f.projectA}, approvals)
	for _, a := range snapA.GetAttention() {
		if a.GetKind() == "tool_approval" {
			t.Errorf("AC9 filter=%s returned tool_approval %s from project %s — the project "+
				"filter must apply to tool approvals; attention = %s",
				f.projectA, a.GetToolApprovalId(), a.GetProjectId(),
				opsAttentionString(snapA))
		}
	}
	t.Logf("AC9 filter=%s attention = %s (no tool_approval)", f.projectA, opsAttentionString(snapA))

	snapB := opsCallSnapshotWithApprovals(t, pool, f.tenantID,
		&apiv1.GetOpsSnapshotRequest{ProjectId: f.projectB}, approvals)
	foundB := false
	for _, a := range snapB.GetAttention() {
		if a.GetKind() == "tool_approval" && a.GetToolApprovalId() == "apr_ops_own" {
			foundB = true
		}
	}
	if !foundB {
		t.Errorf("AC9 filter=%s dropped the project-B tool approval; attention = %s",
			f.projectB, opsAttentionString(snapB))
	}
	t.Logf("AC9 filter=%s attention = %s (tool_approval present)", f.projectB,
		opsAttentionString(snapB))
}
