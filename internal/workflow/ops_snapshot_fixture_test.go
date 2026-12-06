package workflow

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	assets "github.com/beardedparrott/orchicon"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/migrate"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// opsTestPool opens the throwaway database the DB-backed tests run against. It SKIPS when
// ORCHICON_TEST_DSN is unset rather than silently passing: a snapshot test that never touched a
// database would prove nothing about lanes, breadcrumbs or query counts.
//
// The fixture rows are deleted and the schema re-migrated at the end of every test, so a re-run
// never trips over a previous run's rows and a shared throwaway database is left clean.
//
// SAFETY: this used to `DROP SCHEMA public CASCADE`. The repo's other DB tests document
// ORCHICON_TEST_DSN pointing at a live-looking `orchicon` database, so a drop-schema reset here
// could wipe real data. It is gone: the pool now only ever DELETEs the two tenant ids this file
// seeds, and never removes a schema.
func opsTestPool(t *testing.T) *db.Pool {
	t.Helper()
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed Ops Deck snapshot tests")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	t.Cleanup(func() { opsPurgeTenants(t, pool) })
	// The seeded rows are removed up front too, so a run that was killed mid-test does not leave
	// duplicate keys behind for the next one.
	opsPurgeTenants(t, pool)
	if err := migrate.Run(ctx, pool, assets.MigrationsFS, assets.MigrationsDir); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	return pool
}

// opsSeededTenants are the only tenants this file ever writes, and therefore the only rows
// opsPurgeTenants will delete. Anything else in the database is left untouched.
var opsSeededTenants = []string{"tnt_opsdeck_a", "tnt_opsdeck_other"}

// opsPurgeTenants deletes every row the fixture seeds, scoped to opsSeededTenants. It runs as the
// pooled connection (no tenant tx) because it removes the tenants' rows outright.
func opsPurgeTenants(t *testing.T, pool *db.Pool) {
	t.Helper()
	ctx := context.Background()
	// Children before parents; every statement is scoped to the seeded tenants.
	stmts := []string{
		`DELETE FROM worker_executions WHERE tenant_id = ANY($1)`,
		`DELETE FROM workflow_step_runs WHERE tenant_id = ANY($1)`,
		`DELETE FROM workflow_runs WHERE tenant_id = ANY($1)`,
		`DELETE FROM workflow_versions WHERE tenant_id = ANY($1)`,
		`DELETE FROM workflows WHERE tenant_id = ANY($1)`,
		`DELETE FROM usage_records WHERE tenant_id = ANY($1)`,
		`DELETE FROM work_item_dependencies WHERE tenant_id = ANY($1)`,
		`DELETE FROM work_items WHERE tenant_id = ANY($1)`,
		`DELETE FROM workers WHERE tenant_id = ANY($1)`,
		`DELETE FROM projects WHERE tenant_id = ANY($1)`,
	}
	for _, stmt := range stmts {
		if _, err := pool.Exec(ctx, stmt, opsSeededTenants); err != nil {
			// A table that does not exist in this schema is not a failure for the purge; a real
			// error is.
			if strings.Contains(err.Error(), "does not exist") {
				continue
			}
			t.Fatalf("purge seeded tenants: %v\nstatement: %s", err, stmt)
		}
	}
}

// opsFixture is one fully-seeded tenant world used by every assertion below.
type opsFixture struct {
	tenantID string
	// projectA carries the epic › feature › task chain and the main running lane.
	projectA string
	projectB string

	// the live lane on the task work item (one running worker step, one upcoming step)
	runRunningID string
	// the run whose step sits in approval_pending
	runApprovalID string
	// the task work item the running run is bound to
	taskItemID string
	epicItemID string
	featureID  string

	scheduledItemID string
	recurringItemID string
	ephemeralItemID string

	workerID   string
	workerName string
	execID     string
	// approvalStepRunID is the step run in approval_pending (AC7).
	approvalStepRunID string
	// approvalExecID is the execution behind the projectB approval lane. A Tier-2 tool approval
	// resolves its project/breadcrumb through the execution it names, so the fixture needs a real
	// execution row per lane a tool approval is seeded against (AC7 tool-approval half).
	approvalExecID string
	// otherExecID is the second tenant's execution. Its pending approval must never surface: the
	// approval store is process-wide and carries no tenant of its own.
	otherExecID string
}

// opsSeedProject creates a project with the given id/name.
func opsSeedProject(t *testing.T, pool *db.Pool, tenantID, id, name string) {
	t.Helper()
	ctx := context.Background()
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := db.CreateProject(ctx, ttx.Tx, db.ProjectRow{
		ID: id, TenantID: tenantID, Name: name, Slug: id,
		Status: "active", MaxConcurrentRuns: 4,
		Goals: []byte("[]"), ContextFiles: []byte("[]"), SkillFiles: []byte("[]"),
		ExecutionMode: "local",
	}); err != nil {
		t.Fatalf("create project %s: %v", id, err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit project %s: %v", id, err)
	}
}

// opsSeedWorkItem creates a work item.
func opsSeedWorkItem(t *testing.T, pool *db.Pool, w db.WorkItemRow) {
	t.Helper()
	ctx := context.Background()
	ttx, err := pool.BeginTenantTx(ctx, w.TenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := db.CreateWorkItem(ctx, ttx.Tx, w); err != nil {
		t.Fatalf("create work item %s: %v", w.ID, err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit work item %s: %v", w.ID, err)
	}
}

// opsTestStepsJSON is the two-step workflow the live lane runs: `plan` then `build` (which depends
// on plan), so the bead queue order is deterministic.
const opsTestStepsJSON = `[
  {"id":"plan","name":"Plan","kind":"task","position_x":0,"position_y":0},
  {"id":"build","name":"Build","kind":"task","depends_on":["plan"],"position_x":200,"position_y":0}
]`

// opsSeedWorkflowVersion creates a workflow plus version 1 carrying opsTestStepsJSON.
func opsSeedWorkflowVersion(t *testing.T, pool *db.Pool, tenantID, projectID, workflowID, name string) {
	t.Helper()
	ctx := context.Background()
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := db.CreateWorkflow(ctx, ttx.Tx, db.WorkflowRow{
		ID: workflowID, TenantID: tenantID, ProjectID: projectID, Name: name,
		CurrentVersion: 1, Status: "published", Type: "workflow", GitStrategy: strptr("local"),
	}); err != nil {
		t.Fatalf("create workflow %s: %v", workflowID, err)
	}
	if _, err := db.CreateWorkflowVersion(ctx, ttx.Tx, db.WorkflowVersionRow{
		ID: workflowID + "-v1", TenantID: tenantID, WorkflowID: workflowID, Version: 1,
		Status: "published", Steps: []byte(opsTestStepsJSON),
		Inputs: []byte("[]"), Outputs: []byte("[]"),
	}); err != nil {
		t.Fatalf("create workflow version: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit workflow %s: %v", workflowID, err)
	}
}

// seedOpsFixture builds the world AC3-AC9 assert against, in ONE tenant plus a second tenant whose
// run must never appear.
func seedOpsFixture(t *testing.T, pool *db.Pool) *opsFixture {
	t.Helper()
	f := &opsFixture{
		tenantID:          "tnt_opsdeck_a",
		projectA:          "prj_opsdeck_a",
		projectB:          "prj_opsdeck_b",
		runRunningID:      "wfr_ops_running",
		runApprovalID:     "wfr_ops_approval",
		epicItemID:        "wi_ops_epic",
		featureID:         "wi_ops_feature",
		taskItemID:        "wi_ops_task",
		scheduledItemID:   "wi_ops_scheduled",
		recurringItemID:   "wi_ops_recurring",
		ephemeralItemID:   "wi_ops_ephemeral",
		workerID:          "wkr_ops",
		workerName:        "Ops Runner",
		execID:            "exec_ops_running",
		approvalStepRunID: "wsr_ops_approval_step",
		approvalExecID:    "exec_ops_approval",
		otherExecID:       "exec_ops_other",
	}

	// Two projects in the caller's tenant, plus a second tenant entirely.
	opsSeedProject(t, pool, f.tenantID, f.projectA, "Ops Project A")
	opsSeedProject(t, pool, f.tenantID, f.projectB, "Ops Project B")
	opsSeedProject(t, pool, "tnt_opsdeck_other", "prj_other", "Other Tenant Project")

	// Worker (the active execution resolves its name through this row).
	ctx := context.Background()
	ttx, err := pool.BeginTenantTx(ctx, f.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := db.CreateWorker(ctx, ttx.Tx, db.WorkerRow{
		ID: f.workerID, TenantID: f.tenantID, Name: f.workerName, Slug: "ops-runner",
		Status: "active", CurrentVersion: 3,
	}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit worker: %v", err)
	}

	opsSeedWorkflowVersion(t, pool, f.tenantID, f.projectA, "wf_ops_a", "Ops Workflow A")
	opsSeedWorkflowVersion(t, pool, f.tenantID, f.projectB, "wf_ops_b", "Ops Workflow B")

	// The epic › feature › task chain. The task is what the running run is bound to, so its
	// breadcrumb must be [project, epic, feature, task].
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: f.epicItemID, TenantID: f.tenantID, ProjectID: f.projectA,
		Kind: domain.WorkItemKindEpic, Title: "Ops Epic", Status: domain.WorkItemReady,
	})
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: f.featureID, TenantID: f.tenantID, ProjectID: f.projectA,
		ParentID: strptr(f.epicItemID),
		Kind:     domain.WorkItemKindFeature, Title: "Ops Feature", Status: domain.WorkItemReady,
	})
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: f.taskItemID, TenantID: f.tenantID, ProjectID: f.projectA,
		ParentID: strptr(f.featureID),
		Kind:     domain.WorkItemKindTask, Title: "Ops Task", Status: domain.WorkItemRunning,
	})

	// The live lane: a running run on the task work item.
	opsSeedRun(t, pool, f.tenantID, db.WorkflowRunRow{
		ID: f.runRunningID, TenantID: f.tenantID, WorkflowID: "wf_ops_a", WorkflowVersion: 1,
		ProjectID: f.projectA, Status: domain.WorkflowRunRunning,
		CurrentStep: "build", RunContext: []byte("{}"), WorkItemID: f.taskItemID,
		RuntimeImage: "base", StartedAt: timePtr(time.Now().Add(-20 * time.Minute).UTC()),
	})
	// `plan` succeeded and `build` is running with an execution attached.
	opsSeedStepRun(t, pool, db.WorkflowStepRunRow{
		ID: "wsr_ops_plan", TenantID: f.tenantID, WorkflowRunID: f.runRunningID,
		StepID: "plan", StepName: "Plan", StepKind: domain.StepKindTask,
		Status: domain.StepRunSucceeded, Iteration: 1, Result: []byte("{}"),
	})
	opsSeedStepRun(t, pool, db.WorkflowStepRunRow{
		ID: "wsr_ops_build", TenantID: f.tenantID, WorkflowRunID: f.runRunningID,
		StepID: "build", StepName: "Build", StepKind: domain.StepKindTask,
		Status: domain.StepRunRunning, Iteration: 1, Result: []byte("{}"),
		WorkerExecutionID: f.execID,
	})
	// The execution behind that running step.
	opsSeedExecution(t, pool, db.ExecutionRow{
		ID: f.execID, TenantID: f.tenantID, ProjectID: f.projectA,
		WorkerID: f.workerID, WorkerVersion: 3, AdapterID: strptr("adp_ops"),
		Status: domain.ExecutionRunning, HealthState: "healthy",
		WorkflowRunID: f.runRunningID, WorkflowStepID: "wsr_ops_build",
		StartedAt: timePtr(time.Now().Add(-5 * time.Minute).UTC()),
	})

	// The approval lane: a second run whose step waits on a human.
	opsSeedRun(t, pool, f.tenantID, db.WorkflowRunRow{
		ID: f.runApprovalID, TenantID: f.tenantID, WorkflowID: "wf_ops_b", WorkflowVersion: 1,
		ProjectID: f.projectB, Status: domain.WorkflowRunRunning,
		CurrentStep: "plan", RunContext: []byte("{}"), WorkItemID: f.featureID,
		RuntimeImage: "base", StartedAt: timePtr(time.Now().Add(-10 * time.Minute).UTC()),
	})
	// The execution behind the approval step, so a Tier-2 tool approval raised against this
	// execution resolves to projectB (and to the feature work item's breadcrumb).
	opsSeedExecution(t, pool, db.ExecutionRow{
		ID: f.approvalExecID, TenantID: f.tenantID, ProjectID: f.projectB,
		WorkerID: f.workerID, WorkerVersion: 3, AdapterID: strptr("adp_ops"),
		Status: domain.ExecutionRunning, HealthState: "healthy",
		WorkflowRunID: f.runApprovalID, WorkflowStepID: f.approvalStepRunID,
		StartedAt: timePtr(time.Now().Add(-9 * time.Minute).UTC()),
	})
	opsSeedStepRun(t, pool, db.WorkflowStepRunRow{
		ID: f.approvalStepRunID, TenantID: f.tenantID, WorkflowRunID: f.runApprovalID,
		StepID: "plan", StepName: "Plan", StepKind: domain.StepKindApproval,
		Status: domain.StepRunApprovalPending, Iteration: 1, Result: []byte("{}"),
		WorkerExecutionID: f.approvalExecID,
	})

	// Incoming: one scheduled 10 minutes ahead, one recurring 30 hours ahead, one ephemeral that
	// must never appear.
	now := time.Now().UTC()
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: f.scheduledItemID, TenantID: f.tenantID, ProjectID: f.projectA,
		Kind: domain.WorkItemKindTask, Title: "Scheduled Soon", Status: domain.WorkItemPending,
		ScheduledStartAt: timePtr(now.Add(10 * time.Minute)),
	})
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: f.recurringItemID, TenantID: f.tenantID, ProjectID: f.projectA,
		Kind: domain.WorkItemKindTask, Title: "Recurring Later", Status: domain.WorkItemPending,
		RecurringSchedule: []byte(`{"frequency":"daily","interval":1}`),
		RecurringEnabled:  true, NextRunAt: timePtr(now.Add(30 * time.Hour)),
	})
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: f.ephemeralItemID, TenantID: f.tenantID, ProjectID: f.projectA,
		Kind: domain.WorkItemKindTask, Title: "Quick Work", Status: domain.WorkItemReady,
		Ephemeral: true, ScheduledStartAt: timePtr(now.Add(5 * time.Minute)),
	})

	// The second tenant's live run must never surface in the caller's snapshot. It carries a step
	// run and an execution so a process-wide tool approval naming THAT execution has something to
	// resolve against — and still must not appear.
	opsSeedRun(t, pool, "tnt_opsdeck_other", db.WorkflowRunRow{
		ID: "wfr_other_running", TenantID: "tnt_opsdeck_other", WorkflowID: "wf_ops_a",
		WorkflowVersion: 1, ProjectID: "prj_other", Status: domain.WorkflowRunRunning,
		CurrentStep: "plan", RunContext: []byte("{}"), RuntimeImage: "base",
		StartedAt: timePtr(now.Add(-1 * time.Minute)),
	})
	opsSeedStepRun(t, pool, db.WorkflowStepRunRow{
		ID: "wsr_other_running", TenantID: "tnt_opsdeck_other", WorkflowRunID: "wfr_other_running",
		StepID: "plan", StepName: "Plan", StepKind: domain.StepKindTask,
		Status: domain.StepRunRunning, Iteration: 1, Result: []byte("{}"),
		WorkerExecutionID: f.otherExecID,
	})
	opsSeedExecution(t, pool, db.ExecutionRow{
		ID: f.otherExecID, TenantID: "tnt_opsdeck_other", ProjectID: "prj_other",
		WorkerID: "wkr_other", WorkerVersion: 1, AdapterID: strptr("adp_ops"),
		Status: domain.ExecutionRunning, HealthState: "healthy",
		WorkflowRunID: "wfr_other_running", WorkflowStepID: "wsr_other_running",
		StartedAt: timePtr(now.Add(-1 * time.Minute)),
	})

	// Lane A's running execution has measured usage rows; lane B (approval) has NONE, which is what
	// makes the unset-vs-zero half of AC3 assertable from one fixture: a lane whose rows are absent
	// must serialise speed UNSET rather than 0 tok/s.
	for _, row := range opsSpeedRows {
		opsSeedUsage(t, pool, row)
	}

	return f
}

func opsSeedRun(t *testing.T, pool *db.Pool, tenantID string, r db.WorkflowRunRow) {
	t.Helper()
	ctx := context.Background()
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := db.CreateWorkflowRun(ctx, ttx.Tx, r); err != nil {
		t.Fatalf("create run %s: %v", r.ID, err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit run %s: %v", r.ID, err)
	}
}

func opsSeedStepRun(t *testing.T, pool *db.Pool, s db.WorkflowStepRunRow) {
	t.Helper()
	ctx := context.Background()
	ttx, err := pool.BeginTenantTx(ctx, s.TenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, s); err != nil {
		t.Fatalf("create step run %s: %v", s.ID, err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit step run %s: %v", s.ID, err)
	}
}

func opsSeedExecution(t *testing.T, pool *db.Pool, e db.ExecutionRow) {
	t.Helper()
	ctx := context.Background()
	ttx, err := pool.BeginTenantTx(ctx, e.TenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := db.CreateExecution(ctx, ttx.Tx, e); err != nil {
		t.Fatalf("create execution %s: %v", e.ID, err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit execution %s: %v", e.ID, err)
	}
}

func strptr(s string) *string        { return &s }
func timePtr(t time.Time) *time.Time { return &t }

// opsI64 is the int64 twin of strptr, for the SPEED columns — whose nil-ness is the whole point of
// the figure: nil means "not measured", 0 would claim "instant".
func opsI64(v int64) *int64 { return &v }

// opsSpeedRows are the two timing rows seeded on lane A's running execution, and the exact inputs
// TestOpsSnapshotSpeed reduces through the shared helper to get the figure it expects. They live here
// (not inside the test) so the seeded row and the expected value cannot drift apart.
//
// The numbers are deliberately round: row 1 decodes 800 tokens over 1.6s = 500 tok/s, row 2 decodes
// 1200 over 3.0s = 400 tok/s, so the fold is 450. Prefill (non-cached prompt over TTFT) is 1200/0.4 =
// 3000 and (3000+500)/1.0 = 3500, so 3250 — and row 2's 800 cache-READ tokens must not enter its
// numerator, which is why the prefill figure is not 3800.
var opsSpeedRows = []db.UsageRecordRow{
	{
		TenantID: "tnt_opsdeck_a", ProjectID: "prj_opsdeck_a", ExecutionID: "exec_ops_running",
		WorkerID: "wkr_ops", AdapterKind: "opencode", Provider: "anthropic", Model: "claude-x",
		PromptTokens: 1200, CompletionTokens: 800, CacheWriteTokens: 0, CacheReadTokens: 0,
		DurationMs: opsI64(2000), TTFTMs: opsI64(400), DecodeMs: opsI64(1600),
	},
	{
		TenantID: "tnt_opsdeck_a", ProjectID: "prj_opsdeck_a", ExecutionID: "exec_ops_running",
		WorkerID: "wkr_ops", AdapterKind: "opencode", Provider: "anthropic", Model: "claude-x",
		PromptTokens: 3000, CompletionTokens: 1200, CacheWriteTokens: 500, CacheReadTokens: 800,
		DurationMs: opsI64(4000), TTFTMs: opsI64(1000), DecodeMs: opsI64(3000),
	},
}

// opsSeedUsage inserts one usage_records row in the caller's tenant. usage_records is RLS-protected,
// so like every other write in this file it goes through a tenant transaction.
func opsSeedUsage(t *testing.T, pool *db.Pool, row db.UsageRecordRow) {
	t.Helper()
	ctx := context.Background()
	ttx, err := pool.BeginTenantTx(ctx, row.TenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := db.CreateUsageRecord(ctx, ttx.Tx, row); err != nil {
		t.Fatalf("create usage record: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit usage record: %v", err)
	}
}

// opsSpeedSamples maps the seeded rows onto aggregate inputs the way the read side does, with the
// per-request answer a resolver would give for their adapter kind. TestOpsSnapshotSpeed reduces these
// through the shared helper instead of quoting a literal, so an expected figure can never be typed in
// ahead of the implementation and then defended.
func opsSpeedSamples(perRequest bool) []speed.Sample {
	out := make([]speed.Sample, 0, len(opsSpeedRows))
	for _, r := range opsSpeedRows {
		out = append(out, db.SpeedSampleRow{
			ExecutionID: r.ExecutionID, WorkerID: r.WorkerID, AdapterKind: r.AdapterKind,
			Provider: r.Provider, Model: r.Model,
			PromptTokens: r.PromptTokens, CacheReadTokens: r.CacheReadTokens,
			CacheWriteTokens: r.CacheWriteTokens, CompletionTokens: r.CompletionTokens,
			DurationMs: r.DurationMs, TTFTMs: r.TTFTMs, DecodeMs: r.DecodeMs,
		}.Sample(perRequest))
	}
	return out
}

var _ = apiv1.GetOpsSnapshotRequest{}
