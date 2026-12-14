package askorchicon

import (
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/contextfiles"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// artifactExts is the ONLY allowlist of extensions the artifact endpoint serves. Artifact
// markdown files are the per-conversation .md/.mdx files an Ask turn writes OUTSIDE project_dir
// (into the conversation's Ask directory), which the project media endpoint cannot reach because
// it is scoped to a project's project_dir.
var artifactExts = map[string]bool{
	".md":  true,
	".mdx": true,
}

// artifactFileExts is the SECOND allowlist (task 4/11): FILE artefacts a turn or an operator wrote
// into the conversation's Ask directory. They are served with their own Content-Type and, unlike
// markdown, ALWAYS as a download (Content-Disposition: attachment) so nothing renders inline.
var artifactFileExts = map[string]string{
	".pdf":  "application/pdf",
	".zip":  "application/zip",
	".json": "application/json",
	".log":  "text/plain; charset=utf-8",
	".txt":  "text/plain; charset=utf-8",
	".gz":   "application/gzip",
	".tgz":  "application/gzip",
	".tar":  "application/x-tar",
}

// maxArtifactBytes caps the artifact we are willing to read and stream back. An artifact markdown
// file is a design/plan document, not a data dump, so 2 MiB is generous.
const maxArtifactBytes = 2 << 20

// maxFileArtifactBytes caps a FILE artefact. Larger than markdown: a log or a report is routinely
// bigger than a plan document. Matches the mediatype file cap the rest of the pipeline uses.
const maxFileArtifactBytes = 25 << 20

// Sentinel errors for the filesystem core and handler. They map to HTTP statuses in
// artifactHTTPStatus and carry NO filesystem path in their message — an error body must never echo
// the temp-dir layout.
var (
	// ErrArtifactTraversal is returned when the conversation directory exists but reqPath escaped
	// it (absolute-outside-root, or a symlink pointing out). Distinct from "not found" so the AC's
	// "rejecting traversal" is observable and unambiguous.
	ErrArtifactTraversal = errors.New("artifact path escapes the conversation directory")
	// ErrArtifactBadExt is returned when the requested file is not a markdown artifact.
	ErrArtifactBadExt = errors.New("artifact path is not a markdown file")
	// ErrArtifactNotFound is returned when the path is contained but no such regular file exists
	// (or no root had the conversation directory at all).
	ErrArtifactNotFound = errors.New("artifact not found")
	// ErrArtifactNotRegular is returned when the target exists but is not a regular file.
	ErrArtifactNotRegular = errors.New("artifact is not a regular file")
	// ErrArtifactTooLarge is returned when the target exceeds maxArtifactBytes.
	ErrArtifactTooLarge = errors.New("artifact is too large")
	// ErrArtifactBadConvID is returned when the conversation id is empty or not a single safe path
	// segment (contains "/", "\\", or "..").
	ErrArtifactBadConvID = errors.New("invalid conversation id")
	// ErrArtifactBadPath is returned when the requested path is empty, contains a NUL byte, or has
	// a ".." segment (checked BEFORE ResolveWithin so traversal is refused even when it would land
	// back inside the root).
	ErrArtifactBadPath = errors.New("invalid artifact path")
)

// openConversationArtifact resolves reqPath against each conversation directory and returns the
// first regular, size-bounded artifact file that exists. It is the PURE filesystem core: it takes
// the injected roots explicitly, so containment tests need no database.
//
// roots is the list of per-conversation Ask directories (claude + antigravity). For each root the
// conversation directory is filepath.Join(root, convID); reqPath is resolved WITHIN that directory
// by contextfiles.ResolveWithin, which rejects "..", an absolute path outside the root, and symlink
// escapes. The first root that CONTAINS and has the file wins; a root that merely refused containment
// does not stop the search of the next root.
//
// Order of checks (mirrors the AC and plan D7):
//  1. convID must be a single safe segment [ErrArtifactBadConvID];
//  2. reqPath must be non-empty, NUL-free, and free of ".." segments [ErrArtifactBadPath];
//  3. the extension must be markdown [ErrArtifactBadExt];
//  4. containment + existence + regularity + size across the roots.
func openConversationArtifact(roots []string, convID, reqPath string) (*os.File, os.FileInfo, error) {
	if !safeConvID(convID) {
		return nil, nil, ErrArtifactBadConvID
	}
	if !safeArtifactPath(reqPath) {
		return nil, nil, ErrArtifactBadPath
	}
	ext := strings.ToLower(filepath.Ext(reqPath))
	if !artifactExts[ext] && artifactFileExts[ext] == "" {
		return nil, nil, ErrArtifactBadExt
	}

	var containedMiss bool // a root contained the path but the file was absent
	var refused bool       // a root EXISTED but refused containment (escape / absolute-outside / symlink)
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		dir := filepath.Join(root, convID)
		// A missing (or non-directory) conversation directory is NOT a containment refusal — the
		// conversation simply has no artifact under this root. Skip it without marking `refused`,
		// so a conversation whose Ask dir has not been created yet yields 404, not 403.
		if di, err := os.Stat(dir); err != nil || !di.IsDir() {
			continue
		}
		target, err := contextfiles.ResolveWithin(dir, reqPath)
		if err != nil {
			// The directory exists but reqPath escaped it (absolute-outside, or a symlink out).
			refused = true
			continue
		}
		info, err := os.Stat(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				containedMiss = true
				continue
			}
			return nil, nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, nil, ErrArtifactNotRegular
		}
		if info.Size() > artifactSizeCap(ext) {
			return nil, nil, ErrArtifactTooLarge
		}
		f, err := os.Open(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				containedMiss = true
				continue
			}
			return nil, nil, err
		}
		// Re-stat the OPENED descriptor: the target could have been swapped between Stat and Open.
		fi, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		if !fi.Mode().IsRegular() {
			_ = f.Close()
			return nil, nil, ErrArtifactNotRegular
		}
		return f, fi, nil
	}

	if containedMiss {
		return nil, nil, ErrArtifactNotFound
	}
	if refused {
		// Every existing root refused containment for this path (it escaped all of them). 403, not
		// 404, so the AC's "rejecting traversal" is unambiguous and distinguishable in tests.
		return nil, nil, ErrArtifactTraversal
	}
	// No root had the file and none refused containment (every conv dir was absent): nothing to
	// serve. 404.
	return nil, nil, ErrArtifactNotFound
}

// safeConvID reports whether convID is a single path segment safe to join onto a root. It must be
// non-empty and must not contain a slash, a backslash, or be "."/".." — anything else could be aimed
// at a sibling conversation's directory or escape the root entirely.
func safeConvID(convID string) bool {
	convID = strings.TrimSpace(convID)
	if convID == "" || convID == "." || convID == ".." {
		return false
	}
	if strings.ContainsAny(convID, `/\`) {
		return false
	}
	// filepath.Base must equal convID: a trailing slash or an embedded "." must not slip through.
	if convID != filepath.Base(convID) {
		return false
	}
	return true
}

// safeArtifactPath reports whether reqPath is a non-empty, NUL-free path with no ".." segment under
// either separator. The check is LEXICAL and runs before contextfiles.ResolveWithin, so a traversal
// is refused even when it would otherwise land back inside the root.
func safeArtifactPath(reqPath string) bool {
	if reqPath == "" || strings.ContainsRune(reqPath, 0) {
		return false
	}
	// Split on BOTH separators: a Windows-style "..\x" must not pass on a POSIX host.
	for _, seg := range strings.FieldsFunc(reqPath, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if seg == ".." {
			return false
		}
	}
	return true
}

// artifactHTTPStatus maps an artifact core error to its HTTP status code. The mapping is total and
// deliberate: containment and validation refusals are 4xx, and only an unexpected I/O failure is 500.
func artifactHTTPStatus(err error) int {
	switch {
	case errors.Is(err, ErrArtifactBadConvID):
		return http.StatusBadRequest // 400
	case errors.Is(err, ErrArtifactBadPath):
		return http.StatusBadRequest // 400
	case errors.Is(err, ErrArtifactBadExt):
		return http.StatusUnsupportedMediaType // 415
	case errors.Is(err, ErrArtifactTraversal):
		return http.StatusForbidden // 403
	case errors.Is(err, ErrArtifactNotFound):
		return http.StatusNotFound // 404
	case errors.Is(err, ErrArtifactNotRegular):
		return http.StatusBadRequest // 400
	case errors.Is(err, ErrArtifactTooLarge):
		return http.StatusRequestEntityTooLarge // 413
	case errors.Is(err, os.ErrNotExist):
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// artifactErrMessage is the body written for a refused artifact request. It never echoes a
// filesystem path, so a temp-dir layout cannot leak through an error.
func artifactErrMessage(err error) string {
	switch {
	case errors.Is(err, ErrArtifactBadConvID):
		return "invalid conversation id"
	case errors.Is(err, ErrArtifactBadPath):
		return "invalid artifact path"
	case errors.Is(err, ErrArtifactBadExt):
		return "artifact must be a servable artifact type"
	case errors.Is(err, ErrArtifactTraversal):
		return "artifact not found"
	case errors.Is(err, ErrArtifactNotFound):
		return "artifact not found"
	case errors.Is(err, ErrArtifactNotRegular):
		return "artifact is not a regular file"
	case errors.Is(err, ErrArtifactTooLarge):
		return "artifact is too large"
	}
	return "artifact request refused"
}

// artifactContentPath is the display name handed to http.ServeContent. It is the last segment only
// — never the absolute temp path — so the name echoed back never reveals the filesystem layout.
//
// It splits on BOTH separators rather than using filepath.Base, because filepath.Base only splits on
// the host separator: a path written for a Windows host carries backslashes that are legal filename
// characters on POSIX, and Base would return the whole string (directory included). Taking the last
// segment after either separator is deterministic across hosts and can never contain a directory.
func artifactContentPath(reqPath string) string {
	seg := reqPath
	if i := strings.LastIndexAny(seg, `/\`); i >= 0 {
		seg = seg[i+1:]
	}
	if seg == "" || seg == "." || seg == ".." {
		return "artifact.md"
	}
	return seg
}

// SetArtifactRoots injects the per-conversation Ask directories the artifact endpoint searches (the
// claude + antigravity ask roots). Called once by internal/api/api.go at wire time; a nil fn is
// ignored so a partial wiring cannot panic.
func (s *Service) SetArtifactRoots(fn func() []string) {
	if fn == nil {
		return
	}
	s.artifactRoots = fn
}

// ArtifactHandler serves GET /api/v1/ask/conversations/{id}/artifact?path=... — a scoped,
// read-only endpoint for the per-conversation markdown artifacts an Ask turn writes OUTSIDE
// project_dir. It is mounted behind the auth middleware (like /api/v1/blobs and the project media
// handler), so the tenant is always in the context; Ask has no RBAC resource, so the tenant-scoped
// conversation lookup IS the authorization — a caller naming another tenant's (or a missing)
// conversation id gets 404 and never reaches the filesystem.
//
// TUI-EXCLUDED BY DESIGN: like the project media and blob endpoints, this serves Designer Mode's
// markdown surface, which a terminal cannot render.
func (s *Service) ArtifactHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ctx := r.Context()

		// 1. Tenant + identity (the blobs.go pattern): both must be present and agree. Checked
		//    BEFORE anything else, so an unauthenticated caller never touches the DB or filesystem.
		tenantID := tenant.FromContext(ctx)
		if tenantID == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		ident, ok := auth.FromContext(ctx)
		if !ok || ident.TenantID != tenantID {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}

		// 2. Conversation id from the URL path. Validated BEFORE any DB access so a malformed id
		//    (empty, "..", "a/b") never opens a transaction.
		convID := r.PathValue("id")
		if !safeConvID(convID) {
			http.Error(w, artifactErrMessage(ErrArtifactBadConvID), http.StatusBadRequest)
			return
		}

		// 3. Path query parameter. Validated BEFORE any DB access: an empty/NUL/".." path is
		//    refused here, so traversal is rejected even when the conversation exists.
		reqPath := r.URL.Query().Get("path")
		if !safeArtifactPath(reqPath) {
			http.Error(w, artifactErrMessage(ErrArtifactBadPath), http.StatusBadRequest)
			return
		}

		// 4. Extension allowlist: markdown artifacts and file artefacts. Refused before any DB access.
		if ext := strings.ToLower(filepath.Ext(reqPath)); !artifactExts[ext] && artifactFileExts[ext] == "" {
			http.Error(w, artifactErrMessage(ErrArtifactBadExt), http.StatusUnsupportedMediaType)
			return
		}

		// 5. Tenant-scoped conversation lookup. A missing or cross-tenant id is indistinguishable
		//    from a nonexistent one (404), so a probe cannot enumerate conversation ids.
		if s.pool == nil {
			http.Error(w, "artifact store unavailable", http.StatusServiceUnavailable)
			return
		}
		ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
		if err != nil {
			s.logArtifact("begin tx", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		defer ttx.Rollback(ctx)
		if _, err := db.GetConversation(ctx, ttx.Tx, tenantID, convID); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				http.Error(w, artifactErrMessage(ErrArtifactNotFound), http.StatusNotFound)
				return
			}
			s.logArtifact("get conversation", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}

		// 6. Filesystem: resolve + serve through the contained core. The conversation directory is
		//    <root>/<convID> under each injected Ask root.
		var roots []string
		if s.artifactRoots != nil {
			roots = s.artifactRoots()
		}
		f, info, err := openConversationArtifact(roots, convID, reqPath)
		if err != nil {
			http.Error(w, artifactErrMessage(err), artifactHTTPStatus(err))
			return
		}
		defer f.Close()

		serveArtifactFile(w, r, reqPath, info, f)
	})
}

// artifactSizeCap is the per-kind size limit: markdown stays at maxArtifactBytes, file artefacts
// get the larger maxFileArtifactBytes.
func artifactSizeCap(ext string) int64 {
	if !artifactExts[ext] {
		return maxFileArtifactBytes
	}
	return maxArtifactBytes
}

// serveArtifactFile writes the response headers for a resolved artifact and streams its body.
//
// Markdown keeps today's inline rendering (text/markdown, no disposition). FILE artefacts get their
// mapped Content-Type and Content-Disposition: attachment (task 4/11 AC3), so a browser or the
// desktop webview downloads them instead of rendering them inline in the operator's origin. Both
// variants are private + no-cache, nosniff and CSP-sandboxed: artifacts are model/operator-written
// and mutable.
func serveArtifactFile(w http.ResponseWriter, r *http.Request, reqPath string, info os.FileInfo, f *os.File) {
	ext := strings.ToLower(filepath.Ext(reqPath))
	if ct, isFile := artifactFileExts[ext]; isFile {
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": artifactContentPath(reqPath)}))
	} else {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	}
	// Artifacts are mutable (a turn may rewrite them), so they are private + no-cache and the
	// browser revalidates rather than serving a stale copy.
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// A same-origin document could carry script/link payloads; sandbox it so an
	// artifact written by a model cannot execute in the operator's origin.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, artifactContentPath(reqPath), info.ModTime(), f)
}

// logArtifact records an artifact endpoint failure WITHOUT the request path (which could be an
// absolute temp path) — only the operation and the error, so no filesystem layout leaks to logs.
func (s *Service) logArtifact(op string, err error) {
	if s.log == nil {
		return
	}
	s.log.Warn("ask artifact: "+op, "error", err)
}
