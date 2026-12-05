package project

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// mediaExtensions is the allowlist of file extensions the media endpoint will serve, mapped to the
// Content-Type a browser/renderer expects. An extension OUTSIDE this set is refused with 403 — the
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
}

// MediaHandler serves authenticated media files from a project's project_dir at
// GET /api/v1/projects/{id}/media?path=...
//
// It is mounted behind the auth middleware, so the tenant is always in the context. It does NOT
// rely on the Connect RBAC interceptor (which only fires for RPC procedures); it checks the
// project:read entitlement explicitly — the same entitlement ReadProjectFile requires.
//
// THE CONTAINMENT IS resolveProjectTarget, the SAME function readProjectFile and writeProjectFile
// call. A media endpoint that re-implements the checks is the failure mode the extraction exists to
// prevent, and a media leak is as bad as a write leak: the caller sees the file's bytes.
//
// TUI-EXCLUDED BY DESIGN: media serving exists for Designer Mode, a web/desktop surface that renders
// sprites, SVGs, and HTML. A terminal has no renderer for any of them, so this handler is
// deliberately not wired into the TUI.
type MediaHandler struct {
	pool *db.Pool
	log  *slog.Logger
}

// NewMediaHandler constructs a MediaHandler over the pool.
func NewMediaHandler(pool *db.Pool, log *slog.Logger) *MediaHandler {
	return &MediaHandler{pool: pool, log: log}
}

// ServeHTTP implements http.Handler for GET /api/v1/projects/{id}/media?path=...
func (h *MediaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	//    does not fire here; project:read is checked explicitly.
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

	// 5. Extension allowlist, checked BEFORE any filesystem access so a request for a non-media
	//    file is refused without touching the disk.
	ext := strings.ToLower(filepath.Ext(filePath))
	mediaType, allowed := mediaExtensions[ext]
	if !allowed {
		http.Error(w, "unsupported media type", http.StatusForbidden)
		return
	}

	// 6. Look up the project (tenant-scoped) to get project_dir. The tenant scoping IS the
	//    authorization: a caller naming another tenant's project id gets NotFound and never reaches
	//    the filesystem.
	projectDir, err := h.projectDir(ctx, tenantID, projectID)
	if err != nil {
		h.writeProjectError(w, err)
		return
	}
	if strings.TrimSpace(projectDir) == "" {
		http.Error(w, "project_dir is not set on this project", http.StatusConflict)
		return
	}

	// 7. Containment: resolve the path within project_dir through the shared gate. resolveProjectTarget
	//    returns a *connect.Error with a FIXED message (never the path), so the message is safe to
	//    surface; the code decides the status.
	_, target, err := resolveProjectTarget(projectDir, filePath)
	if err != nil {
		h.writeConnectError(w, err)
		return
	}

	// 8. Stream the file. Stat first so Content-Length is set and a non-regular file (e.g. a
	//    directory) is refused without blocking on open.
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "file not found", http.StatusNotFound)
		} else {
			h.log.Error("media: stat", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	if !info.Mode().IsRegular() {
		http.Error(w, "path is not a regular file", http.StatusForbidden)
		return
	}
	f, err := os.Open(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "file not found", http.StatusNotFound)
		} else {
			h.log.Error("media: open", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	// No Cache-Control: media files can be edited via WriteProjectFile, so they are NOT immutable.
	// The browser revalidates on each navigation. (The blob endpoint, by contrast, IS immutable.)
	_, _ = io.Copy(w, f)
}

// projectDir resolves project_dir for id within tenantID, or returns a mapped error. The tenant
// scoping is the authorization boundary.
func (h *MediaHandler) projectDir(ctx context.Context, tenantID, projectID string) (string, error) {
	ttx, err := h.pool.BeginTenantTx(ctx, tenantID)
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

// writeProjectError maps a projectDir-lookup error to an HTTP status.
func (h *MediaHandler) writeProjectError(w http.ResponseWriter, err error) {
	var ce *connect.Error
	if errors.As(err, &ce) {
		switch ce.Code() {
		case connect.CodeNotFound:
			http.Error(w, "project not found", http.StatusNotFound)
			return
		}
	}
	h.log.Error("media: project lookup", "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// writeConnectError maps a connect error from resolveProjectTarget to an HTTP status. Only the code
// is used; the message is already fixed and never leaks a path.
func (h *MediaHandler) writeConnectError(w http.ResponseWriter, err error) {
	var ce *connect.Error
	if errors.As(err, &ce) {
		switch ce.Code() {
		case connect.CodeInvalidArgument:
			// outside the project directory, empty path, or inside protected plane state.
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		case connect.CodeFailedPrecondition:
			// project_dir not set / not accessible / protected location.
			http.Error(w, "project directory not available", http.StatusConflict)
			return
		}
	}
	http.Error(w, "forbidden", http.StatusForbidden)
}
