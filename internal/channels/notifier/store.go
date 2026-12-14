// store.go — the persistence seam (plan §3.2/§3.4). The pgStore wraps the db.* helpers, each in
// its own tenant tx; tests use an in-memory fake. The Store interface is deliberately narrow so
// the notifier core stays testable without a database.
package notifier

import (
	"context"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
)

// Store is the notifier's persistence view of messaging_alert_events + messaging_links.
type Store interface {
	// ActiveLinks returns the tenant's non-revoked links (the fan-out targets).
	ActiveLinks(ctx context.Context, tenantID string) ([]db.MessagingLinkRow, error)
	// Claim inserts (link, event) or reports it already exists (redelivery).
	Claim(ctx context.Context, row db.MessagingAlertEventRow) (bool, error)
	// Window returns the link's sent+burst-held rows since `since` (burst counting / digest totals).
	Window(ctx context.Context, tenantID, linkID string, since time.Time) ([]db.MessagingAlertEventRow, error)
	// Due returns held rows whose flush_at has passed.
	Due(ctx context.Context, tenantID string, now time.Time) ([]db.MessagingAlertEventRow, error)
	// MarkFlushed transitions held rows to flushed after a successful enqueue.
	MarkFlushed(ctx context.Context, tenantID, linkID string, eventIDs []string) error
	// GetLink loads one link row (a flush must skip a link revoked since the hold).
	GetLink(ctx context.Context, tenantID, linkID string) (db.MessagingLinkRow, error)
	// Tenants pages every tenant id (the flush sweep iterates them).
	Tenants(ctx context.Context) ([]string, error)
}

type pgStore struct{ pool *db.Pool }

// NewPGStore builds the pool-backed store.
func NewPGStore(pool *db.Pool) *pgStore { return &pgStore{pool: pool} }

var _ Store = (*pgStore)(nil)

func (s *pgStore) ActiveLinks(ctx context.Context, tenantID string) ([]db.MessagingLinkRow, error) {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListActiveMessagingLinksForTenant(ctx, ttx.Tx, tenantID)
	if err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *pgStore) Claim(ctx context.Context, row db.MessagingAlertEventRow) (bool, error) {
	ttx, err := s.pool.BeginTenantTx(ctx, row.TenantID)
	if err != nil {
		return false, err
	}
	defer ttx.Rollback(ctx)
	inserted, err := db.ClaimMessagingAlertEvent(ctx, ttx.Tx, row.TenantID, row)
	if err != nil {
		return false, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return false, err
	}
	return inserted, nil
}

func (s *pgStore) Window(ctx context.Context, tenantID, linkID string, since time.Time) ([]db.MessagingAlertEventRow, error) {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListMessagingAlertWindow(ctx, ttx.Tx, tenantID, linkID, since)
	if err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *pgStore) Due(ctx context.Context, tenantID string, now time.Time) ([]db.MessagingAlertEventRow, error) {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListDueMessagingAlertEvents(ctx, ttx.Tx, tenantID, now, 200)
	if err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *pgStore) MarkFlushed(ctx context.Context, tenantID, linkID string, eventIDs []string) error {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	if err := db.MarkMessagingAlertEventsFlushed(ctx, ttx.Tx, tenantID, linkID, eventIDs); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

func (s *pgStore) GetLink(ctx context.Context, tenantID, linkID string) (db.MessagingLinkRow, error) {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return db.MessagingLinkRow{}, err
	}
	defer ttx.Rollback(ctx)
	row, err := db.GetMessagingLink(ctx, ttx.Tx, tenantID, linkID)
	if err != nil {
		return db.MessagingLinkRow{}, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return db.MessagingLinkRow{}, err
	}
	return row, nil
}

// Tenants pages the whole tenant table (same pattern as bridge_delivery.go tenantIDs).
func (s *pgStore) Tenants(ctx context.Context) ([]string, error) {
	var out []string
	after := ""
	for {
		rows, err := db.ListTenants(ctx, s.pool, 500, after)
		if err != nil || len(rows) == 0 {
			return out, err
		}
		for _, r := range rows {
			out = append(out, r.ID)
		}
		after = rows[len(rows)-1].ID
	}
}
