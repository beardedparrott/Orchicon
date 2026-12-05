package execution

// todos_snapshot_test.go — the run-state todo snapshot is keyed by RUN, not by execution, so the
// selection logic (not the file layout) is what stops a resumed run from opening with the previous
// execution's all-completed list still crossed off.

import (
	"testing"
	"time"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/worktree"
)

// TestTodosFromSnapshotMapsTheProtoShape pins the run-state source's mapping.
func TestTodosFromSnapshotMapsTheProtoShape(t *testing.T) {
	snap := []worktree.TodoItem{
		{Content: "first", Status: "in_progress", Priority: "high"},
		{Content: "second", Status: "completed", Priority: "medium"},
		// An unknown status must degrade to UNSPECIFIED, not fail the render — the
		// tool accepts whatever the model sends, so the panel has to tolerate it.
		{Content: "third", Status: "banana", Priority: ""},
	}
	got := todosFromSnapshot(snap)
	if len(got) != 3 {
		t.Fatalf("todosFromSnapshot returned %d items, want 3", len(got))
	}
	if got[0].GetContent() != "first" || got[0].GetStatus() != apiv1.TodoStatus_TODO_STATUS_IN_PROGRESS ||
		got[0].GetPriority() != apiv1.TodoPriority_TODO_PRIORITY_HIGH {
		t.Errorf("item 0 = %+v, want first/in_progress/high", got[0])
	}
	if got[1].GetStatus() != apiv1.TodoStatus_TODO_STATUS_COMPLETED {
		t.Errorf("item 1 status = %v, want completed", got[1].GetStatus())
	}
	if got[2].GetStatus() != apiv1.TodoStatus_TODO_STATUS_UNSPECIFIED {
		t.Errorf("an unknown status must map to UNSPECIFIED, got %v", got[2].GetStatus())
	}
	if got := todosFromSnapshot(nil); got != nil {
		t.Errorf("an empty snapshot must yield nil, got %+v", got)
	}
}

// completedSnapshot is the shape that caused the bug: a prior execution's final, all-crossed-off list.
func completedSnapshot() []worktree.TodoItem {
	return []worktree.TodoItem{
		{Content: "Prior step item A", Status: "completed", Priority: "high"},
		{Content: "Prior step item B", Status: "completed", Priority: "medium"},
	}
}

// TestSnapshotBelongsToBounds is the table test for the ownership rule itself.
func TestSnapshotBelongsToBounds(t *testing.T) {
	start := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)

	cases := []struct {
		name    string
		mod     time.Time
		started *time.Time
		ended   *time.Time
		want    bool
	}{
		{"nil started means never started", start.Add(time.Second), nil, nil, false},
		{"zero mtime", time.Time{}, &start, nil, false},
		{"mod exactly at start", start, &start, nil, true},
		{"mod before start is a prior execution", start.Add(-time.Nanosecond), &start, nil, false},
		{"mod one minute before start", start.Add(-time.Minute), &start, nil, false},
		{"mid-execution", start.Add(30 * time.Second), &start, nil, true},
		{"within grace past end", end.Add(snapshotGrace), &start, &end, true},
		{"just past grace", end.Add(snapshotGrace + time.Millisecond), &start, &end, false},
		{"successor execution's write", start.Add(10 * time.Minute), &start, &end, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := snapshotBelongsTo(tc.mod, tc.started, tc.ended); got != tc.want {
				t.Errorf("snapshotBelongsTo(mod=%v, started=%v, ended=%v) = %v, want %v",
					tc.mod, tc.started, tc.ended, got, tc.want)
			}
		})
	}
}

// TestSelectTodosIgnoresPriorExecutionSnapshot_NoParts is AC1 without todowrite parts: a resumed
// execution that has not yet called todowrite must report EMPTY, not the previous execution's
// crossed-off list.
func TestSelectTodosIgnoresPriorExecutionSnapshot_NoParts(t *testing.T) {
	start := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	staleMod := start.Add(-time.Minute) // written by the PRIOR execution

	got := selectExecutionTodos(completedSnapshot(), staleMod, true, &start, nil, nil)
	if len(got) != 0 {
		t.Fatalf("a new execution with no todowrite of its own must start EMPTY, got %d stale item(s): %+v",
			len(got), got)
	}
}

// TestSelectTodosIgnoresPriorExecutionSnapshot_WithOwnParts is AC1/AC2 with parts: once the resumed
// execution submits its own todowrite, that list wins over the stale snapshot.
func TestSelectTodosIgnoresPriorExecutionSnapshot_WithOwnParts(t *testing.T) {
	start := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	staleMod := start.Add(-time.Minute)

	parts := []db.SessionPart{sessionParts(db.SessionPartToolUse, 1, todowritePart([]any{
		item("Read the new acceptance criteria", "pending", "high"),
		item("Reproduce the stale todos", "in_progress", "high"),
	}))}
	got := selectExecutionTodos(completedSnapshot(), staleMod, true, &start, nil, parts)
	if len(got) != 2 {
		t.Fatalf("got %d todos, want the execution's own 2", len(got))
	}
	if got[0].GetContent() != "Read the new acceptance criteria" ||
		got[0].GetStatus() != apiv1.TodoStatus_TODO_STATUS_PENDING {
		t.Errorf("todo[0] = %+v, want the new execution's pending item, not the prior completed list", got[0])
	}
	if got[1].GetContent() != "Reproduce the stale todos" ||
		got[1].GetStatus() != apiv1.TodoStatus_TODO_STATUS_IN_PROGRESS {
		t.Errorf("todo[1] = %+v, want in_progress", got[1])
	}
}

// TestSelectTodosPrefersFreshSnapshot keeps today's live behaviour: the snapshot written DURING this
// execution is authoritative (it covers todowrites the transcript parser may not recognise).
func TestSelectTodosPrefersFreshSnapshot(t *testing.T) {
	start := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	freshMod := start.Add(10 * time.Second)

	parts := []db.SessionPart{sessionParts(db.SessionPartToolUse, 1, todowritePart([]any{
		item("Transcript-only item", "pending", "low"),
	}))}
	got := selectExecutionTodos(completedSnapshot(), freshMod, true, &start, nil, parts)
	if len(got) != 2 {
		t.Fatalf("got %d todos, want the fresh snapshot's 2", len(got))
	}
	if got[0].GetContent() != "Prior step item A" ||
		got[0].GetStatus() != apiv1.TodoStatus_TODO_STATUS_COMPLETED {
		t.Errorf("todo[0] = %+v, want the snapshot's item A (fresh snapshot wins)", got[0])
	}
}

// TestSelectTodosIgnoresSuccessorSnapshot pins the other direction: viewing an execution that has
// ENDED must not show a later execution's list.
func TestSelectTodosIgnoresSuccessorSnapshot(t *testing.T) {
	start := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	laterMod := start.Add(10 * time.Minute) // written by the NEXT execution

	parts := []db.SessionPart{sessionParts(db.SessionPartToolUse, 1, todowritePart([]any{
		item("This execution's own item", "completed", "medium"),
	}))}
	got := selectExecutionTodos([]worktree.TodoItem{
		{Content: "Successor item", Status: "in_progress", Priority: "high"},
	}, laterMod, true, &start, &end, parts)
	if len(got) != 1 || got[0].GetContent() != "This execution's own item" {
		t.Fatalf("an ended execution must fall back to its own transcript, got %+v", got)
	}
}

// TestSelectTodosNoSnapshotUsesTranscript covers the common case of an execution with no snapshot at
// all (snapOK=false), which must still surface its own todowrites.
func TestSelectTodosNoSnapshotUsesTranscript(t *testing.T) {
	start := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	parts := []db.SessionPart{sessionParts(db.SessionPartToolUse, 4, todowritePart([]any{
		item("Only from the transcript", "pending", "medium"),
	}))}
	got := selectExecutionTodos(nil, time.Time{}, false, &start, nil, parts)
	if len(got) != 1 || got[0].GetContent() != "Only from the transcript" {
		t.Fatalf("got %+v, want the single transcript item", got)
	}
}
