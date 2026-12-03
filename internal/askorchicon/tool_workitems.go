package askorchicon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/contextfiles"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"github.com/beardedparrott/orchicon/internal/workflow"
	"github.com/beardedparrott/orchicon/internal/workitem"
)

// toolLogger is the package-level logger used for post-commit side effects (auto-start workflow)
// that need a logger but receive none via the ToolFn signature.
var toolLogger *slog.Logger

var numberRefRe = regexp.MustCompile(`(?i)(?:number|item|#)\s*(\d+)`)

// validateEphemeralPlacement rejects the one ephemeral shape the "hidden from every human view"
// guarantee cannot honour: a CHILD.
func validateEphemeralPlacement(ephemeral bool, parentID string) error {
	if ephemeral && strings.TrimSpace(parentID) != "" {
		return fmt.Errorf("an ephemeral work item cannot have a parent: ephemeral items are hidden from every view, so a child would be invisible in the list but visible inside its parent's tree, and hard-deleting it would rip a row out of a live tree. Create it top-level")
	}
	return nil
}

// ephemeralScopeFor maps the include_ephemeral flag to the ListWorkItems ephemeral scope.
func ephemeralScopeFor(include bool) string {
	if include {
		return "include"
	}
	return "exclude"
}

func toolListWorkItems(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ProjectID string `json:"project_id"`
		Status    string `json:"status"`
		Kind      string `json:"kind"`
		Search    string `json:"search"`
		PageToken string `json:"page_token"`
		// IncludeEphemeral opts the caller into machine-managed transient items (Quick Work).
		IncludeEphemeral bool `json:"include_ephemeral"`
	}
	if len(args) > 0 && string(args) != "null" {
		json.Unmarshal(args, &params)
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	items, err := db.ListWorkItems(ctx, ttx.Tx, db.ListWorkItemsFilter{
		TenantID:  tenantID,
		ProjectID: params.ProjectID,
		Status:    params.Status,
		Kind:      params.Kind,
		Search:    params.Search,
		AfterID:   params.PageToken,
		// Ephemeral transients stay hidden unless asked for by name.
		EphemeralScope: ephemeralScopeFor(params.IncludeEphemeral),
		// Fetch one extra row so truncation is detected without ever loading the whole backlog's fat
		// columns (description, acceptance criteria, budgets, context files…) — the "list is HUGE" bloat.
		PageSize: listCap + 1,
	})
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(items))
	for _, r := range items {
		out = append(out, compactWorkItem(r))
	}
	env := newCompactList(out, "get_work_item")
	if len(items) > listCap {
		env.setNextPage(items[listCap-1].ID)
	}
	return json.Marshal(env)
}

func toolGetWorkItem(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	item, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(item)
}

func toolGetWorkItemRunHistory(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		WorkItemID string `json:"work_item_id"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.WorkItemID == "" {
		return nil, fmt.Errorf("work_item_id is required")
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	entries, err := db.ListRecurringRunHistory(ctx, ttx.Tx, tenantID, params.WorkItemID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(entries)
}

// recurrenceArg is the tool-surface shape of a recurrence.
//
// WHY A NESTED OBJECT rather than a dozen flat `recurrence_*` parameters: a recurrence is one
// decision with fields that must agree (window_start with window_end, days only for weekly), and
// flat parameters make it possible to set half of it. Nesting it means "no recurrence" is the
// absence of one field instead of a dozen "empty means null" conventions.
type recurrenceArg struct {
	Frequency   string   `json:"frequency"`    // minute | hourly | daily | weekly | monthly
	Interval    int32    `json:"interval"`     // >= 1 (e.g. every 2 hours)
	Days        []string `json:"days"`         // Mon..Sun; empty = every day
	StartDate   string   `json:"start_date"`   // YYYY-MM-DD, first occurrence
	StartTime   string   `json:"start_time"`   // HH:MM, time of day
	Timezone    string   `json:"timezone"`     // IANA zone; REQUIRED for a new schedule
	OutputsMode string   `json:"outputs_mode"` // standard (default) | idea | none
	WindowStart string   `json:"window_start"` // HH:MM inclusive; must accompany window_end
	WindowEnd   string   `json:"window_end"`   // HH:MM exclusive
}

// toProto converts the tool's argument shape into the proto message the shared validators take.
//
// THE CONVERSION EXISTS SO THERE IS ONE SET OF RULES. internal/workitem owns ValidateRecurringSchedule,
// ComputeNextRunAt and the flatness/binding invariants, and the Connect API already goes through them.
// Re-implementing those checks here would give the MCP path a second, slowly-diverging opinion about
// what a valid recurrence is — exactly the drift the shared validators exist to prevent.
func (r *recurrenceArg) toProto(tenantTimezone string) *apiv1.RecurringSchedule {
	if r == nil {
		return nil
	}
	tz := strings.TrimSpace(r.Timezone)
	if tz == "" {
		// An empty zone means UTC to the domain, so a caller that omits it would silently schedule in
		// the wrong wall clock. The tenant's zone is the only honest default available to us; the
		// prompt tells the agent to send one explicitly.
		tz = strings.TrimSpace(tenantTimezone)
	}
	return &apiv1.RecurringSchedule{
		Frequency:   r.Frequency,
		Interval:    r.Interval,
		Days:        r.Days,
		StartDate:   r.StartDate,
		StartTime:   r.StartTime,
		Timezone:    tz,
		OutputsMode: r.OutputsMode,
		WindowStart: r.WindowStart,
		WindowEnd:   r.WindowEnd,
	}
}

func toolCreateWorkItem(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ProjectID          string   `json:"project_id"`
		Title              string   `json:"title"`
		Kind               string   `json:"kind"`
		ParentID           string   `json:"parent_id"`
		Priority           int      `json:"priority"`
		Description        string   `json:"description"`
		AcceptanceCriteria string   `json:"acceptance_criteria"`
		Budgets            string   `json:"budgets"`
		ContextWindow      int      `json:"context_window"`
		WorkflowID         string   `json:"workflow_id"`
		ScheduledStartAt   string   `json:"scheduled_start_at"`
		AutoStartWorkflow  bool     `json:"auto_start_workflow"`
		RuntimeImage       string   `json:"runtime_image"`
		ContextFiles       []string `json:"context_files"`
		// DisabledMCPServers is the per-item MCP denylist (names or ids of project servers to exclude).
		DisabledMCPServers []string `json:"disabled_mcp_servers"`
		// SecretIds selects tenant secrets to inject into this item's runs. THE FIELD WAS MISSING,
		// so an agent creating a work item could not grant its worker any secret — which meant the
		// operator had to remember to add them afterwards, every time. The operator asked for it to be
		// part of the creation question instead of a step that gets forgotten.
		SecretIds []string `json:"secret_ids"`
		// run_context is the calling workflow run's run_context JSONB (feature 4.1, AC2): a recurring fire
		// writes the provenance block into it.
		RunContext string `json:"run_context"`
		// Ephemeral marks this item as machine-managed and transient (Ask Orchicon Quick Work): hidden from
		// every human work-item view.
		Ephemeral bool `json:"ephemeral"`
		// Empty = inherit from the project (NEVER silently omitted-but-forced: an omitted field means
		// inherit, which is a real, documented choice.
		ExecutionMode string `json:"execution_mode"`
		// Recurrence makes this a RECURRING work item. Omitted = one-shot, which is the ordinary case.
		Recurrence *recurrenceArg `json:"recurrence"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.Title == "" {
		return nil, fmt.Errorf("title is required")
	}
	if params.ProjectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	// Shared validators (AGENTS.md: the tool and the service cannot drift) —
	// trim + size bounds + JSON validation at the MCP boundary.
	title, err := workitem.ValidateTitle(params.Title)
	if err != nil {
		return nil, err
	}
	description, err := workitem.ValidateDescription(params.Description)
	if err != nil {
		return nil, err
	}
	acceptanceCriteria, err := workitem.ValidateAcceptanceCriteria(params.AcceptanceCriteria)
	if err != nil {
		return nil, err
	}
	budgets, err := workitem.ValidateBudgets(params.Budgets)
	if err != nil {
		return nil, err
	}
	if err := contextfiles.Validate(params.ContextFiles); err != nil {
		return nil, err
	}
	contextFiles, err := contextfiles.ToJSON(params.ContextFiles)
	if err != nil {
		return nil, err
	}
	kind := params.Kind
	if kind == "" {
		kind = domain.WorkItemKindTask
	} else {
		normalized, err := domain.NormalizeWorkItemKind(kind)
		if err != nil {
			return nil, err
		}
		kind = normalized
	}
	// Ephemeral (Quick Work) items are TOP-LEVEL ONLY. Checked here, before
	// the transaction, because it is pure input validation.
	if err := validateEphemeralPlacement(params.Ephemeral, params.ParentID); err != nil {
		return nil, err
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	// Only active projects may host work items (same gate as the Connect
	// Create handler).
	if err := db.RequireProjectActive(ctx, ttx.Tx, tenantID, params.ProjectID); err != nil {
		return nil, fmt.Errorf("project not active: %w", err)
	}
	// Context files must live inside the project directory (the only path guaranteed mounted where
	// workers run) — same rule as the Connect Create handler.
	if len(params.ContextFiles) > 0 {
		if proj, err := db.GetProject(ctx, ttx.Tx, tenantID, params.ProjectID); err == nil {
			if err := contextfiles.ValidateWithin(params.ContextFiles, proj.ProjectDir); err != nil {
				return nil, err
			}
		}
	}
	// THE RECURRENCE IS VALIDATED BEFORE HIERARCHY, exactly as the Connect Create handler does, because
	// a recurring item is EXEMPT from the "only epics are top-level" rule and its flat shape has to be
	// known before ValidateParent runs. Validating after would reject a flat recurring task.
	var recurringScheduleJSON []byte
	if params.Recurrence != nil {
		rec := params.Recurrence
		if workitem.IsRecurringScheduleEmpty(rec.toProto("")) {
			// An object present but carrying nothing is the caller saying "not recurring". Treating it
			// as an error would be pedantic; treating it as a schedule would be wrong.
			params.Recurrence = nil
		} else {
			sched := rec.toProto("")
			validated, verr := workitem.ValidateRecurringSchedule(sched)
			if verr != nil {
				return nil, fmt.Errorf("recurrence: %w", verr)
			}
			recurringScheduleJSON = validated
		}
	}
	isRecurring := recurringScheduleJSON != nil

	// Enforce hierarchy depth, shared with the Create path. Its top-level ONLY shape is enforced just
	// above, before the transaction opens, by validateEphemeralPlacement.
	if err := workitem.ValidateParent(ctx, ttx.Tx, tenantID, params.ParentID, kind, params.ProjectID, isRecurring, params.Ephemeral); err != nil {
		return nil, err
	}
	// THE SAME TWO INVARIANTS THE API ENFORCES, from the same functions: a recurring item is a FLAT
	// top-level task, and it must be bound to a workflow or the fire has nothing to start.
	if isRecurring {
		if err := workitem.ValidateRecurringFlatness(true, kind, params.ParentID); err != nil {
			return nil, err
		}
		if err := workitem.ValidateRecurringWorkflowBinding(true, false, params.WorkflowID); err != nil {
			return nil, err
		}
	}
	var parentID *string
	if params.ParentID != "" {
		parentID = &params.ParentID
	}
	// Parse scheduled start + workflow binding (docs/11 §5.1).
	var scheduledStartAt *time.Time
	if params.ScheduledStartAt != "" {
		t, parseErr := parseScheduledTime(params.ScheduledStartAt)
		if parseErr != nil {
			return nil, fmt.Errorf("parse scheduled_start_at: %w", parseErr)
		}
		scheduledStartAt = &t
	}
	// auto_start_workflow is opt-in, never the default (matches the API:
	// "Start immediately on save" must be requested explicitly).
	autoStart := params.AutoStartWorkflow
	workflowID := strings.TrimSpace(params.WorkflowID)
	status := domain.WorkItemPending
	if scheduledStartAt != nil {
		status = domain.WorkItemScheduled
	}
	// A recurrence wins the status, as in the API: recurring outranks scheduled.
	var nextRunAt *time.Time
	if isRecurring {
		status = domain.WorkItemRecurring
		nextRunAt = workitem.ComputeNextRunAt(params.Recurrence.toProto(""), time.Now().UTC())
	}
	// Trim the runtime image; the MCP stdio process has no daemon resolver, so empty stays empty and
	// the WorkflowReconciler resolves base at run start (functionally identical to the API's eager.
	runtimeImage := strings.TrimSpace(params.RuntimeImage)
	// Work-item execution_mode override (item -> project -> tenant default, resolved in
	// db.EffectiveExecutionMode).
	executionMode, err := workitem.ValidateExecutionMode(params.ExecutionMode)
	if err != nil {
		return nil, err
	}
	var executionModePtr *string
	if executionMode != "" {
		executionModePtr = &executionMode
	}
	disabledMCP, err := workitem.ValidateDisabledMCPServers(params.DisabledMCPServers)
	if err != nil {
		return nil, err
	}
	disabledMCPJSON := []byte("[]")
	if len(disabledMCP) > 0 {
		disabledMCPJSON, _ = json.Marshal(disabledMCP)
	}
	// SECRETS THE WORKER MAY RECEIVE. Validated by the SAME rule the RPC uses (max 10, no empty,
	// no duplicates) so an agent cannot create an item the UI would refuse — and so the allow-list
	// behind `orchicon secret get` is a shape the platform already understands.
	secretIDsJSON := []byte("[]")
	if len(params.SecretIds) > 0 {
		if err := workitem.ValidateSecretIDs(params.SecretIds); err != nil {
			return nil, err
		}
		b, err := json.Marshal(params.SecretIds)
		if err != nil {
			return nil, fmt.Errorf("secret_ids: %w", err)
		}
		secretIDsJSON = b
	}

	row := db.WorkItemRow{
		DisabledMCPServers: disabledMCPJSON,
		ID:                 db.NewID(),
		TenantID:           tenantID,
		ProjectID:          params.ProjectID,
		ParentID:           parentID,
		Kind:               kind,
		Title:              title,
		Description:        description,
		AcceptanceCriteria: acceptanceCriteria,
		Status:             status,
		Priority:           params.Priority,
		Budgets:            budgets,
		ContextWindow:      params.ContextWindow,
		WorkflowID:         &workflowID,
		ScheduledStartAt:   scheduledStartAt,
		AutoStartWorkflow:  autoStart,
		RuntimeImage:       runtimeImage,
		ContextFiles:       contextFiles,
		SecretIDs:          secretIDsJSON,
		Ephemeral:          params.Ephemeral,
		ExecutionMode:      executionModePtr,
		RecurringSchedule:  recurringScheduleJSON,
		NextRunAt:          nextRunAt,
	}
	if workflowID == "" {
		row.WorkflowID = nil
	}
	// Stamp automation provenance (feature 4.1, AC2): a create inside a recurring fire's run carries
	// the run_context (passed on the call or injected into the context by the sandbox Orchicon MCP.
	rc := []byte(params.RunContext)
	if len(rc) == 0 {
		rc = workitem.RunContextFrom(ctx)
	}
	workitem.ApplyAutomationProvenance(&row, rc)
	// IDEA ANCHOR, same rule as the Connect create path: an idea-state spawn is a task
	// under the project's Idea Cloud epic, never parented to whatever the run invented.
	// This path calls db.CreateWorkItem DIRECTLY (it does not go through the service), so
	// the anchoring has to be applied here too — the two create paths share the
	// provenance stamp but not the write, and a rule applied in only one of them is
	// precisely how the original orphan bug survived on the other transport.
	if row.Status == domain.WorkItemIdea {
		if err := workitem.AnchorIdeaToCloudEpic(ctx, ttx.Tx, &row); err != nil {
			return nil, err
		}
	}
	created, err := db.CreateWorkItem(ctx, ttx.Tx, row)
	if err != nil {
		return nil, err
	}
	// Workflow-first enforcement at CREATE, mirroring the Connect Create handler: a SCHEDULED item with
	// no workflow binding has nothing to run.
	if scheduledStartAt != nil {
		if err := workitem.ValidateSequenceSchedule(ctx, ttx.Tx, tenantID, created); err != nil {
			return nil, err
		}
	}
	// Outbox: the MCP path honors invariant #3 for work item mutations.
	if err := workitem.EnqueueWorkItemEvent(ctx, ttx.Tx, "work_item.created", created); err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	// Post-commit auto-start, same guard and call as the Connect Create handler: bound to a workflow,
	// no scheduled time, and auto-start requested — start the run immediately.
	if workflowID != "" && scheduledStartAt == nil && autoStart {
		if err := workflow.StartWorkflowDirect(ctx, pool, toolLogger, tenantID, workflowID, params.ProjectID, created.ID); err != nil {
			toolLogger.Warn("auto-start workflow failed", "work_item", created.ID, "workflow", workflowID, "error", err)
		}
	}
	// ADR-4 reference-only: if caller passes copy_attachments helper, it would invoke copyAttachmentsByReference here (kept wired for worker visibility)
	_ = copyAttachmentsByReference
	return json.Marshal(created)
}

func toolUpdateWorkItem(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	// Pointer-based params: an unset field (nil) is distinct from an explicit zero/empty value, exactly
	// like the proto optional fields the Connect Update handler reads.
	var params struct {
		ID                 string  `json:"id"`
		Title              *string `json:"title"`
		Description        *string `json:"description"`
		AcceptanceCriteria *string `json:"acceptance_criteria"`
		AcceptanceReview   *string `json:"acceptance_review"`
		Status             *string `json:"status"`
		Priority           *int    `json:"priority"`
		Budgets            *string `json:"budgets"`
		ContextWindow      *int    `json:"context_window"`
		ProjectID          *string `json:"project_id"`
		WorkflowID         *string `json:"workflow_id"`
		ParentID           *string `json:"parent_id"`
		ScheduledStartAt   *string `json:"scheduled_start_at"`
		// ClearScheduledStartAt removes the schedule WITHOUT starting the item — the answer to "there is no
		// way to clear a schedule".
		ClearScheduledStartAt *bool   `json:"clear_scheduled_start_at"`
		AutoStartWorkflow     *bool   `json:"auto_start_workflow"`
		WorkflowRunID         *string `json:"workflow_run_id"`
		RuntimeImage          *string `json:"runtime_image"`
		// ExecutionMode sets this item's override ("runtime" | "local").
		ExecutionMode      *string   `json:"execution_mode"`
		ClearExecutionMode *bool     `json:"clear_execution_mode"`
		Kind               *string   `json:"kind"`
		ContextFiles       *[]string `json:"context_files"`
		// DisabledMCPServers replaces the denylist (empty clears; omitted leaves unchanged).
		DisabledMCPServers *[]string `json:"disabled_mcp_servers"`
		// Recurrence sets or REPLACES this item's recurrence. Omitted = leave unchanged.
		Recurrence *recurrenceArg `json:"recurrence"`
		// ClearRecurrence turns the item back into a one-shot. An explicit flag rather than "send an
		// empty object", which would be indistinguishable from an omitted field.
		ClearRecurrence *bool `json:"clear_recurrence"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ID == "" {
		return nil, fmt.Errorf("id is required")
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	// Ideas are system-managed (feature 4.1): the generic update tool must never move an idea out of
	// idea state — only PromoteIdea / DismissIdea are sanctioned.
	if workitem.IsIdeaStatus(current.Status) {
		return nil, workitem.ErrWorkItemIsIdea()
	}
	// Context files must live inside the effective project's directory (the only path guaranteed
	// mounted where workers run) — same rule as the Connect Update handler.
	if params.ContextFiles != nil {
		effProject := current.ProjectID
		if params.ProjectID != nil && *params.ProjectID != "" {
			effProject = *params.ProjectID
		}
		if proj, err := db.GetProject(ctx, ttx.Tx, tenantID, effProject); err == nil {
			if err := contextfiles.ValidateWithin(*params.ContextFiles, proj.ProjectDir); err != nil {
				return nil, err
			}
		}
	}
	update := db.UpdateWorkItemFields{}
	// RECURRENCE: set/replace, or clear.
	//
	// BOTH PATHS ARE VALIDATED BY internal/workitem's own functions, so the MCP surface cannot write a
	// recurrence the Connect API would refuse — flat top-level task, bound to a workflow. A recurring
	// item that only the agent could create would be a second-class item the UI then fails to save.
	if params.ClearRecurrence != nil && *params.ClearRecurrence {
		update.ClearRecurringSchedule = true
	}
	if params.Recurrence != nil {
		if workitem.IsRecurringScheduleEmpty(params.Recurrence.toProto("")) {
			// An object with nothing in it means "not recurring", the same reading the create path takes.
			update.ClearRecurringSchedule = true
			params.Recurrence = nil
		} else {
			sched := params.Recurrence.toProto("")
			validated, verr := workitem.ValidateRecurringSchedule(sched)
			if verr != nil {
				return nil, fmt.Errorf("recurrence: %w", verr)
			}
			update.RecurringSchedule = &validated
			update.NextRunAt = workitem.ComputeNextRunAt(sched, time.Now().UTC())
		}
	}
	if params.Title != nil {
		title, err := workitem.ValidateTitle(*params.Title)
		if err != nil {
			return nil, err
		}
		update.Title = &title
	}
	if params.Description != nil {
		desc, err := workitem.ValidateDescription(*params.Description)
		if err != nil {
			return nil, err
		}
		update.Description = &desc
	}
	if params.AcceptanceCriteria != nil {
		ac, err := workitem.ValidateAcceptanceCriteria(*params.AcceptanceCriteria)
		if err != nil {
			return nil, err
		}
		update.AcceptanceCriteria = &ac
	}
	if params.AcceptanceReview != nil {
		ar, err := workitem.ValidateAcceptanceReview(*params.AcceptanceReview)
		if err != nil {
			return nil, err
		}
		update.AcceptanceReview = &ar
	}
	if params.Status != nil {
		status, err := workitem.ValidateStatus(*params.Status)
		if err != nil {
			return nil, err
		}
		update.Status = &status
	}
	if params.Priority != nil {
		update.Priority = params.Priority
	}
	if params.Budgets != nil {
		budgets, err := workitem.ValidateBudgets(*params.Budgets)
		if err != nil {
			return nil, err
		}
		update.Budgets = &budgets
	}
	if params.ContextWindow != nil {
		update.ContextWindow = params.ContextWindow
	}
	if params.ProjectID != nil {
		update.ProjectID = params.ProjectID
	}
	if params.WorkflowID != nil {
		wfid := *params.WorkflowID
		update.WorkflowID = &wfid
	}
	if params.ParentID != nil {
		update.ParentID = params.ParentID
	}
	// scheduled_start_at parses the same user-friendly strings as the
	// schedule_work_item convenience tool (ISO 8601 or "N minutes from now").
	var scheduledStartAt *time.Time
	if params.ScheduledStartAt != nil {
		t, parseErr := parseScheduledTime(*params.ScheduledStartAt)
		if parseErr != nil {
			return nil, fmt.Errorf("parse scheduled_start_at: %w", parseErr)
		}
		scheduledStartAt = &t
		update.ScheduledStartAt = &t
	}
	if params.ClearScheduledStartAt != nil && *params.ClearScheduledStartAt {
		// An EXPLICIT removal, independent of starting — mirrors the service's clear (clear wins over a
		// simultaneous scheduled_start_at).
		update.ClearScheduledStartAt = true
		scheduledStartAt = nil
		update.ScheduledStartAt = nil
	}
	if params.AutoStartWorkflow != nil {
		v := *params.AutoStartWorkflow
		update.AutoStartWorkflow = &v
		if v && params.ScheduledStartAt == nil {
			update.ClearScheduledStartAt = true
		}
	}
	if params.WorkflowRunID != nil {
		v := *params.WorkflowRunID
		update.WorkflowRunID = &v
	}
	if params.RuntimeImage != nil {
		v := strings.TrimSpace(*params.RuntimeImage)
		update.RuntimeImage = &v
	}
	// CLEAR WINS over a simultaneously supplied value (same rule as the
	// Connect UpdateWorkItem handler).
	if params.ClearExecutionMode != nil && *params.ClearExecutionMode {
		update.ClearExecutionMode = true
	} else if params.ExecutionMode != nil {
		v, err := workitem.ValidateExecutionMode(*params.ExecutionMode)
		if err != nil {
			return nil, err
		}
		if v == "" {
			// Explicit empty string means "back to inherit" — an empty string is
			// never a third stored state.
			update.ClearExecutionMode = true
		} else {
			update.ExecutionMode = &v
		}
	}
	if params.ContextFiles != nil {
		if err := contextfiles.Validate(*params.ContextFiles); err != nil {
			return nil, err
		}
		cfJSON, err := contextfiles.ToJSON(*params.ContextFiles)
		if err != nil {
			return nil, err
		}
		update.ContextFiles = &cfJSON
	}
	if params.DisabledMCPServers != nil {
		v, err := workitem.ValidateDisabledMCPServers(*params.DisabledMCPServers)
		if err != nil {
			return nil, err
		}
		b := []byte("[]")
		if len(v) > 0 {
			b, _ = json.Marshal(v)
		}
		update.DisabledMCPServers = &b
	}
	// Kind switch uses the SAME shared resolution as the Connect Update path (AGENTS.md: the tool and
	// the service cannot drift) — parent walk-up, child reparenting.
	var kindSwitchPlan *workitem.KindSwitchPlan
	if params.Kind != nil {
		kind, err := domain.NormalizeWorkItemKind(*params.Kind)
		if err != nil {
			return nil, err
		}
		if kind != current.Kind {
			effectiveProject := current.ProjectID
			if update.ProjectID != nil && *update.ProjectID != "" {
				effectiveProject = *update.ProjectID
			}
			if effectiveProject != current.ProjectID {
				// Switching kind AND moving to another project: the auto-resolution walk-up follows the current
				// ancestor chain, which must not cross projects.
				keepCurrent := params.ParentID != nil && current.ParentID != nil && *params.ParentID == *current.ParentID
				explicitForTarget := params.ParentID != nil && !keepCurrent
				if !explicitForTarget {
					carryOK := false
					if keepCurrent {
						ok, err := workitem.WorkItemInProject(ctx, ttx.Tx, tenantID, *current.ParentID, effectiveProject)
						if err != nil {
							return nil, err
						}
						carryOK = ok
					}
					if !carryOK {
						return nil, fmt.Errorf("when switching kind and project together, choose the new parent explicitly")
					}
				}
			}
			// Explicit parent passed through verbatim (including an empty
			// string = "clear the parent"), exactly like the Connect Update.
			plan, err := workitem.ResolveKindSwitch(ctx, ttx.Tx, tenantID, current, kind, params.ParentID, effectiveProject)
			if err != nil {
				return nil, err
			}
			kindSwitchPlan = plan
			update.Kind = &kind
		}
	}
	// If reassigning to a different project, the target must be active.
	if update.ProjectID != nil && *update.ProjectID != current.ProjectID {
		if err := db.RequireProjectActive(ctx, ttx.Tx, tenantID, *update.ProjectID); err != nil {
			return nil, fmt.Errorf("target project not active: %w", err)
		}
	}
	// Reparenting is validated against the *effective* project — the request's project_id if also being
	// changed, otherwise the current one — using the same rules as Create (shared helper).
	itemIsRecurring := current.RecurringSchedule != nil
	itemIsEphemeral := current.Ephemeral
	if params.ParentID != nil && kindSwitchPlan == nil {
		effectiveProject := current.ProjectID
		if update.ProjectID != nil && *update.ProjectID != "" {
			effectiveProject = *update.ProjectID
		}
		if err := workitem.ValidateParent(ctx, ttx.Tx, tenantID, *params.ParentID, current.Kind, effectiveProject, itemIsRecurring, itemIsEphemeral); err != nil {
			return nil, err
		}
	} else if params.ParentID == nil && update.ProjectID != nil && *update.ProjectID != "" && *update.ProjectID != current.ProjectID && current.ParentID != nil {
		// The item is moving to another project WITHOUT an explicit reparent, so its current parent is
		// carried over.
		if err := workitem.ValidateParent(ctx, ttx.Tx, tenantID, *current.ParentID, current.Kind, *update.ProjectID, itemIsRecurring, itemIsEphemeral); err != nil {
			return nil, err
		}
	}
	// Apply the kind-switch plan (ADR-WIT-2): resolved parent, status
	// demotion, and schedulability clears.
	if kindSwitchPlan != nil {
		if kindSwitchPlan.NewParentID != nil && (current.ParentID == nil || *current.ParentID != *kindSwitchPlan.NewParentID) {
			update.ParentID = kindSwitchPlan.NewParentID
		} else if kindSwitchPlan.NewParentID == nil && current.ParentID != nil {
			empty := ""
			update.ParentID = &empty
		}
		if kindSwitchPlan.NewStatus != nil {
			update.Status = kindSwitchPlan.NewStatus
		}
		if kindSwitchPlan.ClearWorkerRef {
			update.ClearAssignedWorkerRef = true
		}
		if kindSwitchPlan.ClearScheduledStartAt {
			update.ClearScheduledStartAt = true
		}
		if kindSwitchPlan.ClearRecurringSchedule {
			update.ClearRecurringSchedule = true
		}
	}
	// Saving a scheduled start flips the item to "scheduled" (ADR-001 in
	// architecture-notes/running-workflows-not-showing-in-schedules.md).
	if scheduledStartAt != nil &&
		!workitem.IsActiveRunStatus(current.Status) &&
		!(kindSwitchPlan != nil && kindSwitchPlan.ClearScheduledStartAt) {
		status := domain.WorkItemScheduled
		update.Status = &status
	}
	// Final-state invariant mirror of the Connect Update handler: switching status to anything other
	// than "recurring" clears the schedule.
	if update.Status != nil && *update.Status != domain.WorkItemRecurring && current.RecurringSchedule != nil {
		update.ClearRecurringSchedule = true
	}
	if update.Status != nil && *update.Status == domain.WorkItemRecurring &&
		!(current.RecurringSchedule != nil && !update.ClearRecurringSchedule) {
		status := domain.WorkItemPending
		update.Status = &status
	}
	// Schedule-time validation (architecture-notes §3): scheduling or auto-starting a workflow-less
	// parent WITH children runs a sequence.
	effWorkflow := ""
	if current.WorkflowID != nil {
		effWorkflow = *current.WorkflowID
	}
	if update.WorkflowID != nil {
		effWorkflow = *update.WorkflowID
	}
	if effWorkflow == "" && (scheduledStartAt != nil || (params.AutoStartWorkflow != nil && *params.AutoStartWorkflow)) {
		// Validate against the POST-update workflow binding: an update that unbinds a previously-bound
		// workflow turns a parent-with-children into a sequence, which must be validated too.
		effItem := current
		effItem.WorkflowID = nil
		if err := workitem.ValidateSequenceSchedule(ctx, ttx.Tx, tenantID, effItem); err != nil {
			return nil, err
		}
	}
	// Workflow-first enforcement (standalone dispatch is retired) — the mirror of the Connect Update
	// handler so the two surfaces cannot drift.
	if update.Status != nil && *update.Status != current.Status {
		effWorkflowPtr := (*string)(nil)
		if effWorkflow != "" {
			effWorkflowPtr = &effWorkflow
		}
		children, err := db.ListDirectChildren(ctx, ttx.Tx, tenantID, current.ID)
		if err != nil {
			return nil, err
		}
		if err := workitem.ValidateWorkflowFirstTransition(current.Title, *update.Status, effWorkflowPtr, len(children) > 0); err != nil {
			return nil, err
		}
	}
	updated, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, params.ID, current.Version, update)
	if err != nil {
		return nil, err
	}
	// A kind switch must never trigger the post-commit auto-start on its own — the user re-typed the
	// item, they did not ask to start it now (ADR-WIT-2).
	kindSwitchInFlight := kindSwitchPlan != nil
	userExplicitlyAutoStarts := params.AutoStartWorkflow != nil && *params.AutoStartWorkflow
	// Outbox (invariant #3): a kind switch emits work_item.kind_changed + work_item.updated for the
	// item and work_item.updated for every reparented child; otherwise a single work_item.updated.
	if kindSwitchPlan != nil {
		if err := workitem.EnqueueKindChangedEvent(ctx, ttx.Tx, current, updated); err != nil {
			return nil, err
		}
		if err := workitem.EnqueueWorkItemEvent(ctx, ttx.Tx, "work_item.updated", updated); err != nil {
			return nil, err
		}
		for _, cr := range kindSwitchPlan.ReparentedChildren {
			childFields := db.UpdateWorkItemFields{ParentID: cr.NewParentID}
			child, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, cr.ChildID, cr.ChildVersion, childFields)
			if err != nil {
				return nil, err
			}
			if err := workitem.EnqueueWorkItemEvent(ctx, ttx.Tx, "work_item.updated", child); err != nil {
				return nil, err
			}
		}
	} else if err := workitem.EnqueueWorkItemEvent(ctx, ttx.Tx, "work_item.updated", updated); err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	// Auto-start workflow after commit, with the same guard the Connect Update handler applies: no
	// scheduled time, auto-start true, not a kind-switch (unless the user explicitly asked).
	requestNamedStart := userExplicitlyAutoStarts || params.ScheduledStartAt != nil
	wouldAutoStart := requestNamedStart && updated.ScheduledStartAt == nil && updated.AutoStartWorkflow &&
		!(kindSwitchInFlight && !userExplicitlyAutoStarts)
	autoStartWarning := ""
	if wouldAutoStart {
		effectiveStatus := current.Status
		if update.Status != nil {
			effectiveStatus = *update.Status
		}
		// An EXPLICIT gesture overrides the status gate (an operator may kick off a cancelled/failed
		// item); a stale stored flag is already excluded above, so nothing re-arms silently.
		if userExplicitlyAutoStarts || workitem.IsStartableForAutoStart(effectiveStatus) {
			shouldStart := true
			if updated.WorkflowRunID != "" {
				var runStatus string
				if err := pool.Pool.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id = $1 AND tenant_id = $2`, updated.WorkflowRunID, tenantID).Scan(&runStatus); err == nil {
					if runStatus != domain.WorkflowRunCompleted && runStatus != domain.WorkflowRunFailed && runStatus != domain.WorkflowRunAborted {
						shouldStart = false
					}
				}
			}
			// A work item WITH CHILDREN is a SEQUENCE, never a run: a parent's own workflow binding is
			// meaningless — StartSequence CLEARS it ("a parent with children IS a sequence container.
			if toolItemHasChildren(ctx, pool, tenantID, updated.ID) {
				if err := scheduler.StartSequence(ctx, pool, toolLogger, tenantID, updated.ID, toolStartWorkflowFn(pool)); err != nil {
					toolLogger.Warn("auto-start sequence after update failed", "work_item", updated.ID, "error", err)
				}
			} else if shouldStart && updated.WorkflowID != nil && *updated.WorkflowID != "" {
				if err := workflow.StartWorkflowDirect(ctx, pool, toolLogger, tenantID, *updated.WorkflowID, updated.ProjectID, updated.ID); err != nil {
					toolLogger.Warn("auto-start workflow after update failed", "work_item", updated.ID, "error", err)
				}
			}
		} else if userExplicitlyAutoStarts {
			autoStartWarning = workitem.AutoStartDeclinedWarning(effectiveStatus)
		} else {
			toolLogger.Info("auto-start declined: item not in a startable status",
				"work_item", updated.ID, "status", effectiveStatus)
		}
	}
	// The tool result is raw JSON (no proto response), so an explicit auto-start decline must carry its
	// warning as a sibling field of the item — MCP parity with UpdateWorkItemResponse.warning.
	if autoStartWarning != "" {
		return json.Marshal(struct {
			db.WorkItemRow
			Warning string `json:"warning"`
		}{WorkItemRow: updated, Warning: autoStartWarning})
	}
	return json.Marshal(updated)
}

// toolItemHasChildren reports whether the item has direct children — the "has children = sequence
// parent" determinant the auto-start fire path routes on.
func toolItemHasChildren(ctx context.Context, pool *db.Pool, tenantID, itemID string) bool {
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return false
	}
	defer ttx.Rollback(ctx)
	children, err := db.ListDirectChildren(ctx, ttx.Tx, tenantID, itemID)
	return err == nil && len(children) > 0
}

// toolStartWorkflowFn is the per-child dispatcher scheduler.StartSequence fires each link through —
// byte-for-byte the closure toolControlSequence uses.
func toolStartWorkflowFn(pool *db.Pool) scheduler.StartWorkflowFn {
	return func(ctx context.Context, tenantID, workflowID, projectID, workItemID string) error {
		return workflow.StartWorkflowDirect(ctx, pool, toolLogger, tenantID, workflowID, projectID, workItemID)
	}
}

// toolAssignWorker assigns a worker to a work item, mirroring the AssignWorker RPC.
func toolAssignWorker(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ID       string `json:"id"`
		WorkerID string `json:"worker_id"`
		Version  int    `json:"version"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ID == "" {
		return nil, fmt.Errorf("id is required")
	}
	if params.WorkerID == "" {
		return nil, fmt.Errorf("worker_id is required")
	}
	refJSON, err := json.Marshal(map[string]any{"worker_id": params.WorkerID, "version": params.Version})
	if err != nil {
		return nil, fmt.Errorf("marshal worker ref: %w", err)
	}
	workerRef, err := workitem.ValidateWorkerRef(string(refJSON))
	if err != nil {
		return nil, err
	}
	if workerRef == nil {
		return nil, fmt.Errorf("worker_ref must not be empty for assignment")
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	updated, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, params.ID, current.Version, db.UpdateWorkItemFields{
		AssignedWorkerRef: &workerRef,
	})
	if err != nil {
		return nil, err
	}
	if err := workitem.EnqueueWorkItemEvent(ctx, ttx.Tx, "work_item.worker_assigned", updated); err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return json.Marshal(updated)
}

// toolUnassignWorker clears the worker binding from a work item, mirroring the UnassignWorker RPC
// (status CAS bumping the version.
func toolUnassignWorker(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ID == "" {
		return nil, fmt.Errorf("id is required")
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	// Clear assigned_worker_ref with a version CAS (the bytea column cannot encode NULL through the
	// *[]byte pointer.
	const q = `UPDATE work_items
		SET assigned_worker_ref = NULL, updated_at = now(), version = version + 1
		WHERE tenant_id = $1 AND id = $2 AND version = $3
		RETURNING ` + db.WorkItemSelectCols
	var updated db.WorkItemRow
	err = ttx.Tx.QueryRow(ctx, q, tenantID, params.ID, current.Version).Scan(
		db.WorkItemScanPtrs(&updated)...,
	)
	if err != nil {
		return nil, fmt.Errorf("db: unassign worker: %w", err)
	}
	if err := workitem.EnqueueWorkItemEvent(ctx, ttx.Tx, "work_item.worker_unassigned", updated); err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return json.Marshal(updated)
}

// toolDeleteWorkItem soft-deletes a work item (status → cancelled), matching
// the DeleteWorkItem RPC the UI uses.
func toolDeleteWorkItem(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ID == "" {
		return nil, fmt.Errorf("id is required")
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	// An idea must be dismissed via DismissIdea (cancelled + audited as
	// work_item.dismissed), not soft-deleted through the generic path.
	if workitem.IsIdeaStatus(current.Status) {
		return nil, workitem.ErrWorkItemIsIdea()
	}
	status := domain.WorkItemCancelled
	if _, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, params.ID, current.Version, db.UpdateWorkItemFields{
		Status: &status,
	}); err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"id": params.ID, "status": domain.WorkItemCancelled})
}

// toolArchiveWorkItem hides a terminal work item from every normal view, matching the
// ArchiveWorkItem RPC the UI uses.
func toolArchiveWorkItem(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ID == "" {
		return nil, fmt.Errorf("id is required")
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	// An idea is never terminal-archivable; route it through DismissIdea so
	// the dismissal is audited as work_item.dismissed rather than archived.
	if workitem.IsIdeaStatus(current.Status) {
		return nil, workitem.ErrWorkItemIsIdea()
	}
	if !domain.WorkItemIsTerminalArchivable(current.Status) {
		return nil, fmt.Errorf("work item must be in a terminal state (succeeded, failed, cancelled, or skipped) to be archived; finish or cancel it first")
	}
	children, err := db.ListDirectChildren(ctx, ttx.Tx, tenantID, current.ID)
	if err != nil {
		return nil, err
	}
	if len(children) > 0 {
		return nil, fmt.Errorf("cannot archive a work item that has %d child work item(s); archive the children first", len(children))
	}
	archived, err := db.ArchiveWorkItem(ctx, ttx.Tx, tenantID, current.ID, current.Version, current.Status)
	if err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return json.Marshal(archived)
}

// toolRestoreWorkItem returns an archived work item to the active views, back to the terminal
// status it was archived from, matching the RestoreWorkItem RPC the UI uses.
func toolRestoreWorkItem(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ID == "" {
		return nil, fmt.Errorf("id is required")
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	if current.Status != domain.WorkItemArchived {
		return nil, fmt.Errorf("work item is not archived; only archived work items can be restored")
	}
	fromStatus := domain.WorkItemCancelled
	if current.ArchivedFromStatus != nil && *current.ArchivedFromStatus != "" {
		fromStatus = *current.ArchivedFromStatus
	}
	restored, err := db.RestoreWorkItem(ctx, ttx.Tx, tenantID, current.ID, current.Version, fromStatus)
	if err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return json.Marshal(restored)
}

// toolScheduleWorkItem sets a work item's status to "scheduled" and optionally sets its
// scheduled_start_at.
func toolScheduleWorkItem(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ID            string `json:"id"`
		Status        string `json:"status"`
		ScheduledTime string `json:"scheduled_time"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ID == "" {
		return nil, fmt.Errorf("id is required")
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	// A workflow-less parent with children is a sequence — validate the subtree before scheduling it
	// (architecture-notes §3).
	if current.WorkflowID == nil || *current.WorkflowID == "" {
		if err := workitem.ValidateSequenceSchedule(ctx, ttx.Tx, tenantID, current); err != nil {
			return nil, err
		}
	}
	update := db.UpdateWorkItemFields{}
	status := params.Status
	if status == "" {
		status = "scheduled"
	}
	update.Status = &status
	// Scheduling contradicts "start immediately" — disable auto-start.
	autoStart := false
	update.AutoStartWorkflow = &autoStart
	if params.ScheduledTime != "" {
		t, parseErr := parseScheduledTime(params.ScheduledTime)
		if parseErr != nil {
			return nil, fmt.Errorf("parse scheduled_time: %w", parseErr)
		}
		update.ScheduledStartAt = &t
	}
	if _, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, params.ID, current.Version, update); err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"status":          "scheduled",
		"work_item_id":    params.ID,
		"work_item_title": current.Title,
		"scheduled_start": params.ScheduledTime,
	})
}

// toolReorderWorkItems renumbers sort_order for the siblings under a parent (empty = top level) to
// the given order, in one transaction.
func toolReorderWorkItems(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ProjectID string   `json:"project_id"`
		ParentID  string   `json:"parent_id"`
		ChildIDs  []string `json:"child_ids"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ProjectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	if len(params.ChildIDs) == 0 {
		return nil, fmt.Errorf("child_ids must not be empty")
	}
	seen := make(map[string]bool, len(params.ChildIDs))
	for _, id := range params.ChildIDs {
		if id == "" {
			return nil, fmt.Errorf("child_ids must not contain empty ids")
		}
		if seen[id] {
			return nil, fmt.Errorf("duplicate child id %q", id)
		}
		seen[id] = true
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	if params.ParentID != "" {
		parent, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ParentID)
		if err != nil {
			return nil, err
		}
		if parent.ProjectID != params.ProjectID {
			return nil, fmt.Errorf("parent_id work item is not in the specified project")
		}
	}
	siblings, err := db.ListSiblingsForReorder(ctx, ttx.Tx, tenantID, params.ProjectID, params.ParentID)
	if err != nil {
		return nil, err
	}
	if len(siblings) == 0 {
		return nil, fmt.Errorf("no siblings under the given parent")
	}
	byID := make(map[string]db.WorkItemRow, len(siblings))
	for _, sib := range siblings {
		byID[sib.ID] = sib
	}
	for _, id := range params.ChildIDs {
		if _, ok := byID[id]; !ok {
			return nil, fmt.Errorf("child %q is not a direct child of the given parent in this project", id)
		}
	}
	ordered := make([]db.WorkItemRow, 0, len(siblings))
	placed := make(map[string]bool, len(siblings))
	for _, id := range params.ChildIDs {
		ordered = append(ordered, byID[id])
		placed[id] = true
	}
	for _, sib := range siblings {
		if !placed[sib.ID] {
			ordered = append(ordered, sib)
		}
	}
	for i, sib := range ordered {
		order := float64(i + 1)
		if _, err := db.UpdateWorkItem(ctx, ttx.Tx, tenantID, sib.ID, sib.Version, db.UpdateWorkItemFields{
			SortOrder: &order,
		}); err != nil {
			return nil, err
		}
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	type reorderedItem struct {
		ID    string  `json:"id"`
		Title string  `json:"title"`
		Order float64 `json:"sort_order"`
	}
	out := make([]reorderedItem, 0, len(ordered))
	for i, sib := range ordered {
		out = append(out, reorderedItem{ID: sib.ID, Title: sib.Title, Order: float64(i + 1)})
	}
	return json.Marshal(map[string]any{"reordered": out, "parent_id": params.ParentID})
}

// toolControlSequence drives a sequence parent manually (start / resume / stop) — mirrors the
// ControlSequence RPC (AGENTS.md Ask-Orchicon-sync rule).
func toolControlSequence(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ID == "" {
		return nil, fmt.Errorf("id is required")
	}
	action := strings.ToLower(strings.TrimSpace(params.Action))
	if action == "" {
		return nil, fmt.Errorf("action is required: start, resume, or stop")
	}
	tenantID := tenant.FromContext(ctx)

	// Sequence-parent guard shared with the RPC: must have children and no
	// bound workflow run. Load inside a read tx to validate.
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	current, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		ttx.Rollback(ctx)
		return nil, err
	}
	if current.WorkflowRunID != "" {
		ttx.Rollback(ctx)
		return nil, fmt.Errorf("work item %q is bound to a workflow run — not a sequence parent", params.ID)
	}
	children, err := db.ListDirectChildren(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		ttx.Rollback(ctx)
		return nil, err
	}
	if len(children) == 0 {
		ttx.Rollback(ctx)
		return nil, fmt.Errorf("work item %q has no children — only sequence parents (work items with children) can be started/resumed/stopped", params.ID)
	}

	var outcome string
	switch action {
	case "start":
		if workitem.IsActiveRunStatus(current.Status) {
			ttx.Rollback(ctx)
			return nil, fmt.Errorf("cannot START a sequence that is already running — STOP it first")
		}
		if err := workitem.ValidateSequenceSchedule(ctx, ttx.Tx, tenantID, current); err != nil {
			ttx.Rollback(ctx)
			return nil, err
		}
		if err := ttx.Commit(ctx); err != nil {
			return nil, err
		}
		if err := scheduler.StartSequence(ctx, pool, toolLogger, tenantID, params.ID,
			func(ctx context.Context, tenantID, workflowID, projectID, workItemID string) error {
				return workflow.StartWorkflowDirect(ctx, pool, toolLogger, tenantID, workflowID, projectID, workItemID)
			}); err != nil {
			return nil, err
		}
		outcome = "started"
	case "resume":
		if current.Status != domain.WorkItemFailed && current.Status != domain.WorkItemPending {
			ttx.Rollback(ctx)
			return nil, fmt.Errorf("cannot RESUME a sequence that is not halted (failed) or parked (pending)")
		}
		if err := workitem.ValidateSequenceSchedule(ctx, ttx.Tx, tenantID, current); err != nil {
			ttx.Rollback(ctx)
			return nil, err
		}
		if err := ttx.Commit(ctx); err != nil {
			return nil, err
		}
		if err := scheduler.ResumeSequence(ctx, pool, toolLogger, tenantID, params.ID,
			func(ctx context.Context, tenantID, workflowID, projectID, workItemID string) error {
				return workflow.StartWorkflowDirect(ctx, pool, toolLogger, tenantID, workflowID, projectID, workItemID)
			}); err != nil {
			return nil, err
		}
		outcome = "resumed"
	case "stop":
		if current.Status != domain.WorkItemRunning && current.Status != domain.WorkItemFailed {
			ttx.Rollback(ctx)
			return nil, fmt.Errorf("cannot STOP a sequence that is not running or failed")
		}
		if err := ttx.Commit(ctx); err != nil {
			return nil, err
		}
		if err := scheduler.StopSequence(ctx, pool, toolLogger, tenantID, params.ID); err != nil {
			return nil, err
		}
		outcome = "stopped"
	default:
		ttx.Rollback(ctx)
		return nil, fmt.Errorf("action must be one of start, resume, stop")
	}

	// Re-read the parent after the action for server-confirmed state.
	ttx2, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx2.Rollback(ctx)
	updated, err := db.GetWorkItem(ctx, ttx2.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"action":          outcome,
		"work_item_id":    updated.ID,
		"work_item_title": updated.Title,
		"status":          updated.Status,
	})
}

func parseScheduledTime(s string) (time.Time, error) {
	// Try ISO 8601 first.
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	// Normalize word numbers: "five minutes" → "5 minutes".
	normalized := replaceWordNumbers(s)
	// Try "N [minutes|min|m|hours|hour|h] from now".
	re := regexp.MustCompile(`(?i)(\d+)\s*(minute|min|m|hour|hr|h)\s*(?:from\s*now)?`)
	matches := re.FindStringSubmatch(normalized)
	if len(matches) >= 3 {
		n, _ := strconv.Atoi(matches[1])
		unit := strings.ToLower(matches[2])
		var dur time.Duration
		switch unit {
		case "minute", "min", "m":
			dur = time.Duration(n) * time.Minute
		case "hour", "hr", "h":
			dur = time.Duration(n) * time.Hour
		default:
			return time.Time{}, fmt.Errorf("unknown time unit: %q", unit)
		}
		return time.Now().UTC().Add(dur), nil
	}
	return time.Time{}, fmt.Errorf("unrecognized time format: %q (use ISO 8601 or 'N minutes from now')", s)
}

// wordNumberMap maps spelled-out numbers to digits for the schedule tool's
// "N minutes from now" parsing ("five minutes" → "5 minutes").
var wordNumberMap = map[string]string{
	"zero": "0", "one": "1", "two": "2", "three": "3", "four": "4",
	"five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9",
	"ten": "10", "eleven": "11", "twelve": "12",
}

func wordNumberPattern() string {
	words := make([]string, 0, len(wordNumberMap))
	for w := range wordNumberMap {
		words = append(words, w)
	}
	sort.Strings(words)
	return strings.Join(words, "|")
}

func replaceWordNumbers(s string) string {
	// Replace word numbers that precede a time unit, e.g. "five minutes" → "5 minutes".
	re := regexp.MustCompile(`(?i)(` + wordNumberPattern() + `)\s*(minutes?|min|m|hours?|hr|h)`)
	return re.ReplaceAllStringFunc(s, func(match string) string {
		parts := re.FindStringSubmatch(match)
		if len(parts) >= 3 {
			if digit, ok := wordNumberMap[strings.ToLower(parts[1])]; ok {
				return digit + " " + parts[2]
			}
		}
		return match
	})
}

// copyAttachmentsByReference copies chat message attachments (by blob_ref share) onto a work item.
func copyChatAttachmentsToWorkItem(ctx context.Context, pool *db.Pool, args []byte) ([]byte, error) {
	return nil, nil
}

func copyAttachmentsByReference(ctx context.Context, pool *db.Pool, tenantID, workItemID, projectID string, blobRefs []string, names []string, mimeTypes []string) error {
	if len(blobRefs) == 0 {
		return nil
	}
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	for i, ref := range blobRefs {
		name := "attachment"
		if i < len(names) {
			name = names[i]
		}
		mime := "application/octet-stream"
		if i < len(mimeTypes) {
			mime = mimeTypes[i]
		}
		row := db.WorkItemAttachmentRow{ID: db.NewID(), TenantID: tenantID, WorkItemID: workItemID, ProjectID: projectID, Name: name, MimeType: mime, SizeBytes: 0, BlobRef: ref}
		if _, err := db.CreateWorkItemAttachment(ctx, ttx.Tx, row); err != nil {
			return err
		}
	}
	return ttx.Commit(ctx)
}

// toolHardDeleteWorkItem permanently removes a work item, matching the
// HardDeleteWorkItem RPC (internal/workitem/service.go:1412).
//
// THE OPERATOR'S REASON FOR IT: "We can create a flag. That is fine, but I think the work item should be hard
// deleted once the work is complete. I don't want a ton of invisible records out there. I think currently
// there is no MCP tool to do this only cancelling (soft delete) so we will need to add that."
//
// They were exactly right: the RPC, the cascade and the audit already existed, and the MCP surface offered
// only `delete_work_item`, which is a SOFT delete (status → cancelled). An agent asked to clean up its own
// ephemeral work therefore could not do it, and the rows piled up invisibly — the outcome the operator was
// trying to avoid.
//
// TWO GUARDS, and the first is stricter than the RPC on purpose:
//
//	AN IDEA IS NEVER HARD-DELETED. It is dismissed instead, because destroying an idea takes its provenance
//	with it and provenance is the entire record of where an idea came from. The RPC refuses this too.
//
//	AN ITEM WITH CHILDREN IS REFUSED. `work_items.parent_id` has NO foreign key (the hierarchy is enforced in
//	the service layer), so deleting a parent does not fail — it ORPHANS its children, leaving rows that point
//	at a parent which no longer exists. A silent corruption of the hierarchy is worse than a refused delete,
//	so this refuses and says what to do. The RPC does not check, and the asymmetry is deliberate: the raw RPC
//	is a capability, while this is an agent's interface to a destructive, irreversible act, and the agent has
//	no way to see the children it would orphan.
func toolHardDeleteWorkItem(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}
	if params.ID == "" {
		return nil, fmt.Errorf("id is required")
	}
	tenantID := tenant.FromContext(ctx)
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, params.ID)
	if err != nil {
		return nil, err
	}
	if workitem.IsIdeaStatus(current.Status) {
		return nil, workitem.ErrWorkItemIsIdea()
	}
	children, err := db.ListDirectChildren(ctx, ttx.Tx, tenantID, current.ID)
	if err != nil {
		return nil, err
	}
	if len(children) > 0 {
		return nil, fmt.Errorf("cannot permanently delete a work item that has %d child work item(s); "+
			"delete the children first — parent_id has no foreign key, so removing this row would leave them "+
			"pointing at a parent that no longer exists", len(children))
	}
	// THE AUDIT IS RECORDED FOR A DELETE, unlike the other MCP tools, which do not audit at all.
	before := audit.Snapshot(map[string]any{
		"id":         current.ID,
		"title":      current.Title,
		"kind":       current.Kind,
		"status":     current.Status,
		"project_id": current.ProjectID,
	})
	if err := db.HardDeleteWorkItem(ctx, ttx.Tx, tenantID, current.ID); err != nil {
		return nil, err
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "work_item.hard_deleted", "work_item", current.ID, before, nil); err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"id": current.ID, "hard_deleted": true})
}
