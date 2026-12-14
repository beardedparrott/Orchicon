// enrich.go — fills the event's DB-derived fields (project, work item, title, duration, cost).
// Run events carry no project_id/work_item_id themselves (workflow_reconciler.go
// enqueueRunEvent/enqueueStepEvent), so the enricher resolves them from the run row — the plan's
// decision 3: no producer changes, one reader.
package notifier

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
)

// Enricher fills ev's DB-derived fields. *dbEnricher satisfies it; tests use a fake.
type Enricher interface {
	Enrich(ctx context.Context, ev *Event) error
}

type dbEnricher struct{ pool *db.Pool }

// NewDBEnricher builds the pool-backed enricher.
func NewDBEnricher(pool *db.Pool) *dbEnricher { return &dbEnricher{pool: pool} }

// Enrich resolves one event in a single tenant tx. A missing row is not an error: the event
// simply keeps the fields it has (classify / the fail-closed project check decide its fate).
func (e *dbEnricher) Enrich(ctx context.Context, ev *Event) error {
	switch ev.Type {
	case domain.WorkflowEventRunCompleted, domain.WorkflowEventRunFailed, domain.WorkflowEventStepApproval:
		return e.enrichRunEvent(ctx, ev)
	case domain.RecoveryEventEscalated:
		return e.enrichRecoveryEvent(ctx, ev)
	case "work_item.created":
		return e.enrichProjectName(ctx, ev) // title/status/project come from the payload
	default:
		return nil
	}
}

func (e *dbEnricher) enrichRunEvent(ctx context.Context, ev *Event) error {
	if ev.RunID == "" {
		return nil
	}
	ttx, err := e.pool.BeginTenantTx(ctx, ev.TenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	run, err := db.GetWorkflowRun(ctx, ttx.Tx, ev.TenantID, ev.RunID)
	if err != nil {
		if isNotFound(err) {
			return nil
		}
		return err
	}
	ev.ProjectID = firstNonEmpty(ev.ProjectID, run.ProjectID)
	ev.WorkflowID = firstNonEmpty(ev.WorkflowID, run.WorkflowID)
	if run.StartedAt != nil && run.EndedAt != nil {
		ev.Duration = run.EndedAt.Sub(*run.StartedAt)
	}
	ev.Status = run.Status
	if run.Status == domain.WorkflowRunFailed && strings.TrimSpace(run.ErrorMessage) != "" {
		ev.Summary = run.ErrorMessage
	}
	if cost, cerr := db.SumWorkflowRunCost(ctx, ttx.Tx, ev.TenantID, run.ID); cerr == nil && cost > 0 {
		ev.CostUSD = cost
	}
	if run.WorkItemID != "" {
		ev.WorkItemID = run.WorkItemID
		if wi, werr := db.GetWorkItem(ctx, ttx.Tx, ev.TenantID, run.WorkItemID); werr == nil {
			ev.Title = wi.Title
			ev.Recurring = len(wi.RecurringSchedule) > 0
			if s := resultSummary(wi); s != "" && ev.Summary == "" {
				ev.Summary = s
			}
		}
	}
	if ev.Title == "" && ev.WorkflowID != "" {
		if wf, werr := db.GetWorkflow(ctx, ttx.Tx, ev.TenantID, ev.WorkflowID); werr == nil {
			ev.Title = wf.Name
		}
	}
	if err := e.enrichProjectNameT(ctx, ttx, ev); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

func (e *dbEnricher) enrichRecoveryEvent(ctx context.Context, ev *Event) error {
	if ev.TaskID == "" {
		return nil
	}
	ttx, err := e.pool.BeginTenantTx(ctx, ev.TenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	if wi, werr := db.GetWorkItem(ctx, ttx.Tx, ev.TenantID, ev.TaskID); werr == nil {
		ev.Title = firstNonEmpty(ev.Title, wi.Title)
		ev.WorkItemID = firstNonEmpty(ev.WorkItemID, wi.ID)
	}
	if err := e.enrichProjectNameT(ctx, ttx, ev); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

func (e *dbEnricher) enrichProjectName(ctx context.Context, ev *Event) error {
	if ev.ProjectID == "" {
		return nil
	}
	ttx, err := e.pool.BeginTenantTx(ctx, ev.TenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	if err := e.enrichProjectNameT(ctx, ttx, ev); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

func (e *dbEnricher) enrichProjectNameT(ctx context.Context, ttx *db.TenantTx, ev *Event) error {
	if ev.ProjectID == "" {
		return nil
	}
	if p, err := db.GetProject(ctx, ttx.Tx, ev.TenantID, ev.ProjectID); err == nil {
		ev.ProjectName = p.Name
	}
	return nil
}

// resultSummary is the work item's human-readable result: AcceptanceReview, else the "_summary"
// (or "summary") key of the Results jsonb, capped at 300 runes. "" when there is none.
func resultSummary(wi db.WorkItemRow) string {
	s := strings.TrimSpace(wi.AcceptanceReview)
	if s == "" && len(wi.Results) > 0 {
		var m map[string]any
		if json.Unmarshal(wi.Results, &m) == nil {
			for _, k := range []string{"_summary", "summary"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					s = strings.TrimSpace(v)
					break
				}
			}
		}
	}
	r := []rune(s)
	if len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func isNotFound(err error) bool {
	return errors.Is(err, db.ErrNotFound)
}
