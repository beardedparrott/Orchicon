package messaging

// bridge_files_test.go — no-DB unit tests for the inbound file path (task 4/11): the cap rule and
// the double size check. The DB-backed end-to-end test lives in bridge_files_db_test.go.

import (
	"bytes"
	"context"
	"testing"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
)

func TestInboundFileCap(t *testing.T) {
	cases := []struct {
		maxFile int64
		want    int64
	}{
		{0, maxInboundFileBytes},              // platform silent → 50MB cap binds
		{-1, maxInboundFileBytes},             // negative → same
		{1 << 20, 1 << 20},                    // platform stricter → platform binds
		{200 << 20, maxInboundFileBytes},      // platform looser → attachment cap binds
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
