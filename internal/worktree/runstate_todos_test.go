package worktree

// runstate_todos_test.go — the run-state todo snapshot is keyed by RUN, so the plane can only tell
// WHICH execution wrote it from the file's modification time. These tests pin that the stat reader
// exposes that mtime (and stays silent when there is no snapshot to attribute).

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestReadRunTodoSnapshotStatReturnsItemsAndMtime is the happy path: after a save, the reader must
// return the same items AND the file's real modification time, so the caller can decide whether the
// snapshot belongs to the execution asking.
func TestReadRunTodoSnapshotStatReturnsItemsAndMtime(t *testing.T) {
	dir := t.TempDir()
	items := []TodoItem{
		{Content: "Read the plan", Status: "completed", Priority: "high"},
		{Content: "Implement the fix", Status: "in_progress", Priority: "high"},
	}
	if err := SaveRunTodoSnapshot(dir, items); err != nil {
		t.Fatalf("SaveRunTodoSnapshot: %v", err)
	}

	got, mod, ok := ReadRunTodoSnapshotStat(dir)
	if !ok {
		t.Fatalf("ReadRunTodoSnapshotStat(%q) ok=false, want true for a saved snapshot", dir)
	}
	if len(got) != 2 || got[0].Content != "Read the plan" || got[1].Status != "in_progress" {
		t.Errorf("items = %+v, want the two saved items", got)
	}
	fi, err := os.Stat(filepath.Join(dir, TodoSnapshotName))
	if err != nil {
		t.Fatalf("stat snapshot: %v", err)
	}
	if !mod.Equal(fi.ModTime()) {
		t.Errorf("mod = %v, want the file's mtime %v", mod, fi.ModTime())
	}
	if mod.IsZero() {
		t.Error("mtime must not be zero — it is what scopes the snapshot to an execution")
	}
}

// TestReadRunTodoSnapshotStatHonoursChtimes pins that the mtime is the file's, not the write time:
// pinning it to a known instant is what lets the execution-plane compare it against started_at.
func TestReadRunTodoSnapshotStatHonoursChtimes(t *testing.T) {
	dir := t.TempDir()
	if err := SaveRunTodoSnapshot(dir, []TodoItem{{Content: "stale", Status: "completed", Priority: "low"}}); err != nil {
		t.Fatalf("SaveRunTodoSnapshot: %v", err)
	}
	pinned := time.Date(2024, 6, 1, 9, 30, 0, 0, time.UTC)
	path := filepath.Join(dir, TodoSnapshotName)
	if err := os.Chtimes(path, pinned, pinned); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	got, mod, ok := ReadRunTodoSnapshotStat(dir)
	if !ok {
		t.Fatalf("ReadRunTodoSnapshotStat ok=false, want true")
	}
	if len(got) != 1 || got[0].Content != "stale" {
		t.Errorf("items = %+v, want the single saved item", got)
	}
	if !mod.Equal(pinned) {
		t.Errorf("mod = %v, want the pinned mtime %v", mod, pinned)
	}
}

// TestReadRunTodoSnapshotStatNoSnapshot covers the three "nothing to attribute" cases, each of which
// must report ok=false rather than an empty-but-trusted list.
func TestReadRunTodoSnapshotStatNoSnapshot(t *testing.T) {
	emptyDir := t.TempDir()
	if items, mod, ok := ReadRunTodoSnapshotStat(emptyDir); ok {
		t.Errorf("missing snapshot: got (%+v, %v, true), want ok=false", items, mod)
	}
	if _, mod, ok := ReadRunTodoSnapshotStat(emptyDir); ok || !mod.IsZero() {
		t.Errorf("missing snapshot: got mod=%v ok=%v, want zero time and ok=false", mod, ok)
	}
	// A snapshot the reader cannot decode must not be reported as existing either.
	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, TodoSnapshotName), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write bad snapshot: %v", err)
	}
	if items, mod, ok := ReadRunTodoSnapshotStat(badDir); ok {
		t.Errorf("undecodable snapshot: got (%+v, %v, true), want ok=false", items, mod)
	}
	// No run-state directory at all.
	if items, mod, ok := ReadRunTodoSnapshotStat(""); ok {
		t.Errorf("empty dir: got (%+v, %v, true), want ok=false", items, mod)
	}
}
