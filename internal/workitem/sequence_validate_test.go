package workitem

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"github.com/beardedparrott/orchicon/internal/workflow"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Sequence validation + reorder tests (architecture-notes/
// sequential-multi-workflow-runs.md §1, §3). DB-backed parts are skipped
// unless ORCHICON_TEST_DSN is set (same convention as validate_test.go):
//
//	export ORCHICON_TEST_DSN='postgres://orchicon@127.0.0.1:5432/orchicon?sslmode=disable'
//	go test ./internal/workitem/ -run 'TestSequence|TestReorder|TestValidateSequence' -v

// TestBuildSequenceValidationError verifies the schedule-time rejection
// message matches the design contract exactly.
func TestBuildSequenceValidationError(t *testing.T) {
	err := BuildSequenceValidationError("Parent Title", []string{"Feature A", "Task C"}, nil)
	want := `Cannot schedule "Parent Title": 2 children have no workflow set — "Feature A", "Task C". Bind workflows or remove them from the sequence.`
	if err == nil || err.Error() != want {
		t.Fatalf("message mismatch:\n got: %v\nwant: %s", err, want)
	}
}

func TestValidateWorkflowFirstTransition(t *testing.T) {
	bound := "wf-1"
	runnable := []string{domain.WorkItemReady, domain.WorkItemAssigned, domain.WorkItemScheduled, domain.WorkItemRunning}
	for _, st := range runnable {
		if err := ValidateWorkflowFirstTransition("Loose Leaf", st, nil, false); err == nil {
			t.Errorf("status %q with no workflow must be rejected", st)
		} else if !strings.Contains(err.Error(), "no workflow is set") {
			t.Errorf("status %q rejection must be actionable, got %v", st, err)
		}
		if err := ValidateWorkflowFirstTransition("Loose Leaf", st, &bound, false); err != nil {
			t.Errorf("status %q with a bound workflow must pass, got %v", st, err)
		}
		// A sequence parent with children never executes itself → exempt.
		if err := ValidateWorkflowFirstTransition("Sequence Parent", st, nil, true); err != nil {
			t.Errorf("status %q on a parent with children must pass, got %v", st, err)
		}
	}
	// Non-runnable statuses are never gated.
	for _, st := range []string{domain.WorkItemPending, domain.WorkItemFailed, domain.WorkItemSucceeded, domain.WorkItemCancelled} {
		if err := ValidateWorkflowFirstTransition("Loose Leaf", st, nil, false); err != nil {
			t.Errorf("status %q must not be gated, got %v", st, err)
		}
	}
}

// TestValidateSequenceSubtreeDB walks a real subtree and reports
// workflow-less leaves and unrunnable workflows.
func TestValidateSequenceSubtreeDB(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)

	// A published workflow (runnable) and a draft workflow (not runnable).
	publishedWF := seedPublishedWorkflowForTest(t, pool, projID, true)
	draftWF := seedPublishedWorkflowForTest(t, pool, projID, false)

	parent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Parent", nil, nil, nil)
	// Leaf with no workflow → offender.
	leafNoWF := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "No Workflow Task", &parent.ID, nil, nil)
	// Leaf with a published workflow → OK.
	leafOK := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Bound Task", &parent.ID, &publishedWF, nil)
	// Container child (has its own child) → exempt; its leaf is validated.
	feature := createSequenceItem(t, pool, projID, domain.WorkItemKindFeature, "Feature", &parent.ID, nil, nil)
	_ = createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Task under Feature", &feature.ID, &draftWF, nil)
	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	noWorkflow, badWorkflow, err := ValidateSequenceSubtree(ctx, ttx.Tx, validateParentTestTenant, mustGetSequenceItem(t, pool, parent.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(noWorkflow) != 1 || noWorkflow[0] != "No Workflow Task" {
		t.Errorf("noWorkflow = %v, want [\"No Workflow Task\"]", noWorkflow)
	}
	if len(badWorkflow) != 1 || badWorkflow[0] != "Task under Feature" {
		t.Errorf("badWorkflow = %v, want [\"Task under Feature\"]", badWorkflow)
	}
	_ = leafNoWF
	_ = leafOK
}

// TestValidateSequenceScheduleDB drives the shared validation entry point:
// a valid subtree returns nil; a workflow-less leaf returns the rejection.
func TestValidateSequenceScheduleDB(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)
	wf := seedPublishedWorkflowForTest(t, pool, projID, true)

	parent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Parent", nil, nil, nil)
	_ = createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Bound", &parent.ID, &wf, nil)

	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	if err := ValidateSequenceSchedule(ctx, ttx.Tx, validateParentTestTenant, mustGetSequenceItem(t, pool, parent.ID)); err != nil {
		t.Fatalf("valid subtree should pass, got %v", err)
	}

	// Add an unbound leaf → reject.
	_ = createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Unbound", &parent.ID, nil, nil)
	if err := ValidateSequenceSchedule(ctx, ttx.Tx, validateParentTestTenant, mustGetSequenceItem(t, pool, parent.ID)); err == nil {
		t.Fatal("expected rejection for unbound leaf")
	} else if !strings.Contains(err.Error(), "1 child has no workflow set") {
		t.Fatalf("unexpected rejection message: %v", err)
	}
}

// TestReorderWorkItemsDB reorders siblings through the RPC in one
// transaction and rejects cross-parent / duplicate lists.
func TestReorderWorkItemsDB(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)

	s := New(pool, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	parent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Parent", nil, nil, nil)
	otherParent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Other Parent", nil, nil, nil)
	c1 := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "C1", &parent.ID, nil, nil)
	c2 := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "C2", &parent.ID, nil, nil)
	c3 := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "C3", &parent.ID, nil, nil)
	foreign := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Foreign", &otherParent.ID, nil, nil)

	// Reorder [c3, c1, c2] → persists.
	resp, err := s.ReorderWorkItems(ctx, connect.NewRequest(&apiv1.ReorderWorkItemsRequest{
		ProjectId: projID, ParentId: parent.ID,
		ChildIds: []string{c3.ID, c1.ID, c2.ID},
	}))
	if err != nil {
		t.Fatalf("reorder: %v", err)
	}
	if len(resp.Msg.WorkItems) != 3 {
		t.Fatalf("response has %d items, want 3", len(resp.Msg.WorkItems))
	}
	if resp.Msg.WorkItems[0].Id != c3.ID || resp.Msg.WorkItems[1].Id != c1.ID || resp.Msg.WorkItems[2].Id != c2.ID {
		t.Fatalf("reordered order = %s,%s,%s", resp.Msg.WorkItems[0].Id, resp.Msg.WorkItems[1].Id, resp.Msg.WorkItems[2].Id)
	}
	// Verify persisted sort_order.
	got := sequenceChildren(t, pool, parent.ID)
	if got[0].ID != c3.ID || got[1].ID != c1.ID || got[2].ID != c2.ID {
		t.Fatalf("persisted order = %s,%s,%s", got[0].ID, got[1].ID, got[2].ID)
	}
	// A partial reorder appends the unlisted siblings after the requested
	// ones.
	resp, err = s.ReorderWorkItems(ctx, connect.NewRequest(&apiv1.ReorderWorkItemsRequest{
		ProjectId: projID, ParentId: parent.ID, ChildIds: []string{c1.ID},
	}))
	if err != nil {
		t.Fatalf("partial reorder: %v", err)
	}
	got = sequenceChildren(t, pool, parent.ID)
	if got[0].ID != c1.ID || len(got) != 3 {
		t.Fatalf("after partial reorder: first=%s n=%d, want c1 first + all 3", got[0].ID, len(got))
	}

	// Cross-parent child → reject.
	if _, err := s.ReorderWorkItems(ctx, connect.NewRequest(&apiv1.ReorderWorkItemsRequest{
		ProjectId: projID, ParentId: parent.ID, ChildIds: []string{c1.ID, foreign.ID},
	})); err == nil {
		t.Fatal("expected rejection for a foreign child")
	}
	// Duplicate ids → reject.
	if _, err := s.ReorderWorkItems(ctx, connect.NewRequest(&apiv1.ReorderWorkItemsRequest{
		ProjectId: projID, ParentId: parent.ID, ChildIds: []string{c1.ID, c1.ID},
	})); err == nil {
		t.Fatal("expected rejection for duplicate ids")
	}
	// Empty list → reject.
	if _, err := s.ReorderWorkItems(ctx, connect.NewRequest(&apiv1.ReorderWorkItemsRequest{
		ProjectId: projID, ParentId: parent.ID, ChildIds: []string{},
	})); err == nil {
		t.Fatal("expected rejection for an empty list")
	}
}

// --- test helpers -----------------------------------------------------------

func seedPublishedWorkflowForTest(t *testing.T, pool *db.Pool, projID string, publish bool) string {
	t.Helper()
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	wf, err := db.CreateWorkflow(ctx, ttx.Tx, db.WorkflowRow{
		ID: db.NewID(), TenantID: validateParentTestTenant, ProjectID: projID,
		Name: "wf-" + db.NewID()[:8], CurrentVersion: 0, Status: domain.WorkflowDraft,
		Type: domain.WorkflowTypeTemplate,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateWorkflowVersion(ctx, ttx.Tx, db.WorkflowVersionRow{
		ID: db.NewID(), TenantID: validateParentTestTenant, WorkflowID: wf.ID,
		Version: 1, Status: domain.WorkflowVersionDraft,
		Steps:  []byte(`[{"id":"step-1","name":"Task","kind":"task","ref":"w_se_devops_engineer","worker_version":0,"depends_on":[],"config":""}]`),
		Inputs: []byte("{}"), Outputs: []byte("{}"),
	}); err != nil {
		t.Fatal(err)
	}
	if publish {
		if _, err := db.PublishWorkflowVersion(ctx, ttx.Tx, validateParentTestTenant, wf.ID, 1); err != nil {
			t.Fatal(err)
		}
		// Mirror the workflow service's publish: bump the header's
		// current_version + status so GetWorkflow reports it runnable.
		if _, err := db.UpdateWorkflowCurrentVersion(ctx, ttx.Tx, validateParentTestTenant, wf.ID, wf.Version, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return wf.ID
}

// seedEmptyDagPublishedWorkflowForTest publishes a workflow whose current version has an EMPTY step
// DAG — a run started on it can never progress (the reconciler fails it at start).
func seedEmptyDagPublishedWorkflowForTest(t *testing.T, pool *db.Pool, projID string) string {
	t.Helper()
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	wf, err := db.CreateWorkflow(ctx, ttx.Tx, db.WorkflowRow{
		ID: db.NewID(), TenantID: validateParentTestTenant, ProjectID: projID,
		Name: "empty-" + db.NewID()[:8], CurrentVersion: 0, Status: domain.WorkflowDraft,
		Type: domain.WorkflowTypeTemplate,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateWorkflowVersion(ctx, ttx.Tx, db.WorkflowVersionRow{
		ID: db.NewID(), TenantID: validateParentTestTenant, WorkflowID: wf.ID,
		Version: 1, Status: domain.WorkflowVersionDraft, Steps: []byte("[]"),
		Inputs: []byte("{}"), Outputs: []byte("{}"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishWorkflowVersion(ctx, ttx.Tx, validateParentTestTenant, wf.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdateWorkflowCurrentVersion(ctx, ttx.Tx, validateParentTestTenant, wf.ID, wf.Version, 1); err != nil {
		t.Fatal(err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return wf.ID
}

// TestValidateSequenceRejectsEmptyStepDag verifies a sequence leaf bound to a published workflow
// with an EMPTY step DAG is rejected at schedule time (arming it would create a run that can never.
func TestValidateSequenceRejectsEmptyStepDag(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)
	emptyWF := seedEmptyDagPublishedWorkflowForTest(t, pool, projID)

	parent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Parent", nil, nil, nil)
	_ = createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Empty Bound", &parent.ID, &emptyWF, nil)

	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	noWorkflow, badWorkflow, err := ValidateSequenceSubtree(ctx, ttx.Tx, validateParentTestTenant, mustGetSequenceItem(t, pool, parent.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(noWorkflow) != 0 {
		t.Errorf("unexpected offenders: noWorkflow=%v", noWorkflow)
	}
	if len(badWorkflow) != 1 || badWorkflow[0] != "Empty Bound" {
		t.Errorf("badWorkflow = %v, want [\"Empty Bound\"] (empty step DAG must be rejected)", badWorkflow)
	}
}

func createSequenceItem(t *testing.T, pool *db.Pool, projID, kind, title string, parent *string, workflowID *string, workerRef []byte) db.WorkItemRow {
	t.Helper()
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	w, err := db.CreateWorkItem(ctx, ttx.Tx, db.WorkItemRow{
		ID: db.NewID(), TenantID: validateParentTestTenant, ProjectID: projID,
		ParentID: parent, Kind: kind, Title: title, Status: domain.WorkItemPending,
		WorkflowID: workflowID, AssignedWorkerRef: workerRef,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return w
}

func mustGetSequenceItem(t *testing.T, pool *db.Pool, id string) db.WorkItemRow {
	t.Helper()
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	w, err := db.GetWorkItem(ctx, ttx.Tx, validateParentTestTenant, id)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func sequenceChildren(t *testing.T, pool *db.Pool, parentID string) []db.WorkItemRow {
	t.Helper()
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	children, err := db.ListDirectChildren(ctx, ttx.Tx, validateParentTestTenant, parentID)
	if err != nil {
		t.Fatal(err)
	}
	return children
}

// --- ControlSequence handler ------------------------------------------------

// TestControlSequenceRejectsWorkflowlessLeaf: ControlSequence must reject START on a leaf that has
// no workflow bound (InvalidArgument) — there is nothing to fire.
func TestControlSequenceRejectsWorkflowlessLeaf(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)
	svc := New(pool, slog.New(slog.NewTextHandler(os.Stderr, nil)))

	t.Run("leaf with no workflow bound", func(t *testing.T) {
		leaf := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Leaf", nil, nil, nil)
		_, err := svc.ControlSequence(ctx, connect.NewRequest(&apiv1.ControlSequenceRequest{
			Id:     leaf.ID,
			Action: apiv1.SequenceAction_SEQUENCE_ACTION_RESTART,
		}))
		if err == nil || connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("want InvalidArgument for a workflow-less leaf, got %v", err)
		}
	})

	t.Run("parent carrying a bound run is still controllable", func(t *testing.T) {
		wf := seedPublishedWorkflowForTest(t, pool, projID, true)
		parent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Bound Parent", nil, nil, nil)
		_ = createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "C", &parent.ID, &wf, nil)
		// Stamp a bound run on the parent.
		setSequenceWorkItemField(t, pool, parent.ID, func(f *db.UpdateWorkItemFields) {
			rid := "run-" + db.NewID()
			f.WorkflowRunID = &rid
		})
		var stopped []string
		svc.SetStopSequenceStarter(func(_ context.Context, _, parentID string) error {
			stopped = append(stopped, parentID)
			return nil
		})
		if _, err := svc.ControlSequence(ctx, connect.NewRequest(&apiv1.ControlSequenceRequest{
			Id:     parent.ID,
			Action: apiv1.SequenceAction_SEQUENCE_ACTION_STOP,
		})); err != nil {
			t.Fatalf("STOP on a bound-run parent must be accepted, got %v", err)
		}
		if len(stopped) != 1 || stopped[0] != parent.ID {
			t.Fatalf("stop starter received %v, want [%s]", stopped, parent.ID)
		}
	})
}

// TestControlSequenceStartRejectsActiveRun: START on a parent that is already running is a failed
// precondition — an active chain must be STOPped (parked) before it can be re-fired.
func TestControlSequenceStartRejectsActiveRun(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)
	svc := New(pool, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	wf := seedPublishedWorkflowForTest(t, pool, projID, true)

	parent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Parent", nil, nil, nil)
	_ = createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "C", &parent.ID, &wf, nil)
	setSequenceWorkItemField(t, pool, parent.ID, func(f *db.UpdateWorkItemFields) {
		status := domain.WorkItemRunning
		f.Status = &status
	})

	_, err := svc.ControlSequence(ctx, connect.NewRequest(&apiv1.ControlSequenceRequest{
		Id:     parent.ID,
		Action: apiv1.SequenceAction_SEQUENCE_ACTION_RESTART,
	}))
	if err == nil || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("want FailedPrecondition START on running parent, got %v", err)
	}
}

// TestControlSequenceResumeStops: a stopped (parked) parent resumes through the handler's injected
// starter, and a running parent stops (parks) so its schedule is cleared.
func TestControlSequenceResumeStops(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)
	svc := New(pool, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	wf := seedPublishedWorkflowForTest(t, pool, projID, true)

	parent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Parent", nil, nil, nil)
	c1 := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "C1", &parent.ID, &wf, nil)
	_ = createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "C2", &parent.ID, &wf, nil)
	// Establish chain order.
	reorderSequenceItems(t, pool, projID, parent.ID, []string{c1.ID})

	// Park the parent (parent → pending, schedule cleared) via STOP.
	svc.SetStopSequenceStarter(func(ctx context.Context, tenantID, parentID string) error {
		stop := schedulerStop{}
		return stop.stop(ctx, pool, tenantID, parentID)
	})
	svc.SetResumeSequenceStarter(func(ctx context.Context, tenantID, parentID string) error {
		stop := schedulerStop{}
		return stop.resume(ctx, pool, tenantID, parentID)
	})
	svc.SetStartSequenceStarter(func(ctx context.Context, tenantID, parentID string) error {
		stop := schedulerStop{}
		return stop.start(ctx, pool, tenantID, parentID)
	})

	// STOP: parent was running (armed by a prior fire) → parked pending.
	setSequenceWorkItemField(t, pool, parent.ID, func(f *db.UpdateWorkItemFields) {
		status := domain.WorkItemRunning
		f.Status = &status
		scheduled := time.Now().Add(time.Hour)
		f.ScheduledStartAt = &scheduled
	})
	resp, err := svc.ControlSequence(ctx, connect.NewRequest(&apiv1.ControlSequenceRequest{
		Id:     parent.ID,
		Action: apiv1.SequenceAction_SEQUENCE_ACTION_STOP,
	}))
	if err != nil {
		t.Fatalf("STOP: %v", err)
	}
	if got := resp.Msg.WorkItem.Status; got != apiv1.WorkItemStatus_WORK_ITEM_STATUS_PENDING {
		t.Errorf("parent status after STOP = %v, want pending", got)
	}
	got := mustGetSequenceItem(t, pool, parent.ID)
	if got.ScheduledStartAt != nil {
		t.Errorf("parent scheduled_start_at after STOP = %v, want cleared", got.ScheduledStartAt)
	}

	// RESUME: parked parent → running, first non-succeeded child armed.
	resp2, err := svc.ControlSequence(ctx, connect.NewRequest(&apiv1.ControlSequenceRequest{
		Id:     parent.ID,
		Action: apiv1.SequenceAction_SEQUENCE_ACTION_RESUME,
	}))
	if err != nil {
		t.Fatalf("RESUME: %v", err)
	}
	if got := resp2.Msg.WorkItem.Status; got != apiv1.WorkItemStatus_WORK_ITEM_STATUS_RUNNING {
		t.Errorf("parent status after RESUME = %v, want running", got)
	}
	if got := mustGetSequenceItem(t, pool, c1.ID); got.Status != domain.WorkItemRunning {
		t.Errorf("c1 status after RESUME = %q, want running (armed)", got.Status)
	}
}

// TestControlSequenceResumeHaltedParent: RESUME on a halted chain (parent failed, first
// non-succeeded child failed) is accepted and drives the injected resume starter.
func TestControlSequenceResumeHaltedParent(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)
	svc := New(pool, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	wf := seedPublishedWorkflowForTest(t, pool, projID, true)

	parent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Parent", nil, nil, nil)
	c1 := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "C1", &parent.ID, &wf, nil)
	c2 := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "C2", &parent.ID, &wf, nil)
	reorderSequenceItems(t, pool, projID, parent.ID, []string{c1.ID, c2.ID})

	svc.SetResumeSequenceStarter(func(ctx context.Context, tenantID, parentID string) error {
		stop := schedulerStop{}
		return stop.resume(ctx, pool, tenantID, parentID)
	})

	// Halted chain: parent failed, first child failed, later sibling pending.
	setSequenceWorkItemField(t, pool, parent.ID, func(f *db.UpdateWorkItemFields) {
		status := domain.WorkItemFailed
		f.Status = &status
	})
	setSequenceWorkItemField(t, pool, c1.ID, func(f *db.UpdateWorkItemFields) {
		status := domain.WorkItemFailed
		f.Status = &status
	})

	resp, err := svc.ControlSequence(ctx, connect.NewRequest(&apiv1.ControlSequenceRequest{
		Id:     parent.ID,
		Action: apiv1.SequenceAction_SEQUENCE_ACTION_RESUME,
	}))
	if err != nil {
		t.Fatalf("RESUME on halted parent: %v", err)
	}
	if got := resp.Msg.WorkItem.Status; got != apiv1.WorkItemStatus_WORK_ITEM_STATUS_RUNNING {
		t.Errorf("parent status after RESUME = %v, want running", got)
	}
	if got := mustGetSequenceItem(t, pool, c1.ID); got.Status != domain.WorkItemRunning {
		t.Errorf("c1 status after RESUME = %q, want running (re-armed)", got.Status)
	}
	if got := mustGetSequenceItem(t, pool, c2.ID); got.Status != domain.WorkItemPending {
		t.Errorf("c2 status after RESUME = %q, want pending (not yet)", got.Status)
	}
}

// schedulerStop bridges the test to the real scheduler primitives without
// importing the scheduler package (avoids a package cycle in tests).
type schedulerStop struct{}

func (schedulerStop) stop(ctx context.Context, pool *db.Pool, tenantID, parentID string) error {
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	parent, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, parentID)
	if err != nil {
		return err
	}
	status := domain.WorkItemPending
	if _, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, parentID, parent.Version, db.UpdateWorkItemFields{
		Status:                &status,
		ClearScheduledStartAt: true,
	}); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

func (schedulerStop) resume(ctx context.Context, pool *db.Pool, tenantID, parentID string) error {
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	parent, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, parentID)
	if err != nil {
		return err
	}
	status := domain.WorkItemRunning
	if _, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, parentID, parent.Version, db.UpdateWorkItemFields{
		Status: &status,
	}); err != nil {
		return err
	}
	children, err := db.ListDirectChildren(ctx, ttx.Tx, tenantID, parentID)
	if err != nil {
		return err
	}
	for _, c := range children {
		if c.Status != domain.WorkItemSucceeded {
			s := domain.WorkItemRunning
			if _, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, c.ID, c.Version, db.UpdateWorkItemFields{
				Status: &s,
			}); err != nil {
				return err
			}
			break
		}
	}
	return ttx.Commit(ctx)
}

func (schedulerStop) start(ctx context.Context, pool *db.Pool, tenantID, parentID string) error {
	// Unused by the test — present so SetStartSequenceStarter is satisfied
	// for the (unused) START path; it must not panic.
	return nil
}

func setSequenceWorkItemField(t *testing.T, pool *db.Pool, id string, apply func(f *db.UpdateWorkItemFields)) {
	t.Helper()
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	w, err := db.GetWorkItem(ctx, ttx.Tx, validateParentTestTenant, id)
	if err != nil {
		t.Fatal(err)
	}
	f := db.UpdateWorkItemFields{}
	apply(&f)
	if _, err := db.UpdateWorkItem(ctx, ttx.Tx, validateParentTestTenant, id, w.Version, f); err != nil {
		t.Fatal(err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func reorderSequenceItems(t *testing.T, pool *db.Pool, projID, parentID string, ordered []string) {
	t.Helper()
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	for i, id := range ordered {
		w, err := db.GetWorkItem(ctx, ttx.Tx, validateParentTestTenant, id)
		if err != nil {
			t.Fatal(err)
		}
		o := float64(i + 1)
		if _, err := db.UpdateWorkItem(ctx, ttx.Tx, validateParentTestTenant, id, w.Version, db.UpdateWorkItemFields{
			SortOrder: &o,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// TestUpdateRejectsRunnableStatusWithoutWorkflowDB (AC 1) drives the Connect surface directly: a
// status TRANSITION into a runnable status (ready / assigned / scheduled / running) is rejected.
func TestUpdateRejectsRunnableStatusWithoutWorkflowDB(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)
	svc := New(pool, slog.New(slog.NewTextHandler(os.Stderr, nil)))

	leaf := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Workflow-less leaf", nil, nil, nil)
	for _, st := range []string{domain.WorkItemReady, domain.WorkItemAssigned, domain.WorkItemScheduled, domain.WorkItemRunning} {
		status := statusToProto(st)
		_, err := svc.UpdateWorkItem(ctx, connect.NewRequest(&apiv1.UpdateWorkItemRequest{Id: leaf.ID, Status: &status}))
		if err == nil || connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("transition to %q with no workflow: got %v, want FailedPrecondition", st, err)
		}
	}
	if got := mustGetSequenceItem(t, pool, leaf.ID).Status; got != domain.WorkItemPending {
		t.Fatalf("a rejected transition must not persist; status = %q, want pending", got)
	}

	// The SAME request that binds a workflow is let through (post-update
	// binding, not the stale row).
	wf := seedPublishedWorkflowForTest(t, pool, projID, true)
	assigned := statusToProto(domain.WorkItemAssigned)
	if _, err := svc.UpdateWorkItem(ctx, connect.NewRequest(&apiv1.UpdateWorkItemRequest{
		Id: leaf.ID, WorkflowId: &wf, Status: &assigned,
	})); err != nil {
		t.Fatalf("transition on the request that binds a workflow rejected: %v", err)
	}
	if got := mustGetSequenceItem(t, pool, leaf.ID).Status; got != domain.WorkItemAssigned {
		t.Fatalf("bound transition status = %q, want assigned", got)
	}

	// A sequence parent with children owns ordering only — exempt.
	parent := createSequenceItem(t, pool, projID, domain.WorkItemKindEpic, "Sequence container", nil, nil,
		[]byte(`{"worker_id":"w1"}`))
	_ = createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Bound child", &parent.ID, &wf, nil)
	running := statusToProto(domain.WorkItemRunning)
	if _, err := svc.UpdateWorkItem(ctx, connect.NewRequest(&apiv1.UpdateWorkItemRequest{
		Id: parent.ID, Status: &running,
	})); err != nil {
		t.Fatalf("a sequence parent with children must be exempt from the guard, got %v", err)
	}
}

// TestCreateScheduledWithoutWorkflowRejectedDB (AC 1 + AC 6, the CREATE half): creating a work item
// that lands directly in 'scheduled' with no workflow binding is exactly the zombie the retired.
func TestCreateScheduledWithoutWorkflowRejectedDB(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)
	svc := New(pool, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	start := timestamppb.New(time.Now().Add(time.Hour))

	// No workflow + a schedule → loud rejection (nothing is created).
	if _, err := svc.CreateWorkItem(ctx, connect.NewRequest(&apiv1.CreateWorkItemRequest{
		ProjectId: projID, Kind: apiv1.WorkItemKind_WORK_ITEM_KIND_EPIC,
		Title: "Scheduled unbound", ScheduledStartAt: start,
	})); err == nil {
		t.Fatal("scheduled create with no workflow must be rejected")
	} else if !strings.Contains(err.Error(), "no workflow is set") {
		t.Fatalf("rejection must be actionable, got %v", err)
	}

	// The same create WITHOUT a schedule still lands pending (the gate is a
	// schedule gate, not a create gate).
	pending, err := svc.CreateWorkItem(ctx, connect.NewRequest(&apiv1.CreateWorkItemRequest{
		ProjectId: projID, Kind: apiv1.WorkItemKind_WORK_ITEM_KIND_EPIC,
		Title: "Pending unbound",
	}))
	if err != nil {
		t.Fatalf("pending create with no workflow must still be allowed: %v", err)
	}
	if got := pending.Msg.WorkItem.Status; got != apiv1.WorkItemStatus_WORK_ITEM_STATUS_PENDING {
		t.Fatalf("status = %v, want pending", got)
	}

	// A bound workflow + a schedule is the normal bound run — accepted.
	wf := seedPublishedWorkflowForTest(t, pool, projID, true)
	bound, err := svc.CreateWorkItem(ctx, connect.NewRequest(&apiv1.CreateWorkItemRequest{
		ProjectId: projID, Kind: apiv1.WorkItemKind_WORK_ITEM_KIND_EPIC,
		Title: "Scheduled bound", WorkflowId: wf, ScheduledStartAt: start,
	}))
	if err != nil {
		t.Fatalf("scheduled create with a bound workflow rejected: %v", err)
	}
	if got := bound.Msg.WorkItem.Status; got != apiv1.WorkItemStatus_WORK_ITEM_STATUS_SCHEDULED {
		t.Fatalf("status = %v, want scheduled", got)
	}
}

// TestControlSequenceRestartLeafAfterAbortDB (AC1) drives the real abort path: AbortRunInTx leaves
// work_items.workflow_run_id pointing at the aborted run and the item failed, and a leaf RESTART
// must be accepted anyway — only a LIVE (pending/running/paused) run may refuse it.
func TestControlSequenceRestartLeafAfterAbortDB(t *testing.T) {
	pool := validateParentTestPool(t)
	ctx := tenant.WithID(context.Background(), validateParentTestTenant)
	projID := validateParentProject(t, ctx, pool)
	svc := New(pool, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	wf := seedPublishedWorkflowForTest(t, pool, projID, true)
	leaf := createSequenceItem(t, pool, projID, domain.WorkItemKindTask, "Abort Leaf", nil, &wf, nil)

	// Seed a run bound to the leaf and stamp it on the item.
	now := time.Now().UTC()
	ttx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	run, err := db.CreateWorkflowRun(ctx, ttx.Tx, db.WorkflowRunRow{
		ID: db.NewID(), TenantID: validateParentTestTenant,
		WorkflowID: wf, WorkflowVersion: 1, ProjectID: projID,
		Status: domain.WorkflowRunRunning, WorkItemID: leaf.ID,
		RunContext: []byte("{}"), StartedAt: &now,
	})
	if err != nil {
		t.Fatalf("create workflow run: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	setSequenceWorkItemField(t, pool, leaf.ID, func(f *db.UpdateWorkItemFields) {
		rid := run.ID
		status := domain.WorkItemRunning
		f.WorkflowRunID = &rid
		f.Status = &status
	})

	t.Run("running run blocks RESTART", func(t *testing.T) {
		_, err := svc.ControlSequence(ctx, connect.NewRequest(&apiv1.ControlSequenceRequest{
			Id: leaf.ID, Action: apiv1.SequenceAction_SEQUENCE_ACTION_RESTART,
		}))
		if err == nil || connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("want FailedPrecondition while the bound run is running, got %v", err)
		}
	})

	// Abort the run through the exact path the product uses.
	atx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.AbortRunInTx(ctx, atx.Tx, validateParentTestTenant, run.ID, domain.WorkItemFailed); err != nil {
		atx.Rollback(ctx)
		t.Fatalf("AbortRunInTx: %v", err)
	}
	if err := atx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	// The precondition AC1 names: the item still carries the aborted run's id.
	gtx, err := pool.BeginTenantTx(ctx, validateParentTestTenant)
	if err != nil {
		t.Fatal(err)
	}
	after, err := db.GetWorkItem(ctx, gtx.Tx, validateParentTestTenant, leaf.ID)
	gtx.Rollback(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.WorkflowRunID != run.ID {
		t.Fatalf("workflow_run_id = %q, want the aborted run %q (the stale pointer this test is about)", after.WorkflowRunID, run.ID)
	}
	if after.Status != domain.WorkItemFailed {
		t.Fatalf("status = %q, want %q after abort", after.Status, domain.WorkItemFailed)
	}

	var started []string
	svc.SetStartWorkflowStarter(func(_ context.Context, _, _, _, wiID string) error {
		started = append(started, wiID)
		return nil
	})
	if _, err := svc.ControlSequence(ctx, connect.NewRequest(&apiv1.ControlSequenceRequest{
		Id: leaf.ID, Action: apiv1.SequenceAction_SEQUENCE_ACTION_RESTART,
	})); err != nil {
		t.Fatalf("RESTART after abort must succeed, got %v", err)
	}
	if len(started) != 1 || started[0] != leaf.ID {
		t.Fatalf("start starter received %v, want [%s]", started, leaf.ID)
	}

	t.Run("missing run does not block", func(t *testing.T) {
		ghost := "run-" + db.NewID()
		setSequenceWorkItemField(t, pool, leaf.ID, func(f *db.UpdateWorkItemFields) {
			rid := ghost
			f.WorkflowRunID = &rid
		})
		started = nil
		if _, err := svc.ControlSequence(ctx, connect.NewRequest(&apiv1.ControlSequenceRequest{
			Id: leaf.ID, Action: apiv1.SequenceAction_SEQUENCE_ACTION_RESTART,
		})); err != nil {
			t.Fatalf("RESTART with a stale pointer to a deleted run must succeed, got %v", err)
		}
		if len(started) != 1 || started[0] != leaf.ID {
			t.Fatalf("start starter received %v, want [%s]", started, leaf.ID)
		}
	})
}
