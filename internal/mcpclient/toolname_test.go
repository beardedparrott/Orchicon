package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/askmode"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var validProviderToolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func assertValidWireName(t *testing.T, name string) {
	t.Helper()
	if len(name) > MaxToolNameLen {
		t.Fatalf("wire tool name %q has length %d > %d", name, len(name), MaxToolNameLen)
	}
	if !validProviderToolName.MatchString(name) {
		t.Fatalf("wire tool name %q does not match %s", name, validProviderToolName.String())
	}
	if !askmode.IsOpaqueMCPTool(name) {
		t.Fatalf("wire tool name %q broke askmode.IsOpaqueMCPTool (mode boundary would miss it)", name)
	}
}

func newCustomToolFixture(t *testing.T, tag string, toolNames ...string) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "custom-" + tag, Version: "0.0.1"}, nil)
	for _, tn := range toolNames {
		toolName := tn
		srv.AddTool(&mcp.Tool{
			Name:        toolName,
			Description: "Tool " + toolName,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"v": map[string]any{"type": "string"},
				},
			},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args struct {
				V string `json:"v"`
			}
			_ = json.Unmarshal(req.Params.Arguments, &args)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: tag + ":" + toolName + ":" + args.V}},
			}, nil
		})
	}
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)
	return ts.URL
}

func TestToolNameCapsAndPreservesValidNames(t *testing.T) {
	// Short, already-valid names stay verbatim.
	if got := ToolName("srv", "echo"); got != "mcp__srv__echo" {
		t.Fatalf("ToolName(srv, echo) = %q, want mcp__srv__echo", got)
	}
	if got := ToolName("github", "create_pull_request_review"); got != "mcp__github__create_pull_request_review" {
		t.Fatalf("ToolName(github, create_pull_request_review) = %q", got)
	}
	// Empty tool returns raw prefix for prefix-checking callers.
	if got := ToolName("srv", ""); got != "mcp__srv__" {
		t.Fatalf("ToolName(srv, '') = %q, want mcp__srv__", got)
	}
	// Exact live reproduction: 36-char UUID + 26-char GitHub tool used to yield 69 chars.
	const uuid = "3fbc8f6f-904c-4229-88bd-cba4c674bc24"
	got := ToolName(uuid, "create_pull_request_review")
	assertValidWireName(t, got)
	if !strings.Contains(got, "create_pull_request_review") {
		t.Errorf("expected readable tool name to survive with capped server seg, got %q", got)
	}

	// Ultra-long tool name (> 64 chars by itself).
	longA := "very_long_namespace_prefixed_github_pull_request_review_comment_action_alpha"
	longB := "very_long_namespace_prefixed_github_pull_request_review_comment_action_beta"
	gotA := ToolName(uuid, longA)
	gotB := ToolName(uuid, longB)
	assertValidWireName(t, gotA)
	assertValidWireName(t, gotB)
	if gotA == gotB {
		t.Fatalf("two distinct long tools collided on %q", gotA)
	}
}

func TestManagerUsesHumanNameAndCapsLongToolsEndToEnd(t *testing.T) {
	const (
		githubUUID = "3fbc8f6f-904c-4229-88bd-cba4c674bc24"
		toolPR     = "create_pull_request_review"
		toolLongA  = "get_pull_request_review_thread_comments_with_resolved_status_alpha"
		toolLongB  = "get_pull_request_review_thread_comments_with_resolved_status_beta"
		toolDot    = "issues.create/v2"
	)
	url := newCustomToolFixture(t, "gh", toolPR, toolLongA, toolLongB, toolDot)

	m := startManager(t, ServerSpec{
		ID:   githubUUID,
		Name: "GitHub",
		Type: TypeHTTP,
		URL:  url,
	})
	defs := m.Defs()
	if len(defs) != 4 {
		t.Fatalf("expected 4 defs, got %d: %+v", len(defs), defs)
	}

	seen := map[string]bool{}
	var prWire, longAWire, longBWire, dotWire string
	for _, d := range defs {
		assertValidWireName(t, d.Name)
		if d.ServerID != githubUUID {
			t.Errorf("def %q ServerID = %q, want %q", d.Name, d.ServerID, githubUUID)
		}
		if seen[d.Name] {
			t.Fatalf("duplicate wire tool name %q", d.Name)
		}
		seen[d.Name] = true
		switch {
		case d.Name == "mcp__github__create_pull_request_review":
			prWire = d.Name
		case strings.Contains(d.Description, toolLongA):
			longAWire = d.Name
		case strings.Contains(d.Description, toolLongB):
			longBWire = d.Name
		case strings.Contains(d.Description, toolDot):
			dotWire = d.Name
		}
	}
	if prWire == "" {
		t.Fatalf("expected readable mcp__github__create_pull_request_review, got %+v", defs)
	}

	// Every wire name must route back to the exact upstream MCP tool name.
	cases := []struct {
		wire string
		want string
	}{
		{prWire, "gh:" + toolPR + ":ok"},
		{longAWire, "gh:" + toolLongA + ":ok"},
		{longBWire, "gh:" + toolLongB + ":ok"},
		{dotWire, "gh:" + toolDot + ":ok"},
	}
	for _, tc := range cases {
		res, err := m.Execute(context.Background(), tc.wire, `{"v":"ok"}`)
		if err != nil {
			t.Fatalf("Execute(%q): %v", tc.wire, err)
		}
		if res != tc.want {
			t.Errorf("Execute(%q) = %q, want %q", tc.wire, res, tc.want)
		}
	}
}

func TestManagerDisambiguatesDuplicateServerNamesAndOrchiconImpersonation(t *testing.T) {
	url1 := newCustomToolFixture(t, "s1", "create_pull_request_review")
	url2 := newCustomToolFixture(t, "s2", "create_pull_request_review")
	url3 := newCustomToolFixture(t, "s3", "create_work_item")
	url4 := newCustomToolFixture(t, "s4", "ping")

	m := startManager(t,
		ServerSpec{ID: "3fbc8f6f-904c-4229-88bd-cba4c674bc24", Name: "GitHub", Type: TypeHTTP, URL: url1},
		ServerSpec{ID: "99999999-1111-2222-3333-444444444444", Name: "GitHub", Type: TypeHTTP, URL: url2},
		// Third-party server trying to use the reserved "orchicon" sidecar name.
		ServerSpec{ID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", Name: "Orchicon", Type: TypeHTTP, URL: url3},
		// Server name containing "__" and punctuation.
		ServerSpec{ID: "11111111-2222-3333-4444-555555555555", Name: "My__Prod (Server)", Type: TypeHTTP, URL: url4},
	)

	defs := m.Defs()
	if len(defs) != 4 {
		t.Fatalf("expected 4 tools, got %d: %+v", len(defs), defs)
	}
	byServer := map[string]ToolDef{}
	for _, d := range defs {
		assertValidWireName(t, d.Name)
		if strings.HasPrefix(d.Name, "mcp__orchicon__") {
			t.Fatalf("third-party server masqueraded as platform sidecar: %q", d.Name)
		}
		byServer[d.ServerID] = d
	}

	// Both "GitHub" servers must execute independently against their own backends.
	got1, err := m.Execute(context.Background(), byServer["3fbc8f6f-904c-4229-88bd-cba4c674bc24"].Name, `{"v":"1"}`)
	if err != nil || got1 != "s1:create_pull_request_review:1" {
		t.Fatalf("server1 Execute = %q, %v", got1, err)
	}
	got2, err := m.Execute(context.Background(), byServer["99999999-1111-2222-3333-444444444444"].Name, `{"v":"2"}`)
	if err != nil || got2 != "s2:create_pull_request_review:2" {
		t.Fatalf("server2 Execute = %q, %v", got2, err)
	}
	got3, err := m.Execute(context.Background(), byServer["aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"].Name, `{"v":"3"}`)
	if err != nil || got3 != "s3:create_work_item:3" {
		t.Fatalf("server3 Execute = %q, %v", got3, err)
	}
	got4, err := m.Execute(context.Background(), byServer["11111111-2222-3333-4444-555555555555"].Name, `{"v":"4"}`)
	if err != nil || got4 != "s4:ping:4" {
		t.Fatalf("server4 Execute = %q, %v", got4, err)
	}
}

func TestManagerUUIDWithoutNameStillCapsAndExecutes(t *testing.T) {
	const uuid = "3fbc8f6f-904c-4229-88bd-cba4c674bc24"
	url := newCustomToolFixture(t, "raw", "create_pull_request_review")
	m := startManager(t, ServerSpec{ID: uuid, Type: TypeHTTP, URL: url})
	defs := m.Defs()
	if len(defs) != 1 {
		t.Fatalf("expected 1 def, got %d", len(defs))
	}
	assertValidWireName(t, defs[0].Name)
	got, err := m.Execute(context.Background(), defs[0].Name, `{"v":"ok"}`)
	if err != nil || got != "raw:create_pull_request_review:ok" {
		t.Fatalf("Execute(%q) = %q, %v", defs[0].Name, got, err)
	}
}

func TestServerNamespacesUsesNameNotUUID(t *testing.T) {
	id := "42ffa861-9f5b-455c-8365-c73a6f2bc638"
	got := ServerNamespaces([]ServerSpec{
		{ID: id, Name: "pixellab"},
		{ID: "aaaaaaaa-0000", Name: "orchicon"},
		{ID: "bbbbbbbb-0000", Name: "pixellab"},
		{ID: "plain"},
	})
	if got[0] != "pixellab" {
		t.Fatalf("got %q, want pixellab (not the UUID)", got[0])
	}
	if got[1] == "orchicon" {
		t.Fatalf("reserved sidecar name leaked: %q", got[1])
	}
	if got[2] == got[0] {
		t.Fatalf("collision not disambiguated: %q", got[2])
	}
	if got[3] != "plain" {
		t.Fatalf("nameless spec should fall back to ID, got %q", got[3])
	}
	// agy prefixes mcp_<name>_; every namespace must leave room for long tool names.
	for _, n := range got {
		if len("mcp_"+n+"_")+len("create_character_pro_flash") > 64 {
			t.Errorf("namespace %q too long", n)
		}
	}
}
