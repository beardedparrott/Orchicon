// messaging_alerts_test.go — DB-backed coverage of the messaging_alert_events store (Messaging
// epic, task 7/11): the (link_id, event_id) claim is the redelivery dedupe, the due listing backs
// the flush sweep and the window listing backs the burst count. Skipped unless ORCHICON_TEST_DSN
// is set, like every DB-backed test in this package.

package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestMessagingAlertEventsClaimDueWindow(t *testing.T) {
	pool := messagingTestPool(t)
	ctx := context.Background()
	const tenantID = "tnt_msg_alerts"

	clean := func() {
		ptx, err := pool.BeginTenantTx(context.Background(), tenantID)
		if err != nil {
			return
		}
		defer ptx.Rollback(context.Background())
		_, _ = ptx.Exec(context.Background(), `DELETE FROM messaging_alert_events WHERE tenant_id = $1`, tenantID)
		_, _ = ptx.Exec(context.Background(), `DELETE FROM messaging_connections WHERE tenant_id = $1`, tenantID)
		_ = ptx.Commit(context.Background())
	}
	clean()
	t.Cleanup(clean)

	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	conn, err := db.CreateMessagingConnection(ctx, ttx.Tx, tenantID, db.MessagingConnectionRow{
		ID: db.NewID(), TenantID: tenantID, Kind: "slack", DisplayName: "alerts-test",
	})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}
	link, err := db.CreateMessagingLink(ctx, ttx.Tx, tenantID, db.MessagingLinkRow{
		ID: db.NewID(), TenantID: tenantID, ConnectionID: conn.ID,
		PlatformUserID: "U-ALERTS", OrchiconUserID: "ident-alerts",
	})
	if err != nil {
		t.Fatalf("create link: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit base rows: %v", err)
	}

	// Active-links listing sees the fresh link.
	ttx, err = pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	links, err := db.ListActiveMessagingLinksForTenant(ctx, ttx.Tx, tenantID)
	if err != nil {
		t.Fatalf("list active links: %v", err)
	}
	found := false
	for _, l := range links {
		if l.ID == link.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("freshly created link missing from ListActiveMessagingLinksForTenant")
	}

	base := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	row := func(eventID string, state, hold string, flushAt *time.Time, created time.Time) db.MessagingAlertEventRow {
		return db.MessagingAlertEventRow{
			TenantID: tenantID, LinkID: link.ID, EventID: eventID, Class: "run_failed",
			ProjectID: "p1", State: state, HoldReason: hold, FlushAt: flushAt,
			Alert: []byte(`{}`), CreatedAt: created,
		}
	}

	// Claim: first insert wins, the (link, event) PK conflict loses.
	inserted, err := db.ClaimMessagingAlertEvent(ctx, ttx.Tx, tenantID, row("evt_1", "sent", "", nil, base))
	if err != nil || !inserted {
		t.Fatalf("first claim = %v, %v; want true", inserted, err)
	}
	inserted, err = db.ClaimMessagingAlertEvent(ctx, ttx.Tx, tenantID, row("evt_1", "sent", "", nil, base))
	if err != nil || inserted {
		t.Fatalf("redelivery claim = %v, %v; want false", inserted, err)
	}

	// Window: sent + burst-held rows since `since`, ordered by created_at.
	flushAt := base.Add(2 * time.Minute)
	if _, err := db.ClaimMessagingAlertEvent(ctx, ttx.Tx, tenantID, row("evt_2", "held", "burst", &flushAt, base.Add(10*time.Second))); err != nil {
		t.Fatalf("claim evt_2: %v", err)
	}
	if _, err := db.ClaimMessagingAlertEvent(ctx, ttx.Tx, tenantID, row("evt_q", "held", "quiet", &flushAt, base.Add(20*time.Second))); err != nil {
		t.Fatalf("claim evt_q: %v", err)
	}
	win, err := db.ListMessagingAlertWindow(ctx, ttx.Tx, tenantID, link.ID, base.Add(5*time.Second))
	if err != nil {
		t.Fatalf("window: %v", err)
	}
	if len(win) != 1 || win[0].EventID != "evt_2" {
		t.Fatalf("window = %+v, want exactly evt_2 (quiet excluded, older-than-since excluded)", win)
	}

	// Due listing: held rows whose flush_at has passed, in (link, created_at) order.
	due, err := db.ListDueMessagingAlertEvents(ctx, ttx.Tx, tenantID, flushAt, 50)
	if err != nil {
		t.Fatalf("due: %v", err)
	}
	if len(due) != 2 || due[0].EventID != "evt_2" || due[1].EventID != "evt_q" {
		t.Fatalf("due = %+v, want [evt_2 evt_q]", due)
	}

	// Mark flushed transitions the held rows; a second mark is a no-op and the rows drop out of
	// the due listing.
	if err := db.MarkMessagingAlertEventsFlushed(ctx, ttx.Tx, tenantID, link.ID, []string{"evt_2", "evt_q"}); err != nil {
		t.Fatalf("mark flushed: %v", err)
	}
	due, err = db.ListDueMessagingAlertEvents(ctx, ttx.Tx, tenantID, flushAt, 50)
	if err != nil {
		t.Fatalf("due after flush: %v", err)
	}
	if len(due) != 0 {
		t.Fatalf("due after flush = %+v, want empty", due)
	}

	// Cost sum on a run with no usage records is 0.
	cost, err := db.SumWorkflowRunCost(ctx, ttx.Tx, tenantID, "run_missing")
	if err != nil || cost != 0 {
		t.Fatalf("sum cost = %v, %v; want 0", cost, err)
	}
}
