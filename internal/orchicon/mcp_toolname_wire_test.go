package orchicon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/beardedparrott/orchicon/internal/mcpclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestNativeWireClientsRespect64CharMCPToolLimit guards the exact live failure from
// execution 01M8HQ0JZ5W2MJDBZ8MJ49APWK (muse-spark-1.3-contributor on /responses):
// a UUID-backed GitHub MCP server exposing create_pull_request_review (and even longer
// tool names) must never produce a tool name > 64 chars on /responses, /chat/completions,
// or /messages.
func TestNativeWireClientsRespect64CharMCPToolLimit(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "github-sim", Version: "0.0.1"}, nil)
	for _, toolName := range []string{
		"create_pull_request_review",
		"get_pull_request_review_comments_and_threads_with_very_long_suffix_name",
	} {
		tn := toolName
		srv.AddTool(&mcp.Tool{
			Name:        tn,
			Description: tn,
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok:" + tn}}}, nil
		})
	}
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)

	for _, tc := range []struct {
		label string
		spec  mcpclient.ServerSpec
	}{
		{
			label: "named-github-uuid",
			spec: mcpclient.ServerSpec{
				ID:   "3fbc8f6f-904c-4229-88bd-cba4c674bc24",
				Name: "GitHub",
				Type: mcpclient.TypeHTTP,
				URL:  ts.URL,
			},
		},
		{
			label: "unnamed-uuid",
			spec: mcpclient.ServerSpec{
				ID:   "3fbc8f6f-904c-4229-88bd-cba4c674bc24",
				Type: mcpclient.TypeHTTP,
				URL:  ts.URL,
			},
		},
	} {
		t.Run(tc.label, func(t *testing.T) {
			mgr := mcpclient.NewManager(nil)
			if _, err := mgr.Start(context.Background(), []mcpclient.ServerSpec{tc.spec}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			t.Cleanup(func() { _ = mgr.Close() })

			hi := "hi"
			mt := mcpTools{mgr: mgr, close: mgr.Close}
			req := TurnRequest{
				Model:    "muse-spark-1.3-contributor",
				Tools:    mt.Defs(),
				Messages: []Message{{Role: RoleUser, Content: []Content{{Text: &hi}}}},
			}
			valid := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

			rr := buildResponsesRequest(req)
			if len(rr.Tools) != 2 {
				t.Fatalf("responses tools = %d, want 2", len(rr.Tools))
			}
			for _, td := range rr.Tools {
				if !valid.MatchString(td.Name) {
					t.Errorf("responses tool name %q (len %d) violates 64-char limit", td.Name, len(td.Name))
				}
			}

			or := buildOpenAIRequest(req, Quirks{SupportsToolCalls: true})
			for _, td := range or.Tools {
				if !valid.MatchString(td.Function.Name) {
					t.Errorf("openai tool name %q (len %d) violates 64-char limit", td.Function.Name, len(td.Function.Name))
				}
			}

			ar := buildAnthropicRequest(req, "")
			for _, td := range ar.Tools {
				if !valid.MatchString(td.Name) {
					t.Errorf("anthropic tool name %q (len %d) violates 64-char limit", td.Name, len(td.Name))
				}
			}

			// Executing the wire names routes back cleanly.
			for _, td := range rr.Tools {
				out, err := mt.Execute(context.Background(), td.Name, `{}`)
				if err != nil {
					t.Fatalf("Execute(%q): %v", td.Name, err)
				}
				if out == "" {
					t.Fatalf("Execute(%q) returned empty output", td.Name)
				}
			}
		})
	}
}
