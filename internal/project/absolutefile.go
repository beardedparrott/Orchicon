package project

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/protectedpath"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// absoluteFileHTTPHandler serves and saves ONE file at an ABSOLUTE host path, with no
// project association.
//
// WHY THIS EXISTS, AND WHY IT IS A SEPARATE ENDPOINT. project_dir containment is right for
// project files: a project's path is relative to a root, and that root IS the authorization.
// But an agent writing to /tmp, or an operator editing a file in a folder that is not a
// registered project, is not a project file and never will be. Forcing those into the
// project model means either registering throwaway projects or weakening a containment
// every existing caller depends on. So this endpoint is the operator's explicit "outside
// projects" surface: absolute paths only, its own entitlement, and every access audited.
//
// WHAT IT IS NOT: it does not replace or relax the project paths. ReadProjectFile,
// WriteProjectFile and MediaHandler keep their containment untouched, so nothing that was
// denied before becomes allowed — this is a deliberate, separately-authorized door.
//
// THE HARD FLOOR, which is not negotiable:
//
//   - ABSOLUTE paths only. A relative path has no root to be relative to and is refused
//     rather than interpreted against some working directory.
//   - ".." is refused BEFORE cleaning, so a path cannot be laundered through a traversal.
//   - PROTECTED PLANE STATE IS REFUSED for BOTH directions. The control plane's own data
//     (~/.orchicon, the state DB, secrets material) is not the operator's artwork, and a
//     write there is not a design edit — it is tampering with the plane serving the
//     request. This is the same rule the project paths already enforce.
//   - A SYMLINK TARGET is resolved and re-checked, so a link planted at a harmless path
//     cannot point the read/write into protected state.
//   - It never serves `.git` internals: rewriting an object file corrupts history in a way
//     `git status` cannot see coming.
//
// ENTITLEMENT: `project:read` for GET, `project:write` for POST. Reusing the existing
// entitlements rather than inventing new ones means the operator's current role already
// expresses intent, and a read-only role cannot write arbitrary host files. The endpoint
// checks them itself because it is a plain http.Handler — the Connect RBAC interceptor does
// not fire for it.
//
// AUDIT: every successful WRITE is logged with the real absolute path and the actor. A
// project write is auditable because the project scopes it; an absolute write has no such
// anchor, so the log line IS the record of where bytes landed.

// absoluteFileMaxBytes caps a served or saved file (64 MiB), matching the media endpoint. An
// unbounded read from a path the caller names is a denial-of-service vector.
const absoluteFileMaxBytes = 64 << 20

// errAbsoluteForbidden marks a refusal that is a POLICY decision (protected state, .git) as
// opposed to a not-found or a bad path. Kept distinct so the handler can answer 403 with the
// reason rather than a bare 400.
var errAbsoluteForbidden = errors.New("path is not allowed")

// absoluteFileError maps a resolution error to an HTTP status and a safe message.
func absoluteFileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errAbsoluteForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "file not found", http.StatusNotFound)
	case errors.Is(err, os.ErrPermission):
		http.Error(w, "permission denied", http.StatusForbidden)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

// resolveAbsolutePath validates an absolute path for the absolute-file endpoint.
//
// Split from the handler so the rules are unit-testable with no database, no tenant and no
// HTTP — the same reason openProjectMedia is split out of MediaHandler.
func resolveAbsolutePath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("path query parameter required")
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains a NUL byte")
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("an absolute path is required")
	}
	// REFUSE TRAVERSAL BEFORE CLEANING. filepath.Clean would collapse "a/../../b" into
	// something innocuous, laundering an attempted escape into a valid path; refusing the
	// segment outright is the honest answer.
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == ".." {
			return "", errors.New("path must not contain '..'")
		}
	}
	clean := filepath.Clean(p)

	// PROTECTED PLANE STATE, checked on the LEXICAL path and again on the resolved one.
	stateRoots := protectedpath.StateRoots("")
	if hit := protectedpath.WithinAny(clean, stateRoots); hit != "" {
		return "", fmt.Errorf("%w: %s is inside protected plane state", errAbsoluteForbidden, clean)
	}
	// Resolve symlinks when the target exists; a link must not carry the request into state
	// that the lexical check just approved.
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		if hit := protectedpath.WithinAny(real, stateRoots); hit != "" {
			return "", fmt.Errorf("%w: %s resolves into protected plane state", errAbsoluteForbidden, real)
		}
		return real, nil
	} else if !os.IsNotExist(err) {
		// A permissions or loop error: do not guess at a path we could not resolve.
		return "", err
	}
	// The target does not exist (a new file). Resolve its PARENT so a symlinked directory
	// cannot smuggle the write elsewhere.
	parent := filepath.Dir(clean)
	if realParent, err := filepath.EvalSymlinks(parent); err == nil {
		if hit := protectedpath.WithinAny(realParent, stateRoots); hit != "" {
			return "", fmt.Errorf("%w: %s resolves into protected plane state", errAbsoluteForbidden, realParent)
		}
	}
	return clean, nil
}

// hasGitComponentAbs reports whether any path element is `.git`.
func hasGitComponentAbs(p string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == ".git" {
			return true
		}
	}
	return false
}

// AbsoluteFileHandler serves and saves one file at an absolute path.
//
//	GET  /api/v1/files/absolute?path=/abs/path   → the file's bytes
//	POST /api/v1/files/absolute?path=/abs/path   → write the body there
//
// The response to a write reports the path the bytes actually landed on, so the caller can
// tell the operator where the file went rather than assuming its request was honoured
// verbatim.
func (s *Service) AbsoluteFileHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		// 1. Tenant and identity. This is a plain http.Handler, so it sits behind the auth
		//    middleware but not the Connect RBAC interceptor — the checks below are its own.
		tenantID := tenant.FromContext(ctx)
		if tenantID == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		ident, ok := auth.FromContext(ctx)
		if !ok {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}

		switch r.Method {
		case http.MethodGet:
			if !ident.HasEntitlement("project:read") {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			s.serveAbsoluteFile(w, r)
		case http.MethodPost:
			if !ident.HasEntitlement("project:write") {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			s.writeAbsoluteFile(w, r, tenantID)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}

// serveAbsoluteFile answers the GET half: the file's bytes with a guessed content type.
func (s *Service) serveAbsoluteFile(w http.ResponseWriter, r *http.Request) {
	target, err := resolveAbsolutePath(r.URL.Query().Get("path"))
	if err != nil {
		absoluteFileError(w, err)
		return
	}
	if hasGitComponentAbs(target) {
		http.Error(w, "path is inside .git; project files only, never repository internals", http.StatusForbidden)
		return
	}
	f, err := os.Open(target)
	if err != nil {
		absoluteFileError(w, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "cannot stat file", http.StatusInternalServerError)
		return
	}
	if !info.Mode().IsRegular() {
		http.Error(w, "path is not a regular file", http.StatusBadRequest)
		return
	}
	if info.Size() > absoluteFileMaxBytes {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}

	// CONTENT TYPE FROM THE EXTENSION, with a conservative fallback. `application/octet-stream`
	// for anything unknown means a browser will download rather than try to render it.
	if ct := contentTypeForExt(filepath.Ext(target)); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	// An absolute path is outside every project, so nothing about it is cacheable BY PATH:
	// the same path can be a different file a second later, and a cached response would show
	// the operator stale art after their own save.
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filepath.Base(target), info.ModTime(), f)
}

// writeAbsoluteFile answers the POST half. The body is the new content.
func (s *Service) writeAbsoluteFile(w http.ResponseWriter, r *http.Request, tenantID string) {
	target, err := resolveAbsolutePath(r.URL.Query().Get("path"))
	if err != nil {
		absoluteFileError(w, err)
		return
	}
	if hasGitComponentAbs(target) {
		http.Error(w, "path is inside .git; never repository internals", http.StatusForbidden)
		return
	}

	// Read with a hard cap: a body that never ends must not become an out-of-memory crash.
	body, err := io.ReadAll(io.LimitReader(r.Body, absoluteFileMaxBytes+1))
	if err != nil {
		http.Error(w, "could not read the request body", http.StatusBadRequest)
		return
	}
	if len(body) > absoluteFileMaxBytes {
		http.Error(w, "content too large", http.StatusRequestEntityTooLarge)
		return
	}

	dir := filepath.Dir(target)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		http.Error(w, "the containing directory does not exist", http.StatusBadRequest)
		return
	}
	// ATOMIC: temp file in the TARGET'S OWN directory (so the rename cannot fail with EXDEV),
	// then rename over the target. A reader sees the whole old file or the whole new one —
	// never a half-written image, which for a binary format is corruption.
	tmp, err := os.CreateTemp(dir, ".orchicon-abs-*")
	if err != nil {
		http.Error(w, "cannot create a temporary file in that directory", http.StatusForbidden)
		return
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(body); err != nil {
		cleanup()
		http.Error(w, "could not write the file", http.StatusInternalServerError)
		return
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		http.Error(w, "could not flush the file", http.StatusInternalServerError)
		return
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		http.Error(w, "could not close the file", http.StatusInternalServerError)
		return
	}
	// Match the mode an ordinary file would get, rather than 0600 from CreateTemp: the
	// operator expects their own tools to be able to open what the Designer wrote.
	if err := os.Chmod(tmpName, 0o644); err != nil {
		cleanup()
		http.Error(w, "could not set file permissions", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmpName, target); err != nil {
		cleanup()
		http.Error(w, "could not replace the file", http.StatusInternalServerError)
		return
	}

	// THE AUDIT RECORD. A project write is scoped by its project; this one has no such anchor,
	// so the absolute path and the actor are logged — that line is the only trace of where the
	// bytes went.
	if s.log != nil {
		if ident, ok := auth.FromContext(r.Context()); ok {
			s.log.Info("absolute file write",
				"tenant", tenantID,
				"actor", ident.Subject,
				"path", target,
				"bytes", len(body),
			)
		} else {
			s.log.Info("absolute file write", "tenant", tenantID, "path", target, "bytes", len(body))
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `{"path":%q,"bytes":%d}`, target, len(body))
}

// contentTypeForExt — the media endpoint's allowlist, reused so the two agree. Anything not
// listed returns "" and the caller falls back to octet-stream.
func contentTypeForExt(ext string) string {
	return mediaExtensions[strings.ToLower(ext)]
}
