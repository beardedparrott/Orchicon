package orchicon

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// hangingToolRegistry blocks inside Execute until ctx is cancelled, simulating a hung bash/tool
// call so tests can verify the native tool_hang watchdog cancels toolCtx in place.
type hangingToolRegistry struct {
	exited atomic.Bool
}

func (h *hangingToolRegistry) Defs() []ToolDef {
	return []ToolDef{{Name: "bash", Description: "run command"}}
}

func (h *hangingToolRegistry) Execute(ctx context.Context, name, argsJSON string) (string, error) {
	<-ctx.Done()
	h.exited.Store(true)
	return "", ctx.Err()
}

// TestNativeToolHangCancelsInFlightToolAndRecovers proves that when a tool call exceeds the
// tool-hang window in the native orchicon loop:
//  1. the per-call toolCtx is cancelled (unblocking executeTools without killing the session ctx),
//  2. the model receives a synthesized "cancelled: tool ... exceeded tool-hang window" tool result
//     plus the tool_hang_redirect user nudge on the next turn, and
//  3. the session recovers and finishes cleanly.
func TestNativeToolHangCancelsInFlightToolAndRecovers(t *testing.T) {
	origFloor := progressPollFloor
	progressPollFloor = 20 * time.Millisecond
	t.Cleanup(func() { progressPollFloor = origFloor })

	dir := t.TempDir()
	prov := &mockProvider{
		turns: []scriptedTurn{
			{
				events: []Event{
					ToolCall{Index: 0, ToolCallID: "call-hang-1", Name: "bash", ArgsJSON: `{"command":"hang"}`},
				},
				finish: StopToolUse,
			},
			{
				events: []Event{
					TextDelta{Text: "Recovered from hung command.\nORCHICON WORKER SUMMARY: success"},
				},
				finish: StopStop,
			},
		},
	}

	tools := &hangingToolRegistry{}
	m := testManifest("orchicon/mockprov/test-model")
	m.Budgets = []byte(`{}`)
	zero64 := int64(0)
	m.StallNoProgressWindowSeconds = &zero64
	m.StallNoFileDiffWindowSeconds = &zero64
	m.StallTextLoopWindowSeconds = &zero64
	two := int32(2)
	m.StallNudgeMax = &two

	s, err := NewSession(SessionConfig{
		ExecRow:    testExecRow("exec_tool_hang_recover"),
		Manifest:   m,
		ProjectDir: dir,
		Provider:   prov,
		Tools:      tools,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	// Short tool-hang window so the test completes in milliseconds.
	s.pm.w.toolHang = 40 * time.Millisecond

	cb := &recordedCallback{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Run(ctx, cb); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if !tools.exited.Load() {
		t.Fatal("hanging tool never observed context cancellation")
	}
	if prov.requestCount() != 2 {
		t.Fatalf("provider turns = %d, want 2 (turn 1 hung tool + turn 2 recovery)", prov.requestCount())
	}

	// Verify the second provider request carried both the cancelled tool result and the redirect.
	turn2 := prov.lastRequest()
	var sawCancelledToolResult, sawRedirect bool
	for _, msg := range turn2.Messages {
		for _, c := range msg.Content {
			if c.ToolResult != nil && strings.Contains(c.ToolResult.Content, "exceeded tool-hang window") {
				sawCancelledToolResult = true
			}
			if msg.Role == RoleUser && c.Text != nil && strings.Contains(*c.Text, "tool-hang window") {
				sawRedirect = true
			}
		}
	}
	if !sawCancelledToolResult {
		t.Fatalf("turn 2 missing synthesized cancelled tool result; messages=%+v", turn2.Messages)
	}
	if !sawRedirect {
		t.Fatalf("turn 2 missing tool_hang_redirect user message; messages=%+v", turn2.Messages)
	}

	_, _, _, _, _, _, results := cb.snapshot()
	if len(results) != 1 || !results[0].succeeded {
		t.Fatalf("session result = %+v, want single succeeded verdict", results)
	}
}

// TestNativeToolHangZeroNudgeBudgetCancelsToolAndFailsCleanly verifies that when StallNudgeMax=0,
// a tool_hang cancels the wedged tool goroutine AND escalates to a clean fatal failure without
// leaking the blocked tool goroutine.
func TestNativeToolHangZeroNudgeBudgetCancelsToolAndFailsCleanly(t *testing.T) {
	origFloor := progressPollFloor
	progressPollFloor = 20 * time.Millisecond
	t.Cleanup(func() { progressPollFloor = origFloor })

	dir := t.TempDir()
	prov := &mockProvider{
		turns: []scriptedTurn{
			{
				events: []Event{
					ToolCall{Index: 0, ToolCallID: "call-hang-zero", Name: "bash", ArgsJSON: `{"command":"hang"}`},
				},
				finish: StopToolUse,
			},
		},
	}

	tools := &hangingToolRegistry{}
	m := testManifest("orchicon/mockprov/test-model")
	m.Budgets = []byte(`{}`)
	zero64 := int64(0)
	zero32 := int32(0)
	m.StallNoProgressWindowSeconds = &zero64
	m.StallNoFileDiffWindowSeconds = &zero64
	m.StallTextLoopWindowSeconds = &zero64
	m.StallNudgeMax = &zero32

	s, err := NewSession(SessionConfig{
		ExecRow:    testExecRow("exec_tool_hang_fatal"),
		Manifest:   m,
		ProjectDir: dir,
		Provider:   prov,
		Tools:      tools,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	s.pm.w.toolHang = 40 * time.Millisecond

	cb := &recordedCallback{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Run(ctx, cb); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if !tools.exited.Load() {
		t.Fatal("hanging tool goroutine leaked — toolCtx was not cancelled on fatal tool_hang escalation")
	}
	_, _, _, _, _, _, results := cb.snapshot()
	if len(results) != 1 || results[0].succeeded {
		t.Fatalf("session result = %+v, want single failed verdict", results)
	}
	if !strings.Contains(results[0].errMsg, "stalled:tool_hang:bash:nudge_budget_spent") {
		t.Fatalf("failure reason = %q, want stalled:tool_hang:bash:nudge_budget_spent", results[0].errMsg)
	}
}
