package antigravity

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// TestMapper_BoundaryDoesNotAbortBeforePermissionRejection pins the regression observed on
// execution 01M8N5MFJRNB2FNMGEWQGD2N21: agy emits `tool_call` BEFORE `session/request_permission`
// (see testdata/acp/tool_permission_reject.jsonl:18-23). Firing checkBoundary on the initial
// `tool_call` aborted the entire session before PolicyHandler could softly reject the command and
// let the model try a permitted alternative.
func TestMapper_BoundaryDoesNotAbortBeforePermissionRejection(t *testing.T) {
	projectDir := t.TempDir()
	var violations []string
	m := NewMapper("exec_reject_ok", &followUpCallbacks{log: quiet(), execID: "exec_reject_ok"}, MapperDeps{
		Manifest: scheduler.ExecutionManifest{ProjectDir: projectDir},
		OnViolation: func(tool, reason string) {
			violations = append(violations, tool+": "+reason)
		},
		Log: quiet(),
	})

	cmd := `tools/unity-live.sh stop && rm -rf ~/.config/unity3d/test`
	rawIn, _ := json.Marshal(map[string]any{"CommandLine": cmd})
	info := acp.ToolCallInfo{
		ToolCallID: "call-1",
		Name:       "run_command",
		Kind:       "execute",
		Status:     acp.StatusInProgress,
		RawInput:   rawIn,
	}

	// Step 1: agy announces the proposed tool call (before session/request_permission).
	m.Handle(context.Background(), acp.ToolCall{ToolCallInfo: info})
	if n, why := m.Violations(); n != 0 || len(violations) != 0 {
		t.Fatalf("tool_call announcement triggered premature violation (%d: %q) before permission check", n, why)
	}

	// Step 2: agy transitions to pending while awaiting session/request_permission.
	info.Status = acp.StatusPending
	m.Handle(context.Background(), acp.ToolCallUpdate{ToolCallInfo: info})
	if n, why := m.Violations(); n != 0 || len(violations) != 0 {
		t.Fatalf("pending update triggered premature violation (%d: %q)", n, why)
	}

	// Step 3: PolicyHandler rejects the command, so agy reports StatusFailed (command never ran).
	info.Status = acp.StatusFailed
	m.Handle(context.Background(), acp.ToolCallUpdate{ToolCallInfo: info})
	if n, why := m.Violations(); n != 0 || len(violations) != 0 {
		t.Fatalf("rejected/failed tool call triggered violation (%d: %q); only completed escapes should abort", n, why)
	}
}

// TestMapper_BoundaryStillCatchesCompletedPolicyEscape proves that moving checkBoundary to
// StatusCompleted preserves the post-hoc detector: if agy actually executes a denied command or an
// outside-project write without rejecting it, the violation fires and aborts the session.
func TestMapper_BoundaryStillCatchesCompletedPolicyEscape(t *testing.T) {
	projectDir := t.TempDir()
	var violations []string
	m := NewMapper("exec_escape", &followUpCallbacks{log: quiet(), execID: "exec_escape"}, MapperDeps{
		Manifest: scheduler.ExecutionManifest{ProjectDir: projectDir},
		OnViolation: func(tool, reason string) {
			violations = append(violations, tool+": "+reason)
		},
		Log: quiet(),
	})

	cmd := `tools/unity-live.sh stop && rm -rf ~/.config/unity3d/test`
	rawIn, _ := json.Marshal(map[string]any{"CommandLine": cmd})
	info := acp.ToolCallInfo{
		ToolCallID: "call-escape-1",
		Name:       "run_command",
		Kind:       "execute",
		Status:     acp.StatusInProgress,
		RawInput:   rawIn,
	}

	m.Handle(context.Background(), acp.ToolCall{ToolCallInfo: info})
	// Simulate an auto-approved escape: agy completes the denied command without failing it.
	m.Handle(context.Background(), acp.ToolCallUpdate{
		ToolCallInfo: acp.ToolCallInfo{
			ToolCallID: "call-escape-1",
			Name:       "run_command",
			Status:     acp.StatusCompleted,
		},
	})

	n, why := m.Violations()
	if n != 1 || len(violations) != 1 {
		t.Fatalf("completed denied command recorded %d violations (%v), want 1", n, violations)
	}
	if !strings.Contains(why, "* rm -rf ~/*") {
		t.Errorf("violation reason = %q, want matched worker deny rule", why)
	}
}

// TestSession_PendingDenialsSteerWorkerOnNextTurn verifies that PolicyHandler denials are captured
// and formatted into a constructive steering prompt so Antigravity workers learn WHY a command was
// denied (ACP carries no refusal reason on the wire) and can improvise instead of guessing blind.
func TestSession_PendingDenialsSteerWorkerOnNextTurn(t *testing.T) {
	projectDir, worktreeDir := newPolicyDir(t)
	s := newSession(&Bridge{log: quiet()}, "exec_steer", "tnt_dev", scheduler.ExecutionManifest{
		ProjectDir:   projectDir,
		WorktreePath: worktreeDir,
	}, &followUpCallbacks{log: quiet(), execID: "exec_steer"})

	dec, err := s.policy.RequestPermission(context.Background(), acp.PermissionRequest{
		ToolCall: call("run_command", "execute", map[string]any{
			"CommandLine": "tools/unity-live.sh stop && rm -rf ~/.config/unity3d/test",
		}),
		Options: []acp.PermissionOption{
			{OptionID: "allow", Kind: acp.OptionKindAllowOnce},
			{OptionID: "deny", Kind: acp.OptionKindRejectOnce},
		},
	})
	if err != nil {
		t.Fatalf("RequestPermission: %v", err)
	}
	if dec.OptionID != "deny" {
		t.Fatalf("decision = %+v, want deny", dec)
	}
	denials := s.drainPendingDenials()
	if len(denials) != 1 {
		t.Fatalf("pending denials = %v, want 1", denials)
	}
	prompt := formatDenialSteeringPrompt(denials)
	if !strings.Contains(prompt, "* rm -rf ~/*") || !strings.Contains(prompt, "improvise") {
		t.Errorf("steering prompt lacks rule or improvisation guidance: %q", prompt)
	}
	// Draining a second time is empty (each denial steers once).
	if again := s.drainPendingDenials(); len(again) != 0 {
		t.Errorf("second drain = %v, want empty", again)
	}
}
