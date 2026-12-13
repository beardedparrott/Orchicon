package askorchicon

// model_resolve_db_test.go — DB-backed four-case coverage of the three-step model resolution
// (Messaging epic, task 1 / AC6). Skipped unless ORCHICON_TEST_DSN is set.
//
// Cases: conversation with its own ref → "conversation"; no ref + link with default_model_ref →
// "messaging_link"; no ref + no link default → "tenant_default"; a web-console conversation (no
// link) behaves exactly as before.

import (
	"context"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestModelResolutionFourCases(t *testing.T) {
	pool := chatDBTestPool(t)
	ctx := context.Background()
	tenantID := "tnt_dev"

	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)

	// Ensure the tenant default is set so case 3 has something to fall back to.
	settings, err := db.GetTenantSettings(ctx, ttx.Tx, tenantID)
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	tenantDefault := settings.DefaultAskOrchiconModel
	if tenantDefault == "" {
		settings.DefaultAskOrchiconModel = askTestModelRef
		if _, err := db.UpdateTenantSettings(ctx, ttx.Tx, tenantID, settings); err != nil {
			t.Fatalf("set tenant default: %v", err)
		}
		tenantDefault = askTestModelRef
	}

	// Fixture rows: one connection, one link with a default model, one active thread binding it to
	// a conversation. All rows are deleted in cleanup (cascade handles threads).
	connID := db.NewID()
	linkID := db.NewID()
	linkedConvID := db.NewID()
	unlinkedConvID := db.NewID()

	if _, err := ttx.Tx.Exec(ctx, `INSERT INTO messaging_connections (id, tenant_id, kind, display_name)
		VALUES ($1, $2, 'slack', 'test-conn')`, connID, tenantID); err != nil {
		t.Fatalf("insert connection: %v", err)
	}
	if _, err := ttx.Tx.Exec(ctx, `INSERT INTO messaging_links (id, tenant_id, connection_id, platform_user_id,
			orchicon_user_id, default_model_ref)
		VALUES ($1, $2, $3, 'U-TEST', 'ident-test', 'link/model')`, linkID, tenantID, connID); err != nil {
		t.Fatalf("insert link: %v", err)
	}
	// Linked conversation: NO own model_ref → messaging_link must win.
	if _, err := ttx.Tx.Exec(ctx, `INSERT INTO ask_orchicon_conversations (id, tenant_id, title, model_ref)
		VALUES ($1, $2, 'linked', '')`, linkedConvID, tenantID); err != nil {
		t.Fatalf("insert linked conversation: %v", err)
	}
	if _, err := ttx.Tx.Exec(ctx, `INSERT INTO messaging_threads (id, tenant_id, link_id, conversation_id)
		VALUES ($1, $2, $3, $4)`, db.NewID(), tenantID, linkID, linkedConvID); err != nil {
		t.Fatalf("insert thread: %v", err)
	}
	// Unlinked conversation: NO own model_ref → tenant_default must win.
	if _, err := ttx.Tx.Exec(ctx, `INSERT INTO ask_orchicon_conversations (id, tenant_id, title, model_ref)
		VALUES ($1, $2, 'unlinked', '')`, unlinkedConvID, tenantID); err != nil {
		t.Fatalf("insert unlinked conversation: %v", err)
	}
	t.Cleanup(func() {
		cctx := context.Background()
		ptx, perr := pool.BeginTenantTx(cctx, tenantID)
		if perr != nil {
			return
		}
		_, _ = ptx.Exec(cctx, `DELETE FROM ask_orchicon_conversations WHERE tenant_id = $1 AND id IN ($2, $3)`,
			tenantID, linkedConvID, unlinkedConvID)
		_, _ = ptx.Exec(cctx, `DELETE FROM messaging_connections WHERE tenant_id = $1 AND id = $2`, tenantID, connID)
		_ = ptx.Commit(cctx)
	})

	tests := []struct {
		name    string
		convRef string
		convID  string
		wantRef string
		wantSrc string
	}{
		{"conversation ref wins", "conv/model", unlinkedConvID, "conv/model", "conversation"},
		{"link default when conversation empty", "", linkedConvID, "link/model", "messaging_link"},
		{"tenant default when no link and no conv ref", "", unlinkedConvID, tenantDefault, "tenant_default"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ref, src, err := resolveConversationModel(ctx, ttx.Tx, tenantID, tc.convID, tc.convRef)
			if err != nil {
				t.Fatalf("resolveConversationModel: %v", err)
			}
			if ref != tc.wantRef || src != tc.wantSrc {
				t.Errorf("resolveConversationModel(conv=%q, ref=%q) = (%q, %q), want (%q, %q)",
					tc.convID, tc.convRef, ref, src, tc.wantRef, tc.wantSrc)
			}
		})
	}

	// The web-console conversation (unlinked) must be UNAFFECTED by the messaging machinery: its
	// resolution must equal what the old two-step rule would return.
	ref, src, err := resolveConversationModel(ctx, ttx.Tx, tenantID, unlinkedConvID, "")
	if err != nil {
		t.Fatalf("resolve unlinked: %v", err)
	}
	if src != "tenant_default" || ref != tenantDefault {
		t.Errorf("web-console conversation changed: (%q, %q), want (%q, tenant_default)", ref, src, tenantDefault)
	}
}
