package askorchicon

// disabled_mcp_test.go — THE PER-CONVERSATION MCP TOGGLE'S RPC (AC4, AC6's write half).
//
// The Scope popover's on/off toggle is this call and nothing else. What it must NOT do is the thing the
// item is careful about: turn a project's server off for EVERYONE. So the assertions here are that an id
// outside the conversation's reach is refused, that an empty list clears rather than blanks, and that the
// value comes back on the conversation the same way it went in — a toggle whose read-back is empty is a
// toggle that silently reverts on reload.

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// denyFixture is a project with two ENABLED MCP servers and two conversations in it — the shape the Scope
// popover renders: the servers belong to the project, and the toggle only ever edits one conversation.
type denyFixture struct {
	pool  *db.Pool
	proj  db.ProjectRow
	conv  db.ConversationRow
	other db.ConversationRow
	alpha db.MCPServerRow
	beta  db.MCPServerRow
}

func newDenyFixture(t *testing.T) denyFixture {
	t.Helper()
	pool := workItemKindTestPool(t)
	ctx := context.Background()
	ttx, err := pool.BeginTenantTx(ctx, workItemKindTestTenant)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	proj, err := db.CreateProject(ctx, ttx.Tx, db.ProjectRow{
		ID: db.NewID(), TenantID: workItemKindTestTenant, Name: "Ask MCP Toggle",
		Slug: "ask-mcp-toggle-" + strings.ToLower(db.NewID()), Status: "active", Goals: []byte("[]"),
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	mkConv := func(title string) db.ConversationRow {
		row, err := db.CreateConversation(ctx, ttx.Tx, db.ConversationRow{
			ID: db.NewID(), TenantID: workItemKindTestTenant, ProjectID: proj.ID, Title: title,
		})
		if err != nil {
			t.Fatalf("create conversation %q: %v", title, err)
		}
		return row
	}
	conv, other := mkConv("toggle probe"), mkConv("control conversation")
	upsert := func(name string) db.MCPServerRow {
		row, err := db.UpsertMCPServer(ctx, ttx.Tx, db.MCPServerRow{
			ID: db.NewID(), TenantID: workItemKindTestTenant, Name: name, Transport: "stdio",
			Command: "npx", Args: []string{"-y", name},
			Enabled: true, InstallStatus: "not_installed", ProjectID: proj.ID,
		})
		if err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		return row
	}
	alpha, beta := upsert("toggle-alpha"), upsert("toggle-beta")
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit fixture: %v", err)
	}
	return denyFixture{pool: pool, proj: proj, conv: conv, other: other, alpha: alpha, beta: beta}
}

// readBack returns the conversation as a fresh read sees it — the toggle must survive a reload, which is
// the whole reason it is a column and not client state.
func (f denyFixture) readBack(t *testing.T) db.ConversationRow {
	t.Helper()
	ctx := context.Background()
	tx, err := f.pool.BeginTenantTx(ctx, workItemKindTestTenant)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer tx.Rollback(ctx)
	row, err := db.GetConversation(ctx, tx.Tx, workItemKindTestTenant, f.conv.ID)
	if err != nil {
		t.Fatalf("GetConversation: %v", err)
	}
	return row
}

func (f denyFixture) set(t *testing.T, convID string, ids []string) (*apiv1.Conversation, error) {
	t.Helper()
	svc := New(f.pool, slog.Default(), nil, nil, nil)
	ctx := tenant.WithID(context.Background(), workItemKindTestTenant)
	resp, err := svc.SetConversationDisabledMCPServers(ctx, connect.NewRequest(
		&apiv1.SetConversationDisabledMCPServersRequest{Id: convID, ServerIds: ids}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Conversation, nil
}

func TestSetConversationDisabledMCPServersRPC(t *testing.T) {
	f := newDenyFixture(t)

	// THE TOGGLE OFF: one of the project's servers, by id, is switched off for this conversation — and the
	// call echoes the conversation carrying the list, which is what the UI reconciles against.
	conv, err := f.set(t, f.conv.ID, []string{f.alpha.ID})
	if err != nil {
		t.Fatalf("SetConversationDisabledMCPServers: %v", err)
	}
	if got := conv.GetDisabledMcpServers(); len(got) != 1 || got[0] != f.alpha.ID {
		t.Fatalf("the response carries %v; want [%s]", got, f.alpha.ID)
	}

	// PERSISTED: a fresh read returns the same list, so the toggle survives a reload and a plane restart.
	if got := f.readBack(t).DisabledMCPServerList(); len(got) != 1 || got[0] != f.alpha.ID {
		t.Fatalf("re-read returned %v; want [%s] — the denylist did not persist", got, f.alpha.ID)
	}

	// REPLACES, NOT APPENDS: setting a different list drops the previous entry.
	conv, err = f.set(t, f.conv.ID, []string{f.beta.ID})
	if err != nil {
		t.Fatalf("SetConversationDisabledMCPServers (replace): %v", err)
	}
	if got := conv.GetDisabledMcpServers(); len(got) != 1 || got[0] != f.beta.ID {
		t.Fatalf("a replace returned %v; want [%s] — the list appends instead of replacing", got, f.beta.ID)
	}

	// AN EMPTY LIST CLEARS IT: that is the operator turning the toggle back on.
	conv, err = f.set(t, f.conv.ID, nil)
	if err != nil {
		t.Fatalf("SetConversationDisabledMCPServers (clear): %v", err)
	}
	if got := conv.GetDisabledMcpServers(); len(got) != 0 {
		t.Fatalf("clearing returned %v; want empty", got)
	}
	if got := f.readBack(t).DisabledMCPServerList(); len(got) != 0 {
		t.Fatalf("the cleared list survived the write: %v", got)
	}
}

// TestSetConversationDisabledMCPServersRejectsUnknownServer is the guard that keeps the denylist honest: an
// id the conversation cannot reach is refused rather than stored, so a stale client cannot leave a
// denylist naming a server that no longer exists — which would silently mask a rename.
func TestSetConversationDisabledMCPServersRejectsUnknownServer(t *testing.T) {
	f := newDenyFixture(t)

	// A well-formed id belonging to no one.
	if _, err := f.set(t, f.conv.ID, []string{"srv_does_not_exist"}); err == nil {
		t.Fatal("an id that is not an MCP server of this conversation was accepted")
	} else if !strings.Contains(err.Error(), "unknown MCP server") {
		t.Fatalf("err = %v; want an 'unknown MCP server' rejection", err)
	}

	// AND AN ID FROM ANOTHER PROJECT's server: reachable to that project, not to this conversation.
	ctx := context.Background()
	tx, err := f.pool.BeginTenantTx(ctx, workItemKindTestTenant)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	foreign, err := db.CreateProject(ctx, tx.Tx, db.ProjectRow{
		ID: db.NewID(), TenantID: workItemKindTestTenant, Name: "Other Project",
		Slug: "other-" + strings.ToLower(db.NewID()), Status: "active", Goals: []byte("[]"),
	})
	if err != nil {
		t.Fatalf("create foreign project: %v", err)
	}
	if _, err := db.UpsertMCPServer(ctx, tx.Tx, db.MCPServerRow{
		ID: db.NewID(), TenantID: workItemKindTestTenant, Name: "someone-else's-server", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "elsewhere"}, Enabled: true, InstallStatus: "not_installed",
		ProjectID: foreign.ID,
	}); err != nil {
		t.Fatalf("upsert foreign server: %v", err)
	}
	foreignRow, err := db.ListMCPServersByOwner(ctx, tx.Tx, workItemKindTestTenant, foreign.ID, "")
	if err != nil || len(foreignRow) == 0 {
		t.Fatalf("list foreign servers: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit foreign: %v", err)
	}
	if _, err := f.set(t, f.conv.ID, []string{foreignRow[0].ID}); err == nil {
		t.Fatal("a server owned by a DIFFERENT project was added to this conversation's denylist")
	}

	// NOTHING WAS WRITTEN by either rejected call.
	if got := f.readBack(t).DisabledMCPServerList(); len(got) != 0 {
		t.Fatalf("a rejected call still wrote %v", got)
	}
}

// TestSetConversationDisabledMCPServersUnknownConversation: an id that is not a conversation is NotFound,
// not an internal error — the client's toggle just stops working for a conversation someone deleted.
func TestSetConversationDisabledMCPServersUnknownConversation(t *testing.T) {
	f := newDenyFixture(t)
	svc := New(f.pool, slog.Default(), nil, nil, nil)
	ctx := tenant.WithID(context.Background(), workItemKindTestTenant)
	if _, err := svc.SetConversationDisabledMCPServers(ctx, connect.NewRequest(
		&apiv1.SetConversationDisabledMCPServersRequest{Id: "conv_not_a_real_one", ServerIds: []string{f.alpha.ID}})); err == nil {
		t.Fatal("a nonexistent conversation was accepted")
	}
}
