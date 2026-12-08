package mcpclient

// gateway.go — THE MCP GATEWAY: one small MCP server that fronts many.
//
// WHY IT EXISTS. agy (Antigravity) mounts at most ~128 MCP tools eagerly across ALL servers and defers the
// rest behind a `call_mcp_tool` tool that `agy acp` does not expose, so a big server (PixelLab: ~142
// tools) is partly unreachable. The gateway registers as ONE server with four tools; the servers it fronts
// are connected lazily, on first use, and their tools are discovered (search_tools / describe_tool) and
// invoked (call_tool) one at a time.
//
// SCOPE IS NOT RE-DECIDED HERE. The set of servers behind the gateway is the platform's own resolution
// (project ∪ conversation ∪ worker, minus disabled — mcpsettings / mcpclient.ScopeResolver), serialised by
// the adapter into GatewayEnv when it launches the child. The gateway only serves what it was given, so
// enabling or disabling a server in any scope changes the set exactly as it does for a directly
// registered server (and agy's per-turn staleness check restarts the child when the set changes).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GatewayEnv is the environment variable carrying the JSON-encoded []GatewayServer.
const GatewayEnv = "ORCHICON_MCP_GATEWAY_SERVERS"

// GatewayServerName is the name the gateway registers under. It deliberately does NOT start with
// "orchicon" so the platform-sidecar classifiers never mistake it for the built-in server.
const GatewayServerName = "mcp-gateway"

const gatewayMaxSearchResults = 60

// GatewayServer is the wire form of one fronted server (ServerSpec hides its timeout/protocol from JSON).
type GatewayServer struct {
	ServerSpec
	TimeoutMS       int64  `json:"timeoutMs,omitempty"`
	ProtocolVersion string `json:"protocolVersion,omitempty"`
}

// EncodeGatewayServers serialises specs for GatewayEnv.
func EncodeGatewayServers(specs []ServerSpec) (string, error) {
	out := make([]GatewayServer, 0, len(specs))
	for _, sp := range specs {
		out = append(out, GatewayServer{ServerSpec: sp, TimeoutMS: sp.Timeout.Milliseconds(), ProtocolVersion: sp.ProtocolVersion})
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// DecodeGatewayServers is the inverse of EncodeGatewayServers.
func DecodeGatewayServers(raw string) ([]ServerSpec, error) {
	var in []GatewayServer
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return nil, fmt.Errorf("mcp gateway: decode %s: %w", GatewayEnv, err)
	}
	out := make([]ServerSpec, 0, len(in))
	for _, g := range in {
		sp := g.ServerSpec
		sp.Timeout = time.Duration(g.TimeoutMS) * time.Millisecond
		sp.ProtocolVersion = g.ProtocolVersion
		out = append(out, sp)
	}
	return out, nil
}

type gwEntry struct {
	ns   string
	spec ServerSpec

	mu   sync.Mutex
	mgr  *Manager
	defs []ToolDef
	err  error
}

// Gateway fronts a set of servers behind four tools.
type Gateway struct {
	log     *slog.Logger
	entries []*gwEntry
}

// NewGateway builds a gateway over specs. Nothing is spawned or connected until a tool needs it.
func NewGateway(specs []ServerSpec, log *slog.Logger) *Gateway {
	if log == nil {
		log = slog.Default()
	}
	g := &Gateway{log: log}
	names := ServerNamespaces(specs)
	for i, sp := range specs {
		g.entries = append(g.entries, &gwEntry{ns: names[i], spec: sp})
	}
	return g
}

// Close tears down every connection that was opened.
func (g *Gateway) Close() {
	for _, e := range g.entries {
		e.mu.Lock()
		if e.mgr != nil {
			_ = e.mgr.Close()
		}
		e.mu.Unlock()
	}
}

func (g *Gateway) find(server string) (*gwEntry, error) {
	want := strings.ToLower(strings.TrimSpace(server))
	for _, e := range g.entries {
		if strings.ToLower(e.ns) == want || strings.ToLower(e.spec.ID) == want {
			return e, nil
		}
	}
	names := make([]string, 0, len(g.entries))
	for _, e := range g.entries {
		names = append(names, e.ns)
	}
	return nil, fmt.Errorf("unknown server %q — servers behind this gateway: %s", server, strings.Join(names, ", "))
}

// connect starts the entry's server once and caches the outcome (a failure is cached too, so a broken
// server is reported rather than re-spawned on every call).
func (e *gwEntry) connect(ctx context.Context, log *slog.Logger) ([]ToolDef, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mgr != nil || e.err != nil {
		return e.defs, e.err
	}
	m := NewManager(log)
	defs, err := m.Start(ctx, []ServerSpec{e.spec})
	if err != nil {
		_ = m.Close()
		e.err = fmt.Errorf("server %q could not be started: %w", e.ns, err)
		return nil, e.err
	}
	e.mgr, e.defs = m, defs
	return defs, nil
}

func (e *gwEntry) wireFor(defs []ToolDef, tool string) (ToolDef, bool) {
	for _, d := range defs {
		if d.UpstreamName == tool {
			return d, true
		}
	}
	for _, d := range defs { // forgive case differences
		if strings.EqualFold(d.UpstreamName, tool) {
			return d, true
		}
	}
	return ToolDef{}, false
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:157] + "..."
	}
	return s
}

func textResult(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func errResult(err error) *mcp.CallToolResult {
	r := &mcp.CallToolResult{}
	r.SetError(err)
	return r
}

// Server builds the MCP server exposing the four gateway tools.
func (g *Gateway) Server() *mcp.Server {
	names := make([]string, 0, len(g.entries))
	for _, e := range g.entries {
		names = append(names, e.ns)
	}
	instr := "Gateway to MCP servers that are enabled for this conversation but not mounted as individual tools: " +
		strings.Join(names, ", ") + ". Workflow: search_tools (find a tool) → describe_tool (read its argument schema) → " +
		"call_tool (invoke it). Always describe_tool before the first call_tool to a tool you have not used."
	if len(names) == 0 {
		instr = "No MCP servers are enabled behind this gateway."
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: GatewayServerName, Version: "0.1.0"}, &mcp.ServerOptions{Instructions: instr})

	obj := func(props map[string]any, req ...string) map[string]any {
		m := map[string]any{"type": "object", "properties": props}
		if len(req) > 0 {
			m["required"] = req
		}
		return m
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

	srv.AddTool(&mcp.Tool{
		Name:        "list_servers",
		Description: "List the MCP servers available through this gateway (" + strings.Join(names, ", ") + ") and, for servers already connected, how many tools each has.",
		InputSchema: obj(map[string]any{}),
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var b strings.Builder
		for _, e := range g.entries {
			e.mu.Lock()
			state := "not connected yet (use search_tools to connect)"
			switch {
			case e.err != nil:
				state = "FAILED: " + e.err.Error()
			case e.mgr != nil:
				state = fmt.Sprintf("%d tools", len(e.defs))
			}
			e.mu.Unlock()
			fmt.Fprintf(&b, "%s — %s\n", e.ns, state)
		}
		if b.Len() == 0 {
			return textResult("no servers"), nil
		}
		return textResult(b.String()), nil
	})

	srv.AddTool(&mcp.Tool{
		Name: "search_tools",
		Description: "Find tools behind the gateway. `server` limits the search to one server; `query` is a case-insensitive " +
			"substring matched against tool names and descriptions (empty lists everything). Returns tool names with a one-line description.",
		InputSchema: obj(map[string]any{"server": str("server name (optional)"), "query": str("search text (optional)")}),
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var a struct{ Server, Query string }
		_ = json.Unmarshal(req.Params.Arguments, &a)
		entries := g.entries
		if strings.TrimSpace(a.Server) != "" {
			e, err := g.find(a.Server)
			if err != nil {
				return errResult(err), nil
			}
			entries = []*gwEntry{e}
		}
		q := strings.ToLower(strings.TrimSpace(a.Query))
		var b strings.Builder
		total, shown := 0, 0
		for _, e := range entries {
			defs, err := e.connect(ctx, g.log)
			if err != nil {
				fmt.Fprintf(&b, "[%s] unavailable: %v\n", e.ns, err)
				continue
			}
			sorted := append([]ToolDef(nil), defs...)
			sort.Slice(sorted, func(i, j int) bool { return sorted[i].UpstreamName < sorted[j].UpstreamName })
			for _, d := range sorted {
				if q != "" && !strings.Contains(strings.ToLower(d.UpstreamName+" "+d.Description), q) {
					continue
				}
				total++
				if shown < gatewayMaxSearchResults {
					shown++
					fmt.Fprintf(&b, "%s/%s — %s\n", e.ns, d.UpstreamName, firstLine(d.Description))
				}
			}
		}
		if total == 0 && b.Len() == 0 {
			return textResult("no matching tools"), nil
		}
		if total > shown {
			fmt.Fprintf(&b, "… %d more match — narrow the query or name a server.\n", total-shown)
		}
		return textResult(b.String()), nil
	})

	srv.AddTool(&mcp.Tool{
		Name:        "describe_tool",
		Description: "Return a tool's description and JSON argument schema. Call this before call_tool for a tool you have not used.",
		InputSchema: obj(map[string]any{"server": str("server name"), "tool": str("tool name")}, "server", "tool"),
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var a struct{ Server, Tool string }
		_ = json.Unmarshal(req.Params.Arguments, &a)
		e, err := g.find(a.Server)
		if err != nil {
			return errResult(err), nil
		}
		defs, err := e.connect(ctx, g.log)
		if err != nil {
			return errResult(err), nil
		}
		d, ok := e.wireFor(defs, a.Tool)
		if !ok {
			return errResult(fmt.Errorf("server %q has no tool %q — use search_tools", e.ns, a.Tool)), nil
		}
		schema := d.ParamsJSON
		if schema == "" {
			schema = `{"type":"object","properties":{}}`
		}
		return textResult(fmt.Sprintf("%s/%s\n\n%s\n\nInput schema:\n%s", e.ns, d.UpstreamName, d.Description, schema)), nil
	})

	srv.AddTool(&mcp.Tool{
		Name:        "call_tool",
		Description: "Invoke a tool on a server behind the gateway. `arguments` must match the schema from describe_tool.",
		InputSchema: obj(map[string]any{
			"server":    str("server name"),
			"tool":      str("tool name"),
			"arguments": map[string]any{"type": "object", "description": "tool arguments", "additionalProperties": true},
		}, "server", "tool"),
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var a struct {
			Server, Tool string
			Arguments    json.RawMessage
		}
		if err := json.Unmarshal(req.Params.Arguments, &a); err != nil {
			return errResult(fmt.Errorf("invalid arguments: %w", err)), nil
		}
		e, err := g.find(a.Server)
		if err != nil {
			return errResult(err), nil
		}
		defs, err := e.connect(ctx, g.log)
		if err != nil {
			return errResult(err), nil
		}
		d, ok := e.wireFor(defs, a.Tool)
		if !ok {
			return errResult(fmt.Errorf("server %q has no tool %q — use search_tools", e.ns, a.Tool)), nil
		}
		args := string(a.Arguments)
		if strings.TrimSpace(args) == "null" {
			args = ""
		}
		res, err := e.mgr.ExecuteRich(ctx, d.Name, args)
		if err != nil {
			// Hand the schema back: a malformed call is the usual cause.
			return errResult(fmt.Errorf("%w\n\nInput schema for %s/%s:\n%s", err, e.ns, d.UpstreamName, d.ParamsJSON)), nil
		}
		out := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: res.Text}}}
		for _, m := range res.Media {
			out.Content = append(out.Content, &mcp.ImageContent{Data: m.Data, MIMEType: m.MimeType})
		}
		return out, nil
	})
	return srv
}

// RunGateway serves the gateway over stdio until the transport closes.
func RunGateway(ctx context.Context, specs []ServerSpec, log *slog.Logger) error {
	g := NewGateway(specs, log)
	defer g.Close()
	err := g.Server().Run(ctx, &mcp.StdioTransport{})
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
