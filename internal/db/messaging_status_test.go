package db_test

// messaging_status_test.go — DB-backed coverage of the messaging epic 9/11 status helpers:
// dead-letter listing per connection, requeue (retry) and active fullsend grants. Skipped unless
// ORCHICON_TEST_DSN is set (same gate as messaging_test.go).

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestMessagingStatusHelpers(t *testing.T) {
	pool := messagingTestPool(t)
	ctx := context.Background()
	const tenantID = "tnt_msg_status"

	clean := func() {
		ptx, err := pool.BeginTenantTx(ctx, tenantID)
		if err != nil {
			return
		}
		defer ptx.Rollback(ctx)
		_, _ = ptx.Exec(ctx, `DELETE FROM messaging_connections WHERE tenant_id = $1`, tenantID)
		_ = ptx.Commit(ctx)
	}
	clean()
	t.Cleanup(clean)

	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)

	conn, err := db.CreateMessagingConnection(ctx, ttx.Tx, tenantID, db.MessagingConnectionRow{
		ID:          db.NewID(),
		TenantID:    tenantID,
		Kind:        "slack",
		DisplayName: "status-test",
	})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}
	link, err := db.CreateMessagingLink(ctx, ttx.Tx, tenantID, db.MessagingLinkRow{
		ID: db.NewID(), TenantID: tenantID, ConnectionID: conn.ID,
		PlatformUserID: "U-STATUS", OrchiconUserID: "ident-status",
		PlatformDisplayName: "statusbot",
	})
	if err != nil {
		t.Fatalf("create link: %v", err)
	}
	other, err := db.CreateMessagingConnection(ctx, ttx.Tx, tenantID, db.MessagingConnectionRow{
		ID: db.NewID(), TenantID: tenantID, Kind: "slack", DisplayName: "other",
	})
	if err != nil {
		t.Fatalf("create other connection: %v", err)
	}
	otherLink, err := db.CreateMessagingLink(ctx, ttx.Tx, tenantID, db.MessagingLinkRow{
		ID: db.NewID(), TenantID: tenantID, ConnectionID: other.ID,
		PlatformUserID: "U-OTHER", OrchiconUserID: "ident-other",
	})
	if err != nil {
		t.Fatalf("create other link: %v", err)
	}

	// Dead-letter one delivery on the link, and a pending one on the other connection.
	dl, err := db.InsertMessagingDelivery(ctx, ttx.Tx, tenantID, db.MessagingDeliveryRow{
		ID: db.NewID(), TenantID: tenantID, LinkID: link.ID, Kind: "reply",
		Payload: []byte(`{"text":"dead"}`),
	})
	if err != nil || !dl {
		t.Fatalf("insert dead-letter delivery: %v (%v)", err, dl)
	}
	var deadID string
	if err := ttx.Tx.QueryRow(ctx,
		`SELECT id FROM messaging_deliveries WHERE tenant_id = $1 AND payload->>'text' = 'dead'`,
		tenantID).Scan(&deadID); err != nil {
		t.Fatalf("find dead id: %v", err)
	}
	if err := db.MarkMessagingDeliveryDeadLetter(ctx, ttx.Tx, tenantID, deadID, 5, "boom"); err != nil {
		t.Fatalf("mark dead letter: %v", err)
	}
	if _, err := db.InsertMessagingDelivery(ctx, ttx.Tx, tenantID, db.MessagingDeliveryRow{
		ID: db.NewID(), TenantID: tenantID, LinkID: otherLink.ID, Kind: "reply",
		Payload: []byte(`{"text":"other"}`),
	}); err != nil {
		t.Fatalf("insert other delivery: %v", err)
	}
	var otherID string
	if err := ttx.Tx.QueryRow(ctx,
		`SELECT id FROM messaging_deliveries WHERE tenant_id = $1 AND payload->>'text' = 'other'`,
		tenantID).Scan(&otherID); err != nil {
		t.Fatalf("find other id: %v", err)
	}
	if err := db.MarkMessagingDeliveryDeadLetter(ctx, ttx.Tx, tenantID, otherID, 5, "boom-other"); err != nil {
		t.Fatalf("mark other dead letter: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit base rows: %v", err)
	}

	// List dead letters for the FIRST connection only.
	ttx, err = pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("reopen tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListDeadLetterMessagingDeliveries(ctx, ttx.Tx, tenantID, conn.ID, 0)
	if err != nil {
		t.Fatalf("list dead letters: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != deadID {
		t.Fatalf("dead letters = %+v, want exactly the one for connection %s", rows, conn.ID)
	}
	if rows[0].Status != "dead_letter" || rows[0].Attempts != 5 || rows[0].LastError != "boom" {
		t.Errorf("dead row lost fields: %+v", rows[0])
	}

	// Requeue it: back to pending, attempts reset, and the list is empty afterwards.
	re, err := db.RequeueMessagingDelivery(ctx, ttx.Tx, tenantID, deadID)
	if err != nil {
		t.Fatalf("requeue: %v", err)
	}
	if re.Status != "pending" || re.Attempts != 0 || re.LastError != "" || re.NextAttemptAt != nil {
		t.Errorf("requeued row wrong: %+v", re)
	}
	after, err := db.ListDeadLetterMessagingDeliveries(ctx, ttx.Tx, tenantID, conn.ID, 0)
	if err != nil {
		t.Fatalf("list dead letters after requeue: %v", err)
	}
	if len(after) != 0 {
		t.Errorf("connection still has dead letters after requeue: %+v", after)
	}

	// Requeueing a non-dead-lettered row is ErrNotFound: insert a fresh pending delivery and
	// try to requeue it.
	pendingID := db.NewID()
	if _, err := db.InsertMessagingDelivery(ctx, ttx.Tx, tenantID, db.MessagingDeliveryRow{
		ID: pendingID, TenantID: tenantID, LinkID: link.ID, Kind: "reply",
		Payload: []byte(`{"text":"pending"}`),
	}); err != nil {
		t.Fatalf("insert pending delivery: %v", err)
	}
	if _, err := db.RequeueMessagingDelivery(ctx, ttx.Tx, tenantID, pendingID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("requeue pending row = %v, want ErrNotFound", err)
	}
	// A missing id is ErrNotFound too.
	if _, err := db.RequeueMessagingDelivery(ctx, ttx.Tx, tenantID, "no-such-delivery"); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("requeue missing row = %v, want ErrNotFound", err)
	}
	// The other connection keeps its dead letter (it was never requeued).
	otherRows, err := db.ListDeadLetterMessagingDeliveries(ctx, ttx.Tx, tenantID, other.ID, 0)
	if err != nil || len(otherRows) != 1 || otherRows[0].ID != otherID {
		t.Fatalf("other connection dead letters = %+v (%v), want exactly %s", otherRows, err, otherID)
	}

	// Fullsend grants: one active, one expired. Only the active is listed.
	now := time.Now()
	if _, err := db.UpsertMessagingFullsendGrant(ctx, ttx.Tx, tenantID, db.MessagingFullsendGrantRow{
		ID: db.NewID(), TenantID: tenantID, ConversationID: "conv-active", LinkID: link.ID,
		ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("upsert active grant: %v", err)
	}
	if _, err := db.UpsertMessagingFullsendGrant(ctx, ttx.Tx, tenantID, db.MessagingFullsendGrantRow{
		ID: db.NewID(), TenantID: tenantID, ConversationID: "conv-expired", LinkID: link.ID,
		ExpiresAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("upsert expired grant: %v", err)
	}
	// A grant on the OTHER connection must not leak into this connection's list.
	if _, err := db.UpsertMessagingFullsendGrant(ctx, ttx.Tx, tenantID, db.MessagingFullsendGrantRow{
		ID: db.NewID(), TenantID: tenantID, ConversationID: "conv-other", LinkID: otherLink.ID,
		ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("upsert other grant: %v", err)
	}
	grants, err := db.ListActiveMessagingFullsendGrants(ctx, ttx.Tx, tenantID, conn.ID, now)
	if err != nil {
		t.Fatalf("list active grants: %v", err)
	}
	if len(grants) != 1 || grants[0].ConversationID != "conv-active" {
		t.Fatalf("active grants = %+v, want only conv-active", grants)
	}
	if grants[0].ExpiresAt.Before(now) {
		t.Errorf("listed an expired grant: %+v", grants[0])
	}

	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
}