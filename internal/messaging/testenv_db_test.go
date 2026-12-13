// testenv_db_test.go — the shared DB-backed test environment for the messaging epic (task 2
// onward): a fresh tenant + identities + roles + connection per test, with cleanup. Skipped unless
// ORCHICON_TEST_DSN is set (pattern from service_db_test.go).
package messaging

import (
	"context"
	"os"
	"sync"
	"testing"

	assets "github.com/beardedparrott/orchicon"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/migrate"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// testMigrateOnce applies the shared migrations once per test process.
var testMigrateOnce sync.Once

// msgTestEnv is one test's isolated world inside the shared test database.
type msgTestEnv struct {
	pool     *db.Pool
	tenantID string
	// connID is a messaging connection of the tenant (disabled; tests drive the sink directly).
	connID string
}

// newMsgTestEnv opens the pool, applies the shared migrations once per process (idempotent),
// and seeds a fresh tenant per test.
func newMsgTestEnv(t *testing.T) *msgTestEnv {
	t.Helper()
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed messaging pairing test")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	t.Cleanup(pool.Close)

	testMigrateOnce.Do(func() {
		if err := migrate.Run(ctx, pool, assets.MigrationsFS, assets.MigrationsDir); err != nil {
			t.Fatalf("apply migrations: %v", err)
		}
	})

	tenantID := "tnt_msg2_" + db.NewID()
	if _, err := pool.Pool.Exec(ctx,
		`INSERT INTO tenants (id, slug, name, status) VALUES ($1,$2,$3,'active')`,
		tenantID, tenantID, "Messaging pairing test"); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	env := &msgTestEnv{pool: pool, tenantID: tenantID}

	// Cleanup: every table this env wrote, in FK-safe order. connections cascade to links, codes,
	// threads and deliveries.
	t.Cleanup(func() {
		ptx, perr := pool.BeginTenantTx(context.Background(), tenantID)
		if perr == nil {
			_, _ = ptx.Exec(context.Background(), `DELETE FROM audit_events WHERE tenant_id = $1`, tenantID)
			_, _ = ptx.Exec(context.Background(), `DELETE FROM messaging_connections WHERE tenant_id = $1`, tenantID)
			_, _ = ptx.Exec(context.Background(), `DELETE FROM role_bindings WHERE tenant_id = $1`, tenantID)
			_, _ = ptx.Exec(context.Background(), `DELETE FROM roles WHERE tenant_id = $1`, tenantID)
			_ = ptx.Commit(context.Background())
		}
		_, _ = pool.Pool.Exec(context.Background(), `DELETE FROM identities WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Pool.Exec(context.Background(), `DELETE FROM tenants WHERE id = $1`, tenantID)
	})

	// One disabled connection; tests drive in.SinkFor directly, the Manager is not involved.
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	conn, err := db.CreateMessagingConnection(ctx, ttx.Tx, tenantID, db.MessagingConnectionRow{
		ID:          "conn_" + db.NewID(),
		TenantID:    tenantID,
		Kind:        channels.KindSlack,
		DisplayName: "test",
		Enabled:     false,
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("create connection: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	env.connID = conn.ID
	return env
}

// connConfig returns the channels config the tests feed to SinkFor.
func (e *msgTestEnv) connConfig() channels.ConnectionConfig {
	return channels.ConnectionConfig{ID: e.connID, TenantID: e.tenantID, Kind: channels.KindSlack}
}

// seedIdentity creates one identity with a display name and returns its id.
func (e *msgTestEnv) seedIdentity(t *testing.T, name string) string {
	t.Helper()
	id := "idn_" + db.NewID()
	if _, err := e.pool.Pool.Exec(context.Background(),
		`INSERT INTO identities (id, tenant_id, subject, display_name) VALUES ($1,$2,$3,$4)`,
		id, e.tenantID, "subject-"+id, name); err != nil {
		t.Fatalf("seed identity %s: %v", name, err)
	}
	return id
}

// seedRole creates a role with the given entitlements and returns its id.
func (e *msgTestEnv) seedRole(t *testing.T, name string, ents []string) string {
	t.Helper()
	ctx := context.Background()
	ttx, err := e.pool.BeginTenantTx(ctx, e.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	role, err := db.CreateRole(ctx, ttx.Tx, db.RoleRow{
		TenantID:     e.tenantID,
		Name:         name,
		Entitlements: ents,
	})
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	return role.ID
}

// bind attaches a role to an identity.
func (e *msgTestEnv) bind(t *testing.T, identityID, roleID string) {
	t.Helper()
	ctx := context.Background()
	ttx, err := e.pool.BeginTenantTx(ctx, e.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	if _, err := db.CreateRoleBinding(ctx, ttx.Tx, db.RoleBindingRow{
		TenantID:   e.tenantID,
		IdentityID: identityID,
		RoleID:     roleID,
	}); err != nil {
		t.Fatalf("bind role: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

// updateRole replaces a role's entitlements (the AC4 promotion path).
func (e *msgTestEnv) updateRole(t *testing.T, roleID string, ents []string) {
	t.Helper()
	ctx := context.Background()
	ttx, err := e.pool.BeginTenantTx(ctx, e.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	if _, err := db.UpdateRole(ctx, ttx.Tx, e.tenantID, roleID, "member", ents, -1); err != nil {
		t.Fatalf("update role: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

// asCaller returns an RPC caller context (tenant + identity with "*") for the given identity.
func (e *msgTestEnv) asCaller(identityID string) context.Context {
	ctx := tenant.WithID(context.Background(), e.tenantID)
	ctx = auth.WithIdentity(ctx, auth.ResolvedIdentity{
		IdentityID:   identityID,
		TenantID:     e.tenantID,
		Entitlements: []string{"*"},
		IsAdmin:      true,
		AuthMethod:   "dev",
	})
	return ctx
}

// --- test doubles ---------------------------------------------------------------

// countingSink records Deliver calls and the context each carried.
type countingSink struct {
	mu    sync.Mutex
	calls int
	ctxs  []context.Context
}

func (c *countingSink) Deliver(ctx context.Context, _ channels.InboundEvent) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.ctxs = append(c.ctxs, ctx)
	return nil
}

func (c *countingSink) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *countingSink) lastCtx(t *testing.T) context.Context {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.ctxs) == 0 {
		t.Fatal("countingSink received no Deliver call")
	}
	return c.ctxs[len(c.ctxs)-1]
}
