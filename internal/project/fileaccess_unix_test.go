//go:build unix

package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
)

func assertFileAccessCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected code %v, got nil error", want)
	}
	if connect.CodeOf(err) != want {
		t.Fatalf("expected code %v, got %v (%v)", want, connect.CodeOf(err), err)
	}
}

// setupFileAccessFixture builds root/ with a real file plus a file symlink and a dir symlink
// pointing outside root. outside holds the leak sentinel.
func setupFileAccessFixture(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "project")
	outside = filepath.Join(base, "outside")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "SECRET.txt"), []byte("OUTSIDE_SECRET_7f3a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "SECRET.txt"), filepath.Join(root, "escape-link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape-dir")); err != nil {
		t.Fatal(err)
	}
	return root, outside
}

func TestListFilesInDirOutsideSymlinksNeutral(t *testing.T) {
	root, outside := setupFileAccessFixture(t)
	resp, err := ListFilesInDir(root, "")
	if err != nil {
		t.Fatalf("ListFilesInDir: %v", err)
	}
	byName := map[string]bool{}
	for _, e := range resp.Entries {
		byName[e.Name] = true
		if e.Name == "escape-link.txt" || e.Name == "escape-dir" {
			if e.IsDir {
				t.Errorf("%s: IsDir must be false for an outside-resolving symlink", e.Name)
			}
			if e.Size != 0 {
				t.Errorf("%s: Size must be 0, got %d", e.Name, e.Size)
			}
			if e.IsBinary {
				t.Errorf("%s: IsBinary must be false for an outside-resolving symlink", e.Name)
			}
		}
	}
	if !byName["escape-link.txt"] || !byName["escape-dir"] || !byName["main.go"] {
		t.Fatalf("expected escape-link.txt, escape-dir and main.go in listing, got %v", byName)
	}
	_ = outside
}

func TestListFilesInDirTraversalRefused(t *testing.T) {
	root, outside := setupFileAccessFixture(t)
	for _, sub := range []string{"../", "../outside", "escape-dir"} {
		_, err := ListFilesInDir(root, sub)
		assertFileAccessCode(t, err, connect.CodeInvalidArgument)
		if strings.Contains(err.Error(), outside) || strings.Contains(err.Error(), root) {
			t.Errorf("subpath %q: error leaks a path: %v", sub, err)
		}
		if !strings.Contains(err.Error(), "outside the project directory") {
			t.Errorf("subpath %q: want refusal text, got %v", sub, err)
		}
	}
}

func TestListFilesInDirNoProjectDir(t *testing.T) {
	_, err := ListFilesInDir("", "")
	assertFileAccessCode(t, err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), "project_dir is not set") {
		t.Errorf("want no-project-dir text, got %v", err)
	}
}

func TestListFilesInDirMissingRootInternal(t *testing.T) {
	_, err := ListFilesInDir(filepath.Join(t.TempDir(), "gone"), "")
	assertFileAccessCode(t, err, connect.CodeInternal)
	if !strings.Contains(err.Error(), "list directory failed") {
		t.Errorf("want fixed internal text, got %v", err)
	}
}

func TestReadFileInDirTraversalRefused(t *testing.T) {
	root, outside := setupFileAccessFixture(t)
	for _, p := range []string{"../outside/SECRET.txt", "escape-link.txt"} {
		resp, err := ReadFileInDir(root, p)
		assertFileAccessCode(t, err, connect.CodeInvalidArgument)
		if resp != nil && len(resp.Content) != 0 {
			t.Errorf("path %q: must return no content", p)
		}
		if strings.Contains(err.Error(), outside) || strings.Contains(err.Error(), root) {
			t.Errorf("path %q: error leaks a path: %v", p, err)
		}
	}
}
