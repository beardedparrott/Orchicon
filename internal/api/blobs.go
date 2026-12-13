package api

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/blobstore"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// blobRefPrefix is the namespace every Ask attachment blob is stored under:
// ask_orchicon/<tenantID>/<conversationID>/<name>. Authorization is the tenant prefix
// alone (plan Decision 4): a ref must start with "ask_orchicon/<ctxTenantID>/". Any other
// prefix — another tenant, or an unknown namespace — is refused with 403 (deny-by-default).
const blobRefPrefix = "ask_orchicon/"

// newBlobHandler serves GET /api/v1/blobs/{ref...} from the blob store.
//
// It is mounted behind the auth middleware, so the tenant is always in the context. Ask has
// no RBAC resource (serviceToResource returns "" for AskOrchiconService), so authorization
// is the tenant prefix on the ref — nothing beyond "authenticated" is checked.
//
// THE STORE HAS NO METADATA CALL, so the Content-Type comes from mime.TypeByExtension on the
// ref's extension, falling back to http.DetectContentType on the first 512 bytes (peeked, so the
// stream is not consumed). The Store interface has no seek, so there is no Range support.
func newBlobHandler(store blobstore.Store, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ctx := r.Context()

		tenantID := tenant.FromContext(ctx)
		if tenantID == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		// The identity must be present AND its tenant must match the context tenant. The two are
		// set together by the auth middleware, but checking both costs nothing and makes a future
		// middleware change that separates them fail closed instead of open.
		ident, ok := auth.FromContext(ctx)
		if !ok || ident.TenantID != tenantID {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}

		ref := r.PathValue("ref")
		if !blobAllowed(ref, tenantID) {
			// 400 for a malformed ref (empty / ".." segments), 403 for a wrong-tenant or
			// unknown-namespace ref. Both are refusals; the distinction is only diagnostic.
			if ref == "" || hasDotDotSegment(ref) {
				http.Error(w, "invalid blob ref", http.StatusBadRequest)
			} else {
				http.Error(w, "forbidden", http.StatusForbidden)
			}
			return
		}

		if store == nil {
			// No blob store configured on this deployment: the endpoint exists but has
			// nothing to serve. 503, not 500 — the caller may retry after a restart.
			http.Error(w, "blob store unavailable", http.StatusServiceUnavailable)
			return
		}

		rc, err := store.Get(ctx, ref)
		if err != nil {
			if errors.Is(err, blobstore.ErrNotFound) {
				http.Error(w, "blob not found", http.StatusNotFound)
				return
			}
			if log != nil {
				log.Error("blob: get", "ref-prefix", ref[:min(len(ref), 32)], "error", err)
			}
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		defer rc.Close()

		// Content-Type: extension first, sniffed bytes as fallback. The head is READ (not peeked
		// through a wrapper) and then prepended back with MultiReader: peeking through a bufio.Reader
		// would consume the first 512 bytes from rc and the body below would be served truncated.
		head, _ := io.ReadAll(io.LimitReader(rc, 512))
		contentType := contentTypeFor(ref, head)
		w.Header().Set("Content-Type", contentType)
		// Non-image blobs are DOWNLOADS, not inline documents (task 4/11): an <img> in the web chat
		// only works because images stay inline; a served PDF/log must never render in the operator's
		// origin, so it is offered as an attachment with the ref's base name.
		if !strings.HasPrefix(contentType, "image/") {
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(ref)}))
		}
		// Blobs are immutable by construction (content-addressed refs), so a year of private
		// caching is safe — and "private" keeps it out of shared caches.
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Same-origin SVG with script is a stored-XSS vector against the plane; sandbox the
		// document so a malicious attachment cannot execute in the operator's origin.
		if contentType == "image/svg+xml" || strings.HasPrefix(contentType, "text/html") {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'unsafe-inline'; sandbox")
		}
		_, _ = io.Copy(w, io.MultiReader(bytes.NewReader(head), rc))
	})
}

// blobAllowed reports whether ref is a well-formed ref inside tenantID's Ask namespace.
// A ref must start with "ask_orchicon/<tenantID>/" and contain no ".." or empty segments.
func blobAllowed(ref, tenantID string) bool {
	if tenantID == "" {
		return false
	}
	prefix := blobRefPrefix + tenantID + "/"
	if !strings.HasPrefix(ref, prefix) {
		return false
	}
	rest := strings.TrimPrefix(ref, prefix)
	if rest == "" {
		return false
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == "" || seg == ".." || seg == "." {
			return false
		}
	}
	return true
}

// hasDotDotSegment reports whether the ref contains a ".." path segment (anywhere, including
// the prefix portion). Used only to choose the 400-vs-403 status on a refused request.
func hasDotDotSegment(ref string) bool {
	for _, seg := range strings.Split(ref, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// contentTypeFor derives the response Content-Type for a blob ref: mime.TypeByExtension on the
// extension when it knows the type, otherwise http.DetectContentType on the already-read head.
// DetectContentType only ever looks at the first 512 bytes, which is exactly what the caller
// hands in.
func contentTypeFor(ref string, head []byte) string {
	if ct := mime.TypeByExtension(path.Ext(ref)); ct != "" {
		return ct
	}
	if ct := http.DetectContentType(head); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
