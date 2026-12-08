package antigravity

// ask_mcp_enable_flip_test.go — BUG 1 (antigravity leg): the operator flips a project server's `enabled`
// flag while the conversation is RUNNING, and the NEXT turn must hand agy the new set.
//
// The ACP session is opened with a FIXED `mcpServers` list (ask_turn.go:294-330), so a flip can only be
// applied by the per-turn staleness check (ask_turn.go:72) tearing the child down and re-opening the
// conversation with the new list. mcp_rotation_test.go proves that machinery for a rotated credential;
// nothing proved it for `enabled`, which is the transition the operator performs.
//
// This test drives real TURNS through the harness rather than calling resolveMCP directly, because the
// question is whether the change APPLIES, not whether the resolver was consulted.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/beardedparrott/orchicon/internal/askmode"
	"github.com/beardedparrott/orchicon/internal/mcpclient"
)

// enableFlipScope is a resolver whose ONE optional server is present when the test holds it enabled and
// absent when it holds it disabled — the stand-in for "the operator toggled mcp_servers.enabled on the
// project". `beta` is always on, so a child that lost EVERY server is not what is being measured.
type enableFlipScope struct{ on bool }

func (r *enableFlipScope) ResolveScope(_ context.Context, _ mcpclient.ScopeRef) (mcpclient.Resolution, error) {
	res := mcpclient.Resolution{
		Servers: []mcpclient.ScopedServer{{
			Spec:    mcpclient.ServerSpec{ID: "beta", Type: mcpclient.TypeStdio, Command: []string{"/bin/beta"}},
			From:    mcpclient.ScopeProject,
			FromID:  "project:prj_ask",
			EntryID: "beta",
		}},
		SelectedIDs: []string{"beta"},
	}
	if r.on {
		res.Servers = append([]mcpclient.ScopedServer{{
			Spec:    mcpclient.ServerSpec{ID: "alpha", Type: mcpclient.TypeStdio, Command: []string{"/bin/alpha"}},
			From:    mcpclient.ScopeProject,
			FromID:  "project:prj_ask",
			EntryID: "alpha",
		}}, res.Servers...)
		res.SelectedIDs = append([]string{"alpha"}, res.SelectedIDs...)
	}
	return res, nil
}

// TestAskMCPEnableFlipAppliesNextTurn: off → on → off, one real turn each time, asserting the mcpServers
// the conversation was opened with.
func TestAskMCPEnableFlipAppliesNextTurn(t *testing.T) {
	scope := &enableFlipScope{on: false}
	h := newAskHarness(t, script{})
	h.b.SetScopeResolver(scope)

	// TURN 1: the project's server is disabled, so the conversation opens without it.
	sid := h.create(askmode.Iteration)
	if err := <-h.sendTurn(h.turnCtx(askmode.Iteration), sid, askmode.Iteration, "what can you do?"); err != nil {
		t.Fatalf("turn 1 was not accepted: %v", err)
	}
	waitFor(t, "turn 1 to reach the child", func() bool { return len(h.latestProc().promptsSeen()) >= 1 })
	if got := openedServers(t, h.proc(0)); !hasServer(got, "beta") || hasServer(got, "alpha") {
		t.Fatalf("turn 1 opened the conversation with %q; expected beta only (alpha is disabled on the project)", got)
	}
	h.proc(0).release()

	// THE FLIP ON. The operator did not restart the conversation; the next turn must apply it.
	scope.on = true
	if err := <-h.sendTurn(h.turnCtx(askmode.Iteration), h.sessionID(), askmode.Iteration, "and now?"); err != nil {
		t.Fatalf("turn 2 was not accepted: %v", err)
	}
	waitFor(t, "turn 2 to reach the child", func() bool { return len(h.latestProc().promptsSeen()) >= 1 })
	second := h.latestProc()
	if got := openedServers(t, second); !hasServer(got, "alpha") {
		t.Fatalf("enabling a project MCP server mid-conversation did NOT reach the conversation on the next "+
			"turn — the child was spawned with %q, and its mcpServers are fixed at open", got)
	}
	// AND THE CONVERSATION IS THE SAME ONE: the respawn resumes the persisted session id, so applying the
	// MCP set did not cost the operator the conversation.
	if ids := second.resumedIDs(); len(ids) == 0 || ids[0] != sid {
		t.Errorf("turn 2 re-attached to %v, want the conversation's own session %q", ids, sid)
	}
	second.release()

	// AND THE FLIP OFF: the next turn must open the conversation without it.
	scope.on = false
	if err := <-h.sendTurn(h.turnCtx(askmode.Iteration), h.sessionID(), askmode.Iteration, "one more?"); err != nil {
		t.Fatalf("turn 3 was not accepted: %v", err)
	}
	waitFor(t, "turn 3 to reach the child", func() bool { return len(h.latestProc().promptsSeen()) >= 1 })
	if got := openedServers(t, h.latestProc()); hasServer(got, "alpha") {
		t.Fatalf("disabling a project MCP server mid-conversation did NOT remove it on the next turn: %q", got)
	}
	h.latestProc().release()
}

// openedServers reads the mcpServers names out of whichever attach call this child received — a FIRST turn
// opens the conversation with `session/new`, a later one RESUMES it (and falls back to `session/load`), so
// a test that only read session/new would measure nothing after the first turn.
func openedServers(t *testing.T, fp *fakeACP) []string {
	t.Helper()
	params := fp.sessionNewParams()
	if len(params) == 0 {
		params = fp.sessionResumeParams()
	}
	if len(params) == 0 {
		params = fp.sessionLoadParams()
	}
	if len(params) == 0 {
		t.Fatal("the child received no session/new, session/resume or session/load — no MCP server could " +
			"have been registered with it")
	}
	var body struct {
		MCPServers []struct {
			Name string          `json:"name"`
			Env  json.RawMessage `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(params[0], &body); err != nil {
		t.Fatalf("decode attach params: %v", err)
	}
	names := make([]string, 0, len(body.MCPServers))
	for _, s := range body.MCPServers {
		names = append(names, s.Name)
		names = append(names, gatewayMembers(s.Name, s.Env)...)
	}
	return names
}
