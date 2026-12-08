package antigravity

// mcp_test.go — AC4: the resolved owner-scoped MCP servers (with secrets EXPANDED) travel as ACP `mcpServers`
// on `session/new`, and NOTHING is written under a Google/agent config directory.
//
// THE SECOND HALF IS THE POINT. claude takes its servers as an argv JSON document; ACP takes them on the wire.
// Both are fine. What is NOT fine — and what this test exists to prevent — is a bridge that "helps" by writing
// `~/.gemini/config/mcp_config.json` or a `.agents/mcp_config.json` in the worktree: that would put an
// operator-scoped credential into a file on disk, where a later run (or a screenshot of the workspace) can read
// it, and it is the exact class internal/antigravity/notokens_test.go exists to keep this package out of.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/mcpclient"
)

// fakeScopeResolver returns a fixed resolution and records the scope ref it was asked for.
type fakeScopeResolver struct {
	res  mcpclient.Resolution
	err  error
	refs []mcpclient.ScopeRef
}

func (f *fakeScopeResolver) ResolveScope(ctx context.Context, ref mcpclient.ScopeRef) (mcpclient.Resolution, error) {
	f.refs = append(f.refs, ref)
	return f.res, f.err
}

// TestBridge_MCPServersRenderedOnSessionNewWithExpandedSecrets is AC4's wire half.
func TestBridge_MCPServersRenderedOnSessionNewWithExpandedSecrets(t *testing.T) {
	h := newHarness(t)

	// The operator's servers, exactly as the resolver would return them: one stdio server whose env carries a
	// ${SECRET} reference, and one remote server with an Authorization header reference.
	resolver := &fakeScopeResolver{res: mcpclient.Resolution{
		Servers: []mcpclient.ScopedServer{
			{
				Spec: mcpclient.ServerSpec{
					ID:      "github",
					Command: []string{"npx", "-y", "@modelcontextprotocol/server-github"},
					Env:     map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "${GH_TOKEN}"},
				},
				From:   mcpclient.ScopeProject,
				FromID: "project:prj_1",
			},
			{
				Spec: mcpclient.ServerSpec{
					ID:      "internal",
					URL:     "https://mcp.internal.example/sse",
					Headers: map[string]string{"Authorization": "Bearer ${API_TOKEN}"},
				},
				From:   mcpclient.ScopeWorker,
				FromID: "worker:wrk_1@3",
			},
		},
	}}
	h.b.SetScopeResolver(resolver)
	// The SECRET RESOLVER expands the references. It is the same closure the server wires for claude.
	h.b.SetMCPSecretResolver(func(_ context.Context, tenantID string, env, headers map[string]string) (map[string]string, map[string]string, error) {
		expand := func(m map[string]string) map[string]string {
			out := map[string]string{}
			for k, v := range m {
				switch v {
				case "${GH_TOKEN}":
					out[k] = "ghp_expanded_secret"
				case "Bearer ${API_TOKEN}":
					out[k] = "Bearer expanded_api_token"
				default:
					out[k] = v
				}
			}
			return out
		}
		return expand(env), expand(headers), nil
	})

	// A TEMP HOME, so "nothing was written under ~/.gemini" is a real assertion rather than a hope about this
	// machine.
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("USERPROFILE", tmpHome)

	h.serve(script{updates: []string{updateMessage("done")}})
	h.startAndWait()

	// THE SCOPE IS THE WORKER SCOPE, the same ref claude builds.
	if len(resolver.refs) != 1 {
		t.Fatalf("ResolveScope was called %d times, want 1", len(resolver.refs))
	}
	ref := resolver.refs[0]
	if ref.Kind != mcpclient.ScopeWorker {
		t.Errorf("resolved scope kind = %v, want ScopeWorker", ref.Kind)
	}
	if ref.ProjectID != "prj_1" || ref.WorkerID != "wrk_1" {
		t.Errorf("scope ref = {ProjectID:%q WorkerID:%q}, want {prj_1 wrk_1}", ref.ProjectID, ref.WorkerID)
	}

	params := h.proc().sessionNewParams()
	if len(params) == 0 {
		t.Fatal("session/new carried no params")
	}
	var wire struct {
		MCPServers []struct {
			Name    string          `json:"name"`
			Command string          `json:"command"`
			Args    []string        `json:"args"`
			Env     json.RawMessage `json:"env"`
			URL     string          `json:"url"`
			Type    string          `json:"type"`
			Headers json.RawMessage `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(params[0], &wire); err != nil {
		t.Fatalf("decode session/new params: %v (%s)", err, params[0])
	}
	if len(wire.MCPServers) == 0 {
		t.Fatal("session/new carried no mcpServers — the worker would have no MCP tools at all")
	}
	// THE PLATFORM'S OWN SERVER IS FIRST: a worker must always be able to call `orchicon_*`.
	first := wire.MCPServers[0]
	if first.Name != "orchicon" {
		t.Errorf("mcpServers[0].name = %q, want \"orchicon\" (the platform's own sidecar is unconditional)",
			first.Name)
	}
	if !strings.HasSuffix(first.Command, "orchicon") && first.Command == "" {
		t.Errorf("mcpServers[0].command = %q, want the orchicon binary's `mcp` sidecar", first.Command)
	}
	var orchEnv []map[string]string
	if len(first.Env) > 0 {
		if err := json.Unmarshal(first.Env, &orchEnv); err != nil {
			t.Errorf("mcpServers[0].env is not a {name,value} list: %v (%s)", err, first.Env)
		}
	}
	var sawTenant bool
	for _, e := range orchEnv {
		if e["name"] == "ORCHICON_MCP_TENANT_ID" && e["value"] == "tnt_test" {
			sawTenant = true
		}
	}
	if !sawTenant {
		t.Errorf("the platform sidecar's env = %v, want ORCHICON_MCP_TENANT_ID=tnt_test — without it the "+
			"sidecar has no tenant scope and every orchicon_* call fails", orchEnv)
	}

	// THE RESOLVED SERVERS ARE BEHIND THE GATEWAY (not registered one by one: agy's eager-tool cap), WITH
	// THEIR SECRETS EXPANDED, and only the gateway + the platform's own servers are on the wire.
	var gw []mcpclient.ServerSpec
	for _, s := range wire.MCPServers[1:] {
		switch s.Name {
		case mcpclient.GatewayServerName:
			if len(s.Args) != 1 || s.Args[0] != "mcp-gateway" {
				t.Errorf("gateway args = %v, want [mcp-gateway]", s.Args)
			}
			var kv []map[string]string
			if err := json.Unmarshal(s.Env, &kv); err != nil {
				t.Fatalf("gateway env is not a {name,value} list: %v (%s)", err, s.Env)
			}
			for _, e := range kv {
				if e["name"] == mcpclient.GatewayEnv {
					var derr error
					if gw, derr = mcpclient.DecodeGatewayServers(e["value"]); derr != nil {
						t.Fatal(derr)
					}
				}
			}
		case "github", "internal":
			t.Errorf("server %q was registered directly; it must sit behind the gateway", s.Name)
		}
	}
	var github, internal *mcpclient.ServerSpec
	for i := range gw {
		switch gw[i].ID {
		case "github":
			github = &gw[i]
		case "internal":
			internal = &gw[i]
		}
	}
	if github == nil || internal == nil {
		t.Fatalf("the gateway lacks a resolved server (github=%v internal=%v); servers: %+v", github, internal, wire.MCPServers)
	}
	if github.Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "ghp_expanded_secret" {
		t.Errorf("github token = %q, want the EXPANDED secret — an unexpanded ${SECRET} means the server cannot authenticate",
			github.Env["GITHUB_PERSONAL_ACCESS_TOKEN"])
	}
	if len(github.Command) == 0 || github.Command[0] != "npx" {
		t.Errorf("github command = %v, want the original (unproxied) argv", github.Command)
	}
	if internal.Headers["Authorization"] != "Bearer expanded_api_token" {
		t.Errorf("remote Authorization header = %q, want the expanded token", internal.Headers["Authorization"])
	}

	// AND NOTHING WAS WRITTEN TO A CONFIG DIRECTORY. This is the half of AC4 that is about what the bridge
	// must NOT do.
	assertNoConfigWrites(t, tmpHome, h.worktree)
}

// TestBridge_NoGoogleOrAgentConfigWrites is AC4's negative half, on its own: a full run against a temp HOME
// leaves that HOME and the worktree untouched.
func TestBridge_NoGoogleOrAgentConfigWrites(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("USERPROFILE", tmpHome)

	h := newHarness(t)
	h.serve(script{updates: []string{
		updateUsage(0, 1048576),
		updateMessage("wrote a file"),
		updateUsage(100, 1048576),
	}})
	h.startAndWait()

	assertNoConfigWrites(t, tmpHome, h.worktree)
}

// assertNoConfigWrites proves neither the temp HOME nor the worktree gained a config file. It walks rather than
// stat-ing a list of guesses, so a NEW directory this bridge invents is caught too.
func assertNoConfigWrites(t *testing.T, home, worktree string) {
	t.Helper()
	var found []string
	err := filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == home {
			return nil
		}
		found = append(found, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk the temp HOME: %v", err)
	}
	if len(found) > 0 {
		t.Errorf("the bridge wrote %d entr(ies) under the temp HOME (%s): %v — the MCP servers travel on the ACP "+
			"wire, and no Google/agent config file may be created on disk", len(found), home, found)
	}

	// The worktree is a WORKER's, so it may hold the run's files — but no `.agents` state, which is agy's own
	// customization directory and the thing the work item forbids writing.
	agents := filepath.Join(worktree, ".agents")
	if _, err := os.Stat(agents); err == nil {
		t.Errorf("%s exists — the bridge must never write agy's customization directory; the MCP servers go on "+
			"the wire as session/new's mcpServers", agents)
	}
	// And no `mcp_config.json` anywhere in the worktree.
	var mcpFiles []string
	_ = filepath.WalkDir(worktree, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && strings.Contains(filepath.Base(path), "mcp_config") {
			mcpFiles = append(mcpFiles, path)
		}
		return nil
	})
	if len(mcpFiles) > 0 {
		t.Errorf("the bridge wrote MCP config file(s) into the worktree: %v", mcpFiles)
	}
}

// TestBridge_MCPMissingServerFailsTheLaunch: a server selected but not configured is a LAUNCH failure that falls
// back to the built-in only, never a silent empty set. claude's renderMCP applies the same rule.
func TestBridge_MCPMissingServerFailsTheLaunch(t *testing.T) {
	h := newHarness(t)
	h.b.SetScopeResolver(&fakeScopeResolver{res: mcpclient.Resolution{
		Missing: []string{"server_that_does_not_exist"},
	}})
	h.serve(script{updates: []string{updateMessage("done")}})
	h.startAndWait()

	// The execution still RUNS — claude degrades the same way — but the log carries the failure and the built-in
	// server is present, so the worker keeps its orchicon_* tools.
	params := h.proc().sessionNewParams()
	if len(params) == 0 {
		t.Fatal("session/new carried no params")
	}
	var wire struct {
		MCPServers []struct {
			Name string `json:"name"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(params[0], &wire); err != nil {
		t.Fatalf("decode session/new params: %v", err)
	}
	if len(wire.MCPServers) != 2 || wire.MCPServers[0].Name != "orchicon" || wire.MCPServers[1].Name != "orchicon-todos" {
		t.Errorf("mcpServers = %+v, want the built-in orchicon server plus the worker todos sidecar after a failed resolution",
			wire.MCPServers)
	}
}

// TestBridge_MCPSecretResolutionFailureKeepsTheBuiltin: a secret that cannot be expanded must not leave the
// worker with no MCP tools at all.
func TestBridge_MCPSecretResolutionFailureKeepsTheBuiltin(t *testing.T) {
	h := newHarness(t)
	h.b.SetScopeResolver(&fakeScopeResolver{res: mcpclient.Resolution{
		Servers: []mcpclient.ScopedServer{{
			Spec: mcpclient.ServerSpec{
				ID:      "github",
				Command: []string{"npx", "server-github"},
				Env:     map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "${MISSING_SECRET}"},
			},
		}},
	}})
	h.b.SetMCPSecretResolver(func(context.Context, string, map[string]string, map[string]string) (map[string]string, map[string]string, error) {
		return nil, nil, os.ErrNotExist
	})
	h.serve(script{updates: []string{updateMessage("done")}})
	h.startAndWait()

	params := h.proc().sessionNewParams()
	var wire struct {
		MCPServers []struct {
			Name string `json:"name"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(params[0], &wire); err != nil {
		t.Fatalf("decode session/new params: %v", err)
	}
	if len(wire.MCPServers) != 2 || wire.MCPServers[0].Name != "orchicon" || wire.MCPServers[1].Name != "orchicon-todos" {
		t.Errorf("mcpServers = %+v, want the built-in (+ todos sidecar) only — an unexpandable secret must not cost the worker "+
			"its orchicon_* tools", wire.MCPServers)
	}
}

func TestACPServerNameIsSanitizedNamespaceNotUUID(t *testing.T) {
	sp := mcpclient.ServerSpec{ID: "42ffa861-9f5b-455c-8365-c73a6f2bc638", Name: "pixellab", Command: []string{"/bin/px"}}
	names := mcpclient.ServerNamespaces([]mcpclient.ServerSpec{sp})
	s, ok := acpMCPServerFromSpec(sp, names[0], "")
	if !ok || s.Name != "pixellab" {
		t.Fatalf("got %+v ok=%v, want Name=pixellab", s, ok)
	}
}

// gatewayMembers returns the server ids fronted by the MCP gateway entry (nil for any other server). The
// third-party set is no longer registered with agy one by one, so tests asking "was this server offered?"
// look inside the gateway's env.
func gatewayMembers(name string, env json.RawMessage) []string {
	if name != mcpclient.GatewayServerName {
		return nil
	}
	var kv []map[string]string
	if json.Unmarshal(env, &kv) != nil {
		return nil
	}
	for _, e := range kv {
		if e["name"] != mcpclient.GatewayEnv {
			continue
		}
		specs, err := mcpclient.DecodeGatewayServers(e["value"])
		if err != nil {
			return nil
		}
		ids := make([]string, 0, len(specs))
		for _, sp := range specs {
			ids = append(ids, sp.ID)
		}
		return ids
	}
	return nil
}
