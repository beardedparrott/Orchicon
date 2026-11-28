package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/workflow"
)

// TestExecutionDeliveredVerdict pins the exact predicate used when WorkflowReconciler reads a
// failed execution directly (before TaskReconciler.transitionWorkItemOnResult ->
// propagateStepRunResults commits).
func TestExecutionDeliveredVerdict(t *testing.T) {
	const failOutput = "Review complete.\n\nORCHICON WORKER SUMMARY: failure — Two defects found.\n"
	const okOutput = "All done.\n\nORCHICON WORKER SUMMARY: success — Everything passes.\n"

	cases := []struct {
		name string
		exec db.ExecutionRow
		want string
	}{
		{
			name: "failed with worker summary failure prefix",
			exec: db.ExecutionRow{
				Status:       domain.ExecutionFailed,
				Output:       failOutput,
				ErrorMessage: "worker reported failure in its own ORCHICON WORKER SUMMARY: Two defects found.",
			},
			want: "failure",
		},
		{
			name: "failed with prefix even if output truncated",
			exec: db.ExecutionRow{
				Status:       domain.ExecutionFailed,
				Output:       "",
				ErrorMessage: "worker reported failure in its own ORCHICON WORKER SUMMARY: Two defects found.",
			},
			want: "failure",
		},
		{
			name: "failed with blank error_message and failure summary in output",
			exec: db.ExecutionRow{
				Status:       domain.ExecutionFailed,
				Output:       failOutput,
				ErrorMessage: "",
			},
			want: "failure",
		},
		{
			name: "evidence gate rejected false success is NOT a delivered verdict",
			exec: db.ExecutionRow{
				Status:       domain.ExecutionFailed,
				Output:       okOutput,
				ErrorMessage: "the worker reported success but the evidence contradicts it — not substantiated: project_gate",
			},
			want: "",
		},
		{
			name: "infra crash with no summary is NOT a delivered verdict",
			exec: db.ExecutionRow{
				Status:       domain.ExecutionFailed,
				Output:       "partial tool log",
				ErrorMessage: "provider stream failed: provider status 400 Bad Request",
			},
			want: "",
		},
		{
			name: "fatal stall with stray failure marker is NOT a delivered verdict",
			exec: db.ExecutionRow{
				Status:       domain.ExecutionFailed,
				Output:       failOutput,
				ErrorMessage: "stalled:no_progress",
			},
			want: "",
		},
		{
			name: "succeeded execution returns empty",
			exec: db.ExecutionRow{
				Status: domain.ExecutionSucceeded,
				Output: failOutput,
			},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := executionDeliveredVerdict(tc.exec); got != tc.want {
				t.Errorf("executionDeliveredVerdict() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPRReviewerRejectionRoutesToSSEDespitePropagationRace reproduces the exact incident from
// workflow run 01M8HPQ6RJPP09ST4WHFZXS469:
//
//  1. PR Reviewer finishes cleanly with `ORCHICON WORKER SUMMARY: failure`.
//  2. TaskReconciler.OnResult commits executions.status='failed' (with output + error_message),
//     then runs ReconcileExecutionGit (77ms) before calling propagateStepRunResults.
//  3. WorkflowReconciler.reconcileRun polls inside that gap while step-pr-reviewer.Result still
//     carries only dispatch-time keys (no _decision, no _verdict) and ticket.Results is `{}`.
//
// The reconciler MUST route the rejection through step-9gfybwnv back to step-sse with ZERO
// recovery triggers — never re-dispatching PR Reviewer via summarize_restart.
func TestPRReviewerRejectionRoutesToSSEDespitePropagationRace(t *testing.T) {
	if os.Getenv("ORCHICON_TEST_DSN") == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed verdict routing race test")
	}
	ctx := context.Background()
	trigger := &recordingRecoveryTrigger{}

	steps := []workflow.StepWire{
		{
			ID:     "step-sse",
			Name:   "Senior Software Engineer",
			Kind:   domain.StepKindTask,
			Ref:    "w_se_senior_software_engineer",
			Config: `{"recovery":{"strategy":"summarize_restart","max_attempts":6}}`,
		},
		{
			ID:        "step-pr-reviewer",
			Name:      "PR Reviewer",
			Kind:      domain.StepKindTask,
			Ref:       "w_se_pr_reviewer",
			DependsOn: []string{"step-sse"},
			Config:    `{"recovery":{"strategy":"summarize_restart","max_attempts":6}}`,
		},
		{
			ID:        "step-9gfybwnv",
			Name:      "Loop Decision",
			Kind:      domain.StepKindLoopDecision,
			DependsOn: []string{"step-pr-reviewer"},
			Config:    `{"max_iterations":6,"success_branch":"step-qa","loop_branch":"step-sse"}`,
		},
		{
			ID:        "step-qa",
			Name:      "QA Engineer",
			Kind:      domain.StepKindTask,
			Ref:       "w_se_qa_engineer",
			DependsOn: []string{"step-9gfybwnv"},
			Config:    `{"recovery":{"strategy":"summarize_restart","max_attempts":6}}`,
		},
	}

	var prExecID string
	pool, rc, run, _ := newReconcileRun(t, trigger, steps, func(t *testing.T, ttx *db.TenantTx, run db.WorkflowRunRow, ticket db.WorkItemRow) {
		now := time.Now().UTC()
		prExecID = db.NewID()
		exec, err := db.CreateExecution(ctx, ttx.Tx, db.ExecutionRow{
			ID:             prExecID,
			TenantID:       approvalTestTenant,
			ProjectID:      run.ProjectID,
			TaskID:         ticket.ID,
			WorkerID:       "w_se_pr_reviewer",
			WorkerName:     "PR Reviewer",
			WorkerVersion:  1,
			Status:         domain.ExecutionFailed,
			HealthState:    domain.HealthTerminating,
			StartedAt:      &now,
			EndedAt:        &now,
			WorkflowRunID:  run.ID,
			WorkflowStepID: "step-pr-reviewer",
		})
		if err != nil {
			t.Fatalf("create pr reviewer execution: %v", err)
		}
		out := "Reviewed diff.\n\nORCHICON WORKER SUMMARY: failure — Two defects: AC2 DB test asserts adapter_kind; AC3 recorder test missing.\n"
		errMsg := "worker reported failure in its own ORCHICON WORKER SUMMARY: Two defects: AC2 DB test asserts adapter_kind; AC3 recorder test missing."
		if _, err := db.UpdateExecution(ctx, ttx.Tx, approvalTestTenant, exec.ID, exec.Version, db.UpdateExecutionFields{
			Output:       &out,
			ErrorMessage: &errMsg,
		}); err != nil {
			t.Fatalf("update pr reviewer execution: %v", err)
		}

		// Step 1: SSE already succeeded.
		sseRes, _ := json.Marshal(map[string]any{"_work_item_id": ticket.ID, "_decision": "success"})
		if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
			ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
			StepID: "step-sse", StepName: "Senior Software Engineer", StepKind: domain.StepKindTask,
			Status: domain.StepRunSucceeded, Result: sseRes, StartedAt: &now, EndedAt: &now,
		}); err != nil {
			t.Fatalf("create step-sse: %v", err)
		}

		// Step 2: PR Reviewer is still `running` with ONLY dispatch-time keys (propagateStepRunResults
		// has NOT committed yet — exact state during the ReconcileExecutionGit gap).
		prDispatchOnly, _ := json.Marshal(map[string]any{
			"_work_item_id":   ticket.ID,
			"_worker_id":      "w_se_pr_reviewer",
			"_worker_version": 1,
		})
		if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
			ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
			StepID: "step-pr-reviewer", StepName: "PR Reviewer", StepKind: domain.StepKindTask,
			Status: domain.StepRunRunning, WorkerExecutionID: prExecID,
			Result: prDispatchOnly, StartedAt: &now,
		}); err != nil {
			t.Fatalf("create step-pr-reviewer: %v", err)
		}

		// Step 3 & 4: loop_decision and QA are pending.
		if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
			ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
			StepID: "step-9gfybwnv", StepName: "Loop Decision", StepKind: domain.StepKindLoopDecision,
			Status: domain.StepRunPending, Result: []byte("{}"),
		}); err != nil {
			t.Fatalf("create step-9gfybwnv: %v", err)
		}
		if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
			ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
			StepID: "step-qa", StepName: "QA Engineer", StepKind: domain.StepKindTask,
			Status: domain.StepRunPending, Result: []byte("{}"),
		}); err != nil {
			t.Fatalf("create step-qa: %v", err)
		}
	})

	if err := rc.reconcileRun(ctx, approvalTestTenant, run.ID); err != nil {
		t.Fatalf("reconcileRun: %v", err)
	}

	// 1. ZERO recovery triggers must fire — this was a delivered verdict, not a crash.
	if len(trigger.calls) != 0 {
		t.Fatalf("recovery triggers = %+v, want 0 (PR Reviewer verdict must route to SSE, not recover PR Reviewer)", trigger.calls)
	}

	// 2. The original PR Reviewer step run must record _decision=failure and _verdict=failure.
	firstPRRes := getStepRunResult(t, pool, approvalTestTenant, run.ID, "step-pr-reviewer")
	var parsed map[string]any
	if err := json.Unmarshal(firstPRRes, &parsed); err != nil {
		t.Fatalf("unmarshal pr step result: %v", err)
	}
	if parsed["_decision"] != "failure" || parsed["_verdict"] != "failure" {
		t.Fatalf("step-pr-reviewer result = %s, want _decision=failure and _verdict=failure", string(firstPRRes))
	}

	// 3. step-9gfybwnv must have looped back to step-sse (2 step runs for step-sse now).
	if got := countStepRuns(t, pool, approvalTestTenant, run.ID, "step-sse"); got != 2 {
		t.Fatalf("step-sse step_runs = %d, want 2 (loop_decision must re-enter SSE)", got)
	}
	// 4. QA must NOT have been dispatched.
	if got := getActiveStepRunStatus(t, pool, approvalTestTenant, run.ID, "step-qa"); got != domain.StepRunPending {
		t.Fatalf("step-qa status = %q, want %q", got, domain.StepRunPending)
	}
}

// TestLoopGateIterationTwoRoutesRejectionAndHoldsCrash verifies two edges together:
//   - On loop iteration > 0, loopDecisionUpstreamFailed (backed by loopDecisionUpstreamVerdict)
//     must NOT hold step-9gfybwnv at pending when PR Reviewer failed with a delivered verdict
//     (even when only _decision or execution output carries it and ticket.Results is empty).
//   - Control: when PR Reviewer died from a genuine infra crash (no verdict), pollTaskStep MUST
//     still trigger recovery and MUST NOT re-enter step-sse.
func TestLoopGateIterationTwoRoutesRejectionAndHoldsCrash(t *testing.T) {
	if os.Getenv("ORCHICON_TEST_DSN") == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed loop gate test")
	}
	ctx := context.Background()

	steps := []workflow.StepWire{
		{ID: "step-sse", Name: "Senior Software Engineer", Kind: domain.StepKindTask, Ref: "w_se_senior_software_engineer", Config: `{"recovery":{"strategy":"summarize_restart","max_attempts":6}}`},
		{ID: "step-pr-reviewer", Name: "PR Reviewer", Kind: domain.StepKindTask, Ref: "w_se_pr_reviewer", DependsOn: []string{"step-sse"}, Config: `{"recovery":{"strategy":"summarize_restart","max_attempts":6}}`},
		{ID: "step-9gfybwnv", Name: "Loop Decision", Kind: domain.StepKindLoopDecision, DependsOn: []string{"step-pr-reviewer"}, Config: `{"max_iterations":6,"success_branch":"step-qa","loop_branch":"step-sse"}`},
		{ID: "step-qa", Name: "QA Engineer", Kind: domain.StepKindTask, Ref: "w_se_qa_engineer", DependsOn: []string{"step-9gfybwnv"}},
	}

	t.Run("iteration_1_rejection_routes_to_sse", func(t *testing.T) {
		trigger := &recordingRecoveryTrigger{}
		pool, rc, run, _ := newReconcileRun(t, trigger, steps, func(t *testing.T, ttx *db.TenantTx, run db.WorkflowRunRow, ticket db.WorkItemRow) {
			now := time.Now().UTC()
			execID := db.NewID()
			exec, err := db.CreateExecution(ctx, ttx.Tx, db.ExecutionRow{
				ID: execID, TenantID: approvalTestTenant, ProjectID: run.ProjectID,
				TaskID: ticket.ID, WorkerID: "w_se_pr_reviewer", WorkerName: "PR Reviewer", WorkerVersion: 1,
				Status: domain.ExecutionFailed, HealthState: domain.HealthTerminating,
				StartedAt: &now, EndedAt: &now, WorkflowRunID: run.ID, WorkflowStepID: "step-pr-reviewer",
			})
			if err != nil {
				t.Fatal(err)
			}
			out := "Still missing AC3.\n\nORCHICON WORKER SUMMARY: failure — AC3 still missing.\n"
			errMsg := "worker reported failure in its own ORCHICON WORKER SUMMARY: AC3 still missing."
			if _, err := db.UpdateExecution(ctx, ttx.Tx, approvalTestTenant, exec.ID, exec.Version, db.UpdateExecutionFields{
				Output: &out, ErrorMessage: &errMsg,
			}); err != nil {
				t.Fatal(err)
			}

			sseRes, _ := json.Marshal(map[string]any{"_work_item_id": ticket.ID, "_decision": "success"})
			if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
				ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
				StepID: "step-sse", StepName: "Senior Software Engineer", StepKind: domain.StepKindTask,
				Status: domain.StepRunSucceeded, Iteration: 1, Result: sseRes, StartedAt: &now, EndedAt: &now,
			}); err != nil {
				t.Fatal(err)
			}
			// Simulate a failed PR Reviewer row whose Result has ONLY _decision (no _verdict) and
			// ticket.Results is `{}` — previously loopDecisionUpstreamVerdict returned "" and held
			// step-9gfybwnv (Iteration: 1) at pending forever!
			prRes, _ := json.Marshal(map[string]any{"_work_item_id": ticket.ID, "_decision": "failure", "_summary": "AC3 still missing."})
			if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
				ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
				StepID: "step-pr-reviewer", StepName: "PR Reviewer", StepKind: domain.StepKindTask,
				Status: domain.StepRunFailed, Iteration: 1, WorkerExecutionID: execID,
				Result: prRes, StartedAt: &now, EndedAt: &now,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
				ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
				StepID: "step-9gfybwnv", StepName: "Loop Decision", StepKind: domain.StepKindLoopDecision,
				Status: domain.StepRunPending, Iteration: 1, Result: []byte("{}"),
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
				ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
				StepID: "step-qa", StepName: "QA Engineer", StepKind: domain.StepKindTask,
				Status: domain.StepRunPending, Result: []byte("{}"),
			}); err != nil {
				t.Fatal(err)
			}
		})

		if err := rc.reconcileRun(ctx, approvalTestTenant, run.ID); err != nil {
			t.Fatalf("reconcileRun: %v", err)
		}
		if len(trigger.calls) != 0 {
			t.Fatalf("recovery triggers = %+v, want 0", trigger.calls)
		}
		if got := countStepRuns(t, pool, approvalTestTenant, run.ID, "step-sse"); got != 2 {
			t.Fatalf("step-sse step_runs = %d, want 2 (iteration 1 loop gate must NOT hold a delivered rejection)", got)
		}
	})

	t.Run("infra_crash_still_triggers_recovery", func(t *testing.T) {
		trigger := &recordingRecoveryTrigger{}
		pool, rc, run, _ := newReconcileRun(t, trigger, steps, func(t *testing.T, ttx *db.TenantTx, run db.WorkflowRunRow, ticket db.WorkItemRow) {
			now := time.Now().UTC()
			execID := db.NewID()
			exec, err := db.CreateExecution(ctx, ttx.Tx, db.ExecutionRow{
				ID: execID, TenantID: approvalTestTenant, ProjectID: run.ProjectID,
				TaskID: ticket.ID, WorkerID: "w_se_pr_reviewer", WorkerName: "PR Reviewer", WorkerVersion: 1,
				Status: domain.ExecutionFailed, HealthState: domain.HealthTerminating,
				StartedAt: &now, EndedAt: &now, WorkflowRunID: run.ID, WorkflowStepID: "step-pr-reviewer",
			})
			if err != nil {
				t.Fatal(err)
			}
			errMsg := "provider stream failed: provider status 400 Bad Request"
			if _, err := db.UpdateExecution(ctx, ttx.Tx, approvalTestTenant, exec.ID, exec.Version, db.UpdateExecutionFields{
				ErrorMessage: &errMsg,
			}); err != nil {
				t.Fatal(err)
			}

			sseRes, _ := json.Marshal(map[string]any{"_work_item_id": ticket.ID, "_decision": "success"})
			if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
				ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
				StepID: "step-sse", StepName: "Senior Software Engineer", StepKind: domain.StepKindTask,
				Status: domain.StepRunSucceeded, Result: sseRes, StartedAt: &now, EndedAt: &now,
			}); err != nil {
				t.Fatal(err)
			}
			prDispatchOnly, _ := json.Marshal(map[string]any{"_work_item_id": ticket.ID, "_worker_id": "w_se_pr_reviewer"})
			if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
				ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
				StepID: "step-pr-reviewer", StepName: "PR Reviewer", StepKind: domain.StepKindTask,
				Status: domain.StepRunRunning, WorkerExecutionID: execID,
				Result: prDispatchOnly, StartedAt: &now,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
				ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
				StepID: "step-9gfybwnv", StepName: "Loop Decision", StepKind: domain.StepKindLoopDecision,
				Status: domain.StepRunPending, Result: []byte("{}"),
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.CreateWorkflowStepRun(ctx, ttx.Tx, db.WorkflowStepRunRow{
				ID: db.NewID(), TenantID: approvalTestTenant, WorkflowRunID: run.ID,
				StepID: "step-qa", StepName: "QA Engineer", StepKind: domain.StepKindTask,
				Status: domain.StepRunPending, Result: []byte("{}"),
			}); err != nil {
				t.Fatal(err)
			}
		})

		if err := rc.reconcileRun(ctx, approvalTestTenant, run.ID); err != nil {
			t.Fatalf("reconcileRun: %v", err)
		}
		if len(trigger.calls) != 1 || !strings.Contains(trigger.calls[0].reason, "step_recovery") {
			t.Fatalf("recovery triggers = %+v, want 1 step_recovery trigger for infra crash", trigger.calls)
		}
		if got := getActiveStepRunStatus(t, pool, approvalTestTenant, run.ID, "step-pr-reviewer"); got != domain.StepRunRecovering {
			t.Fatalf("step-pr-reviewer status = %q, want %q", got, domain.StepRunRecovering)
		}
		if got := countStepRuns(t, pool, approvalTestTenant, run.ID, "step-sse"); got != 1 {
			t.Fatalf("step-sse step_runs = %d, want 1 (infra crash must NOT loop back to SSE)", got)
		}
	})
}
