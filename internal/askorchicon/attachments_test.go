package askorchicon

// attachments_test.go — task 4/11: the shared StoreAttachment path. The RPC UploadAttachment and the
// messaging bridge's StoreChannelAttachment both go through it, so its contract (ref scheme, name
// sanitisation, size cap, unavailable-store sentinel) is pinned here without a database.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/beardedparrott/orchicon/internal/blobstore"
)

// newAttachTestService builds the minimum Service StoreAttachment touches (no pool → no audit).
func newAttachTestService(store blobstore.Store) *Service {
	return &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil)), blobStore: store}
}

func TestStoreAttachmentUsesUploadRefScheme(t *testing.T) {
	store := &fakeBlobStore{}
	s := newAttachTestService(store)

	blob, name, err := s.StoreAttachment(context.Background(), "tnt_1", "conv_1", "app.log", "text/plain", []byte("hello"), "messaging")
	if err != nil {
		t.Fatalf("StoreAttachment: %v", err)
	}
	if name != "app.log" {
		t.Errorf("name = %q, want app.log", name)
	}
	wantRef := "ask_orchicon/tnt_1/conv_1/app.log"
	if blob.Ref != wantRef {
		t.Errorf("ref = %q, want %q", blob.Ref, wantRef)
	}
	if len(store.refs) != 1 || store.refs[0] != wantRef {
		t.Errorf("stored %v, want [%s]", store.refs, wantRef)
	}
	if string(store.bytes[0]) != "hello" {
		t.Errorf("stored bytes = %q, want hello", store.bytes[0])
	}
}

func TestStoreAttachmentSanitisesTraversal(t *testing.T) {
	store := &fakeBlobStore{}
	s := newAttachTestService(store)

	_, name, err := s.StoreAttachment(context.Background(), "tnt_1", "conv_1", "../../etc/passwd", "", []byte("x"), "")
	if err != nil {
		t.Fatalf("StoreAttachment: %v", err)
	}
	if len(store.refs) != 1 {
		t.Fatalf("stored %v, want 1", store.refs)
	}
	ref := store.refs[0]
	if ref != "ask_orchicon/tnt_1/conv_1/passwd" {
		t.Errorf("ref = %q, want the sanitised base name", ref)
	}
	if name != "passwd" {
		t.Errorf("name = %q, want passwd", name)
	}
	// Empty mime defaults to octet-stream.
	if store.mimes[0] != "application/octet-stream" {
		t.Errorf("mime = %q, want application/octet-stream", store.mimes[0])
	}
}

func TestStoreAttachmentRefusesOversize(t *testing.T) {
	store := &fakeBlobStore{}
	s := newAttachTestService(store)

	_, _, err := s.StoreAttachment(context.Background(), "tnt_1", "conv_1", "big.bin", "", make([]byte, MaxAttachmentBytes+1), "")
	if err == nil {
		t.Fatal("an oversize attachment was stored, want refusal")
	}
	if len(store.refs) != 0 {
		t.Errorf("stored %v, want nothing", store.refs)
	}
}

func TestStoreAttachmentNoBlobStore(t *testing.T) {
	s := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	_, _, err := s.StoreAttachment(context.Background(), "tnt_1", "conv_1", "x.png", "image/png", []byte("b"), "")
	if !errors.Is(err, errBlobStoreUnavailable) {
		t.Fatalf("err = %v, want errBlobStoreUnavailable", err)
	}
}

func TestSanitizeAttachmentName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"  shot.png  ", "shot.png"},
		{"a/b/c.txt", "c.txt"},
		{`..\..\evil.dll`, "evil.dll"},
		{"", "attachment"},
		{"..", "attachment"},
		{"....", "attachment"}, // the sanitiser strips every ".." leaving nothing → the default
	}
	for _, c := range cases {
		if got := SanitizeAttachmentName(c.in); got != c.want {
			t.Errorf("SanitizeAttachmentName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
