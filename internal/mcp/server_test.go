package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/askmode"
	"github.com/beardedparrott/orchicon/internal/askorchicon"
	"github.com/beardedparrott/orchicon/internal/db"
)

// stubRegistry returns a canned success for any tool call, so a server.Run
// with a large tools/call payload exercises only the stdio reader path.
type stubRegistry struct{}

func (stubRegistry) List() []ToolDef { return nil }

func (stubRegistry) Execute(_ context.Context, _ *db.Pool, _ string, _ json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`), nil
}

// TestServerRunHandlesLargePayload pins the large-payload batch_write fix (AC5): a single JSON-RPC
// tools/call line whose content is well over 64 KiB (the old bufio.Scanner.MaxScanTokenSize cap).
func TestServerRunHandlesLargePayload(t *testing.T) {
	big := strings.Repeat("x", 200_000)
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "batch_write",
			"arguments": map[string]any{
				"writes": []any{map[string]any{"path": "big.txt", "mode": "create", "content": big}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	line := append(payload, '\n')

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origStdin, origStdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	defer func() { os.Stdin, os.Stdout = origStdin, origStdout }()

	srv := New(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, stubRegistry{})

	// Feed the (large) line in a goroutine so a full pipe buffer never
	// deadlocks the reader; Run consumes it until EOF.
	go func() {
		_, _ = inW.Write(line)
		inW.Close()
	}()

	if err := srv.Run(context.Background()); err != nil {
		t.Fatalf("Run returned an error (token too long?): %v", err)
	}
	outW.Close()
	out, _ := io.ReadAll(outR)
	if !strings.Contains(string(out), "ok") {
		t.Fatalf("expected a result for the large payload call, got: %s", out)
	}
}

// scopeCapturingRegistry records the conversation scope each tool call ran under
// (and how many ran), so the stdio boundary can be asserted from the outside.
type scopeCapturingRegistry struct {
	scope askmode.ConversationScope
	calls int
	sawID bool
}

func (c *scopeCapturingRegistry) List() []ToolDef { return nil }

func (c *scopeCapturingRegistry) Execute(ctx context.Context, _ *db.Pool, _ string, _ json.RawMessage) (json.RawMessage, error) {
	c.scope = askmode.ConversationScopeFromContext(ctx)
	c.sawID = c.scope.ConversationID != ""
	c.calls++
	return json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`), nil
}

// driveToolCall runs one tools/call through the REAL stdio path (Run), so an assertion covers
// everything between the env var and the tool's context.
func driveToolCall(t *testing.T, reg ToolRegistry, pool *db.Pool, toolName string) string {
	t.Helper()
	return driveRequest(t, reg, pool, methodToolsCall, map[string]any{"name": toolName, "arguments": map[string]any{}})
}

// driveRequest runs one JSON-RPC request through the REAL stdio path (Run) and returns the response
// line. driveToolCall is a thin wrapper over it, so a tools/list assertion covers exactly the same
// path a tool call does — nothing between the registry and the wire is skipped.
func driveRequest(t *testing.T, reg ToolRegistry, pool *db.Pool, method string, params any) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatal(err)
	}
	line := append(payload, '\n')
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origStdin, origStdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	defer func() { os.Stdin, os.Stdout = origStdin, origStdout }()

	srv := New(slog.New(slog.NewTextHandler(io.Discard, nil)), pool, reg)
	go func() {
		_, _ = inW.Write(line)
		inW.Close()
	}()
	if err := srv.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	outW.Close()
	out, _ := io.ReadAll(outR)
	return string(out)
}

// THE SIDECAR IS A CHILD PROCESS.
func TestToolsCallRestoresTheConversationScopeFromEnv(t *testing.T) {
	t.Setenv("ORCHICON_MCP_CONVERSATION_ID", "conv-ask-1")
	t.Setenv("ORCHICON_MCP_CONVERSATION_PROJECT_ID", "proj-ask-1")
	reg := &scopeCapturingRegistry{}
	driveToolCall(t, reg, nil, "get_current_conversation")

	if reg.calls != 1 {
		t.Fatalf("tool calls = %d, want 1", reg.calls)
	}
	if reg.scope.ConversationID != "conv-ask-1" {
		t.Errorf("ConversationID = %q, want conv-ask-1 — the tool would answer \"no conversation is stamped on this turn\"", reg.scope.ConversationID)
	}
	if reg.scope.ProjectID != "proj-ask-1" {
		t.Errorf("ProjectID = %q, want proj-ask-1", reg.scope.ProjectID)
	}
}

// The OTHER half, and the one a careless implementation gets wrong: a sidecar that serves NO
// conversation (a worker execution, or the plane's own MCP) must leave the context UNSTAMPED.
func TestToolsCallLeavesTheScopeUnstampedWithoutTheEnv(t *testing.T) {
	t.Setenv("ORCHICON_MCP_CONVERSATION_ID", "")
	t.Setenv("ORCHICON_MCP_CONVERSATION_PROJECT_ID", "")
	reg := &scopeCapturingRegistry{}
	driveToolCall(t, reg, nil, "get_current_conversation")

	if reg.calls != 1 {
		t.Fatalf("tool calls = %d, want 1", reg.calls)
	}
	if reg.sawID {
		t.Errorf("a conversation id was stamped from nowhere: %+v", reg.scope)
	}
}

// A PROJECT WITHOUT A CONVERSATION IS NOT A SCOPE, and this is the edge a lazy guard gets wrong.
func TestToolsCallDoesNotStampAProjectWithoutAConversation(t *testing.T) {
	t.Setenv("ORCHICON_MCP_CONVERSATION_ID", "")
	t.Setenv("ORCHICON_MCP_CONVERSATION_PROJECT_ID", "p-orphan")
	reg := &scopeCapturingRegistry{}
	driveToolCall(t, reg, nil, "get_current_conversation")

	if reg.scope.ProjectID != "" {
		t.Errorf("ProjectID = %q leaked into a session with no conversation: %+v", reg.scope.ProjectID, reg.scope)
	}
	if reg.scope.ConversationID != "" {
		t.Errorf("ConversationID = %q was stamped from nowhere: %+v", reg.scope.ConversationID, reg.scope)
	}
}

// --- AC2: the `orchicon mcp` sidecar's Ask tool surface -------------------------------
//
// The Ask system prompt advertises tools by name to every adapter (native AND the external ones —
// antigravity, claude, opencode). An advertised name that `tools/list` does not carry is a tool the model
// will call and can never call, so the sidecar's list is pinned here through the REAL stdio path.

// sidecarRegistry builds the registry exactly as cmd/orchicon runMCP does: a bare askorchicon
// ToolRegistry plus the service-scoped tools the sidecar has to register for itself.
func sidecarRegistry(t *testing.T) *AskOrchiconRegistry {
	t.Helper()
	inner := askorchicon.NewToolRegistry(nil, slog.Default(), nil)
	askorchicon.RegisterSidecarTools(inner)
	return NewAskOrchiconRegistry(inner)
}

type listedTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema struct {
		Type       string                    `json:"type"`
		Properties map[string]propertySchema `json:"properties"`
		Required   []string                  `json:"required"`
	} `json:"inputSchema"`
}

func sidecarToolList(t *testing.T, reg ToolRegistry) map[string]listedTool {
	t.Helper()
	out := driveRequest(t, reg, nil, methodToolsList, nil)
	var resp struct {
		Result struct {
			Tools []listedTool `json:"tools"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.Split(out, "\n")[0])), &resp); err != nil {
		t.Fatalf("tools/list response: %v (%s)", err, out)
	}
	if resp.Error != nil {
		t.Fatalf("tools/list error: %s", resp.Error.Message)
	}
	byName := make(map[string]listedTool, len(resp.Result.Tools))
	for _, tl := range resp.Result.Tools {
		byName[tl.Name] = tl
	}
	return byName
}

// AC2: update_work_item is registered by the sidecar and reaches the wire with its full schema, so
// external-adapter Ask sessions can update an EXISTING work item, not only create one.
func TestAskSidecarListsUpdateWorkItem(t *testing.T) {
	tools := sidecarToolList(t, sidecarRegistry(t))

	u, ok := tools["update_work_item"]
	if !ok {
		t.Fatalf("update_work_item missing from tools/list (have %d tools); external-adapter Ask sessions "+
			"cannot update an existing work item", len(tools))
	}
	required := make(map[string]bool, len(u.InputSchema.Required))
	for _, r := range u.InputSchema.Required {
		required[r] = true
	}
	if !required["id"] {
		t.Errorf("update_work_item required = %v, want it to include \"id\"", u.InputSchema.Required)
	}
	for _, p := range []string{"id", "title", "description", "acceptance_criteria", "status", "priority", "kind", "recurrence"} {
		if _, ok := u.InputSchema.Properties[p]; !ok {
			t.Errorf("update_work_item properties missing %q", p)
		}
	}

	// list_adapter_kinds is advertised by the Ask prompt, so the sidecar must carry it too.
	if _, ok := tools["list_adapter_kinds"]; !ok {
		t.Error("list_adapter_kinds missing from tools/list — the Ask prompt advertises it")
	}

	// send_execution_message is DELIBERATELY absent: it routes through the plane process's in-memory
	// live-session router, which a separate sidecar process does not have, so it could only ever fail.
	if _, ok := tools["send_execution_message"]; ok {
		t.Error("send_execution_message must NOT be advertised by the sidecar — it can never succeed there")
	}
}

// AC2: update_work_item is not merely LISTED, it DISPATCHES. An unregistered name yields `ok`
// (ToolRegistry.Execute returns nil, nil for an unknown tool), so the real handler's own validation
// error proves the call reached it.
func TestAskSidecarUpdateWorkItemIsCallable(t *testing.T) {
	out := driveToolCall(t, sidecarRegistry(t), nil, "update_work_item")
	if !strings.Contains(out, "id is required") {
		t.Fatalf("update_work_item call = %s, want the handler's own \"id is required\" error — the tool "+
			"is registered but not reachable", out)
	}
	if !strings.Contains(out, `"isError":true`) {
		t.Errorf("update_work_item call must surface as an error result, got: %s", out)
	}
}

// The newly sidecar-registered tool dispatches too, and reports the built-in catalog's kinds.
func TestAskSidecarListAdapterKindsCallable(t *testing.T) {
	out := driveToolCall(t, sidecarRegistry(t), nil, "list_adapter_kinds")
	if !strings.Contains(out, "adapter_kinds") || !strings.Contains(out, "opencode") {
		t.Fatalf("list_adapter_kinds call = %s, want the adapter-kinds payload", out)
	}
}
