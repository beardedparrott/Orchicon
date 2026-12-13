package askorchicon

// turn_media_test.go — AC3: a turn's images are stored to the blob store under
// `ask_orchicon/<tenantID>/<convID>/<msgID>/<name>` and referenced by an apiv1.Attachment the assistant
// message carries.
//
// The persistence is what makes a produced picture survive its turn. Without it every adapter's
// SessionEvent.Media died with the drain loop: the transcript said "I drew it" and held nothing.

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/blobstore"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// mediaTestPNG is the fake image the tests carry. Nothing decodes it.
var mediaTestPNG = []byte("\x89PNG\r\n\x1a\nfake-png-bytes")

// fakeBlobStore records what was stored and hands back refs, so a test can assert the REF shape without
// a real object store.
type fakeBlobStore struct {
	refs   []string
	mimes  []string
	bytes  [][]byte
	failOn string
}

func (f *fakeBlobStore) Put(_ context.Context, ref, mimeType string, r io.Reader) (blobstore.Blob, error) {
	b, _ := io.ReadAll(r)
	if f.failOn != "" && strings.Contains(ref, f.failOn) {
		return blobstore.Blob{}, io.ErrUnexpectedEOF
	}
	f.refs = append(f.refs, ref)
	f.mimes = append(f.mimes, mimeType)
	f.bytes = append(f.bytes, b)
	return blobstore.Blob{Ref: ref, MimeType: mimeType, Size: int64(len(b))}, nil
}

func (f *fakeBlobStore) Get(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func (f *fakeBlobStore) Delete(context.Context, string) error { return nil }

// newMediaTestService builds the minimum Service the media path touches.
func newMediaTestService(store blobstore.Store) *Service {
	return &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil)), blobStore: store}
}

// THE CORE PIN: the bytes land under the tenant/conv/msg-scoped ref and the attachment points at the
// HTTP route with the image type.
func TestStoreTurnMediaWritesBlobsAndAttachments(t *testing.T) {
	store := &fakeBlobStore{}
	s := newMediaTestService(store)
	tm := newTurnMedia()

	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, []scheduler.ChatAttachment{
		{Name: "sprite.png", MimeType: "image/png", Data: mediaTestPNG},
	})

	if len(store.refs) != 1 {
		t.Fatalf("stored %d blobs, want 1", len(store.refs))
	}
	wantRef := "ask_orchicon/tnt_1/conv_1/msg_1/sprite.png"
	if store.refs[0] != wantRef {
		t.Errorf("ref = %q, want %q", store.refs[0], wantRef)
	}
	if string(store.bytes[0]) != string(mediaTestPNG) {
		t.Errorf("stored bytes = %q, want the image", store.bytes[0])
	}

	items := tm.snapshotJSON()
	var atts []*apiv1.Attachment
	if err := json.Unmarshal(items, &atts); err != nil {
		t.Fatalf("snapshot is not an attachment array: %v (%s)", err, items)
	}
	if len(atts) != 1 {
		t.Fatalf("snapshot holds %d attachments, want 1", len(atts))
	}
	att := atts[0]
	if att.Name != "sprite.png" {
		t.Errorf("Name = %q, want sprite.png", att.Name)
	}
	if att.MimeType != "image/png" {
		t.Errorf("MimeType = %q, want image/png", att.MimeType)
	}
	if att.Size != int64(len(mediaTestPNG)) {
		t.Errorf("Size = %d, want %d", att.Size, len(mediaTestPNG))
	}
	if att.Url != "/api/v1/blobs/"+wantRef {
		t.Errorf("Url = %q, want /api/v1/blobs/%s", att.Url, wantRef)
	}
	if att.AttachmentType != "image" {
		t.Errorf("AttachmentType = %q, want image", att.AttachmentType)
	}
}

// SECURITY: a name arrives from a MODEL, so a traversal in it must not become a traversal in the ref.
func TestStoreTurnMediaSanitisesNames(t *testing.T) {
	store := &fakeBlobStore{}
	s := newMediaTestService(store)
	tm := newTurnMedia()

	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, []scheduler.ChatAttachment{
		{Name: "../../etc/passwd", MimeType: "image/png", Data: mediaTestPNG},
		{Name: "", MimeType: "image/png", Data: mediaTestPNG},
	})

	if len(store.refs) != 2 {
		t.Fatalf("stored %d blobs, want 2", len(store.refs))
	}
	for _, ref := range store.refs {
		if strings.Contains(ref, "..") {
			t.Errorf("ref %q carries a traversal", ref)
		}
		if strings.Count(ref, "/") != 4 {
			t.Errorf("ref %q is not tenant/conv/msg/name scoped", ref)
		}
	}
	// An unnamed image gets the deterministic `image<ext>` placeholder, and the per-turn dedupe is what
	// keeps a SECOND unnamed image distinct (image.png, image-1.png) — no counter that a rejected
	// image could leave a gap in.
	if store.refs[1] != "ask_orchicon/tnt_1/conv_1/msg_1/image.png" {
		t.Errorf("an empty name did not get a default: %q", store.refs[1])
	}
}

// A repeated name within one turn must not collide on the same ref.
func TestStoreTurnMediaDedupesRepeatedNames(t *testing.T) {
	store := &fakeBlobStore{}
	s := newMediaTestService(store)
	tm := newTurnMedia()

	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, []scheduler.ChatAttachment{
		{Name: "sprite.png", MimeType: "image/png", Data: mediaTestPNG},
		{Name: "sprite.png", MimeType: "image/png", Data: mediaTestPNG},
	})

	if len(store.refs) != 2 {
		t.Fatalf("stored %d blobs, want 2", len(store.refs))
	}
	if store.refs[0] == store.refs[1] {
		t.Errorf("two pictures shared the ref %q", store.refs[0])
	}
	if !strings.HasSuffix(store.refs[1], "sprite-1.png") {
		t.Errorf("the second sprite.png did not get a -1 suffix: %q", store.refs[1])
	}
}

// The rejection rules: a DISALLOWED type, empty bytes, or an oversize image is dropped rather than
// stored. NOTE (task 4/11): the old version of this test dropped `text/plain` because images were the
// only kind kept; that input is now on the file allow-list and moved to the file tests below.
func TestStoreTurnMediaRejectsDisallowedTypes(t *testing.T) {
	store := &fakeBlobStore{}
	s := newMediaTestService(store)
	tm := newTurnMedia()

	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, []scheduler.ChatAttachment{
		{Name: "payload.exe", MimeType: "application/x-msdownload", Data: []byte("MZ")},
		{Name: "empty.png", MimeType: "image/png", Data: nil},
		{Name: "huge.png", MimeType: "image/png", Data: make([]byte, scheduler.MaxMediaBytes+1)},
		{Name: "good.png", MimeType: "image/png", Data: mediaTestPNG},
	})

	if len(store.refs) != 1 {
		t.Fatalf("stored %d blobs, want only the good one", len(store.refs))
	}
	if !strings.HasSuffix(store.refs[0], "good.png") {
		t.Errorf("stored %q, want the good image", store.refs[0])
	}
}

// Task 4/11 AC2: allow-listed FILE media (a PDF and a text log) is stored like an image, under the
// same ref scheme, and the attachment is typed "pdf"/"file" rather than "image".
func TestStoreTurnMediaKeepsAllowListedFiles(t *testing.T) {
	store := &fakeBlobStore{}
	s := newMediaTestService(store)
	tm := newTurnMedia()

	pdf := []byte("%PDF-1.4 fake")
	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, []scheduler.ChatAttachment{
		{Name: "report.pdf", MimeType: "application/pdf", Data: pdf},
		{Name: "app.log", MimeType: "text/plain", Data: []byte("hello")},
	})

	if len(store.refs) != 2 {
		t.Fatalf("stored %d blobs, want 2", len(store.refs))
	}
	if store.refs[0] != "ask_orchicon/tnt_1/conv_1/msg_1/report.pdf" {
		t.Errorf("ref = %q, want the tenant/conv/msg-scoped pdf", store.refs[0])
	}
	if string(store.bytes[1]) != "hello" {
		t.Errorf("stored bytes = %q, want the log text", store.bytes[1])
	}

	var atts []*apiv1.Attachment
	if err := json.Unmarshal(tm.snapshotJSON(), &atts); err != nil {
		t.Fatalf("snapshot is not an attachment array: %v", err)
	}
	if len(atts) != 2 {
		t.Fatalf("snapshot holds %d attachments, want 2", len(atts))
	}
	if atts[0].AttachmentType != "pdf" || atts[1].AttachmentType != "file" {
		t.Errorf("AttachmentTypes = %q, %q; want pdf, file", atts[0].AttachmentType, atts[1].AttachmentType)
	}
	for _, a := range atts {
		if !strings.HasPrefix(a.Url, "/api/v1/blobs/") {
			t.Errorf("Url = %q, want the /api/v1/blobs/ route", a.Url)
		}
	}
}

// A disallowed file type is dropped even though it is non-image with bytes.
func TestStoreTurnMediaDropsDisallowedFile(t *testing.T) {
	store := &fakeBlobStore{}
	s := newMediaTestService(store)
	tm := newTurnMedia()

	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, []scheduler.ChatAttachment{
		{Name: "evil.exe", MimeType: "application/x-msdownload", Data: []byte("MZ\x90")},
	})

	if len(store.refs) != 0 {
		t.Fatalf("stored %d blobs (%q), want none", len(store.refs), store.refs)
	}
	if got := string(tm.snapshotJSON()); got != "[]" {
		t.Errorf("snapshot = %q, want []", got)
	}
}

// A FILE larger than the file cap is dropped; the file cap is larger than the image cap, so an image
// that would be dropped may pass when carried as a file — but only up to MaxFileMediaBytes.
func TestStoreTurnMediaFileSizeCap(t *testing.T) {
	store := &fakeBlobStore{}
	s := newMediaTestService(store)
	tm := newTurnMedia()

	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, []scheduler.ChatAttachment{
		{Name: "huge.pdf", MimeType: "application/pdf", Data: make([]byte, scheduler.MaxFileMediaBytes+1)},
		{Name: "big.png", MimeType: "image/png", Data: make([]byte, scheduler.MaxMediaBytes+1)},
		{Name: "ok.pdf", MimeType: "application/pdf", Data: make([]byte, scheduler.MaxFileMediaBytes)},
	})

	if len(store.refs) != 1 || !strings.HasSuffix(store.refs[0], "ok.pdf") {
		t.Fatalf("stored %v, want only ok.pdf", store.refs)
	}
}

// No blob store configured: the turn keeps its text and the snapshot stays an empty array — never nil,
// never a panic.
func TestStoreTurnMediaWithoutBlobStore(t *testing.T) {
	s := newMediaTestService(nil)
	tm := newTurnMedia()

	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, []scheduler.ChatAttachment{
		{Name: "sprite.png", MimeType: "image/png", Data: mediaTestPNG},
	})

	if got := string(tm.snapshotJSON()); got != "[]" {
		t.Errorf("snapshot = %q, want []", got)
	}
}

// A failed blob write loses the picture, never the turn: the other images still land and nothing panics.
func TestStoreTurnMediaSurvivesStoreFailure(t *testing.T) {
	store := &fakeBlobStore{failOn: "bad.png"}
	s := newMediaTestService(store)
	tm := newTurnMedia()

	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, []scheduler.ChatAttachment{
		{Name: "bad.png", MimeType: "image/png", Data: mediaTestPNG},
		{Name: "good.png", MimeType: "image/png", Data: mediaTestPNG},
	})

	if len(tm.items) != 1 || tm.items[0].Name != "good.png" {
		t.Errorf("the failure took the whole turn with it: %+v", tm.items)
	}
}

// The per-message cap keeps one turn from writing an unbounded number of attachments.
func TestStoreTurnMediaCapsPerMessage(t *testing.T) {
	store := &fakeBlobStore{}
	s := newMediaTestService(store)
	tm := newTurnMedia()

	media := make([]scheduler.ChatAttachment, 0, maxMediaPerMessage+10)
	for i := 0; i < maxMediaPerMessage+10; i++ {
		media = append(media, scheduler.ChatAttachment{
			Name: "shot" + strings.Repeat("x", i%3) + ".png", MimeType: "image/png", Data: mediaTestPNG,
		})
	}
	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", tm, media)

	if len(tm.items) != maxMediaPerMessage {
		t.Errorf("stored %d attachments, want the cap of %d", len(tm.items), maxMediaPerMessage)
	}
}

// A nil accumulator and empty media are no-ops — the common path must not allocate or panic.
func TestStoreTurnMediaNilSafe(t *testing.T) {
	s := newMediaTestService(&fakeBlobStore{})
	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", nil, []scheduler.ChatAttachment{
		{Name: "a.png", MimeType: "image/png", Data: mediaTestPNG},
	})
	s.storeTurnMedia(context.Background(), "tnt_1", "conv_1", "msg_1", newTurnMedia(), nil)
	if got := (*turnMedia)(nil).snapshotJSON(); string(got) != "[]" {
		t.Errorf("a nil accumulator snapshotted to %q, want []", got)
	}
}

// attachmentsFromJSON keeps only URL-bearing entries: a USER row stores AttachmentInput JSON with inline
// data and no url, and those must not surface as URL-less attachments.
func TestAttachmentsFromJSONKeepsOnlyURLs(t *testing.T) {
	if got := attachmentsFromJSON(nil); got != nil {
		t.Errorf("nil raw produced %+v, want nil", got)
	}
	if got := attachmentsFromJSON([]byte("[]")); got != nil {
		t.Errorf("an empty array produced %+v, want nil", got)
	}
	// A URL-less entry (a user's inline upload) is filtered out.
	if got := attachmentsFromJSON([]byte(`[{"name":"inline.png","data":"abc"}]`)); got != nil {
		t.Errorf("a URL-less attachment was surfaced: %+v", got)
	}
	got := attachmentsFromJSON([]byte(`[{"name":"sprite.png","url":"/api/v1/blobs/x/sprite.png","attachmentType":"image"}]`))
	if len(got) != 1 {
		t.Fatalf("surfaced %d attachments, want 1", len(got))
	}
	if got[0].Url != "/api/v1/blobs/x/sprite.png" {
		t.Errorf("Url = %q", got[0].Url)
	}
	// Malformed JSON is not a crash.
	if got := attachmentsFromJSON([]byte("not json")); got != nil {
		t.Errorf("malformed JSON produced %+v, want nil", got)
	}
}
