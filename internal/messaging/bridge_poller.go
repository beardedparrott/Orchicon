// bridge_poller.go — the durable-final poller (Messaging epic, task 3): NO reply is ever lost.
//
// The live watcher (bridge_live.go) delivers the final when the turn's dispatch channel closes
// normally. When that never happens — the subscription was dropped, the process restarted mid-turn —
// this poller finds assistant messages finalized after their thread's creation with no delivery yet
// and delivers them, and (decision 10) delivers stale unfinalized partials as interrupted turns.
package messaging

import (
	"context"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// pollOnce delivers every reply the bridge still owes, across all tenants. Returns the number of
// finals it enqueued.
func (b *Bridge) pollOnce(ctx context.Context) int {
	n := 0
	for _, tenantID := range b.tenantIDs(ctx) {
		got, err := b.pollTenant(ctx, tenantID)
		if err != nil {
			b.log.Warn("messaging bridge: poll failed", "tenant", tenantID, "error", err)
			continue
		}
		n += got
	}
	return n
}

func (b *Bridge) pollTenant(ctx context.Context, tenantID string) (int, error) {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	defer ttx.Rollback(ctx)
	staleBefore := time.Now().Add(-b.opts.StaleTurnAfter)
	rows, err := db.ListUndeliveredMessagingReplies(ctx, ttx.Tx, tenantID, staleBefore, 50)
	if err != nil {
		return 0, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		// The live watcher owns a still-attached turn: never race it.
		if id, ok := b.watchingFor(r.ConversationID); ok && id == r.MessageID {
			continue
		}
		// A non-final row means a turn is still running (or was orphaned). Only a final row, or a
		// stale partial past StaleTurnAfter with no running turn, may be delivered.
		if !r.Final {
			if b.opts.Engine != nil && b.opts.Engine.TurnRunning(r.ConversationID) {
				continue
			}
			// staleBefore already applied by the query: the row IS a stale partial (decision 10).
		}
		// Load + render. A fresh tx per message keeps the render off the listing tx.
		ttx2, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
		if err != nil {
			continue
		}
		msg, err := db.GetMessage(ctx, ttx2.Tx, tenantID, r.ConversationID, r.MessageID)
		if err != nil {
			_ = ttx2.Rollback(ctx)
			b.log.Warn("messaging bridge: poller message load failed", "conversation", r.ConversationID, "error", err)
			continue
		}
		_ = ttx2.Rollback(ctx)
		if !r.Final {
			msg.Content += interruptedNote
		}
		target := deliveryTarget{
			TenantID: tenantID, LinkID: r.LinkID, ConnectionID: r.ConnectionID,
			ChatRef: r.ChatRef, ThreadRef: derefStr(r.ThreadRef),
		}
		inserted, err := b.enqueueFinal(ctx, target, r.MessageID,
			renderFinal(msg, b.converter(ctx, target), targetMaxLen(ctx, b, target)),
			finalFiles(msg, r.ConversationID),
			b.placeholderFor(r.ConversationID))
		if err != nil {
			b.log.Warn("messaging bridge: poller enqueue failed", "conversation", r.ConversationID, "error", err)
			continue
		}
		if inserted {
			b.clearPlaceholder(r.ConversationID)
			n++
			// Task 5/11: promoted questions on the delivered row get their cards (idempotent via
			// the (link, ask) unique index). The façade reads the tenant from ctx only.
			b.postPersistedAsks(tenant.WithID(ctx, tenantID), target, r.ConversationID, r.MessageID)
		}
	}
	return n, nil
}

// pollerLoop runs pollOnce on the poll interval, and prunes the dedupe table hourly (24h window,
// clamped ≥24h in the db layer).
func (b *Bridge) pollerLoop(ctx context.Context) {
	t := time.NewTicker(b.opts.PollInterval)
	defer t.Stop()
	lastPrune := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			b.pollOnce(ctx)
			if time.Since(lastPrune) >= time.Hour {
				lastPrune = time.Now()
				b.pruneSeen(ctx)
			}
		}
	}
}

func (b *Bridge) pruneSeen(ctx context.Context) {
	for _, tenantID := range b.tenantIDs(ctx) {
		ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
		if err != nil {
			continue
		}
		if _, err := db.PruneMessagingInboundSeen(ctx, ttx.Tx, tenantID, 24*time.Hour); err != nil {
			b.log.Warn("messaging bridge: prune seen failed", "tenant", tenantID, "error", err)
			_ = ttx.Rollback(ctx)
			continue
		}
		// The DELETE must be COMMITTED. Rolling this tx back discarded the prune, so the dedupe table
		// grew without bound and the 24h window was never actually applied.
		if err := ttx.Commit(ctx); err != nil {
			b.log.Warn("messaging bridge: prune seen commit failed", "tenant", tenantID, "error", err)
		}
	}
}
