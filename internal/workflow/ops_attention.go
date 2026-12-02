package workflow

import (
	"sort"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
)

// Ops Deck attention kinds. Stable and machine-readable so a client can branch on them.
const (
	opsAttentionStepApproval       = "step_approval"
	opsAttentionToolApproval       = "tool_approval"
	opsAttentionStalledExecution   = "stalled_execution"
	opsAttentionUnhealthyExecution = "unhealthy_execution"
	opsAttentionBlockedRun         = "blocked_run"
)

// Ops Deck incoming kinds.
const (
	opsIncomingQueued    = "queued"
	opsIncomingScheduled = "scheduled"
	opsIncomingRecurring = "recurring"
)

// opsBuildAttention collects everything that needs a human: approval-pending step runs, pending
// Tier-2 tool approvals, stalled/unhealthy executions on live runs, and blocked runs. Most severe
// first, then oldest first.
func opsBuildAttention(st *opsState, runs []db.WorkflowRunRow, in opsInput) []*apiv1.OpsAttention {
	out := make([]*apiv1.OpsAttention, 0, len(runs))

	// Index the live runs so an approval/execution row can be attributed to its run + project.
	runByID := make(map[string]db.WorkflowRunRow, len(runs))
	for _, r := range runs {
		runByID[r.ID] = r
	}

	// --- step approvals ---------------------------------------------------
	for _, sr := range st.stepRuns {
		if sr.Status != domain.StepRunApprovalPending {
			continue
		}
		run, ok := runByID[sr.WorkflowRunID]
		if !ok {
			continue
		}
		a := &apiv1.OpsAttention{
			Kind:          opsAttentionStepApproval,
			Severity:      opsSeverityApproval,
			Breadcrumb:    opsBuildBreadcrumb(run.ProjectID, run.WorkItemID, st),
			ProjectId:     run.ProjectID,
			WorkflowRunId: run.ID,
			StepRunId:     sr.ID,
			Detail:        "Step " + stepDisplayName(sr) + " is waiting on a human approval decision.",
			CreatedAt:     timestamppb.New(sr.CreatedAt),
		}
		if sr.WorkerExecutionID != "" {
			a.ExecutionId = sr.WorkerExecutionID
		}
		out = append(out, a)
	}

	// --- Tier-2 tool approvals -------------------------------------------
	// The approval store is keyed by execution and carries no tenant, project or run: it is the
	// PROCESS-WIDE feed ExecutionService hands out (PendingApprovalRequests), spanning every tenant.
	// An approval row therefore has to be RESOLVED through the execution it names before it may
	// appear here — the tenant scope, the project filter and the breadcrumb all depend on that
	// chain. An approval whose execution is not one of the caller's live-lane executions is DROPPED
	// rather than emitted unscoped: emitting it leaked another tenant's pending approvals into every
	// snapshot and ignored project_id.
	for _, ap := range in.approvals {
		if ap == nil {
			continue
		}
		// st.execs is loaded with a tenant-scoped query, so an execution missing here is not one of
		// the caller's own rows: another tenant's approval, or one on a run that is no longer live.
		// Dropping it is what stops the process-wide approval store leaking across tenants.
		exec, ok := st.execs[ap.GetExecutionId()]
		if !ok {
			continue
		}
		run, ok := runByID[exec.WorkflowRunID]
		if !ok {
			continue
		}
		if in.projectID != "" && run.ProjectID != in.projectID {
			continue
		}
		a := &apiv1.OpsAttention{
			Kind:           opsAttentionToolApproval,
			Severity:       opsSeverityApproval,
			Breadcrumb:     opsBuildBreadcrumb(run.ProjectID, run.WorkItemID, st),
			ProjectId:      run.ProjectID,
			WorkflowRunId:  run.ID,
			ExecutionId:    ap.GetExecutionId(),
			ToolApprovalId: ap.GetRequestId(),
			Detail:         toolApprovalDetail(ap),
		}
		if ap.GetRequestedAt() != nil {
			a.CreatedAt = timestamppb.New(ap.GetRequestedAt().AsTime())
		}
		out = append(out, a)
	}

	// --- stalled / unhealthy executions on live runs -----------------------
	for _, sr := range st.stepRuns {
		if sr.WorkerExecutionID == "" {
			continue
		}
		exec, ok := st.execs[sr.WorkerExecutionID]
		if !ok {
			continue
		}
		run, ok := runByID[sr.WorkflowRunID]
		if !ok {
			continue
		}
		var kind string
		var severity int32
		var detail string
		switch exec.Status {
		case domain.ExecutionStalled:
			kind, severity = opsAttentionStalledExecution, opsSeverityStalled
			detail = "Execution " + exec.ID + " is stalled — it is holding a dispatch slot but is not making progress."
		case domain.ExecutionUnhealthy:
			kind, severity = opsAttentionUnhealthyExecution, opsSeverityBlocked
			detail = "Execution " + exec.ID + " is unhealthy — re-dispatch it or release its slot."
		default:
			continue
		}
		a := &apiv1.OpsAttention{
			Kind:          kind,
			Severity:      severity,
			Breadcrumb:    opsBuildBreadcrumb(run.ProjectID, run.WorkItemID, st),
			ProjectId:     run.ProjectID,
			WorkflowRunId: run.ID,
			StepRunId:     sr.ID,
			ExecutionId:   exec.ID,
			Detail:        detail,
			CreatedAt:     timestamppb.New(sr.CreatedAt),
		}
		out = append(out, a)
	}

	// --- blocked runs ------------------------------------------------------
	for _, run := range runs {
		if run.Status != domain.WorkflowRunRunning {
			continue
		}
		diag := buildRunDiagnosis(diagnosisInput{
			runStatus:    run.Status,
			runtimeReady: run.RuntimeReady,
			projectID:    run.ProjectID,
			active:       st.activeCount[run.ProjectID],
			limit:        st.limits[run.ProjectID],
			stepRuns:     opsRunStepRows(st.stepRuns, run.ID),
			stuck:        st.stuck[run.ProjectID],
			now:          in.now,
			errorMessage: run.ErrorMessage,
			errorKind:    run.ErrorKind,
		})
		if !diag.GetBlocked() {
			continue
		}
		// An awaiting-approval blockage is already reported as a step_approval row; reporting it
		// again as a blocked_run would double-count one human action as two problems.
		if diag.GetBlockageKind() == blockageAwaitingApproval {
			continue
		}
		a := &apiv1.OpsAttention{
			Kind:          opsAttentionBlockedRun,
			Severity:      opsSeverityBlocked,
			Breadcrumb:    opsBuildBreadcrumb(run.ProjectID, run.WorkItemID, st),
			ProjectId:     run.ProjectID,
			WorkflowRunId: run.ID,
			Detail:        diag.GetDetail(),
			Clearable:     diag.GetClearable(),
			CreatedAt:     timestamppb.New(run.CreatedAt),
		}
		out = append(out, a)
	}

	// Most severe first, then oldest first; id as the final tie-break so the order is stable.
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Severity != out[b].Severity {
			return out[a].Severity > out[b].Severity
		}
		at, bt := out[a].CreatedAt.AsTime(), out[b].CreatedAt.AsTime()
		if !at.Equal(bt) {
			return at.Before(bt)
		}
		return attentionTieKey(out[a]) < attentionTieKey(out[b])
	})
	return out
}

// attentionTieKey gives the sort a deterministic final ordering.
func attentionTieKey(a *apiv1.OpsAttention) string {
	return a.Kind + "|" + a.StepRunId + "|" + a.ExecutionId + "|" + a.ToolApprovalId + "|" + a.WorkflowRunId
}

// stepDisplayName prefers the recorded step name, falling back to the step id.
func stepDisplayName(sr db.WorkflowStepRunRow) string {
	if sr.StepName != "" {
		return sr.StepName
	}
	return sr.StepID
}

// toolApprovalDetail renders the Tier-2 approval as one line a human can act on. The store
// records a tool CATEGORY (terminal | web_fetch | git), not a tool name.
func toolApprovalDetail(ap *apiv1.ApprovalRequest) string {
	if cat := ap.GetToolCategory(); cat != "" {
		return "A " + cat + " tool call is waiting on an approval decision."
	}
	return "A tool call is waiting on an approval decision."
}

// opsBuildIncoming classifies the incoming work items into that is coming due:
// recurring first when the item recurs, then scheduled, then plain ready-unstarted work.
// Soonest-first over the whole list.
func opsBuildIncoming(st *opsState, in opsInput, truncated *bool) []*apiv1.OpsIncoming {
	until := in.now.Add(time.Duration(in.lookahead) * time.Second)
	out := make([]*apiv1.OpsIncoming, 0, len(st.incoming))

	for _, w := range st.incoming {
		row := opsClassifyIncoming(w, in.now, until, st)
		if row == nil {
			continue
		}
		out = append(out, row)
	}

	sort.SliceStable(out, func(a, b int) bool {
		at, bt := out[a].At.AsTime(), out[b].At.AsTime()
		if !at.Equal(bt) {
			return at.Before(bt)
		}
		return out[a].WorkItemId < out[b].WorkItemId
	})

	if len(out) > opsIncomingCap {
		out = out[:opsIncomingCap]
		*truncated = true
	}
	return out
}

// opsClassifyIncoming turns one work item into an incoming row, or nil when it is not actually
// incoming inside the window.
func opsClassifyIncoming(w db.WorkItemRow, now, until time.Time, st *opsState) *apiv1.OpsIncoming {
	// Ephemeral (Quick Work) and archived items never reach the Ops Deck. The query already
	// filters both; this is the belt-and-braces the test for AC6 pins.
	if w.Ephemeral || w.ArchivedAt != nil {
		return nil
	}

	row := &apiv1.OpsIncoming{
		WorkItemId: w.ID,
		ProjectId:  w.ProjectID,
		Breadcrumb: opsBuildBreadcrumb(w.ProjectID, w.ID, st),
	}
	if w.WorkflowID != nil {
		row.WorkflowId = *w.WorkflowID
		row.WorkflowName = st.workflowNames[*w.WorkflowID]
	}

	// Recurring wins when the item recurs — its next_run_at is the thing that will fire.
	if w.RecurringEnabled && w.NextRunAt != nil && !w.NextRunAt.Before(now) && !w.NextRunAt.After(until) {
		row.Kind = opsIncomingRecurring
		row.At = timestamppb.New(*w.NextRunAt)
		return row
	}
	// Scheduled: an explicit start time inside the window.
	if w.ScheduledStartAt != nil && !w.ScheduledStartAt.Before(now) && !w.ScheduledStartAt.After(until) {
		row.Kind = opsIncomingScheduled
		row.At = timestamppb.New(*w.ScheduledStartAt)
		return row
	}
	// Queued: waiting for the sequence in front of it. A sequence parent fans out to per-child
	// workflows and only the PARENT is clock-shaped, so a mid-flight chain's remaining children carry
	// neither scheduled_start_at nor next_run_at — they are PENDING under a running parent, and the
	// engine arms one at a time. This is the same membership the Schedules page derives client-side
	// (queuedSequenceChildren), which is why the deck and that page now agree on the number.
	if w.Status == domain.WorkItemPending && w.WorkflowRunID == "" && sequenceParentMidFlight(w.ParentID, st) {
		row.Kind = opsIncomingQueued
		row.At = timestamppb.New(w.UpdatedAt)
		return row
	}
	// Queued: ready to go with no run attached yet.
	if w.Status == domain.WorkItemReady && w.WorkflowRunID == "" {
		row.Kind = opsIncomingQueued
		row.At = timestamppb.New(w.UpdatedAt)
		return row
	}

	// Scheduled in the past or outside the window: not incoming.
	if w.ScheduledStartAt == nil && w.NextRunAt == nil {
		return nil
	}
	return nil
}

// opsSequenceParentStatuses are the statuses in which a sequence parent is IN FLIGHT: the chain is
// alive and its pending children are queued behind the child being executed.
//
// This set is duplicated on purpose in the other two readers — ListIncomingWorkItems
// (internal/db/ops_snapshot.go, the SQL EXISTS branch) and the Schedules pane's
// activeRunStatuses (internal/tui/screens/execution/schedules.go, which mirrors
// frontend/src/lib/schedules-model.ts ACTIVE_RUNNING_STATUSES). Go cannot share a set with SQL or
// with TypeScript, so a change here must be mirrored there; TestOpsIncomingQueuedSequenceChildren
// pins the agreement, and the TUI's queued-child fixtures pin the TUI half.
var opsSequenceParentStatuses = map[string]bool{
	domain.WorkItemRunning:       true,
	domain.WorkItemCheckpointing: true,
	domain.WorkItemRecovering:    true,
}

// sequenceParentMidFlight reports whether a work item's PARENT is a sequence currently in flight:
// a parent in an active status with NO bound run of its own (a parent that carries a run is an
// ordinary lane, not a chain). It reads st.crumbs, the ancestry map the assembly already loaded and
// which covers every parent of an incoming row by construction, so no extra query is issued.
func sequenceParentMidFlight(parentID *string, st *opsState) bool {
	if parentID == nil || *parentID == "" {
		return false
	}
	p, ok := st.crumbs[*parentID]
	if !ok {
		return false
	}
	return p.WorkflowRunID == "" && opsSequenceParentStatuses[p.Status]
}

// opsBuildVitals derives the headline numbers from the assembled snapshot.
func opsBuildVitals(snap *apiv1.OpsSnapshot, st *opsState) *apiv1.OpsVitals {
	v := &apiv1.OpsVitals{
		LiveRuns:           int32(len(snap.Lanes)),
		NeedsAttention:     int32(len(snap.Attention)),
		SpendUsdLastHour:   st.costUSD,
		TokensPerBucket:    st.tokens,
	}

	// Distinct workers, not distinct executions: two parallel steps on one worker are one worker.
	workers := make(map[string]bool)
	for _, lane := range snap.Lanes {
		for _, a := range lane.Active {
			if a.WorkerId != "" {
				workers[a.WorkerId] = true
			}
		}
	}
	v.ExecutingWorkers = int32(len(workers))

	for _, inc := range snap.Incoming {
		if inc.Kind == opsIncomingQueued {
			v.Queued++
		}
	}
	for _, t := range st.tokens {
		v.TokensLastHour += t
	}
	return v
}
