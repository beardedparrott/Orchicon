package claude

// mcp_enable_flip_test.go — BUG 1 (claude leg): the operator flips a project server's `enabled` flag while
// the conversation is RUNNING, and the NEXT turn must launch the child with the new set.
//
// The child's --mcp-config is fixed at fork/exec, so the ONLY way a flip can be applied is: the staleness
// check fires, the child is torn down, and argv() is rebuilt. mcp_rotation_test.go proves that machinery for
// a rotated CREDENTIAL; nothing proved it for `enabled`, which is the transition the operator actually
// performs. This file drives the whole chain per turn: stale decision → argv → the --mcp-config in it.

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/mcpclient"
)

// flipScope is a resolver whose ONE optional server is present when the test holds it enabled and absent
// when it holds it disabled — the stand-in for "the operator toggled mcp_servers.enabled on the project".
// `beta` is always on, so an argv that lost EVERY server is not what is being measured.
type flipScope struct{ on bool }

func (r *flipScope) ResolveScope(_ context.Context, _ mcpclient.ScopeRef) (mcpclient.Resolution, error) {
	res := mcpclient.Resolution{
		Servers: []mcpclient.ScopedServer{{
			Spec:    mcpclient.ServerSpec{ID: "beta", Command: []string{"/bin/beta"}},
			From:    mcpclient.ScopeProject,
			FromID:  "project:p1",
			EntryID: "beta",
		}},
		SelectedIDs: []string{"beta"},
	}
	if r.on {
		res.Servers = append([]mcpclient.ScopedServer{{
			Spec:    mcpclient.ServerSpec{ID: "alpha", Command: []string{"/bin/alpha"}},
			From:    mcpclient.ScopeProject,
			FromID:  "project:p1",
			EntryID: "alpha",
		}}, res.Servers...)
		res.SelectedIDs = append([]string{"alpha"}, res.SelectedIDs...)
	}
	return res, nil
}

// TestAskMCPEnableFlipAppliesNextTurn is the operator's requirement, both directions, on the claude shape.
func TestAskMCPEnableFlipAppliesNextTurn(t *testing.T) {
	scope := &flipScope{on: false}
	b := New(quietLogger())
	b.SetScopeResolver(scope)

	as := newAskSession(b, "conv-flip", filepath.Join(t.TempDir(), "ask"))
	as.tenantID = "tnt_test"
	as.projectID = "p1"
	as.mu.Lock()
	as.alive = true // a live child: argv() at spawn recorded the fingerprint
	as.mu.Unlock()

	registered := func(argv []string) string {
		for i, a := range argv {
			if a == "--mcp-config" && i+1 < len(argv) {
				return argv[i+1]
			}
		}
		return ""
	}

	// TURN 1: the project's server is DISABLED, so argv must not name it.
	argv := as.argv()
	if as.mcpFingerprint == "" {
		t.Fatal("no fingerprint was recorded at spawn")
	}
	if got := registered(argv); !strings.Contains(got, "beta") || strings.Contains(got, "alpha") {
		t.Fatalf("turn 1 registered %q; expected beta only (alpha is disabled on the project)", got)
	}
	if as.sessionMCPStale() {
		t.Fatal("an untouched set reported the child stale — every turn would respawn it")
	}

	// THE FLIP ON. The conversation is not restarted; the next turn must apply it.
	scope.on = true
	if !as.sessionMCPStale() {
		t.Fatal("enabling a project MCP server mid-conversation did NOT mark the child stale — claude ask would " +
			"keep running with the old --mcp-config for the rest of the conversation")
	}
	if got := registered(as.argv()); !strings.Contains(got, "alpha") {
		t.Fatalf("the rebuilt argv does not carry the server that was just enabled: %q", got)
	}

	// AND THE FLIP OFF, same reasoning: the child is respawned without it.
	scope.on = false
	if !as.sessionMCPStale() {
		t.Fatal("disabling a project MCP server mid-conversation did NOT mark the child stale")
	}
	if got := registered(as.argv()); strings.Contains(got, "alpha") {
		t.Fatalf("the rebuilt argv still carries the server that was just disabled: %q", got)
	}

	// AND BACK ON, so a flip-flop cannot wedge the staleness check into one answer.
	scope.on = true
	if !as.sessionMCPStale() {
		t.Fatal("re-enabling did not mark the child stale again")
	}
}
