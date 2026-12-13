package api

// blobs_test.go — AC1 evidence: GET /api/v1/blobs/{ref...} streams blobs from the
// blob store with the right Content-Type and authorizes on the tenant prefix of the
// ref (ask_orchicon/<tenantID>/...), returning 401/403/404 for the refusal cases.
//
// The handler is mounted on the SAME pattern the production mux uses
// ("GET /api/v1/blobs/{ref...}") so the wildcard capture under test is the one that
// ships. Everything here is hermetic: a LocalStore over t.TempDir() and a context
// stamped the way the auth middleware stamps it.

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/blobstore"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// blobTestCtx stamps the context the way middleware.RequireAuth does: tenant in the
// context AND a matching resolved identity. The handler checks both, fail-closed.
func blobTestCtx(tenantID string) context.Context {
	ctx := tenant.WithID(context.Background(), tenantID)
	return auth.WithIdentity(ctx, auth.ResolvedIdentity{
		IdentityID: "id_" + tenantID,
		TenantID:   tenantID,
		Subject:    "user@" + tenantID,
	})
}

// blobTestServer mounts the blob handler on the production pattern over a fresh
// LocalStore and returns the mux plus the store (for Put calls in each test).
func blobTestServer(t *testing.T) (*http.ServeMux, blobstore.Store) {
	t.Helper()
	store, err := blobstore.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	mux := http.NewServeMux()
	// Method-less mount, mirroring production (the handler refuses non-GET with 405 itself).
	mux.Handle("/api/v1/blobs/{ref...}", newBlobHandler(store, slog.New(slog.DiscardHandler)))
	return mux, store
}

func putBlob(t *testing.T, store blobstore.Store, ref, mime string, body []byte) {
	t.Helper()
	if _, err := store.Put(context.Background(), ref, mime, bytes.NewReader(body)); err != nil {
		t.Fatalf("Put %q: %v", ref, err)
	}
}

// TestBlobStreamsAuthorizedRef is the happy path: the owning tenant gets the bytes,
// the extension-derived Content-Type, and the immutable private cache header.
func TestBlobStreamsAuthorizedRef(t *testing.T) {
	mux, store := blobTestServer(t)
	body := []byte("hello attachment")
	ref := "ask_orchicon/tnt_a/conv1/sprite.png"
	putBlob(t, store, ref, "image/png", body)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/"+ref, nil)
	req = req.WithContext(blobTestCtx("tnt_a"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q, want the immutable private policy", cc)
	}
	if got := rec.Body.String(); got != string(body) {
		t.Errorf("body = %q, want %q", got, string(body))
	}
}

// TestBlobBodyIsNotTruncatedByContentSniffing pins the head-prepend fix: the handler
// reads the first 512 bytes to sniff the Content-Type when the extension is unknown,
// and those bytes MUST be served again. A regression that consumed them would serve a
// body 512 bytes short — silent corruption, so it gets its own assertion.
func TestBlobBodyIsNotTruncatedByContentSniffing(t *testing.T) {
	mux, store := blobTestServer(t)
	// 600 bytes > the 512-byte sniff window, under an extension with no registered
	// type so the sniff path is the one exercised.
	body := make([]byte, 600)
	for i := range body {
		body[i] = byte('a' + i%26)
	}
	ref := "ask_orchicon/tnt_a/conv1/blob.bin"
	putBlob(t, store, ref, "application/octet-stream", body)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/"+ref, nil)
	req = req.WithContext(blobTestCtx("tnt_a"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	got, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body length = %d, want %d (head bytes consumed by sniffing?)", len(got), len(body))
	}
}

// TestBlobCrossTenantRefIsForbidden is the AC's cross-tenant refusal: a ref under
// ANOTHER tenant's prefix is 403 even though the caller is authenticated.
func TestBlobCrossTenantRefIsForbidden(t *testing.T) {
	mux, store := blobTestServer(t)
	putBlob(t, store, "ask_orchicon/tnt_b/conv1/secret.png", "image/png", []byte("secret"))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/ask_orchicon/tnt_b/conv1/secret.png", nil)
	req = req.WithContext(blobTestCtx("tnt_a")) // caller is tnt_a, ref is tnt_b's
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for a cross-tenant ref", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("cross-tenant response leaked the blob body: %q", rec.Body.String())
	}
}

// TestBlobUnknownNamespaceIsForbidden: refs outside ask_orchicon/ are denied even when
// the tenant segment happens to match — the namespace is part of the authorization.
func TestBlobUnknownNamespaceIsForbidden(t *testing.T) {
	mux, _ := blobTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/other/tnt_a/x.png", nil)
	req = req.WithContext(blobTestCtx("tnt_a"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for a non-ask_orchicon namespace", rec.Code)
	}
}

// TestBlobMissingRefIsNotFound: an owned-prefix ref that was never stored is 404.
func TestBlobMissingRefIsNotFound(t *testing.T) {
	mux, _ := blobTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/ask_orchicon/tnt_a/conv1/nope.png", nil)
	req = req.WithContext(blobTestCtx("tnt_a"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a missing ref", rec.Code)
	}
}

// TestBlobTraversalRefIsRejected: a ref carrying ".." is a malformed ref (400) and
// never reaches the store. The handler is called DIRECTLY (SetPathValue) because Go's
// ServeMux cleans ".." into a 307 redirect before any handler runs — the mux-level
// behaviour is tested separately in TestBlobTraversalRefNeverServesContent.
func TestBlobTraversalRefIsRejected(t *testing.T) {
	store, err := blobstore.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	handler := newBlobHandler(store, slog.New(slog.DiscardHandler))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/x", nil)
	req = req.WithContext(blobTestCtx("tnt_a"))
	req.SetPathValue("ref", "ask_orchicon/tnt_a/conv1/../tnt_b/ok.png")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a ref with a .. segment", rec.Code)
	}
}

// TestBlobTraversalRefNeverServesContent pins the end-to-end property at the mux: a
// request whose path contains ".." is never served blob content (Go's ServeMux
// redirects it; the store is never consulted).
func TestBlobTraversalRefNeverServesContent(t *testing.T) {
	mux, store := blobTestServer(t)
	// A distinctive body: the invariant is that THESE BYTES are never served, so a short
	// body like "ok" would false-positive against a redirect href that happens to contain it.
	const marker = "OKBYTES-TRAVERSAL-MARKER-9f3a"
	putBlob(t, store, "ask_orchicon/tnt_a/conv1/ok.png", "image/png", []byte(marker))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/ask_orchicon/tnt_a/conv1/../tnt_b/ok.png", nil)
	req = req.WithContext(blobTestCtx("tnt_a"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("traversal ref served content with status 200: %q", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), marker) {
		t.Fatalf("blob bytes leaked on a traversal ref: status=%d body=%q", rec.Code, rec.Body.String())
	}
}

// TestBlobUnauthenticatedAndMismatchedIdentity: no tenant in the context, or an
// identity whose tenant disagrees with the context tenant, is 401 — fail closed.
func TestBlobUnauthenticatedAndMismatchedIdentity(t *testing.T) {
	mux, store := blobTestServer(t)
	ref := "ask_orchicon/tnt_a/conv1/x.png"
	putBlob(t, store, ref, "image/png", []byte("x"))

	// No tenant at all.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/"+ref, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no-tenant status = %d, want 401", rec.Code)
	}

	// Tenant in context but identity belongs to a different tenant.
	ctx := tenant.WithID(context.Background(), "tnt_a")
	ctx = auth.WithIdentity(ctx, auth.ResolvedIdentity{IdentityID: "id_x", TenantID: "tnt_b"})
	req = httptest.NewRequest(http.MethodGet, "/api/v1/blobs/"+ref, nil)
	req = req.WithContext(ctx)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("mismatched-identity status = %d, want 401", rec.Code)
	}
}

// TestBlobMethodNotAllowed: only GET is served.
func TestBlobMethodNotAllowed(t *testing.T) {
	mux, store := blobTestServer(t)
	putBlob(t, store, "ask_orchicon/tnt_a/conv1/x.png", "image/png", []byte("x"))
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/blobs/ask_orchicon/tnt_a/conv1/x.png", nil)
	req = req.WithContext(blobTestCtx("tnt_a"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405 for a non-GET", rec.Code)
	}
}

// TestBlobAllowedRefUnit pins the pure authorization predicate directly, including
// the empty-tenant and trailing-slash edge cases.
func TestBlobAllowedRefUnit(t *testing.T) {
	cases := []struct {
		ref      string
		tenantID string
		want     bool
	}{
		{"ask_orchicon/tnt_a/conv1/x.png", "tnt_a", true},
		{"ask_orchicon/tnt_a/conv1/sub dir/x.png", "tnt_a", true}, // spaces are legal in a segment
		{"ask_orchicon/tnt_b/conv1/x.png", "tnt_a", false},        // other tenant
		{"other/tnt_a/x.png", "tnt_a", false},                     // other namespace
		{"ask_orchicon/tnt_a/", "tnt_a", false},                   // empty remainder
		{"ask_orchicon/tnt_a//x.png", "tnt_a", false},             // empty segment
		{"ask_orchicon/tnt_a/../x.png", "tnt_a", false},           // .. segment
		{"", "tnt_a", false},
		{"ask_orchicon/tnt_a/x.png", "", false}, // no tenant
	}
	for _, c := range cases {
		if got := blobAllowed(c.ref, c.tenantID); got != c.want {
			t.Errorf("blobAllowed(%q, %q) = %v, want %v", c.ref, c.tenantID, got, c.want)
		}
	}
}

// TestBlobHandlerServesNonImageAsAttachment pins task 4/11 AC3 on the route turn-media URLs
// actually hit (/api/v1/blobs/...): a stored PDF is served with its real Content-Type and, unlike
// images, as a DOWNLOAD (Content-Disposition: attachment) so it never renders inline in the
// operator's origin.
func TestBlobHandlerServesNonImageAsAttachment(t *testing.T) {
	mux, store := blobTestServer(t)
	pdf := []byte("%PDF-1.4 fake")
	ref := "ask_orchicon/tnt_a/conv1/msg1/report.pdf"
	putBlob(t, store, ref, "application/pdf", pdf)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/"+ref, nil)
	req = req.WithContext(blobTestCtx("tnt_a"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("Content-Type = %q, want application/pdf", ct)
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "report.pdf") {
		t.Errorf("Content-Disposition = %q, want attachment with filename=\"report.pdf\"", cd)
	}
	if got := rec.Body.String(); got != string(pdf) {
		t.Errorf("body = %q, want the pdf bytes", got)
	}

	// Images stay INLINE: the existing PNG case must carry no disposition.
	img := "ask_orchicon/tnt_a/conv1/msg1/inline.png"
	putBlob(t, store, img, "image/png", []byte("\x89PNG\r\n\x1a\nx"))
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/"+img, nil)
	req2 = req2.WithContext(blobTestCtx("tnt_a"))
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if cd2 := rec2.Header().Get("Content-Disposition"); cd2 != "" {
		t.Errorf("an image got Content-Disposition %q, want none (inline <img>)", cd2)
	}
}
