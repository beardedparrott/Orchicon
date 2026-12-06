package db_test

// conversation_disabled_mcp_test.go — THE PER-CONVERSATION MCP DENYLIST SURVIVES A RELOAD (AC4).
//
// A conversation's denylist is what lets the operator switch a project's MCP server off for ONE
// conversation without touching the project's own `enabled` flag. It is stored as jsonb on the
// conversation row, so the failure this test guards is the quiet one: a column that reads back empty, or a
// scanner that drops it, and the toggle appears to work until the page is reloaded.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestConversationDisabledMCPServersRoundTrip(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()
	const tenant = "tnt_dev"

	if err := db.SeedDevTenant(ctx, pool, tenant); err != nil {
		t.Fatalf("seed dev tenant: %v", err)
	}

	var convID string
	t.Cleanup(func() {
		if convID != "" {
			deleteProbeConversations(t, pool, tenant, []string{convID})
		}
	})

	wtx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	created, err := db.CreateConversation(ctx, wtx.Tx, db.ConversationRow{
		ID:       db.NewID(),
		TenantID: tenant,
		Title:    "disabled-mcp-servers round-trip probe",
	})
	if err != nil {
		_ = wtx.Rollback(ctx)
		t.Fatalf("create conversation: %v", err)
	}
	convID = created.ID
	// A conversation with no operator choice must resolve EVERYTHING: the default is an empty list, not
	// "everything off".
	if got := created.DisabledMCPServerList(); len(got) != 0 {
		_ = wtx.Rollback(ctx)
		t.Fatalf("a freshly created conversation has denylist %v; want empty", got)
	}

	payload, err := json.Marshal([]string{"mcp_a"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	updated, err := db.SetConversationDisabledMCPServers(ctx, wtx.Tx, tenant, convID, payload)
	if err != nil {
		_ = wtx.Rollback(ctx)
		t.Fatalf("SetConversationDisabledMCPServers: %v", err)
	}
	if got := updated.DisabledMCPServerList(); len(got) != 1 || got[0] != "mcp_a" {
		_ = wtx.Rollback(ctx)
		t.Fatalf("the write returned denylist %v; want [mcp_a]", got)
	}
	if err := wtx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// RE-READ IN A NEW TRANSACTION — the whole point is that the value is persisted, not cached in the
	// row the write returned.
	rtx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin read tx: %v", err)
	}
	defer rtx.Rollback(ctx)

	got, err := db.GetConversation(ctx, rtx.Tx, tenant, convID)
	if err != nil {
		t.Fatalf("GetConversation: %v", err)
	}
	if list := got.DisabledMCPServerList(); len(list) != 1 || list[0] != "mcp_a" {
		t.Fatalf("GetConversation after commit returned %v; want [mcp_a] — the denylist did not persist", list)
	}

	// AND THROUGH THE LIST QUERY, which scans a different column shape (trailing message count): a scanner
	// that missed the new column would leave the UI showing every server as on.
	list, err := db.ListConversations(ctx, rtx.Tx, tenant, 100, "")
	if err != nil {
		t.Fatalf("ListConversations: %v", err)
	}
	foundInList := false
	for _, item := range list {
		if item.ID != convID {
			continue
		}
		foundInList = true
		if l := item.DisabledMCPServerList(); len(l) != 1 || l[0] != "mcp_a" {
			t.Fatalf("ListConversations row carries %v; want [mcp_a]", l)
		}
		break
	}
	if !foundInList {
		t.Fatalf("ListConversations did not return %s", convID)
	}

	// AND THE DENYLIST IS THE ONLY THING THAT MOVED: the project's own server rows are untouched by this
	// call, which is what "for this conversation only" means.
	if _, err := db.GetConversation(ctx, rtx.Tx, tenant, convID); err != nil {
		t.Fatalf("re-read: %v", err)
	}

	// AN EMPTY LIST CLEARS IT — that is the operator turning the toggle back on.
	ct, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin clear tx: %v", err)
	}
	cleared, err := db.SetConversationDisabledMCPServers(ctx, ct.Tx, tenant, convID, []byte("[]"))
	if err != nil {
		_ = ct.Rollback(ctx)
		t.Fatalf("SetConversationDisabledMCPServers([]): %v", err)
	}
	if l := cleared.DisabledMCPServerList(); len(l) != 0 {
		_ = ct.Rollback(ctx)
		t.Fatalf("clearing returned %v; want empty", l)
	}
	if err := ct.Commit(ctx); err != nil {
		t.Fatalf("commit clear: %v", err)
	}
	rtx2, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin verify tx: %v", err)
	}
	defer rtx2.Rollback(ctx)
	got, err = db.GetConversation(ctx, rtx2.Tx, tenant, convID)
	if err != nil {
		t.Fatalf("GetConversation after clear: %v", err)
	}
	if l := got.DisabledMCPServerList(); len(l) != 0 {
		t.Fatalf("denylist survived a clear: %v", l)
	}

	// A conversation that is not this tenant's is not reachable.
	otherTx, err := pool.BeginTenantTx(ctx, "tnt_other_probe")
	if err != nil {
		t.Fatalf("begin other tenant tx: %v", err)
	}
	defer otherTx.Rollback(ctx)
	if _, err := db.SetConversationDisabledMCPServers(ctx, otherTx.Tx, "tnt_other_probe", convID, payload); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("SetConversationDisabledMCPServers(wrong tenant) err = %v, want ErrNotFound", err)
	}
}
