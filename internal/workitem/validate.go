// Package workitem implements the WorkItemService Connect handler (docs/07_API_Specification.md
// §3.2, docs/02_Domain_Model.md §2.2).
package workitem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"github.com/jackc/pgx/v5"
)

// Input size bounds (AGENTS.md security standards).
const (
	maxTitleLen     = 500
	maxDescLen      = 1 << 20 // 1 MiB — descriptions can be large
	maxBudgetsLen   = 1 << 20
	maxWorkerRefLen = 1 << 14
	maxProjectIDLen = 200
)

// kindOrder maps a kind to its depth in the hierarchy (1-4). Used to
// enforce max 4 levels (docs/02 §2.2).
var kindOrder = map[string]int{
	domain.WorkItemKindEpic:    1,
	domain.WorkItemKindFeature: 2,
	domain.WorkItemKindTask:    3,
	domain.WorkItemKindSubtask: 4,
}

// validateTopLevelKind rejects a top-level (parentless) work item that is
// not an epic — the hierarchy invariant that only epics are top-level.
func validateTopLevelKind(kind string) error {
	if kind != domain.WorkItemKindEpic {
		return fmt.Errorf("a %s must have a parent; only epics can be top-level", kind)
	}
	return nil
}

// validateKindDepth rejects a parent whose depth is not strictly smaller than the child's (a child
// must be *deeper* than its parent).
func validateKindDepth(childKind, parentKind string) error {
	parentDepth := kindOrder[parentKind]
	childDepth := kindOrder[childKind]
	if childDepth <= parentDepth {
		return fmt.Errorf("a %s must be deeper than its parent (parent is %s)", childKind, parentKind)
	}
	return nil
}

// ValidateParent enforces the work-item hierarchy rules for a parent
// assignment. It is shared by the Create/Update Connect handlers and the
// Ask Orchicon create/update_work_item tools so the paths cannot drift
// (AGENTS.md). parentID "" means "no parent" (top-level), which is valid
// for epics — and for the two kinds of record exempted below. The parent is
// loaded inside the tenant transaction, so a cross-tenant parent is a
// NotFound, not a leak. The parent must belong to the given (effective)
// project.
//
// The trailing optional booleans are the TOP-LEVEL EXEMPTIONS. A caller that
// knows its item is one of the two record kinds which legitimately sit at the
// top of NO tree passes the matching flag and the "only epics are top-level"
// rule is skipped for it. They are positional, in this order:
//
//	0 — recurring: a flat-recurring item is a top-level task. Its flat shape
//	    (kind=task, no parent) is enforced separately by
//	    ValidateRecurringFlatness (D1).
//	1 — ephemeral: a machine-managed transient (Quick Work). Its top-level
//	    ONLY shape (never a child) is enforced separately at the tool
//	    boundary by askorchicon.validateEphemeralPlacement.
//
// Neither flag relaxes anything else: the parentless case is the ONLY case
// they touch, and an item WITH a parent takes the ordinary depth check
// unchanged.
//
// Errors: db.ErrNotFound when the parent id does not exist in the tenant;
// any other error is a plain hierarchy violation (CodeInvalidArgument).
func ValidateParent(ctx context.Context, tx pgx.Tx, tenantID, parentID, childKind, projectID string, topLevelExemptions ...bool) error {
	if parentID == "" {
		// Flat-recurring items are top-level tasks (kind=task, no parent).
		if len(topLevelExemptions) > 0 && topLevelExemptions[0] {
			return nil
		}
		// Without the exemption the two rules collide: ephemeral items are top-level ONLY (a child would be
		// invisible in the list yet rendered inside its real parent's tree.
		if len(topLevelExemptions) > 1 && topLevelExemptions[1] {
			return nil
		}
		return validateTopLevelKind(childKind)
	}
	parent, err := db.GetWorkItem(ctx, tx, tenantID, parentID)
	if err != nil {
		return err
	}
	if parent.ProjectID != projectID {
		return errors.New("parent must be in the same project")
	}
	return validateKindDepth(childKind, parent.Kind)
}

// ValidateTitle trims and bounds-checks a work item title.
func ValidateTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", errors.New("title must not be empty")
	}
	if utf8.RuneCountInString(title) > maxTitleLen {
		return "", fmt.Errorf("title must be at most %d characters", maxTitleLen)
	}
	return title, nil
}

// ValidateDescription trims and bounds-checks a description (empty ok).
func ValidateDescription(s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxDescLen {
		return "", fmt.Errorf("description must be at most %d characters", maxDescLen)
	}
	return s, nil
}

// ValidateAcceptanceCriteria trims and bounds-checks (empty ok).
func ValidateAcceptanceCriteria(s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxDescLen {
		return "", fmt.Errorf("acceptance_criteria must be at most %d characters", maxDescLen)
	}
	return s, nil
}

// ValidateAcceptanceReview trims and bounds-checks the acceptance review field (empty ok — a work
// item without a completed run has no review).
func ValidateAcceptanceReview(s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxDescLen {
		return "", fmt.Errorf("acceptance_review must be at most %d characters", maxDescLen)
	}
	return s, nil
}

// validateKind returns the domain kind string for a proto enum value,
// or an error if unspecified.
func validateKind(kind apiv1.WorkItemKind) (string, error) {
	switch kind {
	case apiv1.WorkItemKind_WORK_ITEM_KIND_EPIC:
		return domain.WorkItemKindEpic, nil
	case apiv1.WorkItemKind_WORK_ITEM_KIND_FEATURE:
		return domain.WorkItemKindFeature, nil
	case apiv1.WorkItemKind_WORK_ITEM_KIND_TASK:
		return domain.WorkItemKindTask, nil
	case apiv1.WorkItemKind_WORK_ITEM_KIND_SUBTASK:
		return domain.WorkItemKindSubtask, nil
	default:
		return "", errors.New("kind must be one of EPIC, FEATURE, TASK, SUBTASK")
	}
}

// validateStatus returns the domain status string for a proto enum value.
func validateStatus(status apiv1.WorkItemStatus) string {
	switch status {
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_PENDING:
		return domain.WorkItemPending
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_READY:
		return domain.WorkItemReady
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_ASSIGNED:
		return domain.WorkItemAssigned
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_RUNNING:
		return domain.WorkItemRunning
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_CHECKPOINTING:
		return domain.WorkItemCheckpointing
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_SUCCEEDED:
		return domain.WorkItemSucceeded
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_FAILED:
		return domain.WorkItemFailed
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_CANCELLED:
		return domain.WorkItemCancelled
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_RECOVERING:
		return domain.WorkItemRecovering
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_SCHEDULED:
		return domain.WorkItemScheduled
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_RECURRING:
		return domain.WorkItemRecurring
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_BLOCKED:
		return domain.WorkItemBlocked
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_SKIPPED:
		return domain.WorkItemSkipped
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_ARCHIVED:
		return domain.WorkItemArchived
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_IDEA:
		return domain.WorkItemIdea
	case apiv1.WorkItemStatus_WORK_ITEM_STATUS_PAUSED:
		return domain.WorkItemPaused
	default:
		return domain.WorkItemPending
	}
}

// ValidateStatus normalizes a domain status string (lowercased, trimmed) against the canonical work
// item statuses.
func ValidateStatus(status string) (string, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	switch status {
	case domain.WorkItemPending, domain.WorkItemScheduled, domain.WorkItemReady,
		domain.WorkItemAssigned, domain.WorkItemRunning, domain.WorkItemCheckpointing,
		domain.WorkItemSucceeded, domain.WorkItemFailed, domain.WorkItemCancelled,
		domain.WorkItemRecovering, domain.WorkItemRecurring, domain.WorkItemSkipped,
		// paused and archived are operator-initiated, so they are settable. blocked/idea are
		// system-managed and stay rejected — widening this to them was a mistake.
		domain.WorkItemPaused, domain.WorkItemArchived:
		return status, nil
	default:
		return "", fmt.Errorf("status must be one of pending, scheduled, ready, assigned, running, checkpointing, succeeded, failed, cancelled, recovering, recurring, skipped, paused, archived")
	}
}

// IsActiveRunStatus reports whether a work item is currently bound to an in-flight workflow run
// (running / checkpointing / recovering).
func IsActiveRunStatus(status string) bool {
	switch status {
	// NOTE: paused is deliberately ABSENT. A paused item is parked and resumable; counting it as
	// active is what locked every gesture out of the work item during the two checkpointing
	// deadlocks, and the same mistake here would be worse because it would be intentional.
	case domain.WorkItemRunning, domain.WorkItemCheckpointing, domain.WorkItemRecovering:
		return true
	default:
		return false
	}
}

// runStatusBlocksRestart reports whether the workflow RUN bound to a leaf work item still owns it,
// so a RESTART must be refused. Only a LIVE run (pending/running/paused) blocks; a terminal run
// (completed/failed/aborted) has released the item. AbortWorkflow leaves
// work_items.workflow_run_id pointing at the aborted run, so checking the ID alone made abort a
// one-way door for RESTART. Note this is a WORKFLOW RUN status, not a work-item status — do not
// confuse it with IsActiveRunStatus.
func runStatusBlocksRestart(status string) bool {
	switch status {
	// Paused blocks because a paused run is RESUMEd in place; firing a second run would
	// orphan it.
	case domain.WorkflowRunPending, domain.WorkflowRunRunning, domain.WorkflowRunPaused:
		return true
	default:
		return false
	}
}

// IsIdeaStatus reports whether a work item status is the system-managed idea state (feature
// 4.1/5.1).
func IsIdeaStatus(status string) bool {
	return status == domain.WorkItemIdea
}

// ErrWorkItemIsIdea is the shared guidance returned when a generic mutation path (UpdateWorkItem /
// DeleteWorkItem / HardDeleteWorkItem / ArchiveWorkItem.
func ErrWorkItemIsIdea() error {
	return errors.New("idea is a system-managed status scoped to the Idea Cloud; act on an idea only via PromoteIdea (approve) or DismissIdea (discard)")
}

// IsStartableForAutoStart reports whether UPDATE-path auto-start may fire for a work item in this
// status.
func IsStartableForAutoStart(status string) bool {
	switch status {
	case domain.WorkItemPending, domain.WorkItemScheduled,
		domain.WorkItemReady, domain.WorkItemAssigned:
		return true
	default:
		return false
	}
}

// runnableWorkflowStatuses are the statuses in which a work item is expected to execute.
var runnableWorkflowStatuses = map[string]bool{
	domain.WorkItemReady:     true,
	domain.WorkItemAssigned:  true,
	domain.WorkItemScheduled: true,
	domain.WorkItemRunning:   true,
}

// IsRunnableStatus reports whether status is a pre-run/run status (ready, assigned, scheduled,
// running) — the statuses ValidateWorkflowFirstTransition gates on a workflow binding.
func IsRunnableStatus(status string) bool { return runnableWorkflowStatuses[status] }

// ValidateWorkflowFirstTransition enforces workflow-first execution: an item may not enter a
// runnable status (ready / assigned / scheduled / running) without a workflow binding.
func ValidateWorkflowFirstTransition(title, newStatus string, workflowID *string, hasChildren bool) error {
	if !runnableWorkflowStatuses[newStatus] {
		return nil
	}
	if hasChildren {
		return nil
	}
	if workflowID != nil && *workflowID != "" {
		return nil
	}
	return fmt.Errorf("Cannot move %q to %q: no workflow is set, so there is nothing to run. Bind a workflow first.", title, newStatus)
}

// AutoStartDeclinedWarning returns the user-facing explanation carried by
// UpdateWorkItemResponse.warning and the Ask Orchicon update tool result when an EXPLICIT.
func AutoStartDeclinedWarning(status string) string {
	return fmt.Sprintf("Auto-start was NOT applied: this item's status is %q. "+
		"Start-immediately-on-save requires the item to be pending, scheduled, ready, or assigned. "+
		"Your changes were saved.", status)
}

// validateDependencyType returns the domain type for a proto enum.
func validateDependencyType(t apiv1.DependencyType) (string, error) {
	switch t {
	case apiv1.DependencyType_DEPENDENCY_TYPE_BLOCKS:
		return domain.DependencyBlocks, nil
	case apiv1.DependencyType_DEPENDENCY_TYPE_DEPENDS_ON:
		return domain.DependencyDependsOn, nil
	case apiv1.DependencyType_DEPENDENCY_TYPE_RELATES_TO:
		return domain.DependencyRelatesTo, nil
	default:
		return "", errors.New("type must be one of BLOCKS, DEPENDS_ON, RELATES_TO")
	}
}

// ValidateBudgets validates a JSON-encoded budgets field (empty → "{}").
func ValidateBudgets(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return []byte("{}"), nil
	}
	if len(s) > maxBudgetsLen {
		return nil, fmt.Errorf("budgets must be at most %d bytes", maxBudgetsLen)
	}
	if !json.Valid([]byte(s)) {
		return nil, errors.New("budgets must be valid JSON")
	}
	return []byte(s), nil
}

// ValidateWorkerRef validates a JSON-encoded worker ref (worker_id + version).
func ValidateWorkerRef(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil // nil = unassign
	}
	if len(s) > maxWorkerRefLen {
		return nil, fmt.Errorf("worker_ref must be at most %d bytes", maxWorkerRefLen)
	}
	if !json.Valid([]byte(s)) {
		return nil, errors.New("worker_ref must be valid JSON")
	}
	return []byte(s), nil
}

// requireTenant resolves the tenant id from the context (mirrors
// internal/project/validate.go).
func requireTenant(ctx context.Context) (string, error) {
	id := tenant.FromContext(ctx)
	if id == "" {
		return "", errors.New("no tenant in context")
	}
	return id, nil
}

// ValidateSequenceSubtree performs the schedule-time / run-instant validation for a parent work
// item with children (architecture-notes/ sequential-multi-workflow-runs.md §3).
func ValidateSequenceSubtree(ctx context.Context, tx pgx.Tx, tenantID string, parent db.WorkItemRow) (noWorkflow, badWorkflow []string, err error) {
	var walk func(id string) error
	walk = func(id string) error {
		children, err := db.ListDirectChildren(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}
		for _, c := range children {
			grandchildren, err := db.ListDirectChildren(ctx, tx, tenantID, c.ID)
			if err != nil {
				return err
			}
			if len(grandchildren) == 0 {
				// Leaf — must execute → must have a runnable workflow.
				if c.WorkflowID == nil || *c.WorkflowID == "" {
					noWorkflow = append(noWorkflow, c.Title)
				} else {
					wf, werr := db.GetWorkflow(ctx, tx, tenantID, *c.WorkflowID)
					if werr != nil || (wf.Status != domain.WorkflowPublished && wf.Status != domain.WorkflowDeprecated) {
						badWorkflow = append(badWorkflow, c.Title)
					} else if !workflowHasSteps(ctx, tx, tenantID, wf) {
						badWorkflow = append(badWorkflow, c.Title)
					}
				}
			} else if err := walk(c.ID); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(parent.ID); err != nil {
		return nil, nil, err
	}
	return noWorkflow, badWorkflow, nil
}

// BuildSequenceValidationError composes the schedule-time rejection message
// for a sequence parent. For the "no workflow set" case it matches the
// design contract exactly:
//
//	> Cannot schedule "Parent Title": 2 children have no workflow set — "Feature A", "Task C". Bind workflows or remove them from the sequence.
func BuildSequenceValidationError(parentTitle string, noWorkflow, badWorkflow []string) error {
	var parts []string
	if len(noWorkflow) > 0 {
		noun, verb := "child", "has"
		if len(noWorkflow) != 1 {
			noun, verb = "children", "have"
		}
		parts = append(parts, fmt.Sprintf("%d %s %s no workflow set — %s", len(noWorkflow), noun, verb, quoteTitles(noWorkflow)))
	}
	if len(badWorkflow) > 0 {
		noun, verb := "child", "has"
		if len(badWorkflow) != 1 {
			noun, verb = "children", "have"
		}
		parts = append(parts, fmt.Sprintf("%d %s %s a workflow that is not runnable — %s", len(badWorkflow), noun, verb, quoteTitles(badWorkflow)))
	}
	msg := fmt.Sprintf("Cannot schedule %q: %s.", parentTitle, strings.Join(parts, "; "))
	if len(noWorkflow) > 0 || len(badWorkflow) > 0 {
		msg += " Bind workflows or remove them from the sequence."
	}
	return errors.New(msg)
}

// quoteTitles renders a list of offending child titles as "A", "B".
func quoteTitles(titles []string) string {
	quoted := make([]string, 0, len(titles))
	for _, t := range titles {
		quoted = append(quoted, fmt.Sprintf("%q", t))
	}
	return strings.Join(quoted, ", ")
}

// workflowHasSteps reports whether the workflow's current version carries at least one step.
func workflowHasSteps(ctx context.Context, tx pgx.Tx, tenantID string, wf db.WorkflowRow) bool {
	version, err := db.GetWorkflowVersion(ctx, tx, tenantID, wf.ID, wf.CurrentVersion)
	if err != nil {
		return false
	}
	var steps []json.RawMessage
	if len(version.Steps) > 0 {
		if err := json.Unmarshal(version.Steps, &steps); err != nil {
			return false
		}
	}
	return len(steps) > 0
}

// validFrequencies is the set of allowed recurring schedule frequencies.
var validFrequencies = map[string]bool{
	"minute":  true,
	"hourly":  true,
	"daily":   true,
	"weekly":  true,
	"monthly": true,
}

// validDays is the set of allowed day names for weekly schedules.
var validDays = map[string]bool{
	"Mon": true, "Tue": true, "Wed": true, "Thu": true,
	"Fri": true, "Sat": true, "Sun": true,
}

// recurringScheduleJSON is the JSON shape stored in the recurring_schedule
// JSONB column. It mirrors the proto RecurringSchedule for DB round-tripping.
type recurringScheduleJSON struct {
	Frequency   string   `json:"frequency"`
	Interval    int      `json:"interval"`
	Days        []string `json:"days"`
	StartDate   string   `json:"start_date"`
	StartTime   string   `json:"start_time"`
	OutputsMode string   `json:"outputs_mode"`
	WindowStart string   `json:"window_start,omitempty"`
	WindowEnd   string   `json:"window_end,omitempty"`
	// Timezone is the IANA zone the wall-clock fields above are expressed in.
	Timezone string `json:"timezone,omitempty"`
}

// IsRecurringScheduleEmpty reports whether a non-nil RecurringSchedule has all
// zero-value fields, which the API contract treats as "clear the schedule".
func IsRecurringScheduleEmpty(msg *apiv1.RecurringSchedule) bool {
	if msg == nil {
		return false
	}
	return strings.TrimSpace(msg.Frequency) == "" &&
		msg.Interval == 0 &&
		len(msg.Days) == 0 &&
		strings.TrimSpace(msg.StartDate) == "" &&
		strings.TrimSpace(msg.StartTime) == "" &&
		strings.TrimSpace(msg.WindowStart) == "" &&
		strings.TrimSpace(msg.WindowEnd) == ""
}

// ValidateRecurringSchedule validates a proto RecurringSchedule message and returns its JSONB
// representation.
func ValidateRecurringSchedule(msg *apiv1.RecurringSchedule) ([]byte, error) {
	if msg == nil {
		return nil, nil
	}
	freq := strings.ToLower(strings.TrimSpace(msg.Frequency))
	if !validFrequencies[freq] {
		return nil, fmt.Errorf("recurring_schedule.frequency must be one of minute, hourly, daily, weekly, monthly; got %q", msg.Frequency)
	}
	if msg.Interval < 1 {
		return nil, fmt.Errorf("recurring_schedule.interval must be >= 1; got %d", msg.Interval)
	}
	days := make([]string, 0, len(msg.Days))
	for _, d := range msg.Days {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if !validDays[d] {
			return nil, fmt.Errorf("recurring_schedule.days contains invalid day %q; must be one of Mon, Tue, Wed, Thu, Fri, Sat, Sun", d)
		}
		days = append(days, d)
	}
	startDate := strings.TrimSpace(msg.StartDate)
	if startDate == "" {
		return nil, errors.New("recurring_schedule.start_date must not be empty")
	}
	if _, err := time.Parse("2006-01-02", startDate); err != nil {
		return nil, fmt.Errorf("recurring_schedule.start_date must be YYYY-MM-DD; got %q", startDate)
	}
	startTime := strings.TrimSpace(msg.StartTime)
	if startTime == "" {
		return nil, errors.New("recurring_schedule.start_time must not be empty")
	}
	if _, err := time.Parse("15:04", startTime); err != nil {
		return nil, fmt.Errorf("recurring_schedule.start_time must be HH:MM; got %q", startTime)
	}
	windowStart := strings.TrimSpace(msg.WindowStart)
	windowEnd := strings.TrimSpace(msg.WindowEnd)
	if (windowStart == "") != (windowEnd == "") {
		return nil, errors.New("recurring_schedule.window_start and window_end must be set together")
	}
	if windowStart != "" && windowEnd != "" {
		ws, err := time.Parse("15:04", windowStart)
		if err != nil {
			return nil, fmt.Errorf("recurring_schedule.window_start must be HH:MM; got %q", windowStart)
		}
		we, err := time.Parse("15:04", windowEnd)
		if err != nil {
			return nil, fmt.Errorf("recurring_schedule.window_end must be HH:MM; got %q", windowEnd)
		}
		windowStartMin := ws.Hour()*60 + ws.Minute()
		windowEndMin := we.Hour()*60 + we.Minute()
		if windowEndMin <= windowStartMin {
			return nil, errors.New("recurring_schedule.window_end must be after window_start (wrapping midnight is not supported in v1)")
		}
		// For daily/weekly/monthly the anchor time must lie inside the window.
		if freq == "daily" || freq == "weekly" || freq == "monthly" {
			st, _ := time.Parse("15:04", startTime)
			m := st.Hour()*60 + st.Minute()
			if m < windowStartMin || m >= windowEndMin {
				return nil, errors.New("recurring_schedule.start_time must lie inside the window")
			}
		}
	}
	// THE ZONE IS VALIDATED HERE, at the boundary, for the same reason every other field is.
	timezone := strings.TrimSpace(msg.Timezone)
	if timezone != "" {
		if _, err := RecurringZone(timezone); err != nil {
			return nil, err
		}
	}
	schedule := recurringScheduleJSON{
		Frequency:   freq,
		Interval:    int(msg.Interval),
		Days:        days,
		StartDate:   startDate,
		StartTime:   startTime,
		OutputsMode: domain.NormalizeRecurringOutputsMode(msg.OutputsMode),
		WindowStart: windowStart,
		WindowEnd:   windowEnd,
		Timezone:    timezone,
	}
	b, err := json.Marshal(schedule)
	if err != nil {
		return nil, fmt.Errorf("recurring_schedule: marshal: %w", err)
	}
	return b, nil
}

// ValidateRecurringFlatness enforces the flat-recurring invariant (D1): a recurring item is a flat
// top-level task with no parent and no hierarchy participation.
func ValidateRecurringFlatness(recurring bool, kind, parentID string) error {
	if !recurring {
		return nil
	}
	if kind != domain.WorkItemKindTask {
		return fmt.Errorf("a recurring work item must be flat (kind=task); got kind %q", kind)
	}
	if parentID != "" {
		return errors.New("a recurring work item must be flat and cannot have a parent")
	}
	return nil
}

// ValidateRecurringWorkflowBinding enforces D7: a schedulable recurring LEAF must be bound to a
// workflow to be schedulable (the recurring fire has nothing to start for a workflow-less leaf).
func ValidateRecurringWorkflowBinding(recurring, hasChildren bool, workflowID string) error {
	if recurring && !hasChildren && workflowID == "" {
		return errors.New("a recurring work item must be bound to a workflow to be schedulable; bind a workflow to this item")
	}
	return nil
}

// parseWindow parses the optional daily window from a schedule.
func parseWindow(schedule *apiv1.RecurringSchedule) (bool, int, int) {
	ws := strings.TrimSpace(schedule.WindowStart)
	we := strings.TrimSpace(schedule.WindowEnd)
	if ws == "" && we == "" {
		return false, 0, 0
	}
	if ws == "" || we == "" {
		return false, 0, 0
	}
	tStart, err := time.Parse("15:04", ws)
	if err != nil {
		return false, 0, 0
	}
	tEnd, err := time.Parse("15:04", we)
	if err != nil {
		return false, 0, 0
	}
	sm := tStart.Hour()*60 + tStart.Minute()
	em := tEnd.Hour()*60 + tEnd.Minute()
	if em <= sm {
		return false, 0, 0
	}
	return true, sm, em
}

func isInWindow(t time.Time, startMin, endMin int) bool {
	m := t.Hour()*60 + t.Minute()
	return m >= startMin && m < endMin
}

func nextWindowStart(t time.Time, startMin int) time.Time {
	m := t.Hour()*60 + t.Minute()
	// THE INSTANT'S OWN LOCATION, not time.UTC.
	if m < startMin {
		// Later today at window start.
		h, mm := startMin/60, startMin%60
		return time.Date(t.Year(), t.Month(), t.Day(), h, mm, 0, 0, t.Location())
	}
	// Next day at window start.
	h, mm := startMin/60, startMin%60
	next := t.AddDate(0, 0, 1)
	return time.Date(next.Year(), next.Month(), next.Day(), h, mm, 0, 0, t.Location())
}

// alignToGrid returns the smallest grid-aligned time >= target for the given anchor cadence.
func alignToGrid(target, anchor time.Time, freq string, interval int) time.Time {
	switch freq {
	case "minute":
		step := time.Duration(interval) * time.Minute
		diff := target.Sub(anchor)
		if diff <= 0 {
			return anchor
		}
		remainder := diff % step
		if remainder == 0 {
			return target
		}
		return target.Add(step - remainder)
	case "hourly":
		step := time.Duration(interval) * time.Hour
		diff := target.Sub(anchor)
		if diff <= 0 {
			return anchor
		}
		remainder := diff % step
		if remainder == 0 {
			return target
		}
		return target.Add(step - remainder)
	default:
		// daily/weekly/monthly: walk from anchor by steps until >= target.
		// Cap at 1000 to avoid infinite loops.
		candidate := anchor
		for i := 0; i < 1000; i++ {
			if !candidate.Before(target) {
				return candidate
			}
			candidate = advanceTime(candidate, freq, interval)
		}
		return target
	}
}

// RecurringZone resolves a schedule's timezone to a location, and is the ONE definition of what a
// valid zone is — shared by the write-side validation and the fire path so the two cannot disagree.
func RecurringZone(name string) (*time.Location, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return time.UTC, nil
	}
	if name == "Local" {
		return nil, errors.New("recurring_schedule.timezone must be an IANA zone name (e.g. America/Chicago); " +
			"the pseudo-zone Local resolves to whichever machine reads it, so it would mean a different zone " +
			"on the server than on the client that set it")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("recurring_schedule.timezone is not a known IANA zone; got %q", name)
	}
	return loc, nil
}

// ComputeNextRunAt computes the first occurrence of a recurring schedule that is >= the given "now"
// time.
func ComputeNextRunAt(schedule *apiv1.RecurringSchedule, now time.Time) *time.Time {
	if schedule == nil {
		return nil
	}
	startDate := strings.TrimSpace(schedule.StartDate)
	startTime := strings.TrimSpace(schedule.StartTime)
	// THE ANCHOR IS BUILT IN THE SCHEDULE'S OWN ZONE.
	loc, err := RecurringZone(schedule.Timezone)
	if err != nil {
		loc = time.UTC
	}
	anchor, err := time.ParseInLocation("2006-01-02 15:04", startDate+" "+startTime, loc)
	if err != nil {
		return nil
	}
	freq := strings.ToLower(strings.TrimSpace(schedule.Frequency))
	interval := int(schedule.Interval)
	if interval < 1 {
		interval = 1
	}
	hasWindow, wsMin, weMin := parseWindow(schedule)

	// For weekly frequency, walk day-by-day so we hit every selected weekday within each cadence week.
	if freq == "weekly" {
		cadenceDays := 7 * interval
		anchorWeekday := int(anchor.Weekday())
		validOffsets := make(map[int]bool)
		if len(schedule.Days) == 0 {
			for i := 0; i < 7; i++ {
				validOffsets[i] = true
			}
		} else {
			for _, d := range schedule.Days {
				wd := weekdayOffset(d)
				offset := (wd - anchorWeekday + 7) % 7
				validOffsets[offset] = true
			}
		}
		candidate := anchor
		// daysSinceAnchor COUNTS CALENDAR-DAY STEPS, rather than dividing elapsed hours by 24.
		// WHOLE CADENCE CYCLES ARE SKIPPED FIRST for the same reason as the non-weekly path: the walk is
		// bounded, and a month-multiplied cadence still shifts the offsets by exactly one period.
		daysSinceAnchor := 0
		if anchor.Before(now) {
			if elapsed := int(now.Sub(anchor).Hours() / 24); elapsed >= cadenceDays {
				cycles := elapsed / cadenceDays
				candidate = anchor.AddDate(0, 0, cycles*cadenceDays)
				daysSinceAnchor = cycles * cadenceDays
			}
		}
		for i := 0; i < 1000; i++ {
			if !candidate.Before(now) {
				if validOffsets[daysSinceAnchor%cadenceDays] {
					if !hasWindow || isInWindow(candidate, wsMin, weMin) {
						return &candidate
					}
				}
			}
			candidate = candidate.AddDate(0, 0, 1)
			daysSinceAnchor++
		}
		return &anchor
	}

	// Non-weekly: fast-forward whole steps FIRST, then walk the remainder.
	//
	// THE WALK IS BOUNDED (1000 steps) as a runaway guard, and it used to start AT THE ANCHOR — so a
	// schedule whose anchor was far enough in the past exhausted the guard and returned the ANCHOR: a
	// next_run_at in the PAST. The item then fires, re-arms in the past, and hot-loops. Skipping whole
	// cadence steps arithmetically makes the distance irrelevant and leaves the walk only the last few
	// steps, where the window gating actually needs to look.
	candidate := fastForwardToNearNow(anchor, now, freq, interval)
	for i := 0; i < 1000; i++ {
		if candidate.Before(now) {
			candidate = advanceTime(candidate, freq, interval)
			continue
		}
		if hasWindow && !isInWindow(candidate, wsMin, weMin) {
			target := nextWindowStart(candidate, wsMin)
			candidate = alignToGrid(target, anchor, freq, interval)
			continue
		}
		return &candidate
	}
	return &anchor
}

// dayMatches reports whether the given time's weekday is in the allowed set.
func dayMatches(t time.Time, days []string) bool {
	weekday := t.Weekday().String()[:3] // "Mon", "Tue", etc.
	for _, d := range days {
		if d == weekday {
			return true
		}
	}
	return false
}

// weekdayOffset returns Go's native weekday number (0=Sun, 1=Mon, … 6=Sat) for a three-letter day
// name.
func weekdayOffset(day string) int {
	switch day {
	case "Sun":
		return 0
	case "Mon":
		return 1
	case "Tue":
		return 2
	case "Wed":
		return 3
	case "Thu":
		return 4
	case "Fri":
		return 5
	case "Sat":
		return 6
	default:
		return 0
	}
}

// advanceTime moves the candidate forward by one step of the given frequency.
// fastForwardToNearNow skips whole cadence steps from an anchor that is already in the past, returning the
// last occurrence at or before now (never after it) so the bounded walk that follows has only a few steps
// left. It never moves the candidate past `now`, which is what keeps the walk's first guard meaningful.
func fastForwardToNearNow(anchor, now time.Time, freq string, interval int) time.Time {
	if interval < 1 {
		interval = 1
	}
	if !anchor.Before(now) {
		return anchor
	}
	switch freq {
	case "minute", "hourly":
		step := time.Minute
		if freq == "hourly" {
			step = time.Hour
		}
		step *= time.Duration(interval)
		if steps := now.Sub(anchor) / step; steps > 0 {
			return anchor.Add(steps * step)
		}
	case "monthly":
		months := (now.Year()-anchor.Year())*12 + int(now.Month()) - int(anchor.Month())
		if steps := months / interval; steps > 0 {
			return anchor.AddDate(0, steps*interval, 0)
		}
	default: // daily, and anything the default advanceTime treats as day-stepping
		if days := int(now.Sub(anchor).Hours() / 24); days >= interval {
			return anchor.AddDate(0, 0, (days/interval)*interval)
		}
	}
	return anchor
}

func advanceTime(t time.Time, freq string, interval int) time.Time {
	switch freq {
	case "minute":
		return t.Add(time.Duration(interval) * time.Minute)
	case "hourly":
		return t.Add(time.Duration(interval) * time.Hour)
	case "daily":
		return t.AddDate(0, 0, interval)
	case "weekly":
		return t.AddDate(0, 0, 7*interval)
	case "monthly":
		return t.AddDate(0, interval, 0)
	default:
		return t.AddDate(0, 0, interval)
	}
}

// ValidateSecretIDs validates per-work-item secret selection: max 10, no empty, no duplicates.
func ValidateSecretIDs(ids []string) error {
	if len(ids) > 10 {
		return fmt.Errorf("too many secrets: max 10, got %d", len(ids))
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" {
			return fmt.Errorf("secret id must not be empty")
		}
		if seen[id] {
			return fmt.Errorf("duplicate secret id %q", id)
		}
		seen[id] = true
	}
	return nil
}

// MaxDisabledMCPServers caps a work item's MCP denylist.
const MaxDisabledMCPServers = 64

// ValidateDisabledMCPServers normalises a per-item MCP denylist: entries are trimmed, empty ones
// dropped, duplicates removed case-insensitively (first spelling kept). It does not check that a
// server exists (inline worker ids are not rows, and a stale entry must never fail dispatch).
func ValidateDisabledMCPServers(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, e := range in {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if len(e) > 200 {
			return nil, fmt.Errorf("disabled_mcp_servers entry too long: max 200 bytes")
		}
		k := strings.ToLower(e)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, e)
	}
	if len(out) > MaxDisabledMCPServers {
		return nil, fmt.Errorf("too many disabled_mcp_servers: max %d, got %d", MaxDisabledMCPServers, len(out))
	}
	return out, nil
}

// executionModeFromProto maps the wire enum onto the stored override: EXECUTION_MODE_UNSPECIFIED
// means "inherit from the project" and is therefore nil (the ONLY inherit representation.
func executionModeFromProto(m apiv1.ExecutionMode) *string {
	var v string
	switch m {
	case apiv1.ExecutionMode_EXECUTION_MODE_RUNTIME:
		v = db.ExecutionModeRuntime
	case apiv1.ExecutionMode_EXECUTION_MODE_LOCAL:
		v = db.ExecutionModeLocal
	default:
		return nil
	}
	return &v
}

// executionModeToProto maps a stored override back to the wire enum.
func executionModeToProto(m *string) (apiv1.ExecutionMode, bool) {
	if m == nil {
		return apiv1.ExecutionMode_EXECUTION_MODE_UNSPECIFIED, false
	}
	switch strings.TrimSpace(*m) {
	case db.ExecutionModeRuntime:
		return apiv1.ExecutionMode_EXECUTION_MODE_RUNTIME, true
	case db.ExecutionModeLocal:
		return apiv1.ExecutionMode_EXECUTION_MODE_LOCAL, true
	default:
		return apiv1.ExecutionMode_EXECUTION_MODE_UNSPECIFIED, false
	}
}

// ValidateExecutionMode normalizes and validates a caller-supplied execution mode string ("" =
// inherit, "runtime", "local").
func ValidateExecutionMode(v string) (string, error) {
	v = strings.TrimSpace(v)
	switch v {
	case "", db.ExecutionModeRuntime, db.ExecutionModeLocal:
		return v, nil
	default:
		return "", fmt.Errorf("execution_mode must be runtime or local")
	}
}

// executionModeEnumFor maps a RESOLVED mode string (never empty — see db.EffectiveExecutionMode)
// onto the wire enum for the read-only effective_execution_mode field.
func executionModeEnumFor(mode string) apiv1.ExecutionMode {
	if strings.TrimSpace(mode) == db.ExecutionModeLocal {
		return apiv1.ExecutionMode_EXECUTION_MODE_LOCAL
	}
	return apiv1.ExecutionMode_EXECUTION_MODE_RUNTIME
}
