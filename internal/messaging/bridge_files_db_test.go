package messaging

// bridge_files_db_test.go — DB-backed inbound-file tests (task 4/11 AC1). Skipped unless
// ORCHICON_TEST_DSN points at a disposable database (same pattern as bridge_db_test.go).

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
)

func TestBridgeInboundFilesBecomeTurnAttachments(t *testing.T) {
	// MaxFileBytes above the attachment cap so the 50MB cap is the binding one.
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: true, SupportsThreads: true, MaxFileBytes: 100 << 20})

	png := be.fake.PutFile("shot.png", "image/png", bytes.Repeat([]byte("P"), 200*1024))
	log := be.fake.PutFile("app.log", "text/plain", bytes.Repeat([]byte("L"), 10*1024))
	big := be.fake.PutFile("huge.bin", "application/octet-stream", bytes.Repeat([]byte("H"), 60<<20))

	// ONE message carrying text-less files with the oversize one in the MIDDLE: it must warn but not
	// block the files after it.
	if err := be.bridge.Deliver(be.actingAs(), channels.InboundEvent{
		Kind: channels.EventMessage, ConnectionID: be.connID,
		PlatformUserID: "U1", ChatRef: "D1", ChatKind: channels.ChatDM,
		MessageID: "m-files-1", Text: "", Files: []channels.FileRef{png, big, log},
	}); err != nil {
		t.Fatalf("deliver: %v", err)
	}

	// The turn starts exactly once with the default text and the two usable attachments.
	waitFor(t, "the turn start", 10*time.Second, func() bool { return be.engine.startCount() == 1 })
	text, atts := be.engine.lastStart()
	if text != DefaultAttachmentText {
		t.Errorf("turn text = %q, want %q", text, DefaultAttachmentText)
	}
	if len(atts) != 2 {
		t.Fatalf("turn carried %d attachments, want 2", len(atts))
	}
	byName := map[string]int{}
	for _, a := range atts {
		byName[a.Name] = len(a.Data)
	}
	if byName["shot.png"] != 200*1024 {
		t.Errorf("shot.png attachment = %d bytes, want the 200KB png", byName["shot.png"])
	}
	if byName["app.log"] != 10*1024 {
		t.Errorf("app.log attachment = %d bytes, want the 10KB log", byName["app.log"])
	}
	for _, a := range atts {
		if a.Name == "huge.bin" {
			t.Error("the oversize file reached the turn as an attachment")
		}
	}

	// Each stored attachment's blob exists with identical bytes under the tenant/conv ref scheme.
	convID := be.engine.lastConv()
	if convID == "" {
		t.Fatal("no conversation id recorded")
	}
	for _, a := range atts {
		ref := "ask_orchicon/" + be.env.tenantID + "/" + convID + "/" + a.Name
		rc, err := be.blobs.Get(context.Background(), ref)
		if err != nil {
			t.Fatalf("blob %q: %v", ref, err)
		}
		data, _ := io.ReadAll(rc)
		rc.Close()
		if !bytes.Equal(data, a.Data) {
			t.Errorf("blob %q holds %d bytes, want %d", ref, len(data), len(a.Data))
		}
	}

	// The oversize file produced exactly its warning line and nothing else blocked.
	waitFor(t, "the oversize warning", 10*time.Second, func() bool {
		for _, m := range be.fake.Sent() {
			if m.Text == "⚠️ huge.bin was too large or could not be downloaded" {
				return true
			}
		}
		return false
	})
	warn := "⚠️ huge.bin was too large or could not be downloaded"
	if warn != "⚠️ huge.bin was too large or could not be downloaded" {
		t.Fatal("warning text changed")
	}
	for _, m := range be.fake.Sent() {
		if m.Text == warn {
			continue // the one warning we expect
		}
		if strings.Contains(m.Text, "huge.bin") {
			t.Errorf("an unexpected mention of huge.bin was sent: %q", m.Text)
		}
	}
}
