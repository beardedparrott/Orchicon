package mcpsettings_test

// resolve_conversation_denylist_test.go — THE PER-CONVERSATION MCP TOGGLE'S BACK END (AC5).
//
// A conversation must be able to switch one of its project's MCP servers off WITHOUT touching the project's
// own `enabled` flag. The mechanism is the same denylist the run scope already applies to a work item, so
// what this test pins is the three claims that make it safe:
//
//  1. the denied server leaves the resolution and is reported in Excluded (NOT Disabled — that field means
//     the row's own enabled flag, a different decision);
//  2. ANOTHER CONVERSATION IN THE SAME PROJECT still sees it — the toggle is per conversation;
//  3. the server row's `enabled` column is UNCHANGED — the denylist is not a write to the project's config.

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	assets "github.com/beardedparrott/orchicon"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/mcpclient"
	"github.com/beardedparrott/orchicon/internal/mcpsettings"
	"github.com/beardedparrott/orchicon/internal/migrate"
)

// denyFixture is the tenant/project/conversations a denylist test runs against.
type denyFixture struct {
	pool    *db.Pool
	tenant  string
	project db.ProjectRow
	c1      db.ConversationRow
	c2      db.ConversationRow
	a       db.MCPServerRow
	b       db.MCPServerRow
}

func newDenyFixture(t *testing.T) denyFixture {
	t.Helper()
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed conversation-denylist test")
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
	// UNIQUE PER RUN: a fixed tenant id makes concurrent test processes contend on the tenants row.
	tenantID := "tnt_convdeny_" + db.NewID()[10:22]
	if err := db.SeedDevTenant(ctx, pool, tenantID); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	t.Cleanup(func() {
		c := context.Background()
		tx, err := pool.BeginTenantTx(c, tenantID)
		if err != nil {
			return
		}
		defer tx.Rollback(c)
		_, _ = tx.Exec(c, `DELETE FROM mcp_servers WHERE tenant_id=$1`, tenantID)
		_, _ = tx.Exec(c, `DELETE FROM ask_orchicon_conversations WHERE tenant_id=$1`, tenantID)
		_, _ = tx.Exec(c, `DELETE FROM projects WHERE tenant_id=$1`, tenantID)
		_ = tx.Commit(c)
	})

	tx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)

	proj, err := db.CreateProject(ctx, tx.Tx, db.ProjectRow{
		ID: db.NewID(), TenantID: tenantID, Name: "Conversation Denylist",
		Slug: "conv-deny-" + db.NewID()[10:22], Status: "active", Goals: []byte("{}"),
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	mkConv := func(title string) db.ConversationRow {
		row, err := db.CreateConversation(ctx, tx.Tx, db.ConversationRow{
			ID: db.NewID(), TenantID: tenantID, Title: title, ProjectID: proj.ID,
		})
		if err != nil {
			t.Fatalf("create conversation %q: %v", title, err)
		}
		return row
	}
	c1, c2 := mkConv("denylist probe"), mkConv("control conversation")

	upsert := func(name string) db.MCPServerRow {
		row, err := db.UpsertMCPServer(ctx, tx.Tx, db.MCPServerRow{
			ID: db.NewID(), TenantID: tenantID, Name: name, Transport: "stdio",
			Command: "npx", Args: []string{"-y", name},
			Enabled: true, InstallStatus: "not_installed",
			ProjectID: proj.ID,
		})
		if err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		return row
	}
	a, b := upsert("server-alpha"), upsert("server-beta")
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit fixture: %v", err)
	}
	return denyFixture{pool: pool, tenant: tenantID, project: proj, c1: c1, c2: c2, a: a, b: b}
}

// setDenylist writes the conversation's denylist (a fresh tx per call, as the UI does).
func (f denyFixture) setDenylist(t *testing.T, convID string, ids []string) {
	t.Helper()
	ctx := context.Background()
	tx, err := f.pool.BeginTenantTx(ctx, f.tenant)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	payload, err := json.Marshal(ids)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := db.SetConversationDisabledMCPServers(ctx, tx.Tx, f.tenant, convID, payload); err != nil {
		t.Fatalf("SetConversationDisabledMCPServers(%s): %v", convID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func (f denyFixture) resolve(t *testing.T, convID string) mcpclient.Resolution {
	t.Helper()
	r, err := mcpsettings.NewResolver(f.pool).ResolveScope(
		withTenant(context.Background(), f.tenant),
		mcpclient.ScopeRef{Kind: mcpclient.ScopeConversation, ProjectID: f.project.ID, ConversationID: convID},
	)
	if err != nil {
		t.Fatalf("ResolveScope(conversation %s): %v", convID, err)
	}
	return r
}

func (f denyFixture) serverRow(t *testing.T, id string) db.MCPServerRow {
	t.Helper()
	ctx := context.Background()
	tx, err := f.pool.BeginTenantTx(ctx, f.tenant)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	row, err := db.GetMCPServer(ctx, tx.Tx, f.tenant, id)
	if err != nil {
		t.Fatalf("GetMCPServer(%s): %v", id, err)
	}
	return row
}

func resolvedHas(r mcpclient.Resolution, id string) bool {
	for _, s := range r.Servers {
		if s.Spec.ID == id || s.EntryID == id {
			return true
		}
	}
	return false
}

func resolvedIDs(r mcpclient.Resolution) []string {
	out := make([]string, 0, len(r.Servers))
	for _, s := range r.Servers {
		out = append(out, s.Spec.ID)
	}
	return out
}

func TestResolveConversationHonoursConversationDenylist(t *testing.T) {
	f := newDenyFixture(t)

	// BASELINE: with an empty denylist both conversations resolve BOTH project servers. This is the state a
	// conversation is in until the operator touches the toggle — and a test that skips it would pass on a
	// resolver that excluded everything.
	for _, conv := range []db.ConversationRow{f.c1, f.c2} {
		r := f.resolve(t, conv.ID)
		if got := resolvedIDs(r); len(got) != 2 {
			t.Fatalf("baseline resolution for %s = %v; want both project servers", conv.ID, got)
		}
		if len(r.Excluded) != 0 {
			t.Fatalf("baseline excluded %v; want nothing", r.Excluded)
		}
	}

	// THE TOGGLE: conversation 1 denies server-alpha, BY ID.
	f.setDenylist(t, f.c1.ID, []string{f.a.ID})

	r1 := f.resolve(t, f.c1.ID)
	if resolvedHas(r1, f.a.ID) {
		t.Fatalf("conversation 1 still resolves the server its operator denied: %v", resolvedIDs(r1))
	}
	if !resolvedHas(r1, f.b.ID) {
		t.Errorf("conversation 1 lost a server it never denied: %v", resolvedIDs(r1))
	}
	if len(r1.Excluded) != 1 || r1.Excluded[0] != f.a.ID {
		t.Fatalf("conversation 1 reports Excluded=%v; want [%s]", r1.Excluded, f.a.ID)
	}
	// Excluded, NOT Disabled: Disabled means the row's own `enabled` flag, a different decision. Reporting a
	// per-conversation choice there would make ask_mcp_tools and the logs unable to tell them apart.
	if len(r1.Disabled) != 0 {
		t.Errorf("a per-conversation choice leaked into Disabled=%v; it belongs in Excluded", r1.Disabled)
	}

	// THE OTHER CONVERSATION IS UNAFFECTED — the toggle is per conversation, which is the whole ask.
	r2 := f.resolve(t, f.c2.ID)
	if got := resolvedIDs(r2); len(got) != 2 {
		t.Fatalf("conversation 2 in the SAME project resolves %v; want both servers — the denylist leaked "+
			"across conversations", got)
	}
	if len(r2.Excluded) != 0 {
		t.Errorf("conversation 2 reports Excluded=%v; want nothing", r2.Excluded)
	}

	// THE PROJECT'S OWN CONFIG IS UNTOUCHED — the denylist is not a write to the server row.
	row := f.serverRow(t, f.a.ID)
	if !row.Enabled {
		t.Fatal("the per-conversation toggle turned the server's own enabled flag off; every other " +
			"conversation in the project just lost a server")
	}
	if row.ProjectID != f.project.ID {
		t.Errorf("server row moved to project %q; want %q", row.ProjectID, f.project.ID)
	}
}

// TestResolveConversationDenylistMatchesByName pins the inherited denySet behaviour: the toggle stores ids,
// but a name in the list excludes the row too (case-insensitively), so a hand-written or stale denylist
// still applies rather than silently turning back on.
func TestResolveConversationDenylistMatchesByName(t *testing.T) {
	f := newDenyFixture(t)
	f.setDenylist(t, f.c1.ID, []string{"SERVER-ALPHA"})

	r := f.resolve(t, f.c1.ID)
	if resolvedHas(r, f.a.ID) {
		t.Fatalf("a denylist holding the server's NAME did not exclude it: %v", resolvedIDs(r))
	}
	if len(r.Excluded) != 1 || r.Excluded[0] != f.a.ID {
		t.Fatalf("Excluded=%v; want the row reported by its ID", r.Excluded)
	}
	if !resolvedHas(r, f.b.ID) {
		t.Errorf("name-matched exclusion also dropped the other server: %v", resolvedIDs(r))
	}
}

// TestResolveConversationWithoutDenylistIsUnchanged is the regression guard on the change: a conversation
// that never used the toggle must resolve EXACTLY what it resolved before this column existed.
func TestResolveConversationWithoutDenylistIsUnchanged(t *testing.T) {
	f := newDenyFixture(t)
	r := f.resolve(t, f.c1.ID)
	if got := resolvedIDs(r); len(got) != 2 {
		t.Fatalf("an untouched conversation resolves %v; want both project servers", got)
	}
	if len(r.Excluded) != 0 || len(r.Disabled) != 0 {
		t.Fatalf("an untouched conversation reports Excluded=%v Disabled=%v; want both empty", r.Excluded, r.Disabled)
	}
	// AND THE PROJECT SCOPE (which the same resolver serves) is not filtered by any conversation's list.
	pr, err := mcpsettings.NewResolver(f.pool).ResolveScope(
		withTenant(context.Background(), f.tenant),
		mcpclient.ScopeRef{Kind: mcpclient.ScopeProject, ProjectID: f.project.ID},
	)
	if err != nil {
		t.Fatalf("ResolveScope(project): %v", err)
	}
	if got := resolvedIDs(pr); len(got) != 2 {
		t.Fatalf("the project scope resolves %v; want both servers", got)
	}
}

func TestResolveConversationAllowlistEnablesProjectDisabledServer(t *testing.T) {
	f := newDenyFixture(t)
	ctx := context.Background()
	tx, err := f.pool.BeginTenantTx(ctx, f.tenant)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	row := f.a
	row.Enabled = false
	if _, err := db.UpsertMCPServer(ctx, tx.Tx, row); err != nil {
		t.Fatalf("disable server a: %v", err)
	}
	payload, _ := json.Marshal([]string{f.a.ID})
	if _, err := db.SetConversationEnabledMCPServers(ctx, tx.Tx, f.tenant, f.c1.ID, payload); err != nil {
		t.Fatalf("SetConversationEnabledMCPServers: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// c1 enables server a for itself without touching the project row or c2.
	r1 := f.resolve(t, f.c1.ID)
	if !resolvedHas(r1, f.a.ID) {
		t.Fatalf("c1 did not resolve project-disabled server in enabled_mcp_servers: %v", resolvedIDs(r1))
	}
	r2 := f.resolve(t, f.c2.ID)
	if resolvedHas(r2, f.a.ID) {
		t.Fatalf("c2 resolved project-disabled server without allowlist: %v", resolvedIDs(r2))
	}
	if f.serverRow(t, f.a.ID).Enabled {
		t.Fatal("project server row was mutated to enabled=true")
	}
}
