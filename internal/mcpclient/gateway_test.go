package mcpclient

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func gatewaySession(t *testing.T, specs []ServerSpec) *mcp.ClientSession {
	t.Helper()
	g := NewGateway(specs, nil)
	t.Cleanup(g.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	ct, st := mcp.NewInMemoryTransports()
	if _, err := g.Server().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func gwCall(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func gwText(r *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestGatewayFrontsServerLazily(t *testing.T) {
	spec := ServerSpec{ID: "42ffa861-9f5b-455c-8365-c73a6f2bc638", Name: "fixture", Type: TypeStdio, Command: fixtureArgs()}
	cs := gatewaySession(t, []ServerSpec{spec})

	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 4 {
		t.Fatalf("gateway must expose exactly 4 tools, got %d", len(tools.Tools))
	}

	if got := gwText(gwCall(t, cs, "list_servers", nil)); !strings.Contains(got, "fixture — not connected yet") {
		t.Fatalf("list_servers before use: %q", got)
	}
	if got := gwText(gwCall(t, cs, "search_tools", map[string]any{"query": "ech"})); !strings.Contains(got, "fixture/echo") {
		t.Fatalf("search_tools: %q", got)
	}
	if got := gwText(gwCall(t, cs, "list_servers", nil)); !strings.Contains(got, "fixture — 4 tools") && !strings.Contains(got, "fixture — 5 tools") {
		t.Fatalf("list_servers after connect: %q", got)
	}
	if got := gwText(gwCall(t, cs, "describe_tool", map[string]any{"server": "fixture", "tool": "echo"})); !strings.Contains(got, `"message"`) {
		t.Fatalf("describe_tool lacks schema: %q", got)
	}
	// addressable by UUID as well as by name
	res := gwCall(t, cs, "call_tool", map[string]any{"server": spec.ID, "tool": "echo", "arguments": map[string]any{"message": "hi"}})
	if res.IsError || gwText(res) != "echo: hi" {
		t.Fatalf("call_tool echo: err=%v %q", res.IsError, gwText(res))
	}
}

func TestGatewayKeepsImagesAndExplainsErrors(t *testing.T) {
	cs := gatewaySession(t, []ServerSpec{{ID: "fx", Name: "fixture", Type: TypeStdio, Command: fixtureArgs()}})

	res := gwCall(t, cs, "call_tool", map[string]any{"server": "fixture", "tool": "image"})
	imgs := 0
	for _, c := range res.Content {
		if _, ok := c.(*mcp.ImageContent); ok {
			imgs++
		}
	}
	if res.IsError || imgs == 0 {
		t.Fatalf("image result must reach the model as ImageContent: err=%v images=%d", res.IsError, imgs)
	}

	if res := gwCall(t, cs, "call_tool", map[string]any{"server": "nope", "tool": "x"}); !res.IsError || !strings.Contains(gwText(res), "fixture") {
		t.Fatalf("unknown server must be an error naming the available servers: %q", gwText(res))
	}
	if res := gwCall(t, cs, "describe_tool", map[string]any{"server": "fixture", "tool": "nope"}); !res.IsError {
		t.Fatal("unknown tool must be an error")
	}
	if res := gwCall(t, cs, "call_tool", map[string]any{"server": "fixture", "tool": "fail"}); !res.IsError {
		t.Fatal("a failing tool must surface as an error")
	}
}

func TestGatewayReportsBrokenServerWithoutLosingTheRest(t *testing.T) {
	cs := gatewaySession(t, []ServerSpec{
		{ID: "bad", Name: "broken", Type: TypeStdio, Command: []string{"/nonexistent/server"}},
		{ID: "ok", Name: "fixture", Type: TypeStdio, Command: fixtureArgs()},
	})
	if got := gwText(gwCall(t, cs, "search_tools", nil)); !strings.Contains(got, "[broken] unavailable") || !strings.Contains(got, "fixture/echo") {
		t.Fatalf("search_tools: %q", got)
	}
}

func TestGatewayEmptySet(t *testing.T) {
	cs := gatewaySession(t, nil)
	if got := gwText(gwCall(t, cs, "list_servers", nil)); got != "no servers" {
		t.Fatalf("got %q", got)
	}
}

func TestGatewayServersRoundTrip(t *testing.T) {
	in := []ServerSpec{{ID: "a", Name: "A", Type: TypeStdio, Command: []string{"x", "y"}, Env: map[string]string{"K": "V"}, Timeout: 90 * time.Second, ProtocolVersion: "2025-03-26"}}
	raw, err := EncodeGatewayServers(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := DecodeGatewayServers(raw)
	if err != nil || len(out) != 1 || out[0].Timeout != 90*time.Second || out[0].ProtocolVersion != "2025-03-26" || out[0].Env["K"] != "V" {
		t.Fatalf("round trip lost data: %+v err=%v", out, err)
	}
}
