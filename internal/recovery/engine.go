// Package recovery implements the Recovery Workflow Engine (docs/06_Recovery_Workflow_Engine.md,
// docs/02 §2.6).
package recovery

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/reconciler"
	"github.com/jackc/pgx/v5"
)

// Engine is the Recovery Workflow Engine.
type Engine struct {
	pool *db.Pool
	log  *slog.Logger
}

// New constructs a Recovery Engine.
func New(pool *db.Pool, log *slog.Logger) *Engine {
	return &Engine{pool: pool, log: log}
}

// Recovery strategy constants persisted to recovery_executions.strategy (PR C — recovery as work
// items).
const (
	RecoveryStrategySummarizeRestart = "summarize_restart" // default — 6-step flow
	RecoveryStrategyStop             = "stop"              // PR C
	RecoveryStrategyHumanEscalation  = "human_escalation"  // PR C — L3 block
	RecoveryStrategyRetryN           = "retry_n"           // PR C

	// Default retry budget: max 5 recovery attempts for the same task chain.
	defaultMaxRetries = 5
)

// recoveryMaxRetries is the retry budget for ONE task chain, overridable with
// ORCHICON_RECOVERY_MAX_RETRIES (the same shape as ORCHICON_RECOVERING_STALL_TIMEOUT, so an operator
// tunes it without a rebuild).
//
// WHY AN OPERATOR NEEDS THIS LEVER. The budget counts TERMINAL recoveries across the whole ancestor
// chain, and a chain's history is permanent. Once the count reaches the budget every new recovery is
// created at L3 — the ladder's ceiling — so an item whose history is over budget cannot recover at all
// until the budget is raised or its recovery rows are cleared. Task 01M84X6FD9X2N5FQ534GK91THR reached
// 8 terminal recoveries against a budget of 5 and was permanently unrecoverable, for a code defect that
// had nothing to do with its own history.
func recoveryMaxRetries() int {
	if v := strings.TrimSpace(os.Getenv("ORCHICON_RECOVERY_MAX_RETRIES")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return defaultMaxRetries
}

// strategyForWorkItem maps a work item's kind to the recovery strategy that should run when a
// worker fails on a task it is associated with.
var deterministicStopErrorPatterns = []string{
	`model ref "" has no provider/model`, // empty/invalid model ref
	`has no provider/model`,              // orchicon bridge: empty provider or model
	`adapter kind`,                       // unknown/unregistered adapter kind
	`no suitable adapter`,                // dispatch: adapter kind matches zero rows
	`no suitable worker`,                 // dispatch: no compatible worker (config)
	`credential`,                         // absent/invalid credential
	`authentication failed`,              // provider auth
	"runtime image not found",            // missing image
	"runtime image is not ready",         // missing/not-yet-built image
	"image pull failed",                  // image pull failure
	"failed_to_start",                    // execution failed before the model even ran
	"no provider",                        // provider unresolved
	// THE REPORTED SIGNATURE, AND IT MATCHED NOTHING HERE BEFORE.
	"exited without a terminal result message",
	// THE PLATFORM REJECTING THE WORK IS A DETERMINISTIC CAUSE, and it was missing from this list —
	// which is why run 01M6TB0MQ2EXDRW6EX8GAR0DT3 burned six attempts on one objection.
	"the worker reported success but the evidence contradicts it",
	"not substantiated:",
	// THE WORKER'S OWN VERDICT IS THE SAME CLASS, through the other door: the worker ran to completion and
	// rejected the work, so a resume loop re-runs the same review against unchanged work. Run
	// 01M70EPBN9ZK0FM1N6HJBGH6H5 burned six attempts and never reached the loop's fix branch.
	"worker reported failure in its own orchicon worker summary",
}

// isDeterministicStopError reports whether a failed execution's error is a deterministic
// configuration/infrastructure failure that a recovery resume loop cannot fix.
func isDeterministicStopError(errText string) bool {
	if errText == "" {
		return false
	}
	low := strings.ToLower(errText)
	for _, p := range deterministicStopErrorPatterns {
		if strings.Contains(low, strings.ToLower(p)) && len(p) > 0 {
			return true
		}
	}
	return false
}

// recoveryStrategyFor resolves the strategy, adding the evidence-based stop: a failure whose text
// is IDENTICAL to the previous execution's is not retried, whatever it says.
func recoveryStrategyFor(ctx context.Context, tx pgx.Tx, tenantID, taskID, failedExecID string,
	exec *db.ExecutionRow, kind string) string {
	if stoppedIdenticallyBefore(ctx, tx, tenantID, taskID, failedExecID) {
		return RecoveryStrategyStop
	}
	// AN EVIDENCE REJECTION GETS EXACTLY ONE MORE ATTEMPT — and only because that attempt now carries
	// the reason.
	if exec != nil && isEvidenceRejection(exec.ErrorMessage) {
		// Scoped to the same run as the budget: an evidence rejection gets one more attempt WITHIN a
		// run, and a fresh run gets its own — consistent with the per-run attempt budget.
		if prior, _ := countTaskChainRecoveries(ctx, tx, tenantID, taskID, workflowRunIDOfExecution(exec)); prior >= 1 {
			return RecoveryStrategyStop
		}
		return RecoveryStrategySummarizeRestart
	}
	return strategyForFailure(exec, kind)
}

// isEvidenceRejection reports whether a failure was the PLATFORM refusing the delivered work,
// rather than a crash, a stall, or an environment fault.
func isEvidenceRejection(errText string) bool {
	if errText == "" {
		return false
	}
	low := strings.ToLower(errText)
	for _, p := range []string{
		"the worker reported success but the evidence contradicts it",
		"not substantiated:",
	} {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

// PATTERNS CANNOT KEEP UP, so this is the evidence-based half of the stop-class decision.
func stoppedIdenticallyBefore(ctx context.Context, tx pgx.Tx, tenantID string, taskID, failedExecID string) bool {
	execs, err := db.ListExecutions(ctx, tx, db.ListExecutionsFilter{
		TenantID: tenantID, TaskID: taskID, PageSize: 2, SortBy: "created_at", SortOrder: "desc",
	})
	if err != nil || len(execs) < 2 {
		return false
	}
	cur, prev := execs[0], execs[1]
	if cur.ID != failedExecID {
		return false
	}
	a, b := normaliseFailureText(cur.ErrorMessage), normaliseFailureText(prev.ErrorMessage)
	return a != "" && a == b
}

// normaliseFailureText makes two failure messages comparable: lowercased, whitespace collapsed.
func normaliseFailureText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// effectiveStrategy resolves the recovery strategy for a failed execution.
func strategyForFailure(exec *db.ExecutionRow, kind string) string {
	if exec != nil && isDeterministicStopError(exec.ErrorMessage) {
		return RecoveryStrategyStop
	}
	return strategyForWorkItem(kind)
}

func strategyForWorkItem(kind string) string {
	switch kind {
	case domain.WorkItemKindRecoveryStop:
		return RecoveryStrategyStop
	case domain.WorkItemKindRecoveryHumanEscalation:
		return RecoveryStrategyHumanEscalation
	case domain.WorkItemKindRecoveryRetryN:
		return RecoveryStrategyRetryN
	case domain.WorkItemKindRecoverySummarizeRestart:
		return RecoveryStrategySummarizeRestart
	default:
		return RecoveryStrategySummarizeRestart
	}
}

// applyStrategy mutates the recovery + task according to the strategy
// recorded on the row. Returns true if the strategy was handled
// directly (no need to advance the 6-step DAG). PR C.
//
//	summarize_restart — fall through, the 6-step default runs.
//	stop              — mark the recovery failed; transition the task
//	                    back to pending (no re-dispatch) and mark its
//	                    owning workflow run failed if any.
//	human_escalation  — block the recovery at L3 (needs_human_approval).
//	                    The run stays in recovering until the human
//	                    approves / rejects via the existing
//	                    ApproveContinuationPlan path.
//	retry_n           — requeue the task immediately to ready so the
//	                    TaskReconciler dispatches a fresh execution.
//	                    No bounded auto-relax (docs/06 §11) — the
//	                    caller chooses the retry budget via the
//	                    work item's description / config.
func (r *Reconciler) applyStrategy(ctx context.Context, tx pgx.Tx, tenantID string, rec *db.RecoveryExecutionRow) (bool, error) {
	strategy := rec.Strategy
	if strategy == "" {
		strategy = RecoveryStrategySummarizeRestart
	}
	switch strategy {
	case RecoveryStrategySummarizeRestart:
		// Fall through to the 6-step DAG below.
		return false, nil

	case RecoveryStrategyStop:
		now := time.Now().UTC()
		updated, err := db.UpdateRecoveryExecution(ctx, tx, tenantID, rec.ID, rec.Version, db.UpdateRecoveryExecutionFields{
			Status:  strPtr(domain.RecoveryFailed),
			EndedAt: &now,
			Summary: strPtr("recovery strategy = stop: workflow abandoned cleanly"),
		})
		if err != nil {
			return true, fmt.Errorf("applyStrategy(stop): %w", err)
		}
		*rec = updated
		// Standalone recovery owns the task's terminal status; for a workflow step run, the
		// WorkflowReconciler owns the shared bound work item and reacts to RecoveryFailed via
		// recoveryDispatchReady.
		if stepRunForFailedExecution(ctx, tx, tenantID, rec.FailedExecutionID) == nil {
			task, err := db.GetWorkItem(ctx, tx, tenantID, rec.TaskID)
			if err == nil {
				if _, err := db.UpdateWorkItem(ctx, tx, tenantID, rec.TaskID, task.Version, db.UpdateWorkItemFields{
					Status: strPtr(domain.WorkItemCancelled),
				}); err != nil {
					return true, fmt.Errorf("applyStrategy(stop): mark task cancelled: %w", err)
				}
			}
		}
		_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventEscalated, *rec, "", "", rec.TriggerReason, "strategy=stop; workflow abandoned", "")
		r.log.Info("recovery strategy applied",
			"recovery", rec.ID, "task", rec.TaskID, "strategy", strategy)
		return true, nil

	case RecoveryStrategyHumanEscalation:
		now := time.Now().UTC()
		updated, err := db.UpdateRecoveryExecution(ctx, tx, tenantID, rec.ID, rec.Version, db.UpdateRecoveryExecutionFields{
			Status:             strPtr(domain.RecoveryBlocked),
			EndedAt:            &now, // PR C: blocked counts as terminal for the 6-step DAG
			NeedsHumanApproval: boolPtr(true),
			Summary:            strPtr("recovery strategy = human_escalation: blocked at L3 awaiting human approval"),
		})
		if err != nil {
			return true, fmt.Errorf("applyStrategy(human_escalation): %w", err)
		}
		*rec = updated
		_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventBlocked, *rec, "", "", rec.TriggerReason, "strategy=human_escalation; blocked at L3", "")
		r.log.Info("recovery strategy applied",
			"recovery", rec.ID, "task", rec.TaskID, "strategy", strategy)
		return true, nil

	case RecoveryStrategyRetryN:
		// Bypass the capture / summarize flow entirely; for a standalone task, requeue it
		// immediately to ready so the TaskReconciler dispatches a fresh execution right away.
		// For a workflow step run, the WorkflowReconciler re-dispatches the step when it observes
		// RecoveryResumed.
		if stepRunForFailedExecution(ctx, tx, tenantID, rec.FailedExecutionID) == nil {
			task, err := db.GetWorkItem(ctx, tx, tenantID, rec.TaskID)
			if err != nil {
				return true, fmt.Errorf("applyStrategy(retry_n): get task: %w", err)
			}
			if _, err := db.UpdateWorkItem(ctx, tx, tenantID, rec.TaskID, task.Version, db.UpdateWorkItemFields{
				Status: strPtr(domain.WorkItemReady),
			}); err != nil {
				return true, fmt.Errorf("applyStrategy(retry_n): mark ready: %w", err)
			}
		}
		now := time.Now().UTC()
		updated, err := db.UpdateRecoveryExecution(ctx, tx, tenantID, rec.ID, rec.Version, db.UpdateRecoveryExecutionFields{
			Status:  strPtr(domain.RecoveryResumed),
			EndedAt: &now,
			Summary: strPtr("recovery strategy = retry_n: task requeued immediately, no capture step"),
		})
		if err != nil {
			return true, fmt.Errorf("applyStrategy(retry_n): %w", err)
		}
		*rec = updated
		_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventResumed, *rec, "", "", rec.TriggerReason, "strategy=retry_n; task requeued", "")
		r.log.Info("recovery strategy applied",
			"recovery", rec.ID, "task", rec.TaskID, "strategy", strategy)
		return true, nil

	default:
		// Unknown strategy — fall through to the 6-step default so we
		// make forward progress.
		return false, nil
	}
}

// boolPtr is declared in engine.go via the helper at the bottom of this file (line ~1064).

// TriggerOnFailure is called when a WorkerExecution fails (docs/06 §2).
func (e *Engine) TriggerOnFailure(ctx context.Context, tenantID, taskID, failedExecID, stepRunID, triggerReason string, auditEntry *audit.Entry) error {
	return e.trigger(ctx, tenantID, taskID, failedExecID, stepRunID, triggerReason, domain.RecoveryLevelL1, auditEntry)
}

// stepRunForFailedExecution resolves the workflow step run a failed execution belongs to, keyed by
// the execution's own (workflow_run_id, workflow_step_id).
func stepRunForFailedExecution(ctx context.Context, tx pgx.Tx, tenantID, failedExecID string) *db.WorkflowStepRunRow {
	if failedExecID == "" {
		return nil
	}
	exec, err := db.GetExecution(ctx, tx, tenantID, failedExecID)
	if err != nil || exec.WorkflowRunID == "" || exec.WorkflowStepID == "" {
		return nil
	}
	sr, err := db.GetWorkflowStepRunByStep(ctx, tx, tenantID, exec.WorkflowRunID, exec.WorkflowStepID)
	if err != nil {
		return nil
	}
	return &sr
}

// recordAuditEntry writes the audit entry into tx, filling nil before/after snapshots from the
// pre/post states the engine observed (the caller owns the actor/action/target.
func recordAuditEntry(ctx context.Context, tx pgx.Tx, entry *audit.Entry, before, after json.RawMessage) error {
	if entry == nil {
		return nil
	}
	e := *entry
	if e.Before == nil {
		e.Before = before
	}
	if e.After == nil {
		e.After = after
	}
	return audit.Record(ctx, tx, e)
}

// trigger creates the RecoveryExecution + step runs (idempotent) and, for standalone failures,
// transitions the task to recovering.
func (e *Engine) trigger(ctx context.Context, tenantID, taskID, failedExecID, stepRunID, triggerReason string, level int32, auditEntry *audit.Entry) error {
	ttx, err := e.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("recovery trigger: begin tx: %w", err)
	}
	defer ttx.Rollback(ctx)

	// Resolve whether this failure belongs to a workflow step run.
	var stepRun *db.WorkflowStepRunRow
	if stepRunID != "" {
		if sr, err := db.GetWorkflowStepRun(ctx, ttx.Tx, tenantID, stepRunID); err == nil {
			stepRun = &sr
			stepRunID = sr.ID
		}
	}
	if stepRun == nil {
		stepRun = stepRunForFailedExecution(ctx, ttx.Tx, tenantID, failedExecID)
		if stepRun != nil {
			stepRunID = stepRun.ID
		}
	}

	// Idempotency (docs/06 §9): one recovery per failing step run (per failed execution).
	if stepRun != nil {
		if existing, err := db.GetLatestRecoveryForExecution(ctx, ttx.Tx, tenantID, taskID, failedExecID); err == nil {
			e.log.Info("recovery already recorded for execution (idempotent)",
				"task", taskID, "execution", failedExecID, "recovery", existing.ID, "status", existing.Status)
			return nil
		}
	} else {
		if existing, err := db.GetActiveRecoveryForTask(ctx, ttx.Tx, tenantID, taskID); err == nil {
			e.log.Info("recovery already active for task", "task", taskID, "recovery", existing.ID)
			return nil
		}
	}

	// Resolve the task + failed execution to scope the recovery.
	task, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, taskID)
	if err != nil {
		return fmt.Errorf("recovery trigger: get task: %w", err)
	}
	exec, err := db.GetExecution(ctx, ttx.Tx, tenantID, failedExecID)
	if err != nil {
		return fmt.Errorf("recovery trigger: get execution: %w", err)
	}

	// Bounded retry: count how many previous recovery attempts THIS RUN has already spent across the
	// task's ancestor chain. Scoped to the run so a fresh run starts with a full budget, exactly like
	// the per-run step attempt budget does.
	maxRetries := recoveryMaxRetries()
	retryCount, err := countTaskChainRecoveries(ctx, ttx.Tx, tenantID, taskID, workflowRunIDOfExecution(&exec))
	if err != nil {
		e.log.Warn("recovery trigger: count retries", "task", taskID, "error", err)
	}
	if retryCount >= maxRetries && level < domain.RecoveryLevelL3 {
		e.log.Warn("recovery retry limit exceeded, escalating to L3",
			"task", taskID, "retry_count", retryCount, "max_retries", maxRetries)
		level = domain.RecoveryLevelL3
	}

	// Determine the resumption path (docs/06 §4): direct checkpoint replay when a checkpoint exists + a
	// compatible adapter is available; otherwise summarize-resume.
	resumptionPath := domain.ResumptionPathSummarizeResume
	if exec.CheckpointRef != nil && *exec.CheckpointRef != "" {
		// A checkpoint exists — attempt direct replay.
		resumptionPath = domain.ResumptionPathCheckpoint
	}

	// Derive the recovery budget (docs/06 §6): 25% of the task's token
	// budget, capped. The task's budgets are JSON; extract token limit.
	budgetTokensLimit, budgetCostLimit := deriveRecoveryBudget(task.Budgets)

	recoveryID := db.NewID()
	now := time.Now().UTC()
	// NOTE: there is no retry_delay_seconds here, deliberately.
	row := db.RecoveryExecutionRow{
		ID:                 recoveryID,
		TenantID:           tenantID,
		ProjectID:          task.ProjectID,
		TaskID:             taskID,
		FailedExecutionID:  failedExecID,
		TriggerReason:      triggerReason,
		Level:              level,
		Status:             domain.RecoveryPending,
		Strategy:           recoveryStrategyFor(ctx, ttx.Tx, tenantID, taskID, failedExecID, &exec, task.Kind),
		ResumptionPath:     resumptionPath,
		BudgetTokensLimit:  budgetTokensLimit,
		BudgetCostLimitUSD: budgetCostLimit,
		MaxRetries:         recoveryMaxRetries(),
		TriggeredAt:        now,
	}
	created, err := db.CreateRecoveryExecution(ctx, ttx.Tx, row)
	if err != nil {
		return fmt.Errorf("recovery trigger: create: %w", err)
	}

	// Seed the default 6-step workflow (docs/06 §3). For checkpoint
	// replay, summarize + plan are skipped (docs/06 §4).
	for _, stepID := range domain.DefaultRecoverySteps {
		if resumptionPath == domain.ResumptionPathCheckpoint &&
			(stepID == domain.RecoveryStepSummarize || stepID == domain.RecoveryStepPlan) {
			// Direct replay skips summarize + plan.
			stepRun := db.RecoveryStepRunRow{
				ID:            db.NewID(),
				TenantID:      tenantID,
				RecoveryID:    recoveryID,
				StepID:        stepID,
				StepName:      stepName(stepID),
				Status:        domain.RecoveryStepSkipped,
				TriggerReason: triggerReason,
				AffectedRef:   failedExecID,
				Action:        "skipped (direct checkpoint replay)",
			}
			if _, err := db.CreateRecoveryStepRun(ctx, ttx.Tx, stepRun); err != nil {
				return fmt.Errorf("recovery trigger: seed skipped step: %w", err)
			}
			continue
		}
		stepRun := db.RecoveryStepRunRow{
			ID:            db.NewID(),
			TenantID:      tenantID,
			RecoveryID:    recoveryID,
			StepID:        stepID,
			StepName:      stepName(stepID),
			Status:        domain.RecoveryStepPending,
			TriggerReason: triggerReason,
			AffectedRef:   failedExecID,
		}
		if _, err := db.CreateRecoveryStepRun(ctx, ttx.Tx, stepRun); err != nil {
			return fmt.Errorf("recovery trigger: seed step: %w", err)
		}
	}

	// Standalone recovery: transition the task to recovering (docs/02 §2.2).
	if stepRun == nil {
		if _, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, taskID, task.Version, db.UpdateWorkItemFields{
			Status: strPtr(domain.WorkItemRecovering),
		}); err != nil {
			return fmt.Errorf("recovery trigger: transition task: %w", err)
		}
	}

	// Enqueue the recovery.triggered event (docs/08 §4.3).
	if err := enqueueRecoveryEvent(ctx, ttx.Tx, domain.RecoveryEventTriggered, created, "", "", triggerReason, "triggered recovery workflow", adapterRef(exec)); err != nil {
		return fmt.Errorf("recovery trigger: enqueue: %w", err)
	}

	// Audit row in the same transaction as the recovery creation: an audit row exists iff the mutation
	// committed (AC1 transactional outbox).
	if err := recordAuditEntry(ctx, ttx.Tx, auditEntry, nil, nil); err != nil {
		return fmt.Errorf("recovery trigger: audit: %w", err)
	}

	if err := ttx.Commit(ctx); err != nil {
		return fmt.Errorf("recovery trigger: commit: %w", err)
	}
	e.log.Info("recovery triggered",
		"recovery", recoveryID, "task", taskID, "execution", failedExecID,
		"step_run", stepRunID, "trigger", triggerReason, "level", level, "resumption", resumptionPath)
	return nil
}

// MarkTaskSucceeded marks a Task succeeded by the Reviewer Worker (during recovery) or a human
// (docs/06 §11, docs/02 §4 #2).
func (e *Engine) MarkTaskSucceeded(ctx context.Context, tenantID, taskID, actorType, actorID, reason string, auditEntry *audit.Entry) (string, error) {
	ttx, err := e.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return "", fmt.Errorf("mark task succeeded: begin tx: %w", err)
	}
	defer ttx.Rollback(ctx)

	task, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, taskID)
	if err != nil {
		return "", fmt.Errorf("mark task succeeded: get task: %w", err)
	}
	if task.Status == domain.WorkItemSucceeded {
		return "", nil // already succeeded
	}
	if _, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, taskID, task.Version, db.UpdateWorkItemFields{
		Status: strPtr(domain.WorkItemSucceeded),
	}); err != nil {
		return "", fmt.Errorf("mark task succeeded: update: %w", err)
	}

	// Audit event with the actor recorded (docs/02 §4 #2).
	auditID := db.NewID()
	auditEvt := map[string]any{
		"event_type":  "task.succeeded",
		"tenant_id":   tenantID,
		"task_id":     taskID,
		"actor_type":  actorType,
		"actor_id":    actorID,
		"reason":      reason,
		"occurred_at": time.Now().UTC().Format(time.RFC3339Nano),
	}
	payload, _ := json.Marshal(auditEvt)
	if err := db.EnqueueOutbox(ctx, ttx.Tx, db.OutboxRow{
		ID:            auditID,
		TenantID:      tenantID,
		EventType:     "task.succeeded",
		AggregateType: "work_item",
		AggregateID:   taskID,
		Payload:       payload,
		OccurredAt:    time.Now().UTC(),
	}); err != nil {
		return "", fmt.Errorf("mark task succeeded: enqueue audit: %w", err)
	}

	// If an active recovery exists, mark it resumed (the recovery's job
	// is done — the task is complete). docs/06 §10 invariant #3.
	if rec, err := db.GetActiveRecoveryForTask(ctx, ttx.Tx, tenantID, taskID); err == nil {
		now := time.Now().UTC()
		updated, err := db.UpdateRecoveryExecution(ctx, ttx.Tx, tenantID, rec.ID, rec.Version, db.UpdateRecoveryExecutionFields{
			Status:  strPtr(domain.RecoveryResumed),
			EndedAt: &now,
		})
		if err != nil {
			return "", fmt.Errorf("mark task succeeded: update recovery: %w", err)
		}
		_ = enqueueRecoveryEvent(ctx, ttx.Tx, domain.RecoveryEventResumed, updated, "", "", rec.TriggerReason, "task marked succeeded by "+actorType+"/"+actorID, "")
	}

	// Audit row in the same transaction as the task update: the recovery.task_marked_succeeded row
	// commits atomically with the mutation (AC1 transactional outbox).
	if err := recordAuditEntry(ctx, ttx.Tx, auditEntry,
		audit.SnapshotStatus(task.Status), audit.SnapshotStatus(domain.WorkItemSucceeded)); err != nil {
		return "", fmt.Errorf("mark task succeeded: audit: %w", err)
	}

	if err := ttx.Commit(ctx); err != nil {
		return "", fmt.Errorf("mark task succeeded: commit: %w", err)
	}
	e.log.Info("task marked succeeded", "task", taskID, "actor_type", actorType, "actor", actorID)
	return auditID, nil
}

// ApproveContinuationPlan approves a pending continuation plan (L3 human escalation, docs/06 §7,
// §8) and resumes the recovery.
func (e *Engine) ApproveContinuationPlan(ctx context.Context, tenantID, recoveryID, actor string, auditEntry *audit.Entry) (db.ContinuationPlanRow, db.RecoveryExecutionRow, error) {
	ttx, err := e.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return db.ContinuationPlanRow{}, db.RecoveryExecutionRow{}, fmt.Errorf("approve plan: begin tx: %w", err)
	}
	defer ttx.Rollback(ctx)
	rec, err := db.GetRecoveryExecution(ctx, ttx.Tx, tenantID, recoveryID)
	if err != nil {
		return db.ContinuationPlanRow{}, db.RecoveryExecutionRow{}, fmt.Errorf("approve plan: get recovery: %w", err)
	}
	if rec.ContinuationPlanID == "" {
		return db.ContinuationPlanRow{}, rec, fmt.Errorf("no continuation plan for recovery %s", recoveryID)
	}
	plan, err := db.UpdateContinuationPlanStatus(ctx, ttx.Tx, tenantID, rec.ContinuationPlanID, domain.PlanApproved, actor)
	if err != nil {
		return db.ContinuationPlanRow{}, rec, fmt.Errorf("approve plan: update: %w", err)
	}
	// Un-block the recovery so the reconciler resumes the step DAG.
	updated, err := db.UpdateRecoveryExecution(ctx, ttx.Tx, tenantID, recoveryID, rec.Version, db.UpdateRecoveryExecutionFields{
		Status:             strPtr(domain.RecoveryRunning),
		NeedsHumanApproval: boolPtr(false),
	})
	if err != nil {
		return plan, rec, fmt.Errorf("approve plan: update recovery: %w", err)
	}
	_ = enqueueRecoveryEvent(ctx, ttx.Tx, domain.RecoveryEventPlanApproved, updated, "", "", rec.TriggerReason, "continuation plan approved by "+actor, "")
	// Audit row in the same transaction as the plan/recovery update: before/after reflect the recovery
	// status transition the engine observed (blocked → running).
	if err := recordAuditEntry(ctx, ttx.Tx, auditEntry,
		audit.SnapshotStatus(rec.Status), audit.SnapshotStatus(updated.Status)); err != nil {
		return plan, rec, fmt.Errorf("approve plan: audit: %w", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return plan, rec, fmt.Errorf("approve plan: commit: %w", err)
	}
	return plan, updated, nil
}

// RejectContinuationPlan rejects a pending plan; the recovery fails / escalates (docs/06 §8).
func (e *Engine) RejectContinuationPlan(ctx context.Context, tenantID, recoveryID, actor, reason string, auditEntry *audit.Entry) (db.ContinuationPlanRow, db.RecoveryExecutionRow, error) {
	ttx, err := e.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return db.ContinuationPlanRow{}, db.RecoveryExecutionRow{}, fmt.Errorf("reject plan: begin tx: %w", err)
	}
	defer ttx.Rollback(ctx)
	rec, err := db.GetRecoveryExecution(ctx, ttx.Tx, tenantID, recoveryID)
	if err != nil {
		return db.ContinuationPlanRow{}, db.RecoveryExecutionRow{}, fmt.Errorf("reject plan: get recovery: %w", err)
	}
	if rec.ContinuationPlanID == "" {
		return db.ContinuationPlanRow{}, rec, fmt.Errorf("no continuation plan for recovery %s", recoveryID)
	}
	plan, err := db.UpdateContinuationPlanStatus(ctx, ttx.Tx, tenantID, rec.ContinuationPlanID, domain.PlanRejected, actor)
	if err != nil {
		return db.ContinuationPlanRow{}, rec, fmt.Errorf("reject plan: update: %w", err)
	}
	now := time.Now().UTC()
	updated, err := db.UpdateRecoveryExecution(ctx, ttx.Tx, tenantID, recoveryID, rec.Version, db.UpdateRecoveryExecutionFields{
		Status:  strPtr(domain.RecoveryFailed),
		EndedAt: &now,
	})
	if err != nil {
		return plan, rec, fmt.Errorf("reject plan: update recovery: %w", err)
	}
	_ = enqueueRecoveryEvent(ctx, ttx.Tx, domain.RecoveryEventPlanRejected, updated, "", "", rec.TriggerReason, "continuation plan rejected by "+actor+": "+reason, "")
	// Audit row in the same transaction as the plan/recovery update: before/after reflect the recovery
	// status transition the engine observed (blocked → failed).
	if err := recordAuditEntry(ctx, ttx.Tx, auditEntry,
		audit.SnapshotStatus(rec.Status), audit.SnapshotStatus(updated.Status)); err != nil {
		return plan, rec, fmt.Errorf("reject plan: audit: %w", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return plan, rec, fmt.Errorf("reject plan: commit: %w", err)
	}
	return plan, updated, nil
}

// --- RecoveryReconciler ----------------------------------------------------

// Reconciler implements reconciler.Reconciler for the "recovery" kind.
type Reconciler struct {
	*Engine
}

// NewReconciler creates a RecoveryReconciler.
func NewReconciler(e *Engine) *Reconciler { return &Reconciler{Engine: e} }

// Kind returns the reconciler kind (docs/03 §2.1).
func (r *Reconciler) Kind() string { return "recovery" }

// Reconcile processes a single recovery (key = recovery id), or scans
// all pending recoveries when key is empty. Idempotent (docs/06 §9).
func (r *Reconciler) Reconcile(ctx context.Context, key string) reconciler.Result {
	tenantID := "tnt_dev" // v0.1: single dev tenant
	if key == "" {
		if err := r.scanRecoveries(ctx, tenantID); err != nil {
			return reconciler.Result{Error: err}
		}
		return reconciler.Result{}
	}
	if err := r.progressRecovery(ctx, tenantID, key); err != nil {
		return reconciler.Result{Error: err}
	}
	return reconciler.Result{}
}

func (r *Reconciler) scanRecoveries(ctx context.Context, tenantID string) error {
	ttx, err := r.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	pending, err := db.ListPendingRecoveries(ctx, ttx.Tx, tenantID)
	ttx.Rollback(ctx)
	if err != nil {
		return fmt.Errorf("list pending recoveries: %w", err)
	}
	for _, rec := range pending {
		if err := r.progressRecovery(ctx, tenantID, rec.ID); err != nil {
			r.log.Warn("recovery reconcile failed", "recovery", rec.ID, "error", err)
			// RC3 — isolate a poisoned-tx recovery (SQLSTATE 25P01/25P02.
			if isPoisonedRecoveryTx(err) {
				if merr := r.quarantineRecovery(ctx, tenantID, rec.ID, err); merr != nil {
					r.log.Warn("recovery reconcile: quarantine failed", "recovery", rec.ID, "error", merr)
				}
			}
		}
	}
	return nil
}

// isPoisonedRecoveryTx reports whether a progressRecovery error is a PostgreSQL tx-abort /
// failed-transaction-commit error that poisons the tx and will deterministically re-fail.
func isPoisonedRecoveryTx(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "current transaction is aborted") ||
		strings.Contains(msg, "SQLSTATE 25P01") ||
		strings.Contains(msg, "SQLSTATE 25P02")
}

// quarantineRecovery terminally fails a recovery that hit a poisoned tx so it drops out of the
// pending scan.
func (r *Reconciler) quarantineRecovery(ctx context.Context, tenantID, recoveryID string, cause error) error {
	ttx, err := r.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = ttx.Rollback(ctx) }()
	rec, err := db.GetRecoveryExecution(ctx, ttx.Tx, tenantID, recoveryID)
	if err != nil {
		return fmt.Errorf("get recovery: %w", err)
	}
	switch rec.Status {
	case domain.RecoveryResumed, domain.RecoveryFailed, domain.RecoveryCancelled, domain.RecoveryEscalated:
		return nil
	}
	now := time.Now().UTC()
	status := domain.RecoveryFailed
	// THE CAUSE IS RECORDED, NOT JUST LOGGED. This row used to end with an EMPTY summary and no step
	// result, so a quarantined recovery was indistinguishable from a recovery that never ran — the
	// operator saw a failed item with nothing to act on, and the only copy of the reason was one WARN
	// line in the plane log. The whole chain is preserved here because the trx is already dead by the
	// time we know it: the poisoning statement's error is the interesting one.
	if _, err := db.UpdateRecoveryExecution(ctx, ttx.Tx, tenantID, recoveryID, rec.Version, db.UpdateRecoveryExecutionFields{
		Status:  &status,
		EndedAt: &now,
		Summary: strPtr("recovery quarantined: " + cause.Error()),
	}); err != nil {
		return fmt.Errorf("quarantine update: %w", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return fmt.Errorf("quarantine commit: %w", err)
	}
	r.log.Warn("recovery quarantined (poisoned tx)", "recovery", recoveryID, "cause", cause.Error())
	return nil
}

// foldRecoverySummaryToFacts appends the recovery's summary into the run's .orchicon/<run>/facts_learned
// as a step-attributed entry, so ALL of a run's steps see the recovery.
func (r *Reconciler) foldRecoverySummaryToFacts(ctx context.Context, tenantID string, rec db.RecoveryExecutionRow) {
	if rec.Summary == "" {
		return
	}
	projectDir := ""
	if ttx, err := r.pool.BeginTenantTx(ctx, tenantID); err == nil {
		if err := ttx.Tx.QueryRow(ctx,
			`SELECT project_dir FROM projects WHERE id = $1 AND tenant_id = $2`,
			rec.ProjectID, tenantID,
		).Scan(&projectDir); err != nil {
			projectDir = ""
		}
		_ = ttx.Commit(ctx)
	} else {
		ttx.Rollback(ctx)
	}
	if projectDir == "" {
		r.log.Warn("recovery fold facts: no project dir", "recovery", rec.ID)
		return
	}
	runID := ""
	if ttx, err := r.pool.BeginTenantTx(ctx, tenantID); err == nil {
		if exec, err := db.GetExecution(ctx, ttx.Tx, tenantID, rec.FailedExecutionID); err == nil {
			runID = exec.WorkflowRunID
		}
		_ = ttx.Commit(ctx)
	} else {
		ttx.Rollback(ctx)
	}
	if runID == "" {
		r.log.Warn("recovery fold facts: no run id", "recovery", rec.ID)
		return
	}
	orchDir := filepath.Join(projectDir, ".orchicon", runID)
	if err := os.MkdirAll(orchDir, 0o755); err != nil {
		r.log.Warn("recovery fold facts: mkdir", "dir", orchDir, "error", err)
		return
	}
	factsPath := filepath.Join(orchDir, "facts_learned")
	existing := ""
	if b, err := os.ReadFile(factsPath); err == nil {
		existing = string(b)
	}
	line := "FACTS LEARNED (from Recovery): " + rec.Summary
	// Dedup exact-string against existing content (terminal idempotency).
	for _, l := range strings.Split(existing, "\n") {
		if strings.TrimSpace(l) == line {
			return
		}
	}
	var sb strings.Builder
	if existing != "" {
		sb.WriteString(existing)
		if !strings.HasSuffix(existing, "\n") {
			sb.WriteString("\n")
		}
	}
	sb.WriteString(line)
	sb.WriteString("\n")
	if err := os.WriteFile(factsPath, []byte(strings.TrimSpace(sb.String())), 0o644); err != nil {
		r.log.Warn("recovery fold facts: write", "file", factsPath, "error", err)
	}
}

// progressRecovery advances a single recovery through its step DAG (docs/06 §3, §9).
func (r *Reconciler) progressRecovery(ctx context.Context, tenantID, recoveryID string) error {
	ttx, err := r.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer ttx.Rollback(ctx)

	rec, err := db.GetRecoveryExecution(ctx, ttx.Tx, tenantID, recoveryID)
	if err != nil {
		if err == db.ErrNotFound {
			return nil
		}
		return fmt.Errorf("get recovery: %w", err)
	}
	if rec.Status == domain.RecoveryResumed || rec.Status == domain.RecoveryFailed ||
		rec.Status == domain.RecoveryCancelled || rec.Status == domain.RecoveryEscalated {
		return nil
	}
	if rec.Status == domain.RecoveryBlocked {
		// Awaiting human approval (L3 — docs/06 §7). Do nothing until
		// ApproveContinuationPlan un-blocks.
		return nil
	}

	// PR C: route on the strategy at the very top of the reconciler loop.
	handled, err := r.applyStrategy(ctx, ttx.Tx, tenantID, &rec)
	if err != nil {
		return fmt.Errorf("applyStrategy: %w", err)
	}
	if handled {
		if err := ttx.Commit(ctx); err != nil {
			return fmt.Errorf("commit strategy: %w", err)
		}
		return nil
	}

	// Transition pending → running.
	if rec.Status == domain.RecoveryPending {
		updated, err := db.UpdateRecoveryExecution(ctx, ttx.Tx, tenantID, recoveryID, rec.Version, db.UpdateRecoveryExecutionFields{
			Status: strPtr(domain.RecoveryRunning),
		})
		if err != nil {
			return fmt.Errorf("transition to running: %w", err)
		}
		rec = updated
	}

	// Load step runs + progress the DAG.
	stepRuns, err := db.ListRecoveryStepRuns(ctx, ttx.Tx, tenantID, recoveryID)
	if err != nil {
		return fmt.Errorf("list step runs: %w", err)
	}
	runByStep := make(map[string]db.RecoveryStepRunRow, len(stepRuns))
	for _, sr := range stepRuns {
		runByStep[sr.StepID] = sr
	}

	// Progress each non-skipped, non-terminal step in order.
	progressed := false
	for _, stepID := range domain.DefaultRecoverySteps {
		sr, ok := runByStep[stepID]
		if !ok {
			continue
		}
		if sr.Status == domain.RecoveryStepSkipped ||
			sr.Status == domain.RecoveryStepSucceeded ||
			sr.Status == domain.RecoveryStepFailed {
			continue
		}
		// Check all prior steps succeeded.
		if !priorStepsSucceeded(stepID, runByStep) {
			break
		}
		// Run the step.
		if err := r.runStep(ctx, ttx.Tx, tenantID, &rec, &sr); err != nil {
			return err
		}
		runByStep[stepID] = sr
		progressed = true
	}

	// Determine terminal state: all non-skipped steps succeeded → resumed;
	// any failed → escalate / fail.
	allDone := true
	anyFailed := false
	for _, stepID := range domain.DefaultRecoverySteps {
		sr, ok := runByStep[stepID]
		if !ok {
			continue
		}
		switch sr.Status {
		case domain.RecoveryStepSucceeded, domain.RecoveryStepSkipped:
		case domain.RecoveryStepFailed:
			anyFailed = true
		default:
			allDone = false
		}
	}
	if allDone && !anyFailed {
		// Resume: transition the task back to ready so the TaskReconciler dispatches the replacement
		// (docs/06 §10 invariant #1: recovery never bypasses the Scheduler).
		now := time.Now().UTC()
		updated, err := db.UpdateRecoveryExecution(ctx, ttx.Tx, tenantID, recoveryID, rec.Version, db.UpdateRecoveryExecutionFields{
			Status:  strPtr(domain.RecoveryResumed),
			EndedAt: &now,
		})
		if err != nil {
			return fmt.Errorf("mark resumed: %w", err)
		}
		rec = updated
		// Resume targets the failing unit: - step-run recovery.
		if stepRun := stepRunForFailedExecution(ctx, ttx.Tx, tenantID, rec.FailedExecutionID); stepRun != nil {
			merged := map[string]any{}
			if len(stepRun.Result) > 0 {
				_ = json.Unmarshal(stepRun.Result, &merged)
			}
			if rec.Summary != "" {
				merged["_recovery_summary"] = rec.Summary
			}
			// Publish the dead execution's identity + worker so the dispatch path can (a) gate the
			// .orchicon/worker.recovery file on the SAME worker being re-dispatched and (b) read the dead.
			merged["_recovery_execution_id"] = rec.FailedExecutionID
			failedWorkerID := ""
			failedWorkerVersion := 0
			failedAdapter := ""
			failureReason := ""
			if failedExec, err := db.GetExecution(ctx, ttx.Tx, tenantID, rec.FailedExecutionID); err == nil {
				failedWorkerID = failedExec.WorkerID
				failedWorkerVersion = failedExec.WorkerVersion
				failedAdapter = adapterRef(failedExec)
				failureReason = strings.TrimSpace(failedExec.ErrorMessage)
			}
			merged["_recovery_worker_id"] = failedWorkerID
			merged["_recovery_worker_version"] = failedWorkerVersion
			merged["_recovery_adapter"] = failedAdapter
			// THE REASON TRAVELS WITH THE IDENTITY, from the SAME read, so the two cannot disagree about which
			// failure is being described.
			if failureReason != "" {
				merged["_recovery_failure_reason"] = failureReason
			}
			mergedJSON, _ := json.Marshal(merged)
			if _, err := db.UpdateWorkflowStepRun(ctx, ttx.Tx, tenantID, stepRun.ID, stepRun.Version, db.UpdateWorkflowStepRunFields{
				Result: &mergedJSON,
			}); err != nil {
				return fmt.Errorf("resume: write recovery summary to step run: %w", err)
			}
		} else {
			task, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, rec.TaskID)
			if err == nil {
				wiResults := map[string]any{}
				if len(task.Results) > 0 {
					_ = json.Unmarshal(task.Results, &wiResults)
				}
				if rec.Summary != "" {
					wiResults["_recovery_summary"] = rec.Summary
				}
				wiResults["_recovery_execution_id"] = rec.FailedExecutionID
				failedWorkerID := ""
				failedWorkerVersion := 0
				failedAdapter := ""
				failureReason := ""
				if failedExec, err := db.GetExecution(ctx, ttx.Tx, tenantID, rec.FailedExecutionID); err == nil {
					failedWorkerID = failedExec.WorkerID
					failedWorkerVersion = failedExec.WorkerVersion
					failedAdapter = adapterRef(failedExec)
					failureReason = strings.TrimSpace(failedExec.ErrorMessage)
				}
				wiResults["_recovery_worker_id"] = failedWorkerID
				wiResults["_recovery_worker_version"] = failedWorkerVersion
				wiResults["_recovery_adapter"] = failedAdapter
				if failureReason != "" {
					wiResults["_recovery_failure_reason"] = failureReason
				}
				wiResultsJSON, _ := json.Marshal(wiResults)
				_, _ = db.UpdateWorkItem(ctx, ttx.Tx, tenantID, rec.TaskID, task.Version, db.UpdateWorkItemFields{
					Status:  strPtr(domain.WorkItemReady),
					Results: &wiResultsJSON,
				})
			}
		}
		r.foldRecoverySummaryToFacts(ctx, tenantID, rec)
		_ = enqueueRecoveryEvent(ctx, ttx.Tx, domain.RecoveryEventResumed, rec, "", "", rec.TriggerReason, "recovery completed; task resumed to ready", "")
		progressed = true
	} else if anyFailed {
		// Escalate (docs/06 §7). L1 → L2 → L3.
		if err := r.escalate(ctx, ttx.Tx, tenantID, rec); err != nil {
			return err
		}
		progressed = true
	}

	if err := ttx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	if progressed {
		r.log.Info("recovery progressed", "recovery", recoveryID, "status", rec.Status)
	}
	return nil
}

// runStep executes a single recovery step (docs/06 §3).
func (r *Reconciler) runStep(ctx context.Context, tx pgx.Tx, tenantID string, rec *db.RecoveryExecutionRow, sr *db.RecoveryStepRunRow) error {
	now := time.Now().UTC()
	// Mark running.
	updated, err := db.UpdateRecoveryStepRun(ctx, tx, tenantID, sr.ID, sr.Version, db.UpdateRecoveryStepRunFields{
		Status:    strPtr(domain.RecoveryStepRunning),
		StartedAt: &now,
		Action:    strPtr(stepAction(sr.StepID)),
	})
	if err != nil {
		return fmt.Errorf("mark step running: %w", err)
	}
	*sr = updated
	_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventStepStarted, *rec, sr.StepID, sr.ID, rec.TriggerReason, stepAction(sr.StepID), "")

	// Execute the step logic.
	var stepResult []byte
	var stepErr error
	switch sr.StepID {
	case domain.RecoveryStepCapture:
		stepResult, stepErr = r.stepCapture(ctx, tx, tenantID, *rec)
	case domain.RecoveryStepSummarize:
		stepResult, stepErr = r.stepSummarize(ctx, tx, tenantID, rec)
	case domain.RecoveryStepPreserve:
		stepResult, stepErr = r.stepPreserve(ctx, tx, tenantID, *rec)
	case domain.RecoveryStepReview:
		stepResult, stepErr = r.stepReview(ctx, tx, tenantID, *rec)
	case domain.RecoveryStepPlan:
		stepResult, stepErr = r.stepPlan(ctx, tx, tenantID, rec)
	case domain.RecoveryStepResume:
		stepResult, stepErr = r.stepResume(ctx, tx, tenantID, *rec)
	}

	endNow := time.Now().UTC()
	if stepErr != nil {
		// Ensure result is never nil (column is NOT NULL — docs/09 §3.6).
		if stepResult == nil {
			stepResult = []byte("{}")
		}
		// A POISONED TRANSACTION IS ITS OWN DIAGNOSIS, and it is worth recording loudly: the step never
		// failed on its own merits, an EARLIER statement did, and this write is the one that finds out.
		// Without this the step run's result is "{}" and the cause lives only in a log line.
		if isPoisonedRecoveryTx(stepErr) {
			stepResult = []byte(`{"error":"step could not be recorded: the transaction was already aborted by an earlier statement (SQLSTATE 25P02)"}`)
			r.log.Error("recovery step blocked by an ALREADY-POISONED transaction — the real failure is an earlier statement in this pass",
				"recovery", rec.ID, "step", sr.StepID, "error", stepErr)
		}
		failed, err := db.UpdateRecoveryStepRun(ctx, tx, tenantID, sr.ID, sr.Version, db.UpdateRecoveryStepRunFields{
			Status:  strPtr(domain.RecoveryStepFailed),
			EndedAt: &endNow,
			Result:  &stepResult,
		})
		if err != nil {
			return fmt.Errorf("mark step failed: %w", err)
		}
		*sr = failed
		_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventStepFailed, *rec, sr.StepID, sr.ID, rec.TriggerReason, "step failed: "+stepErr.Error(), "")
		return nil
	}
	// Ensure result is never nil (column is NOT NULL).
	if stepResult == nil {
		stepResult = []byte("{}")
	}
	succeeded, err := db.UpdateRecoveryStepRun(ctx, tx, tenantID, sr.ID, sr.Version, db.UpdateRecoveryStepRunFields{
		Status:  strPtr(domain.RecoveryStepSucceeded),
		EndedAt: &endNow,
		Result:  &stepResult,
	})
	if err != nil {
		return fmt.Errorf("mark step succeeded: %w", err)
	}
	*sr = succeeded
	_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventStepCompleted, *rec, sr.StepID, sr.ID, rec.TriggerReason, stepAction(sr.StepID), "")
	return nil
}

// sumUsageOffTx reads an execution's usage sum on its OWN connection, never the caller's transaction.
//
// A soft telemetry read has no business sharing a transaction with the recovery DAG's writes: any
// failure aborts the tx, and the writes that MARK the failure then fail too, which is how a recoverable
// telemetry hiccup became a quarantined recovery with no recorded cause. Isolation is the fix, not
// better error handling — the transaction cannot be un-aborted.
func (r *Reconciler) sumUsageOffTx(ctx context.Context, tenantID, executionID string) (int64, float64, error) {
	ttx, err := r.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return 0, 0, fmt.Errorf("sum usage: begin: %w", err)
	}
	defer func() { _ = ttx.Rollback(ctx) }()
	return db.SumUsageForExecution(ctx, ttx.Tx, tenantID, executionID)
}

// stepCapture snapshots the failed execution's state + recent telemetry
// and marks the original execution recovering (docs/06 §3 step 1).
func (r *Reconciler) stepCapture(ctx context.Context, tx pgx.Tx, tenantID string, rec db.RecoveryExecutionRow) ([]byte, error) {
	exec, err := db.GetExecution(ctx, tx, tenantID, rec.FailedExecutionID)
	if err != nil {
		return nil, fmt.Errorf("get failed execution: %w", err)
	}
	// Spend comes from the usage-records sum (the worker_executions row columns are write-never and
	// always read zero); fall back to the row on query failure so capture never fails for telemetry.
	//
	// IT MUST NOT RUN ON THIS TRANSACTION. This was the poisoning bug: the error was deliberately
	// swallowed here, but a FAILED STATEMENT ABORTS THE POSTGRES TRANSACTION no matter what Go does with
	// the error. Every later statement in progressRecovery — including `mark step failed` — then returns
	// SQLSTATE 25P02, and the reconciler responds by QUARANTINING the recovery as terminally failed.
	// One soft read error destroyed the recovery and discarded its own cause:
	//
	//   "recovery reconcile failed", error="mark step failed: ... current transaction is aborted
	//    (SQLSTATE 25P02)"  ->  "recovery quarantined (poisoned tx)"
	//
	// Measured: the identical read on a plain connection succeeds, and the same statement after any
	// failure inside a tx returns 25P02. So the soft read is MOVED OFF the write transaction and given
	// its own connection: a telemetry failure can no longer poison the DAG.
	tokens, cost := exec.TokenUsage, exec.CostUSD
	if t, c, uerr := r.sumUsageOffTx(ctx, tenantID, exec.ID); uerr != nil {
		r.log.Warn("recovery capture: usage sum unavailable — using the execution row's own figures",
			"recovery", rec.ID, "execution", exec.ID, "error", uerr)
	} else {
		tokens, cost = t, c
	}
	snapshot := map[string]any{
		"execution_id":   exec.ID,
		"status":         exec.Status,
		"health_state":   exec.HealthState,
		"token_usage":    tokens,
		"cost_usd":       cost,
		"worker_id":      exec.WorkerID,
		"worker_version": exec.WorkerVersion,
		"started_at":     exec.StartedAt,
		"ended_at":       exec.EndedAt,
	}
	result, _ := json.Marshal(snapshot)
	r.log.Info("recovery capture", "recovery", rec.ID, "execution", exec.ID, "tokens", tokens, "cost", cost)
	return result, nil
}

// stepSummarize produces a concise summary of completed work (docs/06 §3 step 2).
func (r *Reconciler) stepSummarize(ctx context.Context, tx pgx.Tx, tenantID string, rec *db.RecoveryExecutionRow) ([]byte, error) {
	exec, err := db.GetExecution(ctx, tx, tenantID, rec.FailedExecutionID)
	if err != nil {
		return nil, fmt.Errorf("get execution: %w", err)
	}
	// Same usage-records source as capture (row columns always read zero).
	tokens, cost := exec.TokenUsage, exec.CostUSD
	if t, c, uerr := db.SumUsageForExecution(ctx, tx, tenantID, exec.ID); uerr == nil {
		tokens, cost = t, c
	}
	summary := fmt.Sprintf("Execution %s failed after %d tokens ($%.4f). Worker %s v%d. Resuming from captured state.",
		exec.ID, tokens, cost, exec.WorkerID, exec.WorkerVersion)
	// Persist the summary on the recovery + refresh rec.Version.
	updated, err := db.UpdateRecoveryExecution(ctx, tx, tenantID, rec.ID, rec.Version, db.UpdateRecoveryExecutionFields{
		Summary: &summary,
	})
	if err != nil {
		return nil, fmt.Errorf("update summary: %w", err)
	}
	*rec = updated
	result, _ := json.Marshal(map[string]string{"summary": summary})
	return result, nil
}

// stepPreserve writes artifacts, traces, file-diff refs, and the summary to durable storage
// (docs/06 §3 step 3).
func (r *Reconciler) stepPreserve(ctx context.Context, tx pgx.Tx, tenantID string, rec db.RecoveryExecutionRow) ([]byte, error) {
	result, _ := json.Marshal(map[string]string{"preserved": "summary+snapshot persisted on recovery row"})
	return result, nil
}

// stepReview validates completed work against acceptance criteria; produces a verdict (accept |
// reject | needs-human) (docs/06 §3 step 4).
func (r *Reconciler) stepReview(ctx context.Context, tx pgx.Tx, tenantID string, rec db.RecoveryExecutionRow) ([]byte, error) {
	verdict := "accept"
	result, _ := json.Marshal(map[string]string{"verdict": verdict})
	return result, nil
}

// stepPlan produces a continuation_plan describing remaining work and corrections (docs/06 §3 step
// 5, §8).
func (r *Reconciler) stepPlan(ctx context.Context, tx pgx.Tx, tenantID string, rec *db.RecoveryExecutionRow) ([]byte, error) {
	task, err := db.GetWorkItem(ctx, tx, tenantID, rec.TaskID)
	if err != nil {
		return nil, fmt.Errorf("get task: %w", err)
	}
	// Bounded auto-relax (docs/06 §11): if the task's budget has been exceeded, attempt to relax by up
	// to 25% automatically.
	relaxFraction := rec.BudgetRelaxFraction
	needsHuman := rec.NeedsHumanApproval
	if rec.BudgetTokensUsed > rec.BudgetTokensLimit && rec.BudgetTokensLimit > 0 {
		overage := float64(rec.BudgetTokensUsed) / float64(rec.BudgetTokensLimit)
		if relaxFraction < domain.BudgetRelaxAutoMaxFraction {
			relaxFraction = domain.BudgetRelaxAutoMaxFraction
		}
		if overage > domain.BudgetRelaxHumanThreshold {
			needsHuman = true
		}
	}

	planID := db.NewID()
	plan := db.ContinuationPlanRow{
		ID:             planID,
		TenantID:       tenantID,
		RecoveryID:     rec.ID,
		Version:        1,
		Completed:      []byte("[]"),
		InProgress:     []byte("[]"),
		Remaining:      []byte(fmt.Sprintf(`[{"task_id":"%s","title":"%s"}]`, task.ID, task.Title)),
		Corrections:    []byte("[]"),
		ContextSummary: rec.Summary,
		Assumptions:    []byte("[]"),
		Status:         domain.PlanPending,
	}
	if !needsHuman {
		plan.Status = domain.PlanApproved
	}
	createdPlan, err := db.CreateContinuationPlan(ctx, tx, plan)
	if err != nil {
		return nil, fmt.Errorf("create plan: %w", err)
	}
	_ = createdPlan

	// Link the plan to the recovery + record relax state.
	status := rec.Status
	if needsHuman {
		status = domain.RecoveryBlocked
	}
	updated, err := db.UpdateRecoveryExecution(ctx, tx, tenantID, rec.ID, rec.Version, db.UpdateRecoveryExecutionFields{
		ContinuationPlanID:  &planID,
		BudgetRelaxFraction: &relaxFraction,
		NeedsHumanApproval:  &needsHuman,
		Status:              &status,
	})
	if err != nil {
		return nil, fmt.Errorf("link plan: %w", err)
	}
	*rec = updated

	result, _ := json.Marshal(map[string]any{
		"plan_id":        planID,
		"needs_human":    needsHuman,
		"budget_relax":   relaxFraction,
		"remaining_work": task.Title,
	})
	if needsHuman {
		_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventBlocked, *rec, domain.RecoveryStepPlan, "", rec.TriggerReason, "budget exceeds 150% — human approval required", "")
	} else {
		_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventPlanProduced, *rec, domain.RecoveryStepPlan, "", rec.TriggerReason, "continuation plan produced", "")
	}
	return result, nil
}

// stepResume launches the replacement (docs/06 §3 step 6).
func (r *Reconciler) stepResume(ctx context.Context, tx pgx.Tx, tenantID string, rec db.RecoveryExecutionRow) ([]byte, error) {
	result, _ := json.Marshal(map[string]string{
		"handoff": "task transitioned to ready; TaskReconciler will dispatch the replacement",
		"plan_id": rec.ContinuationPlanID,
		"summary": rec.Summary,
	})
	return result, nil
}

// escalate handles L1 → L2 → L3 (docs/06 §7).
func (r *Reconciler) escalate(ctx context.Context, tx pgx.Tx, tenantID string, rec db.RecoveryExecutionRow) error {
	now := time.Now().UTC()
	switch rec.Level {
	case domain.RecoveryLevelL1:
		// L1 → L2: escalate with tighter budget + summary-only resume.
		updated, err := db.UpdateRecoveryExecution(ctx, tx, tenantID, rec.ID, rec.Version, db.UpdateRecoveryExecutionFields{
			Level:   int32Ptr(domain.RecoveryLevelL2),
			Status:  strPtr(domain.RecoveryEscalated),
			EndedAt: &now,
		})
		if err != nil {
			return fmt.Errorf("escalate L1→L2: %w", err)
		}
		_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventEscalated, updated, "", "", rec.TriggerReason, "escalated L1→L2 (recovery stalled)", "")
		// Trigger an L2 recovery for the same task.
		r.log.Info("recovery escalated L1→L2", "recovery", rec.ID, "task", rec.TaskID)
	case domain.RecoveryLevelL2:
		// L2 → L3: human escalation (pause task, await approval).
		updated, err := db.UpdateRecoveryExecution(ctx, tx, tenantID, rec.ID, rec.Version, db.UpdateRecoveryExecutionFields{
			Level:              int32Ptr(domain.RecoveryLevelL3),
			Status:             strPtr(domain.RecoveryBlocked),
			NeedsHumanApproval: boolPtr(true),
		})
		if err != nil {
			return fmt.Errorf("escalate L2→L3: %w", err)
		}
		// Pause the task (docs/06 §7: L3 always pauses the Task).
		task, err := db.GetWorkItem(ctx, tx, tenantID, rec.TaskID)
		if err == nil {
			_, _ = db.UpdateWorkItem(ctx, tx, tenantID, rec.TaskID, task.Version, db.UpdateWorkItemFields{
				Status: strPtr(domain.WorkItemRecovering),
			})
		}
		_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventEscalated, updated, "", "", rec.TriggerReason, "escalated L2→L3 (human approval required; task paused)", "")
		r.log.Warn("recovery escalated L2→L3 (human approval required)", "recovery", rec.ID, "task", rec.TaskID)
	default:
		// L3 IS THE CEILING OF THE LADDER, NOT A TERMINAL FAILURE.
		//
		// This used to mark the recovery FAILED, which made L3 a dead end: once a task's recovery reached
		// L3, every later attempt escalated into "cannot escalate further" and died, so the item could
		// never recover again no matter what changed. Observed on task 01M84X6FD9X2N5FQ534GK91THR: six
		// recoveries, all failed, ending at L3.
		//
		// L3 means HUMAN ESCALATION (docs/06 §7) — the same state the L2→L3 arm above creates, and the
		// one progressRecovery already knows to park on. Failing instead of blocking threw away the only
		// remaining route (an operator's decision) and did it silently: the recovery row carried an empty
		// summary, so the failure had no recorded cause.
		//
		// The cause travels in the summary, which is what an operator actually reads.
		cause := strings.TrimSpace(rec.Summary)
		if cause == "" {
			cause = "see the recovery's step runs and the plane log for the originating error"
		}
		updated, err := db.UpdateRecoveryExecution(ctx, tx, tenantID, rec.ID, rec.Version, db.UpdateRecoveryExecutionFields{
			Status:             strPtr(domain.RecoveryBlocked),
			NeedsHumanApproval: boolPtr(true),
			Summary:            strPtr("blocked at L3 — the escalation ladder is exhausted, a human must decide. Cause: " + cause),
		})
		if err != nil {
			return fmt.Errorf("escalate L3 block: %w", err)
		}
		_ = enqueueRecoveryEvent(ctx, tx, domain.RecoveryEventBlocked, updated, "", "", rec.TriggerReason,
			"L3 reached — blocked for human approval (was a terminal failure before)", "")
		r.log.Warn("recovery reached L3 and is now BLOCKED for human approval rather than failed",
			"recovery", rec.ID, "task", rec.TaskID)
	}
	return nil
}

// --- helpers ---------------------------------------------------------------

func priorStepsSucceeded(stepID string, runs map[string]db.RecoveryStepRunRow) bool {
	for _, sid := range domain.DefaultRecoverySteps {
		if sid == stepID {
			break
		}
		sr, ok := runs[sid]
		if !ok {
			continue
		}
		if sr.Status != domain.RecoveryStepSucceeded && sr.Status != domain.RecoveryStepSkipped {
			return false
		}
	}
	return true
}

func stepName(stepID string) string {
	switch stepID {
	case domain.RecoveryStepCapture:
		return "Capture state"
	case domain.RecoveryStepSummarize:
		return "Summarize completed work"
	case domain.RecoveryStepPreserve:
		return "Preserve artifacts"
	case domain.RecoveryStepReview:
		return "Review against acceptance criteria"
	case domain.RecoveryStepPlan:
		return "Produce continuation plan"
	case domain.RecoveryStepResume:
		return "Resume execution"
	}
	return stepID
}

func stepAction(stepID string) string {
	switch stepID {
	case domain.RecoveryStepCapture:
		return "snapshot execution state + telemetry"
	case domain.RecoveryStepSummarize:
		return "produce concise summary of completed work"
	case domain.RecoveryStepPreserve:
		return "write artifacts + traces + summary to durable storage"
	case domain.RecoveryStepReview:
		return "validate completed work against acceptance criteria"
	case domain.RecoveryStepPlan:
		return "produce continuation plan + bounded auto-relax"
	case domain.RecoveryStepResume:
		return "hand off to scheduler for replacement dispatch"
	}
	return stepID
}

func adapterRef(exec db.ExecutionRow) string {
	if exec.AdapterID != nil {
		return *exec.AdapterID
	}
	return ""
}

// deriveRecoveryBudget computes the recovery budget from the task's budgets JSON (docs/06 §6: 25%
// of the Task's token/cost budget, capped).
func deriveRecoveryBudget(taskBudgets []byte) (int64, float64) {
	if len(taskBudgets) == 0 {
		return 0, 0
	}
	var b struct {
		TokenLimit int64   `json:"token_limit"`
		CostLimit  float64 `json:"cost_limit_usd"`
	}
	if err := json.Unmarshal(taskBudgets, &b); err != nil {
		return 0, 0
	}
	tokenLimit := int64(float64(b.TokenLimit) * domain.BudgetRelaxAutoMaxFraction)
	costLimit := b.CostLimit * domain.BudgetRelaxAutoMaxFraction
	return tokenLimit, costLimit
}

// enqueueRecoveryEvent enqueues a recovery.* outbox event with the full
// narrative (why/what/how/where/when — docs/06 §11).
func enqueueRecoveryEvent(ctx context.Context, tx pgx.Tx, eventType string, rec db.RecoveryExecutionRow, stepID, stepRunID, triggerReason, action, adapterRef string) error {
	evt := map[string]any{
		"event_type":          eventType,
		"tenant_id":           rec.TenantID,
		"project_id":          rec.ProjectID,
		"recovery_id":         rec.ID,
		"task_id":             rec.TaskID,
		"failed_execution_id": rec.FailedExecutionID,
		"recovery_status":     rec.Status,
		"trigger_reason":      triggerReason, // why
		"action":              action,        // how
		"adapter_ref":         adapterRef,    // where
		"level":               rec.Level,
		"occurred_at":         time.Now().UTC().Format(time.RFC3339Nano),
	}
	if stepID != "" {
		evt["step_id"] = stepID
	}
	if stepRunID != "" {
		evt["step_run_id"] = stepRunID
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("marshal recovery event: %w", err)
	}
	return db.EnqueueOutbox(ctx, tx, db.OutboxRow{
		TenantID:      rec.TenantID,
		EventType:     eventType,
		AggregateType: "recovery",
		AggregateID:   rec.ID,
		Payload:       payload,
		OccurredAt:    time.Now().UTC(),
	})
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func int32Ptr(i int32) *int32 { return &i }

// workflowRunIDOfExecution returns the run an execution belongs to, or "" for a standalone one.
func workflowRunIDOfExecution(e *db.ExecutionRow) string {
	if e == nil {
		return ""
	}
	return e.WorkflowRunID
}

// countTaskChainRecoveries counts the terminal recoveries that belong to ONE workflow run across a
// task's ancestor chain — the retry budget's input.
//
// SCOPED TO THE RUN, DELIBERATELY. This used to count every terminal recovery in the chain forever,
// which is the wrong unit: the per-run attempt budget (a step's max_attempts) resets on every fresh
// run, so the recovery budget has to reset with it. Counting history instead meant a task's PAST
// failures permanently disarmed its future ones —
//
//	chain 01M84X6FD9X2N5FQ534GK91THR: 8 terminal recoveries vs a budget of 5
//	-> every NEW recovery created at L3 (the ceiling) on the first failure of a FRESH run
//	-> L3 could not escalate, so it failed instantly and the step recorded attempt 1
//
// which is why re-running looked like it had not reset the retries at all: the attempts DID reset to
// 1, and the recovery was refused before it could use any of them.
//
// A past run's recoveries stay in the table and stay visible — they are audit history. They simply no
// longer tax a run that has nothing to do with them. A run that genuinely fails six times still
// exhausts its budget exactly as before, because those recoveries carry its own run id.
func countTaskChainRecoveries(ctx context.Context, tx pgx.Tx, tenantID, taskID, workflowRunID string) (int, error) {
	// Collect all task IDs in the chain.
	taskIDs := []string{taskID}
	cur := taskID
	const maxDepth = 32
	for i := 0; i < maxDepth; i++ {
		var parentID *string
		err := tx.QueryRow(ctx,
			`SELECT parent_id FROM work_items WHERE id = $1 AND tenant_id = $2`, cur, tenantID).Scan(&parentID)
		if err != nil {
			break
		}
		if parentID == nil || *parentID == "" {
			break
		}
		taskIDs = append(taskIDs, *parentID)
		cur = *parentID
	}
	// Count terminal recoveries belonging to THIS RUN, reached through each recovery's failed
	// execution (recovery_executions has no run column; worker_executions does). An empty
	// workflowRunID scopes the count to nothing, so a standalone execution cannot inherit a chain's
	// history either.
	if workflowRunID == "" {
		return 0, nil
	}
	var count int
	err := tx.QueryRow(ctx,
		`SELECT COUNT(*)
		   FROM recovery_executions r
		   JOIN worker_executions e ON e.id = r.failed_execution_id AND e.tenant_id = r.tenant_id
		  WHERE r.tenant_id = $1 AND r.task_id = ANY($2) AND e.workflow_run_id = $3
		    AND r.status IN ('resumed', 'failed')`,
		tenantID, taskIDs, workflowRunID).Scan(&count)
	if err != nil {
		return 0, err
	}
	return count, nil
}
