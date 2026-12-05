package project

// writefile_test.go — AC3 evidence: writeProjectFile writes text/binary bytes to a regular
// file inside project_dir under ResolveWithin + protectedpath containment, atomically,
// and the audit snapshot never carries the content.
//
// writeProjectFile is the DB-FREE filesystem core of the WriteProjectFile RPC (the RPC
// adds the tenant-scoped project_dir lookup and the audit row), so every rule below is
// exercised here without a database — the same hermetic pattern readfile_test.go uses.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
)

// TestWriteProjectFileCreatesAndWrites is the happy path: content lands at the right
// place, the result reports size/rel/created/sha256, and no temp file is left behind.
func TestWriteProjectFileCreatesAndWrites(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	content := []byte("sprite bytes v2")

	// create_parents=true: Designer Mode saving into a not-yet-existing assets/ is the
	// common case. (create_parents=false with a missing parent is NotFound — pinned in
	// TestWriteProjectFileCreateParents.)
	res, err := writeProjectFile(root, "assets/a.txt", content, true)
	if err != nil {
		t.Fatalf("writeProjectFile: %v", err)
	}
	got, rerr := os.ReadFile(filepath.Join(root, "assets", "a.txt"))
	if rerr != nil {
		t.Fatalf("read back: %v", rerr)
	}
	if string(got) != string(content) {
		t.Errorf("content = %q, want %q", got, content)
	}
	if res.Size != int64(len(content)) {
		t.Errorf("Size = %d, want %d", res.Size, len(content))
	}
	if res.Rel != filepath.Join("assets", "a.txt") {
		t.Errorf("Rel = %q, want assets/a.txt", res.Rel)
	}
	if !res.Created {
		t.Error("Created = false, want true for a new file")
	}
	want := sha256.Sum256(content)
	if res.SHA256 != hex.EncodeToString(want[:]) {
		t.Errorf("SHA256 = %q, want %q", res.SHA256, hex.EncodeToString(want[:]))
	}
	// Atomic write must not litter the directory with temp files.
	matches, _ := filepath.Glob(filepath.Join(root, "assets", ".orchicon-write-*"))
	if len(matches) != 0 {
		t.Errorf("temp files left behind: %v", matches)
	}
}

// TestWriteProjectFileOverwritePreservesMode: an existing file's permissions survive a
// save (a Designer edit must not silently widen permissions).
func TestWriteProjectFileOverwritePreservesMode(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	target := filepath.Join(root, "s.svg")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	res, err := writeProjectFile(root, "s.svg", []byte("new"), false)
	if err != nil {
		t.Fatalf("writeProjectFile: %v", err)
	}
	if res.Created {
		t.Error("Created = true, want false for an overwrite")
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatalf("lstat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600 preserved", info.Mode().Perm())
	}
}

// TestWriteProjectFileCreateParents: missing parents are created only when asked.
func TestWriteProjectFileCreateParents(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()

	// Without createParents a missing parent is NotFound.
	_, err := writeProjectFile(root, "deep/nested/x.png", []byte("x"), false)
	assertCode(t, err, connect.CodeNotFound)

	// With createParents the nested file lands.
	if _, err := writeProjectFile(root, "deep/nested/x.png", []byte("x"), true); err != nil {
		t.Fatalf("writeProjectFile with createParents: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "deep", "nested", "x.png")); err != nil {
		t.Errorf("nested file missing: %v", err)
	}
}

// TestWriteProjectFileTraversalRejected: ".." is refused and NOTHING is written outside
// the root.
func TestWriteProjectFileTraversalRejected(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	parent := filepath.Dir(root)
	escape := filepath.Join(parent, "escaped.txt")
	defer os.Remove(escape)

	_, err := writeProjectFile(root, "../escaped.txt", []byte("evil"), true)
	assertCode(t, err, connect.CodeInvalidArgument)
	if _, serr := os.Stat(escape); serr == nil {
		t.Fatal("traversal write created a file outside the root")
	}
}

// TestWriteProjectFileAbsolutePathOutsideRejected: an absolute path outside the root is
// refused.
func TestWriteProjectFileAbsolutePathOutsideRejected(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	_, err := writeProjectFile(root, outside, []byte("x"), false)
	assertCode(t, err, connect.CodeInvalidArgument)
}

// TestWriteProjectFileGitInternalsRejected: writing into .git is refused — the RPC edits
// project files, never repository internals.
func TestWriteProjectFileGitInternalsRejected(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	_, err := writeProjectFile(root, ".git/config", []byte("x"), false)
	assertCode(t, err, connect.CodeInvalidArgument)
}

// TestWriteProjectFileRootIsNotAFile: the project_dir itself is not a writable target.
func TestWriteProjectFileRootIsNotAFile(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	_, err := writeProjectFile(root, ".", []byte("x"), false)
	assertCode(t, err, connect.CodeInvalidArgument)
}

// TestWriteProjectFileSymlinkTargetRejected: an existing symlink as the target is refused
// and the file it points at is NOT modified.
func TestWriteProjectFileSymlinkTargetRejected(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target.txt")
	if err := os.WriteFile(outside, []byte("original"), 0o644); err != nil {
		t.Fatalf("seed outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}
	_, err := writeProjectFile(root, "link.txt", []byte("evil"), false)
	assertCode(t, err, connect.CodeInvalidArgument)
	got, rerr := os.ReadFile(outside)
	if rerr != nil {
		t.Fatalf("read outside: %v", rerr)
	}
	if string(got) != "original" {
		t.Errorf("symlink target was modified: %q", got)
	}
}

// TestWriteProjectFileSymlinkedParentEscapeRejected is the verifyParentWritable pin: a
// symlinked parent that escapes the root is refused BEFORE create_parents can create
// anything through the link — no filesystem mutation on a refused path.
func TestWriteProjectFileSymlinkedParentEscapeRejected(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}
	_, err := writeProjectFile(root, "link/sub/x.png", []byte("data"), true)
	assertCode(t, err, connect.CodeInvalidArgument)
	// The refusal must not have created anything outside the root.
	if _, serr := os.Stat(filepath.Join(outside, "sub")); serr == nil {
		t.Fatal("refused write created a directory outside the root through the symlinked parent")
	}
}

// TestWriteProjectFileOversizeRejected: content over the 16 MiB cap is
// ResourceExhausted, and nothing is written.
func TestWriteProjectFileOversizeRejected(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	big := make([]byte, maxWriteBytes+1)
	_, err := writeProjectFile(root, "big.png", big, false)
	assertCode(t, err, connect.CodeResourceExhausted)
	if _, serr := os.Stat(filepath.Join(root, "big.png")); serr == nil {
		t.Error("oversize write created a file")
	}
}

// TestWriteProjectFileEmptyContent: an empty write truncates/creates an empty file and
// reports size 0.
func TestWriteProjectFileEmptyContent(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "empty.txt"), []byte("not empty"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	res, err := writeProjectFile(root, "empty.txt", nil, false)
	if err != nil {
		t.Fatalf("writeProjectFile: %v", err)
	}
	if res.Size != 0 {
		t.Errorf("Size = %d, want 0", res.Size)
	}
	info, err := os.Lstat(filepath.Join(root, "empty.txt"))
	if err != nil {
		t.Fatalf("lstat: %v", err)
	}
	if info.Size() != 0 {
		t.Errorf("on-disk size = %d, want 0", info.Size())
	}
}

// TestFileWrittenAuditSnapshotNeverCarriesContent: the audit projection has exactly the
// path/size/created/sha256 keys and none of the written bytes — the one invariant an
// audit table must not violate.
func TestFileWrittenAuditSnapshotNeverCarriesContent(t *testing.T) {
	secret := "SECRET-SPRITE-BYTES"
	res := writeResult{
		Rel:     "assets/a.png",
		Size:    int64(len(secret)),
		Created: true,
		SHA256:  strings.Repeat("ab", 32),
	}
	snap := fileWrittenAuditSnapshot(res)
	blob, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if strings.Contains(string(blob), secret) {
		t.Errorf("audit snapshot leaked content: %s", blob)
	}
	for _, key := range []string{"path", "size", "created", "sha256"} {
		if _, ok := snap[key]; !ok {
			t.Errorf("audit snapshot missing key %q", key)
		}
	}
	if len(snap) != 4 {
		t.Errorf("audit snapshot has %d keys, want exactly 4: %v", len(snap), snap)
	}
}

// TestHasGitComponent pins the component-wise rule: a ".git" SEGMENT is refused, but a
// file merely named "*.git" (repo.git/config) is a legal project file.
func TestHasGitComponent(t *testing.T) {
	root := "/proj"
	cases := []struct {
		target string
		want   bool
	}{
		{"/proj/.git/config", true},
		{"/proj/sub/.git/HEAD", true},
		{"/proj/repo.git/config", false},
		{"/proj/assets/a.png", false},
	}
	for _, c := range cases {
		if got := hasGitComponent(root, c.target); got != c.want {
			t.Errorf("hasGitComponent(%q) = %v, want %v", c.target, got, c.want)
		}
	}
	if !errors.Is(nil, nil) {
		t.Fatal("unreachable")
	}
}
