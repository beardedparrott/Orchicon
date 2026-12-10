package askorchicon

// AC1 regression test: while a Claude tool call is OPEN (issued, not yet resolved), the stall
// monitor must hold openToolTime non-zero and judge no-progress with the FULL noProgressWindow —
// not drop to the shorter no-tool window — and must clear the open slot when the tool_result
// arrives.
//
// The bug: claude emits `part`/`tool_use` (completed semantics, opencode-shaped) AND `tool_part`
// (issued). Without the tool_part the monitor's observe("tool_use") cleared openToolTime, so the
// window silently shrank to noToolWindow while a Bash call was running.

import (
	"testing"
	"time"
)

// TestChatStallOpenClaudeToolUsesNoProgressWindow pins the window choice while a Claude tool is
// open: the open-tool clock holds, stallReason judges with noProgressWindow (not the shorter
// no-tool window), and a completed `tool_use` part clears the slot.
func TestChatStallOpenClaudeToolUsesNoProgressWindow(t *testing.T) {
	m := newChatStallMonitor("claude/test-model", nil)
	m.noProgressWindow = 10 * time.Second
	// The no-tool window must be SHORTER than noProgressWindow, or this test proves nothing: an
	// idle monitor would trip on the short window and the difference would be invisible.
	short := 1 * time.Second
	m.noToolWindow = &short
	base := time.Now()
	m.now = func() time.Time { return base }

	// The adapter emitted the tool START (Kind tool_part carries the tool name) — the same event
	// internal/claude emits for an in-flight tool_use (see ask.go handleLine).
	m.observeToolStart("Bash", "tu-1")
	m.mu.Lock()
	openZero := m.openToolTime.IsZero()
	name := m.openToolName
	m.mu.Unlock()
	if openZero {
		t.Fatal("openToolTime is zero while a tool call is open — the monitor is blind to the running tool")
	}
	if name != "Bash" {
		t.Errorf("openToolName = %q, want Bash", name)
	}

	// Past the SHORT no-tool window but inside noProgressWindow: a blind monitor (openToolTime
	// zero) would trip here; a correct one must not.
	m.now = func() time.Time { return base.Add(5 * time.Second) }
	if reason := m.stallReason(); reason != "" {
		t.Fatalf("stallReason = %q at 5s with an open tool, want empty (noProgressWindow is 10s)", reason)
	}

	// The completed `part`/`tool_use` (opencode semantics) CLEARS the open slot — which is exactly
	// why claude must ALSO emit tool_part: observe("tool_use") treats the part as completed.
	m.observe("tool_use", map[string]any{"tool": "Bash", "state": map[string]any{"input": map[string]any{"command": "sleep 5"}}})
	m.mu.Lock()
	cleared := m.openToolTime.IsZero()
	m.mu.Unlock()
	if !cleared {
		t.Fatal("observe(tool_use) did not clear the open slot")
	}
}

// TestChatStallToolResultClosesTheClaudeToolSlot pins the resolution half: the typed tool_result
// (Kind tool_result, as internal/claude emits it) closes the open-tool slot via closeTool, so the
// turn is not judged stalled/wedged on a resolved call.
func TestChatStallToolResultClosesTheClaudeToolSlot(t *testing.T) {
	m := newChatStallMonitor("claude/test-model", nil)
	m.noProgressWindow = 10 * time.Second
	short := 1 * time.Second
	m.noToolWindow = &short
	base := time.Now()
	m.now = func() time.Time { return base }

	m.observeToolStart("Bash", "tu-9")
	m.now = func() time.Time { return base.Add(2 * time.Second) }

	// The collector's tool_result arm calls closeTool() for the resolved call.
	m.closeTool()
	m.mu.Lock()
	open := !m.openToolTime.IsZero()
	m.mu.Unlock()
	if open {
		t.Fatal("closeTool() did not clear the open slot after the tool_result")
	}

	// The close REFRESHED lastActivity (a resolved tool is progress), so at +3s — inside the
	// 10s noProgressWindow, measured from the CLOSE — there is no stall. Judging from the ORIGINAL
	// start instead would make every long tool call look stalled the moment it resolved.
	m.now = func() time.Time { return base.Add(3 * time.Second) }
	if reason := m.stallReason(); reason != "" {
		t.Fatalf("stallReason = %q after resolution, want empty (lastActivity is refreshed by closeTool)", reason)
	}
}

// TestChatStallToolResultPairsWithTheOpenCall pins the pairing half of the tool_result arm: the
// collector resolves the open call with resolveToolResult(evt.ToolCallID), so a result naming a
// DIFFERENT call must NOT close the call that is actually still running (a false close strands the
// real one with no clock at all), while a matching id — and an unpaired one, which has nothing to
// contradict — does close it.
func TestChatStallToolResultPairsWithTheOpenCall(t *testing.T) {
	m := newChatStallMonitor("claude/test-model", nil)
	m.noProgressWindow = 10 * time.Second
	short := 1 * time.Second
	m.noToolWindow = &short
	base := time.Now()
	m.now = func() time.Time { return base }

	m.observeToolStart("Bash", "tu-open")

	// A result for some OTHER call (a parallel tool, or a stale replay) leaves the open call open.
	m.resolveToolResult("tu-other")
	m.mu.Lock()
	stillOpen := !m.openToolTime.IsZero() && m.openToolName == "Bash"
	id := m.openToolID
	m.mu.Unlock()
	if !stillOpen {
		t.Fatal("resolveToolResult(tu-other) closed the open Bash call — a mismatched id must not resolve a call it did not open")
	}
	if id != "tu-open" {
		t.Errorf("openToolID = %q, want tu-open", id)
	}

	// The MATCHING id resolves it.
	m.resolveToolResult("tu-open")
	m.mu.Lock()
	closed := m.openToolTime.IsZero()
	m.mu.Unlock()
	if !closed {
		t.Fatal("resolveToolResult with the matching id did not close the open call")
	}
}

// TestChatStallUnpairedToolResultStillResolves pins the other half of the same rule: a result with no
// id (or a start the transport never announced with one — opencode's tool_part carries none) must
// still resolve the open call. Leaving a RESOLVED call looking open is what trips the no-progress
// window and aborts a turn that has already made progress.
func TestChatStallUnpairedToolResultStillResolves(t *testing.T) {
	m := newChatStallMonitor("orchicon/deepseek/deepseek-flash", nil)
	m.noProgressWindow = 10 * time.Second
	short := 1 * time.Second
	m.noToolWindow = &short
	base := time.Now()
	m.now = func() time.Time { return base }

	// A start with NO id (the opencode shape), then its resolution — also with no id.
	m.observeToolStart("bash", "")
	m.now = func() time.Time { return base.Add(2 * time.Second) }
	m.resolveToolResult("")
	m.mu.Lock()
	open := !m.openToolTime.IsZero()
	m.mu.Unlock()
	if open {
		t.Fatal("an unpaired tool_result left the resolved call open — the no-progress window would abort a healthy turn")
	}
}
