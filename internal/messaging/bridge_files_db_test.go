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

// TestBridgeFinalUploadsFilesAfterText pins task 4/11 AC6: a final reply carrying a PNG and a zip
// uploads BOTH as files, after the text, and a file over the platform limit is replaced by a text
// line with a console deep link.
func TestBridgeFinalUploadsFilesAfterText(t *testing.T) {
	// MaxFileBytes 1MB: chart.png (2KB) and logs.zip (3KB) fit; big.zip (2MB) does not.
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: true, SupportsThreads: true, MaxFileBytes: 1 << 20})

	ctx := context.Background()
	png := bytes.Repeat([]byte("P"), 2*1024)
	zip := bytes.Repeat([]byte("Z"), 3*1024)
	big := bytes.Repeat([]byte("B"), 2<<20)
	for _, f := range []struct {
		name, mime string
		data       []byte
	}{{"chart.png", "image/png", png}, {"logs.zip", "application/zip", zip}, {"big.zip", "application/zip", big}} {
		// The refs the final row's attachments will point at: stored under a msg-scoped path.
		ref := "ask_orchicon/" + be.env.tenantID + "/CONVFINAL/" + f.name
		if _, err := be.blobs.Put(ctx, ref, f.mime, bytes.NewReader(f.data)); err != nil {
			t.Fatalf("put %s: %v", f.name, err)
		}
	}
	// The attachments JSON the final assistant row carries (protoc-gen-go json tags).
	be.engine.mu.Lock()
	be.engine.finalAttachments = []byte(`[
	  {"name":"chart.png","mime_type":"image/png","size":2048,"url":"/api/v1/blobs/ask_orchicon/` + be.env.tenantID + `/CONVFINAL/chart.png"},
	  {"name":"logs.zip","mime_type":"application/zip","size":3072,"url":"/api/v1/blobs/ask_orchicon/` + be.env.tenantID + `/CONVFINAL/logs.zip"},
	  {"name":"big.zip","mime_type":"application/zip","size":2097152,"url":"/api/v1/blobs/ask_orchicon/` + be.env.tenantID + `/CONVFINAL/big.zip"}
	]`)
	be.engine.mu.Unlock()

	be.deliver("m-final-files", "summarise")

	waitFor(t, "both uploads", 15*time.Second, func() bool { return len(be.fake.Uploads()) >= 2 })
	uploads := be.fake.Uploads()
	if len(uploads) != 2 {
		t.Fatalf("uploads = %d (%v), want 2", len(uploads), uploads)
	}
	if uploads[0].Name != "chart.png" || uploads[0].MIME != "image/png" || len(uploads[0].Data) != len(png) {
		t.Errorf("first upload = %+v, want chart.png image/png", uploads[0].Name)
	}
	if uploads[1].Name != "logs.zip" || uploads[1].MIME != "application/zip" || len(uploads[1].Data) != len(zip) {
		t.Errorf("second upload = %v, want logs.zip application/zip", uploads[1].Name)
	}

	// ORDER: every upload happened after the reply text. The reply text is the placeholder SEND
	// followed by the EDITS that replace it; the only SEND allowed after an upload is the
	// over-limit 📎 link line, which is itself a text fallback, not the reply.
	log := be.fake.CallLog()
	firstUpload, lastEdit := -1, -1
	for i, e := range log {
		if strings.HasPrefix(e, "upload:") && firstUpload < 0 {
			firstUpload = i
		}
		if e == "edit" {
			lastEdit = i
		}
	}
	if firstUpload < 0 || firstUpload <= lastEdit {
		t.Errorf("uploads were not after the reply text: call log %v", log)
	}

	// The over-limit file was replaced by the 📎 console deep link line (the link carries the
	// REAL conversation id, which the engine recorded when the turn started).
	convID := be.engine.lastConv()
	waitFor(t, "the over-limit line", 10*time.Second, func() bool {
		for _, m := range be.fake.Sent() {
			if strings.HasPrefix(m.Text, FileLinkPrefix) && strings.Contains(m.Text, "big.zip") &&
				strings.Contains(m.Text, "/ask-orchicon?conversationId="+convID) {
				return true
			}
		}
		return false
	})
	if convID == "" {
		t.Fatal("no conversation recorded")
	}
	for _, m := range be.fake.Sent() {
		if strings.HasPrefix(m.Text, FileLinkPrefix) && !strings.Contains(m.Text, "big.zip") {
			t.Errorf("an unexpected file link line was sent: %q", m.Text)
		}
	}
}
