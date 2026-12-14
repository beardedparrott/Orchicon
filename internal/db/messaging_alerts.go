// messaging_alerts.go — the messaging_alert_events store (Messaging epic, task 7/11: proactive
// alerts). One row per (link, event) alert decision. The primary key is the redelivery dedupe:
// ClaimMessagingAlertEvent inserts with ON CONFLICT DO NOTHING and reports whether THIS call
// inserted (same rule as InsertMessagingDelivery). The row doubles as the quiet-hours / burst /
// idea-coalesce hold buffer (state='held', flushed when flush_at passes) and survives restarts.
package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// MessagingAlertEventRow is one messaging_alert_events row. Alert carries the raw notifier.Alert
// JSON the flush renders.
type MessagingAlertEventRow struct {
	TenantID   string
	LinkID     string
	EventID    string
	Class      string
	ProjectID  string
	State      string // sent | held | flushed
	HoldReason string // "" | quiet | burst | ideas
	FlushAt    *time.Time
	Alert      []byte
	CreatedAt  time.Time
}

const messagingAlertEventCols = `tenant_id, link_id, event_id, class, project_id, state,
	hold_reason, flush_at, alert, created_at`

func scanMessagingAlertEvent(scan func(dest ...any) error) (MessagingAlertEventRow, error) {
	var r MessagingAlertEventRow
	err := scan(&r.TenantID, &r.LinkID, &r.EventID, &r.Class, &r.ProjectID, &r.State,
		&r.HoldReason, &r.FlushAt, &r.Alert, &r.CreatedAt)
	return r, err
}

// ClaimMessagingAlertEvent inserts the alert-event row unless (link_id, event_id) already
// exists; it returns whether THIS call inserted. Callers treat false as a redelivery and do
// nothing.
func ClaimMessagingAlertEvent(ctx context.Context, tx pgx.Tx, tenantID string, r MessagingAlertEventRow) (bool, error) {
	const q = `INSERT INTO messaging_alert_events (` + messagingAlertEventCols + `)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT DO NOTHING`
	tag, err := tx.Exec(ctx, q, r.TenantID, r.LinkID, r.EventID, r.Class, r.ProjectID, r.State,
		r.HoldReason, r.FlushAt, r.Alert, r.CreatedAt)
	if err != nil {
		return false, fmt.Errorf("db: claim messaging alert event: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ListMessagingAlertWindow returns the link's rows with hold_reason IN (”,'burst')
// (i.e. the immediate + burst-held rows) created at or after since, ordered by created_at.
// It backs the burst-window count and the digest's "sent+held in window" total.
func ListMessagingAlertWindow(ctx context.Context, tx pgx.Tx, tenantID, linkID string, since time.Time) ([]MessagingAlertEventRow, error) {
	const q = `SELECT ` + messagingAlertEventCols + ` FROM messaging_alert_events
		WHERE tenant_id = $1 AND link_id = $2
		  AND hold_reason IN ('','burst') AND created_at >= $3
		ORDER BY created_at, event_id`
	rows, err := tx.Query(ctx, q, tenantID, linkID, since)
	if err != nil {
		return nil, fmt.Errorf("db: list messaging alert window: %w", err)
	}
	defer rows.Close()
	var out []MessagingAlertEventRow
	for rows.Next() {
		r, err := scanMessagingAlertEvent(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListDueMessagingAlertEvents returns the held rows whose flush_at has passed, for the flush
// sweep, in (link, created_at) order. limit bounds one pass.
func ListDueMessagingAlertEvents(ctx context.Context, tx pgx.Tx, tenantID string, now time.Time, limit int) ([]MessagingAlertEventRow, error) {
	const q = `SELECT ` + messagingAlertEventCols + ` FROM messaging_alert_events
		WHERE tenant_id = $1 AND state = 'held' AND flush_at IS NOT NULL AND flush_at <= $2
		ORDER BY link_id, created_at, event_id
		LIMIT $3`
	rows, err := tx.Query(ctx, q, tenantID, now, limit)
	if err != nil {
		return nil, fmt.Errorf("db: list due messaging alert events: %w", err)
	}
	defer rows.Close()
	var out []MessagingAlertEventRow
	for rows.Next() {
		r, err := scanMessagingAlertEvent(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkMessagingAlertEventsFlushed transitions the named held rows to 'flushed' in one tx.
func MarkMessagingAlertEventsFlushed(ctx context.Context, tx pgx.Tx, tenantID, linkID string, eventIDs []string) error {
	if len(eventIDs) == 0 {
		return nil
	}
	const q = `UPDATE messaging_alert_events SET state = 'flushed'
		WHERE tenant_id = $1 AND link_id = $2 AND event_id = ANY($3) AND state = 'held'`
	if _, err := tx.Exec(ctx, q, tenantID, linkID, eventIDs); err != nil {
		return fmt.Errorf("db: mark messaging alert events flushed: %w", err)
	}
	return nil
}

// SumWorkflowRunCost sums usage_records.cost_usd for one workflow run. 0 when there is no usage.
func SumWorkflowRunCost(ctx context.Context, tx pgx.Tx, tenantID, runID string) (float64, error) {
	const q = `SELECT COALESCE(SUM(cost_usd), 0) FROM usage_records
		WHERE tenant_id = $1 AND workflow_run_id = $2`
	var total float64
	if err := tx.QueryRow(ctx, q, tenantID, runID).Scan(&total); err != nil {
		return 0, fmt.Errorf("db: sum workflow run cost: %w", err)
	}
	return total, nil
}

// ListActiveMessagingLinksForTenant returns the tenant's non-revoked messaging links, the
// notifier's per-event fan-out target set.
func ListActiveMessagingLinksForTenant(ctx context.Context, tx pgx.Tx, tenantID string) ([]MessagingLinkRow, error) {
	return ListMessagingLinks(ctx, tx, tenantID, "", false)
}
