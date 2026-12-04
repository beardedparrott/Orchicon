package db_test

// conversation_preview_utf8_test.go — a conversation preview must ALWAYS be valid UTF-8.
//
// THE DEFECT THIS PINS: LastMessagePreview cut the newest user message with content[:120] — a
// BYTE offset. A message whose byte 120 fell inside a multibyte glyph produced an invalid-UTF-8
// preview; protobuf refuses to marshal a `string` field holding invalid UTF-8, so the ENTIRE
// ListConversations response failed with `internal: marshal message: ... invalid UTF-8` and every
// conversation disappeared from the web app and the TUI rail. The data was never lost — only the
// read was broken.
//
//	export ORCHICON_TEST_DSN='postgres://.../orchicon_test?sslmode=disable'
//	go test ./internal/db/ -run TestLastMessagePreviewIsValidUTF8 -v

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestLastMessagePreviewIsValidUTF8(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()
	const tenant = "tnt_dev"
	const convID = "01ZZUTF8PREVIEWPROBE00001"
	const msgID = "01ZZUTF8PREVIEWPROBE00002"

	// 119 ASCII bytes then a 3-byte em dash: byte 120 (0-based index 119) is the em dash's FIRST
	// byte, so content[:120] ends with a lone 0xE2 — exactly the production shape.
	content := strings.Repeat("a", 119) + "—" + " tail"

	ttx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin tenant tx: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		cleanup, err := pool.BeginTenantTx(ctx, tenant)
		if err != nil {
			t.Errorf("cleanup: begin: %v", err)
			return
		}
		if _, err := cleanup.Exec(ctx, `DELETE FROM ask_orchicon_messages WHERE tenant_id = $1 AND id = $2`, tenant, msgID); err != nil {
			t.Errorf("cleanup: delete message: %v", err)
		}
		if _, err := cleanup.Exec(ctx, `DELETE FROM ask_orchicon_conversations WHERE tenant_id = $1 AND id = $2`, tenant, convID); err != nil {
			t.Errorf("cleanup: delete conversation: %v", err)
		}
		if err := cleanup.Commit(ctx); err != nil {
			t.Errorf("cleanup: commit: %v", err)
		}
	})

	if _, err := ttx.Exec(ctx,
		`INSERT INTO ask_orchicon_conversations (id, tenant_id, title, model_ref) VALUES ($1, $2, 'utf8 probe', '')`,
		convID, tenant); err != nil {
		t.Fatalf("insert conversation: %v", err)
	}
	if _, err := ttx.Exec(ctx,
		`INSERT INTO ask_orchicon_messages (id, tenant_id, conversation_id, role, content) VALUES ($1, $2, $3, 'user', $4)`,
		msgID, tenant, convID, content); err != nil {
		t.Fatalf("insert message: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit fixture: %v", err)
	}

	rtx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin read tx: %v", err)
	}
	defer rtx.Rollback(ctx)

	preview, err := db.LastMessagePreview(ctx, rtx.Tx, tenant, convID)
	if err != nil {
		t.Fatalf("LastMessagePreview: %v", err)
	}
	if !utf8.ValidString(preview) {
		t.Fatalf("preview is NOT valid UTF-8 (protobuf will refuse the whole list): %q", preview)
	}
	if len(preview) > 120 {
		t.Fatalf("preview is %d bytes, cap is 120", len(preview))
	}
	if preview != strings.Repeat("a", 119) {
		t.Fatalf("preview = %q, want 119 'a' bytes with the split rune dropped", preview)
	}
}
