package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// This file holds the BATCH readers the Ops Deck snapshot needs. Each one takes a
// whole id set and answers in ONE round-trip, so assembling the tenant-wide picture
// costs a constant number of queries rather than N+1 per lane.

// ListLiveWorkflowRuns returns the tenant's live runs (pending/running/paused),
// oldest-started first, capped at limit. projectID="" means the whole tenant.
func ListLiveWorkflowRuns(ctx context.Context, tx pgx.Tx, tenantID, projectID string, limit int) ([]WorkflowRunRow, error) {
	if limit <= 0 || limit > 1000 {
		limit = 201
	}
	q := `SELECT id, tenant_id, workflow_id, workflow_version, project_id, status,
		current_step, run_context, work_item_id, bound_worker_ref, runtime_image,
		runtime_ready, worktree_status, worktree_path, worktree_branch, error_message, error_kind,
			version, started_at, ended_at, created_at, updated_at
		FROM workflow_runs
		WHERE tenant_id = $1 AND status IN ('pending','running','paused')`
	args := []any{tenantID}
	if projectID != "" {
		q += fmt.Sprintf(` AND project_id = $%d`, len(args)+1)
		args = append(args, projectID)
	}
	q += fmt.Sprintf(` ORDER BY started_at ASC NULLS LAST, id ASC LIMIT $%d`, len(args)+1)
	args = append(args, limit)

	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("db: list live workflow runs: %w", err)
	}
	defer rows.Close()
	var out []WorkflowRunRow
	for rows.Next() {
		var r WorkflowRunRow
		var wiID *string
		if err := rows.Scan(
			&r.ID, &r.TenantID, &r.WorkflowID, &r.WorkflowVersion,
			&r.ProjectID, &r.Status, &r.CurrentStep, &r.RunContext,
			&wiID, &r.BoundWorkerRef, &r.RuntimeImage, &r.RuntimeReady,
			&r.WorktreeStatus, &r.WorktreePath, &r.WorktreeBranch, &r.ErrorMessage, &r.ErrorKind,
			&r.Version, &r.StartedAt, &r.EndedAt,
			&r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("db: scan live workflow run: %w", err)
		}
		if wiID != nil {
			r.WorkItemID = *wiID
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListWorkflowStepRunsForRuns is the batch form of ListWorkflowStepRuns: every step run of
// every given run in one query, oldest first (the order the headsUp rules expect).
func ListWorkflowStepRunsForRuns(ctx context.Context, tx pgx.Tx, tenantID string, runIDs []string) ([]WorkflowStepRunRow, error) {
	if len(runIDs) == 0 {
		return nil, nil
	}
	const q = `SELECT id, tenant_id, workflow_run_id, step_id, step_name, step_kind,
		status, attempt, result, worker_execution_id,
		iteration, superseded_by, worktree_status, worktree_path, worktree_branch,
		started_at, ended_at, version,
		created_at, updated_at
		FROM workflow_step_runs
		WHERE tenant_id = $1 AND workflow_run_id = ANY($2)
		ORDER BY workflow_run_id, created_at ASC, id ASC`
	rows, err := tx.Query(ctx, q, tenantID, runIDs)
	if err != nil {
		return nil, fmt.Errorf("db: list workflow step runs for runs: %w", err)
	}
	defer rows.Close()
	var out []WorkflowStepRunRow
	for rows.Next() {
		var s WorkflowStepRunRow
		var supBy *string
		if err := rows.Scan(
			&s.ID, &s.TenantID, &s.WorkflowRunID, &s.StepID, &s.StepName,
			&s.StepKind, &s.Status, &s.Attempt, &s.Result,
			&s.WorkerExecutionID,
			&s.Iteration, &supBy, &s.WorktreeStatus, &s.WorktreePath, &s.WorktreeBranch,
			&s.StartedAt, &s.EndedAt, &s.Version,
			&s.CreatedAt, &s.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("db: scan workflow step run: %w", err)
		}
		if supBy != nil {
			s.SupersededBy = *supBy
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListExecutionsByIDs returns the given executions keyed by id, with the worker name joined in.
func ListExecutionsByIDs(ctx context.Context, tx pgx.Tx, tenantID string, ids []string) (map[string]ExecutionRow, error) {
	out := make(map[string]ExecutionRow, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	const q = `SELECT we.id, we.tenant_id, we.project_id, we.task_id, we.worker_id, we.worker_version,
		we.adapter_id, we.status, we.health_state, we.started_at, we.ended_at,
		we.token_usage, we.cost_usd, we.checkpoint_ref, we.recovery_id,
		we.worktree_status, we.worktree_path, we.worktree_branch, we.pr_url, we.pr_state,
		we.workflow_run_id, we.workflow_step_id, '', COALESCE(wkr.name, '') AS worker_name,
		we.error_message, we.output, we.conversation, we.is_follow_up, we.iteration, we.version,
		we.created_at, we.updated_at
		FROM worker_executions we
		LEFT JOIN workers wkr ON wkr.id = we.worker_id AND wkr.tenant_id = we.tenant_id
		WHERE we.tenant_id = $1 AND we.id = ANY($2)`
	rows, err := tx.Query(ctx, q, tenantID, ids)
	if err != nil {
		return nil, fmt.Errorf("db: list executions by ids: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e ExecutionRow
		if err := rows.Scan(
			&e.ID, &e.TenantID, &e.ProjectID, &e.TaskID, &e.WorkerID,
			&e.WorkerVersion, &e.AdapterID, &e.Status, &e.HealthState,
			&e.StartedAt, &e.EndedAt, &e.TokenUsage, &e.CostUSD,
			&e.CheckpointRef, &e.RecoveryID,
			&e.WorktreeStatus, &e.WorktreePath, &e.WorktreeBranch, &e.PrURL, &e.PrState,
			&e.WorkflowRunID, &e.WorkflowStepID, &e.WorkflowName, &e.WorkerName,
			&e.ErrorMessage, &e.Output, &e.Conversation, &e.IsFollowUp, &e.Iteration,
			&e.Version,
			&e.CreatedAt, &e.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("db: scan execution: %w", err)
		}
		out[e.ID] = e
	}
	return out, rows.Err()
}

// WorkflowVersionHeader is the name + steps of one pinned workflow version.
type WorkflowVersionHeader struct {
	WorkflowID string
	Name       string
	Version    int
	Steps      []byte
}

// WorkflowVersionKey is the map key ListWorkflowVersionHeaders uses for a (workflow, version) pair.
func WorkflowVersionKey(workflowID string, version int) string {
	return fmt.Sprintf("%s@%d", workflowID, version)
}

// ListWorkflowVersionHeaders resolves the workflow NAME and pinned steps JSON for many
// (workflow_id, version) pairs in one query. A missing version row still yields the name with
// empty steps, so a pruned version never hides the lane's workflow name.
func ListWorkflowVersionHeaders(ctx context.Context, tx pgx.Tx, tenantID string, workflowIDs []string, versions []int) (map[string]WorkflowVersionHeader, error) {
	out := make(map[string]WorkflowVersionHeader, len(workflowIDs))
	if len(workflowIDs) == 0 {
		return out, nil
	}
	if len(versions) != len(workflowIDs) {
		return nil, fmt.Errorf("db: list workflow version headers: %d ids vs %d versions", len(workflowIDs), len(versions))
	}
	const q = `SELECT w.id, w.name, COALESCE(v.version, k.ver) AS ver, COALESCE(v.steps, '[]'::jsonb)
		FROM unnest($2::text[], $3::int[]) AS k(wid, ver)
		JOIN workflows w ON w.tenant_id = $1 AND w.id = k.wid
		LEFT JOIN workflow_versions v
			ON v.tenant_id = $1 AND v.workflow_id = k.wid AND v.version = k.ver`
	rows, err := tx.Query(ctx, q, tenantID, workflowIDs, versions)
	if err != nil {
		return nil, fmt.Errorf("db: list workflow version headers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h WorkflowVersionHeader
		if err := rows.Scan(&h.WorkflowID, &h.Name, &h.Version, &h.Steps); err != nil {
			return nil, fmt.Errorf("db: scan workflow version header: %w", err)
		}
		out[WorkflowVersionKey(h.WorkflowID, h.Version)] = h
	}
	return out, rows.Err()
}

// WorkItemCrumbRow is the minimal work-item shape a breadcrumb needs.
type WorkItemCrumbRow struct {
	ID        string
	ProjectID string
	ParentID  string
	Kind      string
	Title     string
	// Status is the item's own status. It rides the ancestry row so a reader that needs the PARENT's
	// state (the Ops Deck's incoming classifier asks whether a pending child's parent is a sequence
	// mid-flight) can answer it from the one recursive query already being issued, instead of a
	// second read or a stale lane-derived guess.
	Status string
	// WorkflowRunID is "" for a parent that is a sequence container rather than an ordinary lane.
	WorkflowRunID string
}

// ListWorkItemAncestry returns the given work items AND their ancestor chain in one recursive
// CTE (depth-capped at 5 so a corrupt parent cycle cannot spin).
func ListWorkItemAncestry(ctx context.Context, tx pgx.Tx, tenantID string, ids []string) (map[string]WorkItemCrumbRow, error) {
	out := make(map[string]WorkItemCrumbRow, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	const q = `WITH RECURSIVE chain AS (
			SELECT id, project_id, COALESCE(parent_id, '') AS parent_id, kind, title, status,
			       COALESCE(workflow_run_id, '') AS workflow_run_id, 0 AS depth
			  FROM work_items WHERE tenant_id = $1 AND id = ANY($2)
			UNION
			SELECT p.id, p.project_id, COALESCE(p.parent_id, ''), p.kind, p.title, p.status,
			       COALESCE(p.workflow_run_id, ''), c.depth + 1
			  FROM work_items p JOIN chain c ON p.id = c.parent_id
			 WHERE p.tenant_id = $1 AND c.depth < 5)
		SELECT DISTINCT ON (id) id, project_id, parent_id, kind, title, status, workflow_run_id
		  FROM chain ORDER BY id, depth`
	rows, err := tx.Query(ctx, q, tenantID, ids)
	if err != nil {
		return nil, fmt.Errorf("db: list work item ancestry: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r WorkItemCrumbRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ParentID, &r.Kind, &r.Title, &r.Status, &r.WorkflowRunID); err != nil {
			return nil, fmt.Errorf("db: scan work item crumb: %w", err)
		}
		out[r.ID] = r
	}
	return out, rows.Err()
}

// ProjectLite is the minimal project shape the snapshot needs.
type ProjectLite struct {
	ID                string
	Name              string
	MaxConcurrentRuns int
}

// ListProjectsByIDs returns the given projects keyed by id.
func ListProjectsByIDs(ctx context.Context, tx pgx.Tx, tenantID string, ids []string) (map[string]ProjectLite, error) {
	out := make(map[string]ProjectLite, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	const q = `SELECT id, name, max_concurrent_runs FROM projects
		WHERE tenant_id = $1 AND id = ANY($2)`
	rows, err := tx.Query(ctx, q, tenantID, ids)
	if err != nil {
		return nil, fmt.Errorf("db: list projects by ids: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p ProjectLite
		if err := rows.Scan(&p.ID, &p.Name, &p.MaxConcurrentRuns); err != nil {
			return nil, fmt.Errorf("db: scan project lite: %w", err)
		}
		out[p.ID] = p
	}
	return out, rows.Err()
}

// CountActiveExecutionsForProjects is the batch form of CountActiveExecutionsForProject.
func CountActiveExecutionsForProjects(ctx context.Context, tx pgx.Tx, tenantID string, projectIDs []string) (map[string]int, error) {
	out := make(map[string]int, len(projectIDs))
	if len(projectIDs) == 0 {
		return out, nil
	}
	const q = `SELECT project_id, count(*) FROM worker_executions
		WHERE tenant_id = $1 AND project_id = ANY($2)
		  AND status IN ` + activeExecutionStatuses + `
		GROUP BY project_id`
	rows, err := tx.Query(ctx, q, tenantID, projectIDs)
	if err != nil {
		return nil, fmt.Errorf("db: count active executions for projects: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var pid string
		var n int
		if err := rows.Scan(&pid, &n); err != nil {
			return nil, fmt.Errorf("db: scan active execution count: %w", err)
		}
		out[pid] = n
	}
	return out, rows.Err()
}

// ListStuckExecutionsForProjects is the batch form of ListStuckExecutionsForProject, grouped by
// project.
func ListStuckExecutionsForProjects(ctx context.Context, tx pgx.Tx, tenantID string, projectIDs []string) (map[string][]ExecutionRow, error) {
	out := make(map[string][]ExecutionRow, len(projectIDs))
	if len(projectIDs) == 0 {
		return out, nil
	}
	const q = `SELECT we.id, we.tenant_id, we.project_id, we.task_id, we.worker_id, we.worker_version,
		we.adapter_id, we.status, we.health_state, we.started_at, we.ended_at,
		we.token_usage, we.cost_usd, we.checkpoint_ref, we.recovery_id,
		we.worktree_status, we.worktree_path, we.worktree_branch, we.pr_url, we.pr_state,
		we.workflow_run_id, we.workflow_step_id, '', COALESCE(wkr.name, '') AS worker_name,
		we.error_message, we.output, we.conversation, we.is_follow_up, we.iteration, we.version,
		we.created_at, we.updated_at
		FROM worker_executions we
		LEFT JOIN workers wkr ON wkr.id = we.worker_id AND wkr.tenant_id = we.tenant_id
		WHERE we.tenant_id = $1 AND we.project_id = ANY($2)
		  AND we.status IN ` + stuckExecutionStatuses + `
		ORDER BY we.created_at ASC`
	rows, err := tx.Query(ctx, q, tenantID, projectIDs)
	if err != nil {
		return nil, fmt.Errorf("db: list stuck executions for projects: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e ExecutionRow
		if err := rows.Scan(
			&e.ID, &e.TenantID, &e.ProjectID, &e.TaskID, &e.WorkerID,
			&e.WorkerVersion, &e.AdapterID, &e.Status, &e.HealthState,
			&e.StartedAt, &e.EndedAt, &e.TokenUsage, &e.CostUSD,
			&e.CheckpointRef, &e.RecoveryID,
			&e.WorktreeStatus, &e.WorktreePath, &e.WorktreeBranch, &e.PrURL, &e.PrState,
			&e.WorkflowRunID, &e.WorkflowStepID, &e.WorkflowName, &e.WorkerName,
			&e.ErrorMessage, &e.Output, &e.Conversation, &e.IsFollowUp, &e.Iteration,
			&e.Version,
			&e.CreatedAt, &e.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("db: scan stuck execution: %w", err)
		}
		out[e.ProjectID] = append(out[e.ProjectID], e)
	}
	return out, rows.Err()
}

// ListIncomingWorkItems returns the work items that will come due inside [now, until]: scheduled
// items, recurring items whose next_run_at falls in the window, ready items with no run yet, and
// the QUEUED CHILDREN of a sequence that is mid-flight. Ephemeral (Quick Work) items, archived
// items and ideas are excluded — they are not Ops Deck work. Classification into
// scheduled/recurring/queued happens in Go.
//
// THE QUEUED-CHILDREN BRANCH IS A MEMBERSHIP SOURCE, not an optimization. A sequence parent fans
// out to per-child workflows and only the PARENT carries anything clock-shaped
// (scheduled_start_at / next_run_at); the engine resets the children to PENDING and arms one at a
// time. So without this branch a mid-flight chain's remaining children match NONE of the other
// three predicates, and the deck reported "0 incoming / 0 queued" on a tenant whose Schedules page
// listed them — the Schedules page derives them client-side (queuedSequenceChildren,
// frontend/src/lib/schedules-model.ts:80 and internal/tui/screens/execution/schedules.go:641).
// This predicate is that derivation in SQL, so the two surfaces agree by construction.
func ListIncomingWorkItems(ctx context.Context, tx pgx.Tx, tenantID, projectID string, now, until time.Time, limit int) ([]WorkItemRow, error) {
	if limit <= 0 || limit > 1000 {
		limit = 201
	}
	q := `SELECT ` + WorkItemSelectCols + `
		FROM work_items w
		WHERE w.tenant_id = $1 AND w.archived_at IS NULL AND w.ephemeral = false AND w.status <> 'idea'
		  AND (
		    (w.recurring_enabled AND w.next_run_at IS NOT NULL AND w.next_run_at >= $2 AND w.next_run_at <= $3)
		    OR (w.scheduled_start_at IS NOT NULL AND w.scheduled_start_at >= $2 AND w.scheduled_start_at <= $3)
		    OR (w.status = 'ready' AND COALESCE(w.workflow_run_id, '') = '' AND w.recurring_schedule IS NULL
		        AND (w.scheduled_start_at IS NULL OR w.scheduled_start_at <= $2))
		    OR (w.status = 'pending' AND COALESCE(w.workflow_run_id, '') = ''
		        AND EXISTS (
		          SELECT 1 FROM work_items p
		          WHERE p.tenant_id = $1 AND p.id = w.parent_id
		            AND p.status IN ('running', 'checkpointing', 'recovering')
		            AND COALESCE(p.workflow_run_id, '') = ''))
		  )`
	args := []any{tenantID, now, until}
	if projectID != "" {
		q += fmt.Sprintf(` AND w.project_id = $%d`, len(args)+1)
		args = append(args, projectID)
	}
	q += fmt.Sprintf(` ORDER BY COALESCE(w.next_run_at, w.scheduled_start_at, w.updated_at) ASC, w.id ASC LIMIT $%d`, len(args)+1)
	args = append(args, limit)

	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("db: list incoming work items: %w", err)
	}
	defer rows.Close()
	var out []WorkItemRow
	for rows.Next() {
		var w WorkItemRow
		if err := rows.Scan(WorkItemScanPtrs(&w)...); err != nil {
			return nil, fmt.Errorf("db: scan incoming work item: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// UsageBuckets sums tokens and cost into n buckets of width `bucket` starting at `since`,
// oldest first. projectID="" means the whole tenant. Samples outside the window are dropped.
func UsageBuckets(ctx context.Context, tx pgx.Tx, tenantID, projectID string, since time.Time, bucket time.Duration, n int) (tokens []int64, costUSD float64, err error) {
	tokens = make([]int64, n)
	if n <= 0 || bucket <= 0 {
		return tokens, 0, nil
	}
	q := `SELECT floor(extract(epoch FROM occurred_at - $2::timestamptz) / $3::double precision)::int AS b,
			COALESCE(SUM(total_tokens), 0), COALESCE(SUM(cost_usd), 0)
		FROM usage_records
		WHERE tenant_id = $1 AND occurred_at >= $2`
	args := []any{tenantID, since, bucket.Seconds()}
	if projectID != "" {
		q += fmt.Sprintf(` AND project_id = $%d`, len(args)+1)
		args = append(args, projectID)
	}
	q += ` GROUP BY b`
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("db: usage buckets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var idx int
		var t int64
		var c float64
		if err := rows.Scan(&idx, &t, &c); err != nil {
			return nil, 0, fmt.Errorf("db: scan usage bucket: %w", err)
		}
		if idx < 0 || idx >= n {
			continue
		}
		tokens[idx] += t
		costUSD += c
	}
	return tokens, costUSD, rows.Err()
}

// LastTextPartsForExecutions returns up to perExec newest `text` transcript parts for each
// execution, newest first. Only the TAIL is read: the whole transcript per tile is what made the
// GUI hang, so the server does not fetch it either.
func LastTextPartsForExecutions(ctx context.Context, tx pgx.Tx, tenantID string, execIDs []string, perExec int) (map[string][]SessionPart, error) {
	out := make(map[string][]SessionPart, len(execIDs))
	if len(execIDs) == 0 {
		return out, nil
	}
	if perExec <= 0 {
		perExec = 5
	}
	const q = `SELECT x.id, p.seq, p.kind, p.payload
		FROM unnest($2::text[]) AS x(id)
		CROSS JOIN LATERAL (
			SELECT seq, kind, payload
			  FROM execution_session_parts
			 WHERE tenant_id = $1 AND execution_id = x.id AND kind = 'text'
			 ORDER BY seq DESC LIMIT $3
		) p`
	rows, err := tx.Query(ctx, q, tenantID, execIDs, perExec)
	if err != nil {
		return nil, fmt.Errorf("db: last text parts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var execID, kind string
		var seq int64
		var payload []byte
		if err := rows.Scan(&execID, &seq, &kind, &payload); err != nil {
			return nil, fmt.Errorf("db: scan session part: %w", err)
		}
		out[execID] = append(out[execID], SessionPart{
			ExecutionID: execID,
			TenantID:    tenantID,
			Seq:         seq,
			Kind:        kind,
			Payload:     payload,
		})
	}
	return out, rows.Err()
}

// ListWorkflowNamesByIDs returns id→name for the given workflows in one query.
func ListWorkflowNamesByIDs(ctx context.Context, tx pgx.Tx, tenantID string, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	const q = `SELECT id, name FROM workflows WHERE tenant_id = $1 AND id = ANY($2)`
	rows, err := tx.Query(ctx, q, tenantID, ids)
	if err != nil {
		return nil, fmt.Errorf("db: list workflow names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("db: scan workflow name: %w", err)
		}
		out[id] = name
	}
	return out, rows.Err()
}
