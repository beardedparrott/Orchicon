package project

// media_test.go — AC2 evidence: the media path streams binary image/media files from
// project_dir under contextfiles.ResolveWithin + protectedpath containment, and refuses
// outside-root, protected-path, and non-media-extension requests.
//
// openProjectMedia is the DB-FREE core of the endpoint (the RPC/handler layer only adds
// the tenant-scoped project_dir lookup), so every containment rule below is exercised
// here without a database — the same hermetic pattern readfile_test.go uses.

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
)

// TestOpenProjectMediaAllowedExtensions: every allowlisted extension opens and reports
// the mapped Content-Type; case-insensitive extensions are accepted.
func TestOpenProjectMediaAllowedExtensions(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()

	cases := []struct{ ext, wantType string }{
		{".png", "image/png"},
		{".jpg", "image/jpeg"},
		{".jpeg", "image/jpeg"},
		{".webp", "image/webp"},
		{".gif", "image/gif"},
		{".svg", "image/svg+xml"},
		{".aseprite", "application/octet-stream"},
		// `.xlsx` is served so the Designer's table surface can load a workbook: ReadProjectFile
		// reports it binary with an EMPTY body, so the media endpoint is its only transport.
		{".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
		{".PNG", "image/png"}, // case-insensitive
	}
	for i, c := range cases {
		name := filepath.Join(root, "img"+string(rune('a'+i))+c.ext)
		if err := os.WriteFile(name, []byte("bytes"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		f, _, ct, err := openProjectMedia(root, filepath.Base(name))
		if err != nil {
			t.Fatalf("openProjectMedia(%s): %v", c.ext, err)
		}
		if f != nil {
			_ = f.Close()
		}
		if ct != c.wantType {
			t.Errorf("%s: Content-Type = %q, want %q", c.ext, ct, c.wantType)
		}
	}
}

// TestOpenProjectMediaTraversalRejected: a ".." path is refused by the shared gate
// (resolveProjectTarget → contextfiles.ResolveWithin) and maps to 403.
func TestOpenProjectMediaTraversalRejected(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(secret, []byte("top secret"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	rel := "../" + filepath.Base(outside) + "/secret.png"
	_, _, _, err := openProjectMedia(root, rel)
	if err == nil {
		t.Fatalf("openProjectMedia(%q) succeeded; traversal must be refused", rel)
	}
	assertCode(t, err, connect.CodeInvalidArgument)
	if got := mediaHTTPStatus(err); got != http.StatusForbidden {
		t.Errorf("mediaHTTPStatus = %d, want 403", got)
	}
}

// TestOpenProjectMediaAbsolutePathOutsideRejected: an absolute path outside the root is
// refused by the same gate.
func TestOpenProjectMediaAbsolutePathOutsideRejected(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	_, _, _, err := openProjectMedia(root, outside)
	if err == nil {
		t.Fatal("openProjectMedia(absolute outside path) succeeded; must be refused")
	}
	assertCode(t, err, connect.CodeInvalidArgument)
	if got := mediaHTTPStatus(err); got != http.StatusForbidden {
		t.Errorf("mediaHTTPStatus = %d, want 403", got)
	}
}

// TestOpenProjectMediaUnsupportedExtension: a non-media extension is refused BEFORE any
// filesystem access (415), even when the file exists.
func TestOpenProjectMediaUnsupportedExtension(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}
	_, _, _, err := openProjectMedia(root, "notes.txt")
	if !errors.Is(err, ErrUnsupportedMedia) {
		t.Fatalf("err = %v, want ErrUnsupportedMedia", err)
	}
	if got := mediaHTTPStatus(err); got != http.StatusUnsupportedMediaType {
		t.Errorf("mediaHTTPStatus = %d, want 415", got)
	}
}

// TestOpenProjectMediaMissingFileIsNotFound: an allowlisted extension that does not exist
// maps to 404 (not 500).
func TestOpenProjectMediaMissingFileIsNotFound(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	_, _, _, err := openProjectMedia(root, "missing.png")
	if err == nil {
		t.Fatal("openProjectMedia(missing) succeeded; want not-found")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
	if got := mediaHTTPStatus(err); got != http.StatusNotFound {
		t.Errorf("mediaHTTPStatus = %d, want 404", got)
	}
}

// TestOpenProjectMediaDirectoryRejected: a directory with a media extension is not a
// regular file and is refused (400), never opened.
func TestOpenProjectMediaDirectoryRejected(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "dir.png"), 0o755); err != nil {
		t.Fatalf("mkdir dir.png: %v", err)
	}
	_, _, _, err := openProjectMedia(root, "dir.png")
	if !errors.Is(err, errNotRegular) {
		t.Fatalf("err = %v, want errNotRegular", err)
	}
	if got := mediaHTTPStatus(err); got != http.StatusBadRequest {
		t.Errorf("mediaHTTPStatus = %d, want 400", got)
	}
}

// TestOpenProjectMediaSymlinkEscapeRejected: a symlink inside the root pointing at a
// file outside it is refused by resolveProjectTarget's EvalSymlinks check.
func TestOpenProjectMediaSymlinkEscapeRejected(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("symlink behaviour under root is environment-specific")
	}
	setupHermeticEnv(t)
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target.png")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.png")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}
	_, _, _, err := openProjectMedia(root, "link.png")
	if err == nil {
		t.Fatal("openProjectMedia(symlink escape) succeeded; must be refused")
	}
	// ResolveWithin refuses it (InvalidArgument) — 403 at the HTTP layer.
	if got := mediaHTTPStatus(err); got != http.StatusForbidden {
		t.Errorf("mediaHTTPStatus = %d, want 403 (err=%v)", got, err)
	}
}

// TestMediaHTTPStatusMapping pins the status table the handler surfaces, so a future
// refactor of mediaHTTPStatus cannot silently change what clients see.
func TestMediaHTTPStatusMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"unsupported", ErrUnsupportedMedia, http.StatusUnsupportedMediaType},
		{"too large", ErrMediaTooLarge, http.StatusRequestEntityTooLarge},
		{"not regular", errNotRegular, http.StatusBadRequest},
		{"not exist", os.ErrNotExist, http.StatusNotFound},
		{"invalid argument", connect.NewError(connect.CodeInvalidArgument, errors.New("x")), http.StatusForbidden},
		{"not found", connect.NewError(connect.CodeNotFound, errors.New("x")), http.StatusNotFound},
		{"precondition", connect.NewError(connect.CodeFailedPrecondition, errors.New("x")), http.StatusConflict},
		{"permission denied", connect.NewError(connect.CodePermissionDenied, errors.New("x")), http.StatusForbidden},
		{"internal", connect.NewError(connect.CodeInternal, errors.New("x")), http.StatusInternalServerError},
		{"other", errors.New("boom"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		if got := mediaHTTPStatus(c.err); got != c.want {
			t.Errorf("%s: mediaHTTPStatus = %d, want %d", c.name, got, c.want)
		}
	}
}
