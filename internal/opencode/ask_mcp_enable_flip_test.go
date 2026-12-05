package opencode

// ask_mcp_enable_flip_test.go — BUG 1 (opencode leg): the operator flips a project server's `enabled`
// flag while the conversation is RUNNING, and the next turn must run on a serve carrying the new set.
//
// opencode's shape differs from the other three: an Ask conversation's MCP set is BAKED INTO THE SERVE's
// config at creation and the pool is keyed by that set (servepool.go:62, hostServeSetKey:121). So a flip
// cannot be applied by respawning the child — it moves the conversation onto ANOTHER serve, and the old
// session id 404s on the new data dir, which the caller turns into scheduler.ErrSessionNotFound and
// recreates the session with the conversation's seed system prompt. This test pins the first half of that
// chain: the NEXT TURN resolves the new set and lands on a different serve with the right servers.

import (
	"context"
	"testing"

	"github.com/beardedparrott/orchicon/internal/askmode"
	"github.com/beardedparrott/orchicon/internal/mcpclient"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// enableFlipScope: one optional server present when the test holds it enabled and absent when it holds it
// disabled — the stand-in for the operator toggling `enabled` on the project.
type enableFlipScope struct{ on bool }

func (r *enableFlipScope) ResolveScope(_ context.Context, _ mcpclient.ScopeRef) (mcpclient.Resolution, error) {
	res := mcpclient.Resolution{
		Servers: []mcpclient.ScopedServer{{
			Spec:    mcpclient.ServerSpec{ID: "beta", Command: []string{"/bin/beta"}},
			From:    mcpclient.ScopeProject,
			FromID:  "proj-1",
			EntryID: "beta",
		}},
	}
	if r.on {
		res.Servers = append([]mcpclient.ScopedServer{{
			Spec:    mcpclient.ServerSpec{ID: "alpha", Command: []string{"/bin/alpha"}},
			From:    mcpclient.ScopeProject,
			FromID:  "proj-1",
			EntryID: "alpha",
		}}, res.Servers...)
	}
	return res, nil
}

// serveSetIDs reads the server ids baked into a serve, under its own lock.
func serveSetIDs(t *testing.T, hs *HostServe) []string {
	t.Helper()
	if hs == nil {
		t.Fatal("no serve was returned for this turn")
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	out := make([]string, 0, len(hs.mcpSet.Servers))
	for _, s := range hs.mcpSet.Servers {
		out = append(out, s.Spec.ID)
	}
	return out
}

// TestAskMCPEnableFlipMovesTheConversationToTheNewServe drives three turns with one flip in each
// direction.
func TestAskMCPEnableFlipMovesTheConversationToTheNewServe(t *testing.T) {
	scope := &enableFlipScope{on: false}
	a := newTestAdapter(t)
	a.SetHostScopeResolver(scope)
	a.SetAskHostServePool(NewHostServePool(a.log, t.TempDir(), "", ProfileInteractive))

	turnCtx := func() context.Context {
		ctx := tenant.WithID(context.Background(), "tnt_ask")
		return askmode.WithConversationScope(ctx, askmode.ConversationScope{
			ConversationID: "conv-flip", ProjectID: "proj-1",
		})
	}
	has := func(ids []string, want string) bool {
		for _, id := range ids {
			if id == want {
				return true
			}
		}
		return false
	}

	// TURN 1: alpha is disabled on the project.
	first := a.askServeFor(turnCtx())
	if ids := serveSetIDs(t, first); !has(ids, "beta") || has(ids, "alpha") {
		t.Fatalf("turn 1 resolved %v; expected beta only (alpha is disabled on the project)", ids)
	}
	if first.StartError() != nil {
		t.Fatalf("the turn's serve reported a start error: %v", first.StartError())
	}

	// THE FLIP ON: the next turn must resolve the new set and land on a DIFFERENT serve, because the MCP
	// set is baked into the serve at creation and cannot be changed underneath a running session.
	scope.on = true
	second := a.askServeFor(turnCtx())
	if second == first {
		t.Fatal("the conversation stayed on the serve built for the OLD set — a server the operator just " +
			"enabled can never reach this conversation")
	}
	if ids := serveSetIDs(t, second); !has(ids, "alpha") {
		t.Fatalf("the serve the conversation moved to does not carry the server that was just enabled: %v", ids)
	}
	if second.dataDir == first.dataDir {
		t.Fatalf("two different sets share the data dir %q — the session would resolve against the old config",
			second.dataDir)
	}

	// AND THE FLIP OFF: the conversation moves back, and the set it lands on omits alpha.
	scope.on = false
	third := a.askServeFor(turnCtx())
	if third == second {
		t.Fatal("the conversation stayed on the serve carrying the set the operator just removed")
	}
	if ids := serveSetIDs(t, third); has(ids, "alpha") {
		t.Fatalf("the serve the conversation moved to still carries the server that was just disabled: %v", ids)
	}

	// NOTHING WAS STARTED: askServeFor only SELECTS the serve (the caller starts it), and a pool that
	// spawned opencode serve from a unit test would leave processes behind.
	for i, hs := range []*HostServe{first, second, third} {
		if hs.Enabled() && hs.Client() != nil {
			t.Errorf("serve %d was started by askServeFor — selection must not start a process", i)
		}
	}
}
