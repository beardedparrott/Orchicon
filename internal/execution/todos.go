package execution

import (
	"encoding/json"
	"time"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/worktree"
)

// snapshotGrace tolerates a final todowrite landing just after ended_at was stamped (the file is
// written by the adapter; ended_at is stamped by the plane, a hair later).
const snapshotGrace = 30 * time.Second

// snapshotBelongsTo reports whether a run-state todo snapshot last modified at `mod` was written
// during the lifetime of the execution [started, ended]. The snapshot file is keyed by RUN, so
// without this check a resumed run (or the next step of a healthy run) shows its predecessor's
// crossed-off list from frame 1 — the bug this scoping fixes.
//
// A nil `started` means the execution never started, so the snapshot cannot be its own. The
// StartedAt bound has no tolerance on purpose: a negative one would re-admit the prior step's final
// write when steps chain quickly. The EndedAt bound tolerates `snapshotGrace`.
func snapshotBelongsTo(mod time.Time, started, ended *time.Time) bool {
	if started == nil || mod.IsZero() || mod.Before(*started) {
		return false
	}
	if ended != nil && mod.After(ended.Add(snapshotGrace)) {
		return false
	}
	return true
}

// selectExecutionTodos picks the todo list to show for ONE execution: the run-state snapshot only if
// THIS execution wrote it (see snapshotBelongsTo), else the execution's own transcript tool_use
// parts, else nothing — a new execution starts with an empty list until its own model calls
// `todowrite`.
func selectExecutionTodos(snap []worktree.TodoItem, snapMod time.Time, snapOK bool,
	started, ended *time.Time, parts []db.SessionPart) []*apiv1.TodoItem {
	if snapOK && snapshotBelongsTo(snapMod, started, ended) {
		return todosFromSnapshot(snap)
	}
	return latestTodos(parts)
}

// latestTodos returns the worker's most recent todo list for an execution by walking its
// session-transcript tool_use parts from the highest sequence downward and returning the FIRST.
func latestTodos(parts []db.SessionPart) []*apiv1.TodoItem {
	for _, p := range parts {
		if p.Kind != db.SessionPartToolUse {
			continue
		}
		raw, ok := todoItemsFromPayload(p.Payload)
		if !ok {
			continue
		}
		out := make([]*apiv1.TodoItem, 0, len(raw))
		for _, t := range raw {
			out = append(out, &apiv1.TodoItem{
				Content:  t.Content,
				Status:   todoStatusFromString(t.Status),
				Priority: todoPriorityFromString(t.Priority),
			})
		}
		return out
	}
	return nil
}

// todosFromSnapshot maps the run-state snapshot's items to the proto shape the RPC returns.
func todosFromSnapshot(items []worktree.TodoItem) []*apiv1.TodoItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]*apiv1.TodoItem, 0, len(items))
	for _, t := range items {
		out = append(out, &apiv1.TodoItem{
			Content:  t.Content,
			Status:   todoStatusFromString(t.Status),
			Priority: todoPriorityFromString(t.Priority),
		})
	}
	return out
}

// rawTodo is the minimal shape of one todowrite todo entry.
type rawTodo struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
}

// todoItemsFromPayload decodes a persisted tool_use part payload (`{"part": <opencode part>,
// "error": ...}`) and returns the todos array of the part IF it is a completed todowrite call.
func todoItemsFromPayload(payload []byte) ([]rawTodo, bool) {
	if len(payload) == 0 {
		return nil, false
	}
	var env struct {
		Part json.RawMessage `json:"part"`
	}
	if err := json.Unmarshal(payload, &env); err != nil || len(env.Part) == 0 {
		return nil, false
	}
	var part struct {
		Tool  string          `json:"tool"`
		State json.RawMessage `json:"state"`
	}
	if err := json.Unmarshal(env.Part, &part); err != nil || part.Tool != "todowrite" {
		return nil, false
	}
	if len(part.State) == 0 {
		return nil, false
	}
	var state struct {
		Input json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(part.State, &state); err != nil || len(state.Input) == 0 {
		return nil, false
	}
	var input struct {
		Todos json.RawMessage `json:"todos"`
	}
	if err := json.Unmarshal(state.Input, &input); err != nil || len(input.Todos) == 0 {
		return nil, false
	}
	var todos []rawTodo
	if err := json.Unmarshal(input.Todos, &todos); err != nil || todos == nil {
		return nil, false
	}
	return todos, true
}

// todoStatusFromString maps a todowrite status string to the proto enum.
func todoStatusFromString(s string) apiv1.TodoStatus {
	switch s {
	case "pending":
		return apiv1.TodoStatus_TODO_STATUS_PENDING
	case "in_progress":
		return apiv1.TodoStatus_TODO_STATUS_IN_PROGRESS
	case "completed":
		return apiv1.TodoStatus_TODO_STATUS_COMPLETED
	case "cancelled":
		return apiv1.TodoStatus_TODO_STATUS_CANCELLED
	default:
		return apiv1.TodoStatus_TODO_STATUS_UNSPECIFIED
	}
}

// todoPriorityFromString maps a todowrite priority string to the proto enum.
// Unknown values map to UNSPECIFIED.
func todoPriorityFromString(s string) apiv1.TodoPriority {
	switch s {
	case "high":
		return apiv1.TodoPriority_TODO_PRIORITY_HIGH
	case "medium":
		return apiv1.TodoPriority_TODO_PRIORITY_MEDIUM
	case "low":
		return apiv1.TodoPriority_TODO_PRIORITY_LOW
	default:
		return apiv1.TodoPriority_TODO_PRIORITY_UNSPECIFIED
	}
}
