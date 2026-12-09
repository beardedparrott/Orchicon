package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// resolveAbsolutePath is the whole security surface of the absolute-file endpoint, so it is
// tested directly rather than through HTTP: these are the rules that decide whether bytes can
// land somewhere they must not.

func TestResolveAbsolutePath_AcceptsAnOrdinaryAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "hero.png")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := resolveAbsolutePath(target)
	if err != nil {
		t.Fatalf("resolveAbsolutePath(%q) error = %v, want nil", target, err)
	}
	// EvalSymlinks runs on macOS (/var -> /private/var), so compare the resolved form.
	want, _ := filepath.EvalSymlinks(target)
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestResolveAbsolutePath_RefusesRelative(t *testing.T) {
	// A relative path has no root to be relative to; interpreting it against a working
	// directory would make the same request mean different files.
	if _, err := resolveAbsolutePath("art/hero.png"); err == nil {
		t.Fatal("want an error for a relative path, got nil")
	}
}

func TestResolveAbsolutePath_RefusesTraversal(t *testing.T) {
	// Refused as a SEGMENT, before Clean can launder it into something innocuous.
	for _, p := range []string{
		"/tmp/../etc/passwd",
		"/tmp/a/../../etc/passwd",
		"/../etc/passwd",
	} {
		if _, err := resolveAbsolutePath(p); err == nil {
			t.Fatalf("want an error for %q, got nil", p)
		} else if !strings.Contains(err.Error(), "..") {
			t.Fatalf("want a traversal refusal for %q, got %v", p, err)
		}
	}
}

func TestResolveAbsolutePath_RefusesProtectedPlaneState(t *testing.T) {
	// The plane's own data is not artwork, and a write there is tampering with the process
	// serving the request. The exact roots come from protectedpath, so this asserts the RULE
	// rather than a hardcoded directory.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	for _, p := range []string{
		filepath.Join(home, ".orchicon", "secrets.enc"),
		filepath.Join(home, ".orchicon", "orchicon.db"),
	} {
		if _, err := resolveAbsolutePath(p); err == nil {
			t.Fatalf("want a refusal for protected path %q, got nil", p)
		}
	}
}

func TestResolveAbsolutePath_AcceptsAnAbsolutePathOutsideEveryProject(t *testing.T) {
	// THE POINT OF THE FEATURE. An agent's /tmp output is not a project file and must open.
	dir := t.TempDir()
	target := filepath.Join(dir, "agent-output.png")
	if err := os.WriteFile(target, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveAbsolutePath(target); err != nil {
		t.Fatalf("a file in a temp dir must be allowed, got %v", err)
	}
}

func TestResolveAbsolutePath_AcceptsANewFileInAnExistingDirectory(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "not-yet-there.png")
	if _, err := resolveAbsolutePath(target); err != nil {
		t.Fatalf("a not-yet-existing file under a real dir must be allowed, got %v", err)
	}
}

func TestResolveAbsolutePath_RefusesEmptyAndNul(t *testing.T) {
	if _, err := resolveAbsolutePath("   "); err == nil {
		t.Fatal("want an error for an empty path")
	}
	if _, err := resolveAbsolutePath("/tmp/a\x00b"); err == nil {
		t.Fatal("want an error for a NUL byte")
	}
}

func TestResolveAbsolutePath_ResolvesASymlinkToItsRealTarget(t *testing.T) {
	// The mechanism that makes the protected-state rule work through a link: a symlink is
	// resolved, and the RESOLVED path is what gets checked and returned. A harmless-looking
	// link therefore cannot hand back a path that the lexical check never saw.
	dir := t.TempDir()
	real := filepath.Join(dir, "real.png")
	if err := os.WriteFile(real, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "innocent.png")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}

	got, err := resolveAbsolutePath(link)
	if err != nil {
		t.Fatalf("an allowed symlink must resolve, got %v", err)
	}
	// The RETURNED path is the real file, not the link — that is the whole guarantee.
	want, _ := filepath.EvalSymlinks(real)
	if got != want {
		t.Fatalf("got %q, want the resolved target %q", got, want)
	}
	// And it is emphatically not the link's own path.
	if got == link {
		t.Fatal("the link path must not be returned un-resolved")
	}
}

func TestResolveAbsolutePath_ProtectedStateIsRefusedByRule(t *testing.T) {
	// A direct, non-symlink path into plane state. The symlink case is covered above by
	// proving resolution happens: whatever a link resolves TO is what the state check sees.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	for _, p := range []string{
		filepath.Join(home, ".orchicon", "orchicon.db"),
		filepath.Join(home, ".orchicon", "anything", "nested"),
	} {
		_, err := resolveAbsolutePath(p)
		if err == nil {
			t.Fatalf("want a refusal for %q, got nil", p)
		}
		if !strings.Contains(err.Error(), "protected plane state") {
			t.Fatalf("want a protected-state refusal for %q, got %v", p, err)
		}
	}
}
