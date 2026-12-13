package db_test

// messaging_test.go — DB-backed coverage of the Messaging epic task 1 schema (AC3): the migration
// applies cleanly, RLS blocks cross-tenant reads on every new table, and the db.*Messaging*
// helpers round-trip. Skipped unless ORCHICON_TEST_DSN is set; AC3 evidence is a run WITH the DSN
// showing 0 skipped.

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	assets "github.com/beardedparrott/orchicon"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/migrate"
)

const (
	msgTenantA = "tnt_msg_rls_a"
	msgTenantB = "tnt_msg_rls_b"
)

func messagingTestPool(t *testing.T) *db.Pool {
	t.Helper()
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed messaging test")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := migrate.Run(ctx, pool, assets.MigrationsFS, assets.MigrationsDir); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	return pool
}

var msgTables = []string{
	"messaging_connections",
	"messaging_links",
	"messaging_pairing_codes",
	"messaging_threads",
	"messaging_inbound_seen",
	"messaging_deliveries",
	"messaging_fullsend_grants",
}

// TestMessagingSchemaRLS proves the migration applied (catalog check) and that RLS blocks
// cross-tenant reads on EVERY new table, with a same-tenant positive control so the probe is not
// vacuous.
func TestMessagingSchemaRLS(t *testing.T) {
	pool := messagingTestPool(t)
	ctx := context.Background()

	// 1. Catalog: RLS enabled + forced + exactly one tenant_isolation policy per table.
	for _, tbl := range msgTables {
		var enabled, forced bool
		if err := pool.Pool.QueryRow(ctx,
			`SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = $1`, tbl,
		).Scan(&enabled, &forced); err != nil {
			t.Fatalf("%s catalog check: %v", tbl, err)
		}
		if !enabled || !forced {
			t.Errorf("%s: relrowsecurity=%v relforcerowsecurity=%v, want both true", tbl, enabled, forced)
		}
		var policies int
		if err := pool.Pool.QueryRow(ctx,
			`SELECT count(*) FROM pg_policies WHERE tablename = $1 AND policyname = 'tenant_isolation'`, tbl,
		).Scan(&policies); err != nil {
			t.Fatalf("%s policy check: %v", tbl, err)
		}
		if policies != 1 {
			t.Errorf("%s: tenant_isolation policies = %d, want 1", tbl, policies)
		}
	}

	// 2. Fixture: one row per table under tenant A, chained through the FKs.
	connID := db.NewID()
	linkID := db.NewID()
	ttx, err := pool.BeginTenantTx(ctx, msgTenantA)
	if err != nil {
		t.Fatalf("begin tenant A tx: %v", err)
	}
	if _, err := db.CreateMessagingConnection(ctx, ttx.Tx, msgTenantA, db.MessagingConnectionRow{
		ID: connID, TenantID: msgTenantA, Kind: "slack", DisplayName: "rls-fixture",
	}); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	if _, err := db.CreateMessagingLink(ctx, ttx.Tx, msgTenantA, db.MessagingLinkRow{
		ID: linkID, TenantID: msgTenantA, ConnectionID: connID,
		PlatformUserID: "U-RLS", OrchiconUserID: "ident-rls",
	}); err != nil {
		t.Fatalf("seed link: %v", err)
	}
	if err := db.CreateMessagingPairingCode(ctx, ttx.Tx, msgTenantA, db.NewID(), connID,
		"hash-rls", "ident-rls", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("seed pairing code: %v", err)
	}
	if _, err := db.CreateMessagingThread(ctx, ttx.Tx, msgTenantA, db.MessagingThreadRow{
		ID: db.NewID(), TenantID: msgTenantA, LinkID: linkID, ConversationID: "conv-rls",
	}); err != nil {
		t.Fatalf("seed thread: %v", err)
	}
	if err := db.RecordMessagingInboundSeen(ctx, ttx.Tx, msgTenantA, connID, "msg-rls-1"); err != nil {
		t.Fatalf("seed seen: %v", err)
	}
	if err := db.CreateMessagingDelivery(ctx, ttx.Tx, msgTenantA, db.NewID(), linkID, "reply",
		[]byte(`{"text":"hi"}`)); err != nil {
		t.Fatalf("seed delivery: %v", err)
	}
	if _, err := db.UpsertMessagingFullsendGrant(ctx, ttx.Tx, msgTenantA, db.MessagingFullsendGrantRow{
		ID: db.NewID(), TenantID: msgTenantA, ConversationID: "conv-rls", LinkID: linkID,
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed grant: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit tenant A fixture: %v", err)
	}
	t.Cleanup(func() {
		ptx, perr := pool.BeginTenantTx(context.Background(), msgTenantA)
		if perr != nil {
			return
		}
		defer ptx.Rollback(context.Background())
		_, _ = ptx.Exec(context.Background(), `DELETE FROM messaging_connections WHERE tenant_id = $1`, msgTenantA)
		_ = ptx.Commit(context.Background())
	})

	// 3. Behaviour: probe as a role subject to RLS. A superuser bypasses RLS, so when the
	// connecting user is one, SET LOCAL ROLE to a NOLOGIN probe the tables are granted to.
	tx, err := pool.BeginTenantTx(ctx, msgTenantB)
	if err != nil {
		t.Fatalf("begin probe tx: %v", err)
	}
	defer tx.Rollback(ctx)
	var isSuperStr string
	if err := tx.Tx.QueryRow(ctx, `SELECT current_setting('is_superuser')`).Scan(&isSuperStr); err != nil {
		t.Fatalf("is_superuser: %v", err)
	}
	isSuper := isSuperStr == "on" || isSuperStr == "true"
	if isSuper {
		// A superuser bypasses RLS, so probe as a role that is subject to it. The grants are
		// committed FIRST: GRANT inside a transaction that later aborts (the deliberate constraint
		// violations below are expected errors) would roll the grants back.
		gtx, gerr := pool.Pool.Begin(ctx)
		if gerr != nil {
			t.Fatalf("grant tx: %v", gerr)
		}
		if _, err := gtx.Exec(ctx,
			`DO $$ BEGIN CREATE ROLE orchicon_rls_probe NOLOGIN; EXCEPTION WHEN duplicate_object THEN NULL; END $$`); err != nil {
			_ = gtx.Rollback(ctx)
			t.Fatalf("create probe role: %v", err)
		}
		for _, tbl := range msgTables {
			if _, err := gtx.Exec(ctx, `GRANT SELECT ON `+tbl+` TO orchicon_rls_probe`); err != nil {
				_ = gtx.Rollback(ctx)
				t.Fatalf("grant %s: %v", tbl, err)
			}
		}
		if _, err := gtx.Exec(ctx, `GRANT orchicon_rls_probe TO CURRENT_USER`); err != nil {
			_ = gtx.Rollback(ctx)
			t.Fatalf("grant membership: %v", err)
		}
		if err := gtx.Commit(ctx); err != nil {
			t.Fatalf("grant commit: %v", err)
		}
		if _, err := tx.Tx.Exec(ctx, `SET LOCAL ROLE orchicon_rls_probe`); err != nil {
			t.Fatalf("set local role: %v", err)
		}
	}
	for _, tc := range []struct {
		tenant  string
		wantMin int
	}{
		{msgTenantB, 0}, // cross-tenant: nothing may be visible
		{msgTenantA, 1}, // same-tenant positive control
	} {
		if _, err := tx.Tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tc.tenant); err != nil {
			t.Fatalf("set tenant: %v", err)
		}
		for _, tbl := range msgTables {
			var n int
			if err := tx.Tx.QueryRow(ctx, `SELECT count(*) FROM `+tbl).Scan(&n); err != nil {
				t.Fatalf("%s count under %s: %v", tbl, tc.tenant, err)
			}
			if tc.wantMin == 0 && n != 0 {
				t.Errorf("%s: cross-tenant read returned %d rows under %s, want 0", tbl, n, tc.tenant)
			}
			if tc.wantMin == 1 && n < 1 {
				t.Errorf("%s: same-tenant read returned %d rows under %s, want >= 1 (probe vacuous?)", tbl, n, tc.tenant)
			}
		}
	}
}

// TestMessagingCRUDRoundTrip exercises the db.*Messaging* helpers end to end, including the
// schema constraints (unique link, favourites cap), revoke-deactivates-threads, the prune clamp,
// the fullsend grant upsert/expiry, and cascade delete.
func TestMessagingCRUDRoundTrip(t *testing.T) {
	pool := messagingTestPool(t)
	ctx := context.Background()
	const tenantID = "tnt_msg_crud"

	clean := func() {
		ptx, err := pool.BeginTenantTx(context.Background(), tenantID)
		if err != nil {
			return
		}
		defer ptx.Rollback(context.Background())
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
		ID:          db.NewID(),
		TenantID:    tenantID,
		Kind:        "discord",
		DisplayName: "crud",
		CredentialSecrets: map[string]db.MessagingCredentialSecret{
			"bot_token": {SecretID: "sec-1", Owned: true},
		},
	})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}
	got, err := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, conn.ID)
	if err != nil {
		t.Fatalf("get connection: %v", err)
	}
	if got.DisplayName != "crud" || got.CredentialSecrets["bot_token"].SecretID != "sec-1" {
		t.Errorf("connection round-trip lost data: %+v", got)
	}
	if _, err := db.GetMessagingConnection(ctx, ttx.Tx, "tnt_msg_missing", conn.ID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("cross-tenant get = %v, want ErrNotFound", err)
	}
	list, err := db.ListMessagingConnections(ctx, ttx.Tx, tenantID)
	if err != nil || len(list) == 0 {
		t.Fatalf("list connections: %v (%d)", err, len(list))
	}

	// Status + field updates.
	now := time.Now()
	if err := db.UpdateMessagingConnectionStatus(ctx, ttx.Tx, tenantID, conn.ID, "connected", "", &now); err != nil {
		t.Fatalf("update status: %v", err)
	}
	name, enabled := "crud-renamed", true
	updated, err := db.UpdateMessagingConnection(ctx, ttx.Tx, tenantID, conn.ID,
		db.UpdateMessagingConnectionFields{DisplayName: &name, Enabled: &enabled})
	if err != nil {
		t.Fatalf("update connection: %v", err)
	}
	if updated.DisplayName != "crud-renamed" || !updated.Enabled || updated.Status != "connected" {
		t.Errorf("update lost fields: %+v", updated)
	}

	// Link: create, unique violation, favourites cap.
	link, err := db.CreateMessagingLink(ctx, ttx.Tx, tenantID, db.MessagingLinkRow{
		ID: db.NewID(), TenantID: tenantID, ConnectionID: conn.ID,
		PlatformUserID: "U-CRUD", OrchiconUserID: "ident-crud",
	})
	if err != nil {
		t.Fatalf("create link: %v", err)
	}
	// COMMIT the base rows before the expected-violation inserts: an FK check in ANOTHER
	// transaction blocks on an uncommitted referenced row until this commits.
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit base rows: %v", err)
	}
	ttx, err = pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("reopen tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	// --- EXPECTED-VIOLATION section. Postgres aborts a transaction on ANY error, so every
	// intentional constraint violation here gets its own tenant tx. ---
	vtx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin violation tx: %v", err)
	}
	if _, err := db.CreateMessagingLink(ctx, vtx.Tx, tenantID, db.MessagingLinkRow{
		ID: db.NewID(), TenantID: tenantID, ConnectionID: conn.ID,
		PlatformUserID: "U-CRUD", OrchiconUserID: "ident-crud-2",
	}); err == nil {
		t.Error("duplicate (connection_id, platform_user_id) accepted, want unique violation")
	}
	_ = vtx.Rollback(ctx)

	vtx2, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin violation tx 2: %v", err)
	}
	favs := make([]string, 11)
	for i := range favs {
		favs[i] = "orchicon/p/m"
	}
	if _, err := db.CreateMessagingLink(ctx, vtx2.Tx, tenantID, db.MessagingLinkRow{
		ID: db.NewID(), TenantID: tenantID, ConnectionID: conn.ID,
		PlatformUserID: "U-CRUD-2", OrchiconUserID: "ident-crud-2", FavouriteModelRefs: favs,
	}); err == nil {
		t.Error("11 favourite_model_refs accepted, want CHECK violation")
	}
	_ = vtx2.Rollback(ctx)

	// Link field updates + default model ref.
	modelRef := "orchicon/anthropic/claude"
	favs2 := []string{modelRef}
	alert := []byte(`{"alerts":true}`)
	ttl := 3600
	qhStart, qhEnd, qhTZ := "22:00", "07:00", "UTC"
	updatedLink, err := db.UpdateMessagingLink(ctx, ttx.Tx, tenantID, link.ID, db.UpdateMessagingLinkFields{
		DefaultModelRef:    &modelRef,
		FavouriteModelRefs: &favs2,
		AlertPrefs:         &alert,
		FullsendTTLSeconds: &ttl,
		QuietHoursStart:    &qhStart,
		QuietHoursEnd:      &qhEnd,
		QuietHoursTZ:       &qhTZ,
	})
	if err != nil {
		t.Fatalf("update link: %v", err)
	}
	if updatedLink.DefaultModelRef == nil || *updatedLink.DefaultModelRef != modelRef {
		t.Errorf("default_model_ref not persisted: %+v", updatedLink)
	}
	if updatedLink.FullsendTTLSeconds != 3600 || updatedLink.QuietHoursTZ != "UTC" {
		t.Errorf("ttl/quiet hours not persisted: %+v", updatedLink)
	}

	// Thread + revoke deactivates threads; revoke is idempotent.
	threadRef := "T-CRUD"
	if _, err := db.CreateMessagingThread(ctx, ttx.Tx, tenantID, db.MessagingThreadRow{
		ID: db.NewID(), TenantID: tenantID, LinkID: link.ID,
		PlatformThreadRef: &threadRef, ConversationID: "conv-crud",
	}); err != nil {
		t.Fatalf("create thread: %v", err)
	}
	revoked, err := db.RevokeMessagingLink(ctx, ttx.Tx, tenantID, link.ID)
	if err != nil {
		t.Fatalf("revoke link: %v", err)
	}
	if revoked.RevokedAt == nil {
		t.Error("revoked_at not stamped")
	}
	var active bool
	if err := ttx.Tx.QueryRow(ctx,
		`SELECT active FROM messaging_threads WHERE tenant_id = $1 AND link_id = $2`, tenantID, link.ID,
	).Scan(&active); err != nil {
		t.Fatalf("read thread active: %v", err)
	}
	if active {
		t.Error("revoke did not deactivate the thread")
	}
	if _, err := db.RevokeMessagingLink(ctx, ttx.Tx, tenantID, link.ID); err != nil {
		t.Errorf("second revoke = %v, want idempotent nil", err)
	}

	// Seen dedupe + prune clamp. msg-1h must SURVIVE the 24h-clamped prune (without the clamp,
	// olderThan=1m would take it too); msg-3d (72h old) must be deleted by it.
	if err := db.RecordMessagingInboundSeen(ctx, ttx.Tx, tenantID, conn.ID, "msg-crud"); err != nil {
		t.Fatalf("record seen: %v", err)
	}
	if err := db.RecordMessagingInboundSeen(ctx, ttx.Tx, tenantID, conn.ID, "msg-crud"); err != nil {
		t.Fatalf("duplicate seen = %v, want ON CONFLICT DO NOTHING", err)
	}
	if _, err := ttx.Tx.Exec(ctx,
		`INSERT INTO messaging_inbound_seen (tenant_id, connection_id, platform_message_id, seen_at)
		 VALUES ($1, $2, 'msg-1h', now() - interval '1 hour'), ($1, $2, 'msg-3d', now() - interval '72 hours')`,
		tenantID, conn.ID); err != nil {
		t.Fatalf("seed aged seen rows: %v", err)
	}
	if n, err := db.PruneMessagingInboundSeen(ctx, ttx.Tx, tenantID, time.Minute); err != nil || n != 1 {
		t.Errorf("prune with olderThan=1m = (%d, %v), want (1, nil) — the 24h clamp must keep the 1h row", n, err)
	}
	if n, err := db.PruneMessagingInboundSeen(ctx, ttx.Tx, tenantID, 48*time.Hour); err != nil || n != 0 {
		t.Errorf("prune with olderThan=48h = (%d, %v), want (0, nil) — only msg-crud and msg-1h remain", n, err)
	}
	var survivors int
	if err := ttx.Tx.QueryRow(ctx,
		`SELECT count(*) FROM messaging_inbound_seen WHERE tenant_id = $1 AND connection_id = $2`,
		tenantID, conn.ID).Scan(&survivors); err != nil {
		t.Fatalf("count survivors: %v", err)
	}
	if survivors != 2 {
		t.Errorf("survivors = %d, want 2 (msg-crud + msg-1h)", survivors)
	}

	// Fullsend grant: upsert is stable per conversation; the expiry sweep deletes the EXPIRED row
	// and must leave a re-granted (unexpired) row alone.
	expiredAt := time.Now().Add(-time.Hour)
	g1, err := db.UpsertMessagingFullsendGrant(ctx, ttx.Tx, tenantID, db.MessagingFullsendGrantRow{
		ID: db.NewID(), TenantID: tenantID, ConversationID: "conv-crud", LinkID: link.ID,
		ExpiresAt: expiredAt,
	})
	if err != nil {
		t.Fatalf("upsert grant: %v", err)
	}
	g2, err := db.UpsertMessagingFullsendGrant(ctx, ttx.Tx, tenantID, db.MessagingFullsendGrantRow{
		ID: db.NewID(), TenantID: tenantID, ConversationID: "conv-crud", LinkID: link.ID,
		ExpiresAt: expiredAt,
	})
	if err != nil {
		t.Fatalf("re-upsert grant: %v", err)
	}
	if g1.ID != g2.ID {
		t.Errorf("upsert replaced the row id: %q then %q", g1.ID, g2.ID)
	}
	deleted, err := db.DeleteExpiredMessagingFullsendGrants(ctx, ttx.Tx, time.Now())
	if err != nil {
		t.Fatalf("delete expired grants: %v", err)
	}
	found := false
	for _, d := range deleted {
		if d.ConversationID == "conv-crud" {
			found = true
		}
	}
	if !found {
		t.Error("expiry sweep did not find the expired grant")
	}
	// Re-grant after the sweep: a NEW row, and the next sweep must not touch it.
	g3, err := db.UpsertMessagingFullsendGrant(ctx, ttx.Tx, tenantID, db.MessagingFullsendGrantRow{
		ID: db.NewID(), TenantID: tenantID, ConversationID: "conv-crud", LinkID: link.ID,
		ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("re-grant after sweep: %v", err)
	}
	if g3.ID == g1.ID {
		t.Errorf("post-sweep grant reused the swept row id %q", g1.ID)
	}
	deleted2, err := db.DeleteExpiredMessagingFullsendGrants(ctx, ttx.Tx, time.Now())
	if err != nil {
		t.Fatalf("second expiry sweep: %v", err)
	}
	for _, d := range deleted2 {
		if d.ConversationID == "conv-crud" {
			t.Error("second sweep deleted the unexpired re-grant")
		}
	}

	// Pairing code: unique hash. Its own txs — a unique violation aborts the tx it ran in, and
	// the sections AFTER this one (second thread, cascade delete) need a clean ttx.
	ptx3, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin pairing tx: %v", err)
	}
	if err := db.CreateMessagingPairingCode(ctx, ptx3.Tx, tenantID, db.NewID(), conn.ID,
		"hash-crud", "ident-crud", time.Now().Add(time.Hour)); err != nil {
		_ = ptx3.Rollback(ctx)
		t.Fatalf("create pairing code: %v", err)
	}
	if err := ptx3.Commit(ctx); err != nil {
		t.Fatalf("commit pairing code: %v", err)
	}
	ptx4, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin pairing tx 2: %v", err)
	}
	if err := db.CreateMessagingPairingCode(ctx, ptx4.Tx, tenantID, db.NewID(), conn.ID,
		"hash-crud", "ident-crud", time.Now().Add(time.Hour)); err == nil {
		t.Error("duplicate code_hash accepted, want unique violation")
	}
	_ = ptx4.Rollback(ctx)

	// Model resolution reads the link default through the active thread.
	if _, err := db.CreateMessagingThread(ctx, ttx.Tx, tenantID, db.MessagingThreadRow{
		ID: db.NewID(), TenantID: tenantID, LinkID: link.ID, ConversationID: "conv-crud-2",
	}); err != nil {
		t.Fatalf("create second thread: %v", err)
	}
	// The first link is revoked, so its default must NOT resolve; un-revoke state is not part of
	// the helper surface, so assert the revoked link resolves ErrNotFound.
	if _, err := db.MessagingLinkDefaultModelForConversation(ctx, ttx.Tx, tenantID, "conv-crud"); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("revoked link default resolved = %v, want ErrNotFound", err)
	}

	// Delete cascades to links/threads/codes/deliveries/grants/seen.
	if err := db.DeleteMessagingConnection(ctx, ttx.Tx, tenantID, conn.ID); err != nil {
		t.Fatalf("delete connection: %v", err)
	}
	for _, tbl := range msgTables {
		if tbl == "messaging_connections" {
			continue
		}
		var n int
		if err := ttx.Tx.QueryRow(ctx,
			`SELECT count(*) FROM `+tbl+` WHERE tenant_id = $1`, tenantID).Scan(&n); err != nil {
			t.Fatalf("cascade count %s: %v", tbl, err)
		}
		if n != 0 {
			t.Errorf("%s: %d rows survived the connection delete (cascade broken)", tbl, n)
		}
	}

	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
}