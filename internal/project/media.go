package project

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// mediaExtensions is the allowlist of file extensions the media endpoint will serve, mapped to the
// Content-Type a browser/renderer expects. An extension OUTSIDE this set is refused with 415 — the
// endpoint serves media, not arbitrary project files, so a request for notes.txt never reaches the
// filesystem at all. The mapping is explicit rather than mime.TypeByExtension so a .svg is always
// image/svg+xml regardless of what the host's mime.types happens to say.
var mediaExtensions = map[string]string{
	".png":      "image/png",
	".jpg":      "image/jpeg",
	".jpeg":     "image/jpeg",
	".webp":     "image/webp",
	".gif":      "image/gif",
	".svg":      "image/svg+xml",
	".aseprite": "application/octet-stream",
	// `.xlsx` is served so the Designer's table surface can load a workbook: it is a zip,
	// so ReadProjectFile reports is_binary with an EMPTY body and the media endpoint is the
	// only transport that returns its bytes. Not svg/html, so no CSP hardening is needed.
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
}

// maxMediaBytes caps one served media file (64 MiB). A sprite sheet or exported SVG can be large,
// but an unbounded stream from a network endpoint is a denial-of-service vector.
const maxMediaBytes = 64 << 20

// Sentinel errors the media path returns so mediaHTTPStatus can map them to precise HTTP codes
// without inspecting message text.
var (
	// ErrUnsupportedMedia is returned when the requested extension is outside the allowlist.
	ErrUnsupportedMedia = errors.New("unsupported media type")
	// ErrMediaTooLarge is returned when the target file exceeds maxMediaBytes.
	ErrMediaTooLarge = errors.New("media file too large")
	// errNotRegular is returned when the target is not a regular file (directory, device, …).
	errNotRegular = errors.New("path is not a regular file")
)

// openProjectMedia is the DB-FREE core of media serving: it applies the extension allowlist, the
// shared containment gate (resolveProjectTarget), the regular-file and size checks, and opens the
// file. Split out so the containment rules are unit-testable without a database (the AC2 evidence).
//
// THE CONTAINMENT IS resolveProjectTarget — the SAME function readProjectFile and writeProjectFile
// call. A media endpoint that re-implements the checks is the failure mode the extraction exists to
// prevent, and a media leak is as bad as a write leak: the caller sees the file's bytes.
func openProjectMedia(projectDir, reqPath string) (*os.File, os.FileInfo, string, error) {
	ext := strings.ToLower(filepath.Ext(reqPath))
	contentType, allowed := mediaExtensions[ext]
	if !allowed {
		return nil, nil, "", ErrUnsupportedMedia
	}
	_, target, err := resolveProjectTarget(projectDir, reqPath)
	if err != nil {
		return nil, nil, "", err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, "", errNotRegular
	}
	if info.Size() > maxMediaBytes {
		return nil, nil, "", ErrMediaTooLarge
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, nil, "", err
	}
	// Re-stat the OPENED descriptor: the target could have been swapped between Stat and Open.
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, "", err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, "", errNotRegular
	}
	return f, fi, contentType, nil
}

// mediaHTTPStatus maps a media error to an HTTP status code (plan Decision 9). Containment
// violations (resolveProjectTarget's InvalidArgument) map to 403 so the AC's "rejecting" is
// unambiguous and distinguishable in tests; the media-specific sentinels get their precise codes.
func mediaHTTPStatus(err error) int {
	switch {
	case errors.Is(err, ErrUnsupportedMedia):
		return http.StatusUnsupportedMediaType // 415
	case errors.Is(err, ErrMediaTooLarge):
		return http.StatusRequestEntityTooLarge // 413
	case errors.Is(err, errNotRegular):
		return http.StatusBadRequest // 400
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		switch ce.Code() {
		case connect.CodeInvalidArgument:
			// outside the project directory, or inside protected plane state.
			return http.StatusForbidden // 403
		case connect.CodeNotFound:
			return http.StatusNotFound // 404
		case connect.CodeFailedPrecondition:
			// project_dir unset / not accessible / protected root.
			return http.StatusConflict // 409
		case connect.CodePermissionDenied:
			return http.StatusForbidden // 403
		}
		return http.StatusInternalServerError
	}
	if errors.Is(err, os.ErrNotExist) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// MediaHandler serves authenticated media files from a project's project_dir at
// GET /api/v1/projects/{id}/media?path=...
//
// It is mounted behind the auth middleware, so the tenant is always in the context. It does NOT rely
// on the Connect RBAC interceptor (which only fires for RPC procedures); it checks the project:read
// entitlement explicitly — the same entitlement ReadProjectFile requires.
//
// TUI-EXCLUDED BY DESIGN: media serving exists for Designer Mode, a web/desktop surface that renders
// sprites, SVGs, and HTML. A terminal has no renderer for any of them, so this handler is
// deliberately not wired into the TUI.
func (s *Service) MediaHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ctx := r.Context()

		// 1. Tenant must be present (the auth middleware sets it).
		tenantID := tenant.FromContext(ctx)
		if tenantID == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}

		// 2. Entitlement check. This is an HTTP endpoint, not a Connect RPC, so the RBAC interceptor
		//    does not fire here; project:read is checked explicitly. Done BEFORE any DB access so a
		//    forbidden caller never opens a transaction.
		ident, ok := auth.FromContext(ctx)
		if !ok || !ident.HasEntitlement("project:read") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}

		// 3. Project ID from the URL path (Go 1.22+ ServeMux wildcard {id}).
		projectID := r.PathValue("id")
		if projectID == "" {
			http.Error(w, "project id required", http.StatusBadRequest)
			return
		}

		// 4. Path query parameter.
		filePath := r.URL.Query().Get("path")
		if strings.TrimSpace(filePath) == "" {
			http.Error(w, "path query parameter required", http.StatusBadRequest)
			return
		}

		// 5. Look up the project (tenant-scoped) to get project_dir. The tenant scoping IS the
		//    authorization: a caller naming another tenant's project id gets NotFound and never
		//    reaches the filesystem.
		projectDir, err := s.mediaProjectDir(ctx, tenantID, projectID)
		if err != nil {
			writeMediaError(w, s.log, err)
			return
		}
		if strings.TrimSpace(projectDir) == "" {
			http.Error(w, "project_dir is not set on this project", http.StatusConflict)
			return
		}

		// 6. Open through the contained, allowlisted core.
		f, info, contentType, err := openProjectMedia(projectDir, filePath)
		if err != nil {
			writeMediaError(w, s.log, err)
			return
		}
		defer f.Close()

		w.Header().Set("Content-Type", contentType)
		// Media files are mutable (Designer saves), so they are NOT immutable: private + no-cache so
		// the browser revalidates. http.ServeContent adds Last-Modified / If-Modified-Since / Range.
		w.Header().Set("Cache-Control", "private, no-cache")
		// Same-origin SVG with script is a stored-XSS vector against the plane; sandbox the document.
		if contentType == "image/svg+xml" || strings.HasPrefix(contentType, "text/html") {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'unsafe-inline'; sandbox")
		}
		http.ServeContent(w, r, filepath.Base(filePath), info.ModTime(), f)
	})
}

// mediaProjectDir resolves project_dir for id within tenantID, or returns a mapped error.
func (s *Service) mediaProjectDir(ctx context.Context, tenantID, projectID string) (string, error) {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return "", connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	p, err := db.GetProject(ctx, ttx.Tx, tenantID, projectID)
	if err != nil {
		return "", mapDBError(err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return "", connect.NewError(connect.CodeInternal, err)
	}
	return p.ProjectDir, nil
}

// writeMediaError maps a media error to an HTTP response. The connect message is already fixed
// (never a path), so it is safe to surface; anything unexpected is logged and genericised.
func writeMediaError(w http.ResponseWriter, log *slog.Logger, err error) {
	status := mediaHTTPStatus(err)
	switch status {
	case http.StatusForbidden, http.StatusNotFound, http.StatusConflict,
		http.StatusUnsupportedMediaType, http.StatusRequestEntityTooLarge, http.StatusBadRequest:
		http.Error(w, err.Error(), status)
	default:
		if log != nil {
			log.Error("media: serve", "error", err)
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}
