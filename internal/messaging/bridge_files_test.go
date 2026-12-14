package messaging

// bridge_files_test.go — no-DB unit tests for the inbound file path (task 4/11): the cap rule and
// the double size check. The DB-backed end-to-end test lives in bridge_files_db_test.go.

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
	"github.com/beardedparrott/orchicon/internal/db"
)

func TestInboundFileCap(t *testing.T) {
	cases := []struct {
		maxFile int64
		want    int64
	}{
		{0, maxInboundFileBytes},         // platform silent → 50MB cap binds
		{-1, maxInboundFileBytes},        // negative → same
		{1 << 20, 1 << 20},               // platform stricter → platform binds
		{200 << 20, maxInboundFileBytes}, // platform looser → attachment cap binds
	}
	for _, c := range cases {
		if got := inboundFileCap(channels.Limits{MaxFileBytes: c.maxFile}); got != c.want {
			t.Errorf("inboundFileCap(MaxFileBytes=%d) = %d, want %d", c.maxFile, got, c.want)
		}
	}
}

func TestDownloadCappedEnforcesCap(t *testing.T) {
	ctx := context.Background()
	fake := channeltest.NewFakeConnector(channels.Limits{})
	small := fake.PutFile("app.log", "text/plain", bytes.Repeat([]byte("l"), 10*1024))

	// A normal file passes.
	data, mime, err := downloadCapped(ctx, fake, small, 1<<20)
	if err != nil || len(data) != 10*1024 {
		t.Fatalf("downloadCapped(10KB) = %d bytes, err %v", len(data), err)
	}
	if mime != "text/plain" {
		t.Errorf("mime = %q, want text/plain", mime)
	}

	// The reported size refuses the file BEFORE any download.
	huge := fake.PutFile("huge.bin", "application/octet-stream", bytes.Repeat([]byte("h"), 1024))
	huge.Size = 60 << 20 // what a platform would report for a 60MB file
	if _, _, err := downloadCapped(ctx, fake, huge, 50<<20); err == nil {
		t.Fatal("a 60MB reported file passed a 50MB cap")
	}

	// An UNDER-reported size is still cut off by the LimitReader: the connector's body is 1024
	// bytes but the ref claims 0, so only the stream limiter can stop it.
	huge2 := channels.FileRef{ID: huge.ID, Name: "huge.bin", MIME: "application/octet-stream", Size: 0}
	if _, _, err := downloadCapped(ctx, fake, huge2, 32); err == nil {
		t.Fatal("an under-reported 64KB stream passed a 32-byte cap")
	}

	// An unknown ref fails.
	if _, _, err := downloadCapped(ctx, fake, channels.FileRef{ID: "nope"}, 1<<20); err == nil {
		t.Fatal("an unknown file ref passed")
	}

	// A zero cap refuses everything.
	if _, _, err := downloadCapped(ctx, fake, small, 0); err == nil {
		t.Fatal("a zero cap passed")
	}
}

// --- Part C: finalFiles + the over-limit line (no DB) -------------------------------

func TestFinalFilesExtractsBlobURLs(t *testing.T) {
	convID := "conv_9"
	msg := db.MessageRow{Attachments: []byte(`[
		{"name":"chart.png","mime_type":"image/png","size":2048,"url":"/api/v1/blobs/ask_orchicon/t/c/conv_9/chart.png"},
		{"name":"no-url.txt","mime_type":"text/plain","size":10},
		{"name":"logs.zip","mime_type":"application/zip","size":3072,"url":"/api/v1/blobs/ask_orchicon/t/c/conv_9/logs.zip"}
	]`)}
	got := finalFiles(msg, convID)
	if len(got) != 2 {
		t.Fatalf("finalFiles = %d, want 2 (only url entries)", len(got))
	}
	if got[0].Name != "chart.png" || got[0].BlobRef != "ask_orchicon/t/c/conv_9/chart.png" || got[0].ConvID != convID {
		t.Errorf("first file = %+v", got[0])
	}
	if got[1].BlobRef != "ask_orchicon/t/c/conv_9/logs.zip" {
		t.Errorf("second file blob_ref = %q", got[1].BlobRef)
	}
	if finalFiles(db.MessageRow{Attachments: []byte("[]")}, convID) != nil {
		t.Error("an empty attachment array must yield no files")
	}
}

func TestFileTooLargeLineCarriesConsoleLink(t *testing.T) {
	b := &Bridge{opts: BridgeOptions{ConsoleBaseURL: "https://console.example/"}}
	line := b.fileTooLargeLine(filePayload{Name: "big.zip", Size: 2 << 20, ConvID: "conv 9"})
	if !strings.HasPrefix(line, FileLinkPrefix) {
		t.Errorf("line = %q, want the 📎 prefix", line)
	}
	if !strings.Contains(line, "big.zip") || !strings.Contains(line, "2.1 MB") {
		t.Errorf("line = %q, want the name and size", line)
	}
	if !strings.Contains(line, "https://console.example/ask-orchicon?conversationId=conv+9") {
		t.Errorf("line = %q, want the console deep link (trimmed base, escaped id)", line)
	}
}

func TestHumanBytes(t *testing.T) {
	cases := []struct {
		n    int64
		want string
	}{
		{0, "0 B"}, {999, "999 B"}, {1000, "1.0 KB"}, {1500, "1.5 KB"},
		{1_500_000, "1.5 MB"}, {2 << 20, "2.1 MB"},
	}
	for _, c := range cases {
		if got := humanBytes(c.n); got != c.want {
			t.Errorf("humanBytes(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}
