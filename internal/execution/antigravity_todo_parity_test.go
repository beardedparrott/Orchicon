package execution

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/beardedparrott/orchicon/internal/antigravity"
	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/db"
)

// TestAntigravityMapperTodoWriteParsesWithoutAdapterBranch is the Antigravity leg of the todo-panel
// parity criterion: agy's MCP-spelled todowrite call is persisted by the Antigravity Mapper in the shared
// envelope and decodes through latestTodos with no adapter-specific branch.
func TestAntigravityMapperTodoWriteParsesWithoutAdapterBranch(t *testing.T) {
	var parts []db.SessionPart
	var seq int64
	m := antigravity.NewMapper("exec-agy-todo", claudeParityNoop{}, antigravity.MapperDeps{
		ExecDir: t.TempDir(),
		Record: func(_ context.Context, k string, payload map[string]any) {
			b, err := json.Marshal(payload)
			if err != nil {
				return
			}
			seq++
			parts = append(parts, db.SessionPart{Kind: k, Seq: seq, Payload: b})
		},
	})
	input := json.RawMessage(`{"todos":[{"content":"step 1","status":"in_progress","priority":"high"},{"content":"step 2","status":"pending","priority":"low"}]}`)
	info := acp.ToolCallInfo{ToolCallID: "tc-1", Name: "mcp_orchicon-todos_todowrite", Kind: "other", RawInput: input}
	m.Handle(context.Background(), acp.ToolCall{ToolCallInfo: info})
	info.Status = acp.StatusCompleted
	m.Handle(context.Background(), acp.ToolCallUpdate{ToolCallInfo: info})

	// DESC by seq, as the RPC walks them.
	var desc []db.SessionPart
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i].Kind == db.SessionPartToolUse {
			desc = append(desc, parts[i])
		}
	}
	if len(desc) == 0 {
		t.Fatal("the Antigravity mapper persisted no tool_use part for todowrite")
	}
	todos := latestTodos(desc)
	if len(todos) != 2 || todos[0].Content != "step 1" || todos[0].Priority != todoPriorityFromString("high") || todos[1].Status != todoStatusFromString("pending") {
		t.Fatalf("latestTodos = %+v, want the two agy todos", todos)
	}
}
