package askorchicon

// ask_mcp_enable_flip_test.go — BUG 1 (native leg): the operator flips a project server's `enabled`
// flag while the conversation is RUNNING, and the very next turn must offer (or stop offering) its
// tools.
//
// The existing tests only ever rotated a CREDENTIAL (ask_mcp_rotation_test.go) or ADDED a server
// (ask_mcp_test.go). Neither drives `enabled`, which is the operator's actual complaint: "I turned the
// server on and the conversation still cannot use it." This file pins that one transition in both
// directions, through the real tool choke point (AskToolDefs) AND through ask_mcp_tools, the tool the
// model itself calls to answer "what am I offered right now?".

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/beardedparrott/orchicon/internal/mcpclient"
)

// flipResolver is a scope resolver whose ONE optional server is present in `Servers` when the test
// holds it enabled and in `Disabled` when it holds it disabled — the stand-in for the operator
// flipping `mcp_servers.enabled` on the project. `beta` is always on, so a turn always has SOME
// surface: an empty answer is not what is being tested.
type flipResolver struct {
	on bool
}

func (r *flipResolver) ResolveScope(_ context.Context, _ mcpclient.ScopeRef) (mcpclient.Resolution, error) {
	res := mcpclient.Resolution{
		Servers: []mcpclient.ScopedServer{{
			Spec:    mcpclient.ServerSpec{ID: "beta", Type: mcpclient.TypeStdio, Command: []string{"/bin/beta"}},
			From:    mcpclient.ScopeProject,
			FromID:  "project:p1",
			EntryID: "beta",
		}},
		SelectedIDs: []string{"beta"},
	}
	if r.on {
		res.Servers = append([]mcpclient.ScopedServer{{
			Spec:    mcpclient.ServerSpec{ID: "alpha", Type: mcpclient.TypeStdio, Command: []string{"/bin/alpha"}},
			From:    mcpclient.ScopeProject,
			FromID:  "project:p1",
			EntryID: "alpha",
		}}, res.Servers...)
		res.SelectedIDs = append([]string{"alpha"}, res.SelectedIDs...)
		return res, nil
	}
	res.Disabled = []string{"alpha"}
	return res, nil
}

// stubFlipConnect installs a connect seam that advertises one tool PER SPEC IT IS GIVEN — so the defs
// a turn offers are exactly the resolved set, and an assertion on them reads the resolution rather
// than a fixture the test wrote by hand.
func stubFlipConnect(t *testing.T) {
	t.Helper()
	restore := stubAskMCPConnect(func(_ context.Context, specs []mcpclient.ServerSpec) (askMCPClient, error) {
		defs := make([]mcpclient.ToolDef, 0, len(specs))
		for _, s := range specs {
			defs = append(defs, mcpclient.ToolDef{
				Name:        mcpclient.ToolName(s.ID, "do"),
				ServerID:    s.ID,
				Description: "tool of " + s.ID,
			})
		}
		return &askMCPFakeClient{defs: defs, execOut: "ok"}, nil
	})
	t.Cleanup(restore)
}

// TestNativeAskMCPEnableFlipAppliesNextTurn is the operator's stated requirement, both directions.
func TestNativeAskMCPEnableFlipAppliesNextTurn(t *testing.T) {
	stubFlipConnect(t)
	res := &flipResolver{on: false}
	svc := &Service{toolRegistry: NewToolRegistry(nil, nil, nil)}
	svc.SetScopeResolver(res)
	p := svc.NativeAskTools()
	ctx := mcpCtx(modeIteration, "c_flip", "p1")

	offered := func() []string {
		var out []string
		for _, d := range p.AskToolDefs(ctx) {
			out = append(out, d.Name)
		}
		return out
	}
	alpha := mcpclient.ToolName("alpha", "do")
	beta := mcpclient.ToolName("beta", "do")

	// TURN 1: the project's server is DISABLED. Only beta is offered.
	got := offered()
	if contains(got, alpha) {
		t.Fatalf("a disabled server's tool was offered on turn 1: %v", got)
	}
	if !contains(got, beta) {
		t.Fatalf("turn 1 did not offer the always-on server's tool: %v", got)
	}

	// THE FLIP ON: the operator enables the project's server. The conversation is NOT restarted —
	// the next turn of the SAME conversation must offer the new tool.
	res.on = true
	got = offered()
	if !contains(got, alpha) {
		t.Fatalf("enabling a project MCP server mid-conversation did NOT make its tools available on the next "+
			"turn (the conversation was never restarted, so nothing else could have applied it): %v", got)
	}
	if !contains(got, beta) {
		t.Errorf("the flip on also dropped the server that was already there: %v", got)
	}

	// AND THE FLIP OFF: the next turn must stop offering it.
	res.on = false
	got = offered()
	if contains(got, alpha) {
		t.Fatalf("disabling a project MCP server mid-conversation did NOT remove its tools on the next turn: %v", got)
	}
	if !contains(got, beta) {
		t.Errorf("the flip off also dropped the server that was already there: %v", got)
	}

	// AND BACK ON, so a flip-flop cannot wedge the client into one state.
	res.on = true
	got = offered()
	if !contains(got, alpha) {
		t.Fatalf("re-enabling did not restore the tool: %v", got)
	}
}

// TestNativeAskMCPToolsReportsTheSetAfterAFlip pins ask_mcp_tools itself: it is the model's own
// evidence, and it must answer with what resolves NOW rather than with the cached entry from the turn
// that started the client.
func TestNativeAskMCPToolsReportsTheSetAfterAFlip(t *testing.T) {
	stubFlipConnect(t)
	res := &flipResolver{on: false}
	svc := &Service{toolRegistry: NewToolRegistry(nil, nil, nil)}
	svc.SetScopeResolver(res)
	ctx := mcpCtx(modeIteration, "c_flip2", "p1")

	// A LIVE CLIENT FIRST, while alpha is disabled — exactly the state the bug was reported from:
	// the conversation started, the client was built, and then the operator enabled the server.
	if _, err := svc.askMCPFor(ctx); err != nil {
		t.Fatalf("askMCPFor (first): %v", err)
	}
	res.on = true

	// NO AskToolDefs call in between: ask_mcp_tools must refresh for itself, or it answers from the
	// cache built while the server was still disabled.
	out, err := toolAskMCPTools(ctx, svc)
	if err != nil {
		t.Fatalf("toolAskMCPTools: %v", err)
	}
	var view askMCPToolsView
	if err := json.Unmarshal(out, &view); err != nil {
		t.Fatalf("decode ask_mcp_tools: %v\n%s", err, out)
	}
	ids := make([]string, 0, len(view.Servers))
	for _, s := range view.Servers {
		ids = append(ids, s.ID)
	}
	if !contains(ids, "alpha") {
		t.Fatalf("ask_mcp_tools did not list the server the operator just enabled — it answered from the "+
			"cache built before the flip: servers=%v tools=%v", ids, view.Tools)
	}
	if !contains(view.Tools, mcpclient.ToolName("alpha", "do")) {
		t.Errorf("ask_mcp_tools listed alpha as a server but not its tool: tools=%v", view.Tools)
	}
	// AND THE DISABLE DIRECTION, same reasoning.
	res.on = false
	out, err = toolAskMCPTools(ctx, svc)
	if err != nil {
		t.Fatalf("toolAskMCPTools (after disabling): %v", err)
	}
	view = askMCPToolsView{}
	if err := json.Unmarshal(out, &view); err != nil {
		t.Fatalf("decode: %v", err)
	}
	ids = ids[:0]
	for _, s := range view.Servers {
		ids = append(ids, s.ID)
	}
	if contains(ids, "alpha") {
		t.Fatalf("ask_mcp_tools still lists the server the operator just disabled: %v", ids)
	}
}
