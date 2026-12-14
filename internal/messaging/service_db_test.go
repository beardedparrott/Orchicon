package messaging

// service_db_test.go — DB-backed handler test for the MessagingService (AC4): credentials are
// stored in tenant secrets and NEVER appear in any RPC response; audit rows are asserted. Skipped
// unless ORCHICON_TEST_DSN is set.

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect"
	assets "github.com/beardedparrott/orchicon"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/migrate"
	"github.com/beardedparrott/orchicon/internal/secrets"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// fakeRuntime records Sync/Stop calls and reports no live status (the live=false path).
type fakeRuntime struct {
	mu      sync.Mutex
	syncs   []runtimeSync
	stopped []string
}

type runtimeSync struct {
	id      string
	enabled bool
	creds   map[string]string
}

func (f *fakeRuntime) Sync(_ context.Context, cfg channels.ConnectionConfig, enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncs = append(f.syncs, runtimeSync{id: cfg.ID, enabled: enabled, creds: cfg.Credentials})
}

func (f *fakeRuntime) Stop(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, id)
}

func (f *fakeRuntime) Status(string) (channels.Status, bool) { return channels.Status{}, false }

func (f *fakeRuntime) Connector(string) (channels.Connector, bool) { return nil, false }

func (f *fakeRuntime) last() (runtimeSync, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.syncs) == 0 {
		return runtimeSync{}, false
	}
	return f.syncs[len(f.syncs)-1], true
}

// assertNoSecret marshals the response and fails if any secret substring appears in it.
func assertNoSecret(t *testing.T, msg proto.Message, secretSubstrings ...string) {
	t.Helper()
	b, err := protojson.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	for _, s := range secretSubstrings {
		if strings.Contains(string(b), s) {
			t.Errorf("credential value leaked into response %s", s)
		}
	}
}

func TestMessagingServiceHandler(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed messaging handler test")
	}
	ctx0 := context.Background()
	pool, err := db.Open(ctx0, dsn)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := migrate.Run(ctx0, pool, assets.MigrationsFS, assets.MigrationsDir); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	// Fresh tenant per run so audit/secrets state cannot collide with earlier runs. tenant_secrets
	// has an FK to tenants, so the tenant row must exist first.
	tenantID := "tnt_msg_" + db.NewID()
	if _, err := pool.Pool.Exec(ctx0,
		`INSERT INTO tenants (id, slug, name, status) VALUES ($1,$2,$3,'active')`,
		tenantID, tenantID, "Messaging test"); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	// audit_events.actor_identity_id has an FK to identities; the actor
	// identity used below must exist. Unique per run so a crashed earlier
	// run cannot collide on the primary key.
	idnID := "idn_msg_" + db.NewID()
	if _, err := pool.Pool.Exec(ctx0,
		`INSERT INTO identities (id, tenant_id, subject) VALUES ($1,$2,$3)`,
		idnID, tenantID, "messaging-test-subject"); err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	ctx := tenant.WithID(ctx0, tenantID)
	ctx = auth.WithIdentity(ctx, auth.ResolvedIdentity{
		IdentityID: idnID, TenantID: tenantID,
		Entitlements: []string{"*"}, AuthMethod: "dev",
	})

	kek := bytes.Repeat([]byte("K"), 32)
	sec := secrets.New(pool, kek)
	rt := &fakeRuntime{}
	svc := New(pool, sec, rt, nil)

	tok := "xoxb-SECRET-" + db.NewID()
	tokA := "xapp-SECRET-" + db.NewID()
	tok2 := "xoxb-ROTATED-" + db.NewID()

	// Cleanup: audit rows + any surviving secrets for this fresh tenant.
	t.Cleanup(func() {
		ptx, perr := pool.BeginTenantTx(context.Background(), tenantID)
		if perr != nil {
			return
		}
		defer ptx.Rollback(context.Background())
		_, _ = ptx.Exec(context.Background(), `DELETE FROM audit_events WHERE tenant_id = $1`, tenantID)
		_, _ = ptx.Exec(context.Background(), `DELETE FROM tenant_secrets WHERE tenant_id = $1`, tenantID)
		_, _ = ptx.Exec(context.Background(), `DELETE FROM messaging_connections WHERE tenant_id = $1`, tenantID)
		_ = ptx.Commit(context.Background())
		_, _ = pool.Pool.Exec(context.Background(), `DELETE FROM identities WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Pool.Exec(context.Background(), `DELETE FROM tenants WHERE id = $1`, tenantID)
	})

	// --- 1. Create (slack, two credential values, enabled) ---
	created, err := svc.CreateConnection(ctx, connect.NewRequest(&apiv1.CreateConnectionRequest{
		Kind:             "slack",
		DisplayName:      "Test Slack",
		Enabled:          true,
		CredentialValues: map[string]string{"bot_token": tok, "app_token": tokA},
	}))
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	assertNoSecret(t, created.Msg, tok, tokA)
	conn := created.Msg.Connection
	if conn.Kind != "slack" || conn.DisplayName != "Test Slack" || !conn.Enabled {
		t.Errorf("connection fields wrong: %+v", conn)
	}
	if len(conn.Credentials) != 2 {
		t.Fatalf("credentials = %+v, want 2 keys", conn.Credentials)
	}
	botSecretID, appSecretID := "", ""
	for _, c := range conn.Credentials {
		if !c.Owned || c.SecretId == "" {
			t.Errorf("credential %+v must be owned with a secret id", c)
		}
		switch c.Key {
		case "bot_token":
			botSecretID = c.SecretId
		case "app_token":
			appSecretID = c.SecretId
		}
	}
	if botSecretID == "" || appSecretID == "" {
		t.Fatalf("credential keys not both present: %+v", conn.Credentials)
	}
	// The values really are in tenant secrets.
	vals, err := sec.DecryptForInjection(ctx, tenantID, []string{botSecretID, appSecretID})
	if err != nil {
		t.Fatalf("DecryptForInjection: %v", err)
	}
	found := 0
	for _, v := range vals {
		if v == tok || v == tokA {
			found++
		}
	}
	if found != 2 {
		t.Errorf("decrypted values = %v, want the two tokens", vals)
	}
	// The runtime was synced with the credentials (enabled=true).
	last, ok := rt.last()
	if !ok || !last.enabled || last.id != conn.Id || last.creds["bot_token"] != tok {
		t.Errorf("runtime sync after create = %+v (ok=%v)", last, ok)
	}

	// --- 2. List / Update / Status ---
	listed, err := svc.ListConnections(ctx, connect.NewRequest(&apiv1.ListConnectionsRequest{}))
	if err != nil {
		t.Fatalf("ListConnections: %v", err)
	}
	assertNoSecret(t, listed.Msg, tok, tokA)
	if len(listed.Msg.Connections) != 1 || listed.Msg.Connections[0].Id != conn.Id {
		t.Errorf("ListConnections = %+v, want the one connection", listed.Msg.Connections)
	}

	disabled := false
	displayName := "Renamed Slack"
	updated, err := svc.UpdateConnection(ctx, connect.NewRequest(&apiv1.UpdateConnectionRequest{
		Id:               conn.Id,
		DisplayName:      &displayName,
		Enabled:          &disabled,
		CredentialValues: map[string]string{"bot_token": tok2},
	}))
	if err != nil {
		t.Fatalf("UpdateConnection: %v", err)
	}
	assertNoSecret(t, updated.Msg, tok, tokA, tok2)
	if updated.Msg.Connection.DisplayName != "Renamed Slack" || updated.Msg.Connection.Enabled {
		t.Errorf("update did not apply: %+v", updated.Msg.Connection)
	}
	// The rotation reached the secret store.
	rot, err := sec.DecryptForInjection(ctx, tenantID, []string{botSecretID})
	if err != nil {
		t.Fatalf("decrypt after rotation: %v", err)
	}
	rotated := false
	for _, v := range rot {
		if v == tok2 {
			rotated = true
		}
	}
	if !rotated {
		t.Errorf("bot_token not rotated: %v", rot)
	}
	last, _ = rt.last()
	if last.enabled {
		t.Error("runtime sync after disable must have enabled=false")
	}

	st, err := svc.GetConnectionStatus(ctx, connect.NewRequest(&apiv1.GetConnectionStatusRequest{Id: conn.Id}))
	if err != nil {
		t.Fatalf("GetConnectionStatus: %v", err)
	}
	assertNoSecret(t, st.Msg, tok, tokA, tok2)
	if st.Msg.Status.Live {
		t.Error("fake runtime reports no live status; Live must be false")
	}
	if st.Msg.Status.ConnectionId != conn.Id || st.Msg.Status.State == "" {
		t.Errorf("status = %+v", st.Msg.Status)
	}
	if _, err := svc.GetConnectionStatus(ctx, connect.NewRequest(&apiv1.GetConnectionStatusRequest{Id: db.NewID()})); err == nil {
		t.Error("status of a missing connection must be an error")
	}

	// --- 3. Links ---
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	link, err := db.CreateMessagingLink(ctx, ttx.Tx, tenantID, db.MessagingLinkRow{
		ID: db.NewID(), TenantID: tenantID, ConnectionID: conn.Id,
		PlatformUserID: "U-AC4", OrchiconUserID: "ident-ac4",
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("seed link: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	lister, err := svc.ListLinks(ctx, connect.NewRequest(&apiv1.ListLinksRequest{}))
	if err != nil {
		t.Fatalf("ListLinks: %v", err)
	}
	if len(lister.Msg.Links) != 1 || lister.Msg.Links[0].Id != link.ID {
		t.Errorf("ListLinks = %+v, want the seeded link", lister.Msg.Links)
	}

	modelRef := "orchicon/anthropic/claude"
	upd, err := svc.UpdateLink(ctx, connect.NewRequest(&apiv1.UpdateLinkRequest{
		Id:              link.ID,
		DefaultModelRef: &modelRef,
		FavouriteModelRefs: &apiv1.FavouriteModelRefs{Refs: []string{
			modelRef, "orchicon/openai/gpt-5",
		}},
		QuietHours:         &apiv1.MessagingQuietHours{Start: "22:00", End: "07:00", Tz: "UTC"},
		FullsendTtlSeconds: ptr(int32(3600)),
		AlertPrefsJson:     ptr(`{"alerts":true}`),
	}))
	if err != nil {
		t.Fatalf("UpdateLink: %v", err)
	}
	if upd.Msg.Link.DefaultModelRef != modelRef || len(upd.Msg.Link.FavouriteModelRefs) != 2 ||
		upd.Msg.Link.FullsendTtlSeconds != 3600 || upd.Msg.Link.QuietHours.Tz != "UTC" {
		t.Errorf("UpdateLink did not persist: %+v", upd.Msg.Link)
	}

	// Invalid cases: 11 favourites, bad tz, 2-segment ref.
	eleven := &apiv1.FavouriteModelRefs{Refs: []string{
		"a/b/c", "a/b/c2", "a/b/c3", "a/b/c4", "a/b/c5", "a/b/c6",
		"a/b/c7", "a/b/c8", "a/b/c9", "a/b/c10", "a/b/c11",
	}}
	if _, err := svc.UpdateLink(ctx, connect.NewRequest(&apiv1.UpdateLinkRequest{
		Id: link.ID, FavouriteModelRefs: eleven,
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("11 favourites: err = %v, want InvalidArgument", err)
	}
	if _, err := svc.UpdateLink(ctx, connect.NewRequest(&apiv1.UpdateLinkRequest{
		Id:         link.ID,
		QuietHours: &apiv1.MessagingQuietHours{Start: "22:00", End: "07:00", Tz: "Mars/Olympus"},
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("bad tz: err = %v, want InvalidArgument", err)
	}
	badRef := "two/segments"
	if _, err := svc.UpdateLink(ctx, connect.NewRequest(&apiv1.UpdateLinkRequest{
		Id: link.ID, DefaultModelRef: &badRef,
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("2-segment ref: err = %v, want InvalidArgument", err)
	}

	// Revoke: revoked_at set, hidden from ListLinks, UpdateLink refused.
	rev, err := svc.RevokeLink(ctx, connect.NewRequest(&apiv1.RevokeLinkRequest{Id: link.ID}))
	if err != nil {
		t.Fatalf("RevokeLink: %v", err)
	}
	if rev.Msg.Link.RevokedAt == nil {
		t.Error("revoked_at not stamped")
	}
	after, err := svc.ListLinks(ctx, connect.NewRequest(&apiv1.ListLinksRequest{}))
	if err != nil {
		t.Fatalf("ListLinks after revoke: %v", err)
	}
	if len(after.Msg.Links) != 0 {
		t.Errorf("revoked link still listed: %+v", after.Msg.Links)
	}
	withRevoked, err := svc.ListLinks(ctx, connect.NewRequest(&apiv1.ListLinksRequest{IncludeRevoked: true}))
	if err != nil || len(withRevoked.Msg.Links) != 1 {
		t.Errorf("include_revoked = %+v (%v), want 1", withRevoked.Msg.Links, err)
	}
	if _, err := svc.UpdateLink(ctx, connect.NewRequest(&apiv1.UpdateLinkRequest{
		Id: link.ID, DefaultMode: ptr("plan"),
	})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("UpdateLink on revoked: err = %v, want FailedPrecondition", err)
	}

	// --- 4. Delete ---
	if _, err := svc.DeleteConnection(ctx, connect.NewRequest(&apiv1.DeleteConnectionRequest{Id: conn.Id})); err != nil {
		t.Fatalf("DeleteConnection: %v", err)
	}
	rt.mu.Lock()
	stopped := append([]string(nil), rt.stopped...)
	rt.mu.Unlock()
	if len(stopped) == 0 || stopped[len(stopped)-1] != conn.Id {
		t.Errorf("runtime Stop not recorded: %v", stopped)
	}
	if _, err := sec.Get(ctx, tenantID, botSecretID); err == nil {
		t.Error("owned secret survived connection delete")
	}
	if _, err := svc.ListConnections(ctx, connect.NewRequest(&apiv1.ListConnectionsRequest{})); err != nil {
		t.Fatalf("ListConnections after delete: %v", err)
	}

	// --- 5. Audit ---
	for _, tc := range []struct {
		action string
		min    int
	}{
		{"messaging.connection.created", 1},
		{"messaging.connection.updated", 1},
		{"messaging.connection.deleted", 1},
		{"messaging.link.updated", 1},
		{"messaging.link.revoked", 1},
	} {
		rows, err := pool.ListAuditEvents(ctx, tenantID, tc.action, "", "", "", "", 50, time.Time{}, time.Time{})
		if err != nil {
			t.Fatalf("ListAuditEvents %s: %v", tc.action, err)
		}
		if len(rows) < tc.min {
			t.Errorf("audit %s: %d rows, want >= %d", tc.action, len(rows), tc.min)
		}
		for _, r := range rows {
			if bytes.Contains(r.Before, []byte(tok)) || bytes.Contains(r.After, []byte(tok)) ||
				bytes.Contains(r.Before, []byte(tok2)) || bytes.Contains(r.After, []byte(tok2)) {
				t.Errorf("audit %s row leaks a credential value", tc.action)
			}
		}
	}
}

func ptr[T any](v T) *T { return &v }
