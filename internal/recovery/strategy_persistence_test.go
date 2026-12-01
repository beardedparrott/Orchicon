package recovery

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
)

// TestCreateRecoveryExecutionPersistsStrategy guards against the regression on run
// 01M8HPQ6RJPP09ST4WHFZXS469 where CreateRecoveryExecution omitted the `strategy` column from its
// INSERT list, causing PostgreSQL to overwrite every computed strategy ("stop", "human_escalation",
// "retry_n") with DEFAULT 'summarize_restart'.
func TestCreateRecoveryExecutionPersistsStrategy(t *testing.T) {
	if os.Getenv("ORCHICON_TEST_DSN") == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed strategy persistence test")
	}
	f := seedKeysSetup(t, true)
	ctx := context.Background()
	const tenant = "tnt_dev"

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"stop", RecoveryStrategyStop, RecoveryStrategyStop},
		{"human_escalation", RecoveryStrategyHumanEscalation, RecoveryStrategyHumanEscalation},
		{"retry_n", RecoveryStrategyRetryN, RecoveryStrategyRetryN},
		{"summarize_restart", RecoveryStrategySummarizeRestart, RecoveryStrategySummarizeRestart},
		{"empty_defaults_to_summarize_restart", "", RecoveryStrategySummarizeRestart},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ttx, err := f.pool.BeginTenantTx(ctx, tenant)
			if err != nil {
				t.Fatalf("begin tx: %v", err)
			}
			now := time.Now().UTC()
			created, err := db.CreateRecoveryExecution(ctx, ttx.Tx, db.RecoveryExecutionRow{
				ID:                 db.NewID(),
				TenantID:           tenant,
				ProjectID:          f.projectID,
				TaskID:             f.taskID,
				FailedExecutionID:  f.execID,
				RecoveryWorkflowID: "wf-recovery",
				TriggerReason:      "test_strategy_" + tc.name,
				Level:              domain.RecoveryLevelL1,
				Status:             domain.RecoveryPending,
				CurrentStep:        "capture",
				Strategy:           tc.in,
				ResumptionPath:     domain.ResumptionPathSummarizeResume,
				TriggeredAt:        now,
			})
			if err != nil {
				_ = ttx.Rollback(ctx)
				t.Fatalf("CreateRecoveryExecution(%q): %v", tc.in, err)
			}
			if created.Strategy != tc.want {
				_ = ttx.Rollback(ctx)
				t.Fatalf("RETURNING strategy = %q, want %q", created.Strategy, tc.want)
			}
			fetched, err := db.GetRecoveryExecution(ctx, ttx.Tx, tenant, created.ID)
			if err != nil {
				_ = ttx.Rollback(ctx)
				t.Fatalf("GetRecoveryExecution: %v", err)
			}
			_ = ttx.Rollback(ctx)
			if fetched.Strategy != tc.want {
				t.Fatalf("SELECT strategy = %q, want %q", fetched.Strategy, tc.want)
			}
		})
	}
}

// TestTriggerAndApplyStopStrategy verifies the full TriggerOnFailure -> progressRecovery path for a
// deterministic stop-class error (such as a worker-reported failure summary):
//   - strategy="stop" is persisted by TriggerOnFailure
//   - progressRecovery marks the recovery terminal-failed (never resumed)
//   - a workflow-bound step's shared work item is NOT cancelled by applyStrategy(stop), while a
//     standalone task IS marked cancelled.
func TestTriggerAndApplyStopStrategy(t *testing.T) {
	if os.Getenv("ORCHICON_TEST_DSN") == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed stop-strategy test")
	}
	for _, workflowBound := range []bool{true, false} {
		name := "standalone"
		if workflowBound {
			name = "workflow_bound"
		}
		t.Run(name, func(t *testing.T) {
			f := seedKeysSetup(t, workflowBound)
			ctx := context.Background()
			const tenant = "tnt_dev"

			// Stamp the exact stop-class error message from run 01M8HPQ6RJPP09ST4WHFZXS469.
			ttx, err := f.pool.BeginTenantTx(ctx, tenant)
			if err != nil {
				t.Fatalf("begin tx: %v", err)
			}
			execRow, err := db.GetExecution(ctx, ttx.Tx, tenant, f.execID)
			if err != nil {
				_ = ttx.Rollback(ctx)
				t.Fatalf("get execution: %v", err)
			}
			stopErr := "worker reported failure in its own ORCHICON WORKER SUMMARY: Two defects found"
			if _, err := db.UpdateExecution(ctx, ttx.Tx, tenant, execRow.ID, execRow.Version, db.UpdateExecutionFields{
				ErrorMessage: &stopErr,
			}); err != nil {
				_ = ttx.Rollback(ctx)
				t.Fatalf("update execution error_message: %v", err)
			}
			if workflowBound {
				taskRow, err := db.GetWorkItem(ctx, ttx.Tx, tenant, f.taskID)
				if err != nil {
					_ = ttx.Rollback(ctx)
					t.Fatalf("get work item: %v", err)
				}
				running := domain.WorkItemRunning
				if _, err := db.UpdateWorkItem(ctx, ttx.Tx, tenant, taskRow.ID, taskRow.Version, db.UpdateWorkItemFields{
					Status: &running,
				}); err != nil {
					_ = ttx.Rollback(ctx)
					t.Fatalf("set work item running: %v", err)
				}
			}
			if err := ttx.Commit(ctx); err != nil {
				t.Fatalf("commit setup: %v", err)
			}

			engine := newQuietEngine(f.pool)
			if err := engine.TriggerOnFailure(ctx, tenant, f.taskID, f.execID, f.stepRunID, "step_recovery", nil); err != nil {
				t.Fatalf("TriggerOnFailure: %v", err)
			}
			recID := recoveryIDFor(t, f.pool, f.taskID)

			// Verify strategy="stop" actually landed in PostgreSQL.
			ttxCheck, err := f.pool.BeginTenantTx(ctx, tenant)
			if err != nil {
				t.Fatalf("begin check tx: %v", err)
			}
			recBefore, err := db.GetRecoveryExecution(ctx, ttxCheck.Tx, tenant, recID)
			_ = ttxCheck.Rollback(ctx)
			if err != nil {
				t.Fatalf("get recovery: %v", err)
			}
			if recBefore.Strategy != RecoveryStrategyStop {
				t.Fatalf("persisted strategy = %q, want %q", recBefore.Strategy, RecoveryStrategyStop)
			}

			// Run progressRecovery — it must stop (RecoveryFailed), never resume.
			rc := NewReconciler(engine)
			if err := rc.progressRecovery(ctx, tenant, recID); err != nil {
				t.Fatalf("progressRecovery: %v", err)
			}
			if got := getRecoveryStatus(t, f.pool, tenant, recID); got != domain.RecoveryFailed {
				t.Fatalf("recovery status = %q, want %q (stop strategy must never resume)", got, domain.RecoveryFailed)
			}

			// Verify work-item ownership boundary.
			ttxWI, err := f.pool.BeginTenantTx(ctx, tenant)
			if err != nil {
				t.Fatalf("begin wi check tx: %v", err)
			}
			wiAfter, err := db.GetWorkItem(ctx, ttxWI.Tx, tenant, f.taskID)
			_ = ttxWI.Rollback(ctx)
			if err != nil {
				t.Fatalf("get work item after stop: %v", err)
			}
			if workflowBound {
				if wiAfter.Status != domain.WorkItemRunning {
					t.Fatalf("workflow-bound work item status = %q, want %q (WorkflowReconciler owns the shared ticket)", wiAfter.Status, domain.WorkItemRunning)
				}
			} else {
				if wiAfter.Status != domain.WorkItemCancelled {
					t.Fatalf("standalone work item status = %q, want %q", wiAfter.Status, domain.WorkItemCancelled)
				}
			}
		})
	}
}
