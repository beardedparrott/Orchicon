package orchicon

// budget_warning_test.go pins the native adapter's budget-ladder contract: every dimension of the
// shared ladder (tokens, cost_usd, tool_call_count, wall_clock_seconds) is evaluated on EVERY turn,
// independently of the compaction policy, and each newly crossed warn/escalate/final tier injects its
// configured BudgetLadder.Message text exactly once per (dimension, tier) as a user turn recorded with
// source "budget_warning".

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
)

// budgetSession builds a native session carrying the given merged budget JSON plus a session-parts
// recorder, so a test can follow one warning from the ladder all the way into db.SessionPart.
func budgetSession(t *testing.T, budgets string, prov Provider, tools ToolRegistry) (*Session, *recordingStore, *sessionPartsRecorder) {
	t.Helper()
	m := testManifest("orchicon/mockprov/deepseek-v4-flash")
	m.Budgets = []byte(budgets)
	s, err := NewSession(SessionConfig{
		ExecRow:    testExecRow("exec_test"),
		Manifest:   m,
		ProjectDir: t.TempDir(),
		Provider:   prov,
		Tools:      tools,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	store := &recordingStore{}
	// The pump is deliberately NOT started: the test flushes synchronously so the parts it asserts on
	// are already in the store (no sleeping or polling for a background goroutine).
	rec := newSessionPartsRecorder(store.record, "exec_test", "tnt_test")
	s.SetTranscriptObserver(rec.observe)
	t.Cleanup(func() { rec.Close() })
	return s, store, rec
}

// queueInjections snapshots the pending injection queue (order preserved).
func queueInjections(s *Session) []injectedMsg {
	if s.inj == nil {
		return nil
	}
	s.inj.mu.Lock()
	defer s.inj.mu.Unlock()
	return append([]injectedMsg(nil), s.inj.msgs...)
}

// setToolUses seeds the turn's emitted-tool-call count (the tool_call_count dimension) without running
// a whole tool round.
func setToolUses(s *Session, n int) {
	s.noteMu.Lock()
	s.toolUses = n
	s.noteMu.Unlock()
}

// userMessageParts returns every db.SessionPartUserMessage payload mirrored by the recorder.
func userMessageParts(t *testing.T, store *recordingStore) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, p := range partsOf(store) {
		if p.Kind != db.SessionPartUserMessage {
			continue
		}
		var pl map[string]any
		if err := json.Unmarshal(p.Payload, &pl); err != nil {
			t.Fatalf("user_message part payload invalid: %v", err)
		}
		out = append(out, pl)
	}
	return out
}

// AC1 + AC4(a): crossing the warn tier on tool_call_count queues the CONFIGURED ladder text, delivers
// it as the next user turn AFTER the tool result, persists it to the JSONL transcript as a
// TransUserMessage with source "budget_warning", and mirrors the same text+source into
// db.SessionPartUserMessage.
func TestNativeBudgetWarningToolCallCountInjectedAndPersisted(t *testing.T) {
	const budgets = `{"tool_call_count":10,
		"warnings":{"fractions":{"tool_call_count":[0.5,0.75,0.9]},
		"messages":{"tool_call_count":["WARN {pct}pct of the tool budget","ESC {pct}pct","FINAL {pct}pct"]}}}`

	tools := newMockTools()
	tools.results["noop"] = "ok"
	// Five emitted calls in ONE turn → toolUses = 5 of 10 → exactly the warn tier.
	var evs []Event
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("tc%d", i)
		evs = append(evs,
			ToolCallStart{Index: i, ToolCallID: id, Name: "noop"},
			ToolCallDelta{Index: i, ArgsJSONDelta: `{}`},
			ToolCallEnd{Index: i})
	}
	prov := &mockProvider{turns: []scriptedTurn{
		{events: evs, finish: StopToolUse, usage: Usage{InputTokens: 100, OutputTokens: 10}},
		{events: []Event{TextDelta{Text: "Done."}}, finish: StopStop, usage: Usage{InputTokens: 100, OutputTokens: 10}},
	}}
	s, store, rec := budgetSession(t, budgets, prov, tools)

	cb := &recordedCallback{}
	if err := s.Run(context.Background(), cb); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := prov.requestCount(); n != 2 {
		t.Fatalf("provider turns = %d, want 2 (warning must not restart the session)", n)
	}

	// The text is the ladder's, not a hard-coded copy: it carries the interpolated percentage.
	want := s.cs.budget.Message("tool_call_count", 0.5)
	if want == "" || want != "WARN 50pct of the tool budget" {
		t.Fatalf("ladder message for tool_call_count@0.5 = %q", want)
	}

	// AC4(a): strict assistant(tool_use) → tool(tool_result) → user(budget_warning) alternation in the
	// SECOND request's history (the turn that follows the crossing).
	msgs := prov.lastRequest().Messages
	if len(msgs) < 4 {
		t.Fatalf("turn-2 history has %d messages, want goal + assistant + tool + warning", len(msgs))
	}
	last, prev, prev2 := msgs[len(msgs)-1], msgs[len(msgs)-2], msgs[len(msgs)-3]
	if last.Role != RoleUser || len(last.Content) == 0 || last.Content[0].Text == nil || *last.Content[0].Text != want {
		t.Errorf("last message = %+v, want the budget warning as a user turn", last)
	}
	if prev.Role != RoleTool || prev.Content[0].ToolResult == nil {
		t.Errorf("message before the warning = %+v, want the tool result (warning must drain AFTER tool results)", prev)
	}
	if prev2.Role != RoleAssistant || prev2.Content[0].ToolUse == nil {
		t.Errorf("message before the tool result = %+v, want the assistant tool_use", prev2)
	}

	// JSONL transcript: a TransUserMessage carrying source "budget_warning".
	evs2, err := Load(s.TranscriptPath())
	if err != nil {
		t.Fatalf("Load transcript: %v", err)
	}
	found := 0
	for _, e := range evs2 {
		if e.Type != TransUserMessage {
			continue
		}
		var d struct {
			Text   string `json:"text"`
			Source string `json:"source"`
		}
		if json.Unmarshal(e.Data, &d) != nil {
			continue
		}
		if d.Source == injectSourceBudgetWarning {
			found++
			if d.Text != want {
				t.Errorf("transcript warning text = %q, want %q", d.Text, want)
			}
		}
	}
	if found != 1 {
		t.Errorf("transcript TransUserMessage{budget_warning} entries = %d, want 1", found)
	}

	// sessionPartsRecorder → db.SessionPartUserMessage with the same text and source (Web/Desktop/TUI).
	rec.flush()
	var mirrored []map[string]any
	for _, p := range userMessageParts(t, store) {
		if p["source"] == injectSourceBudgetWarning {
			mirrored = append(mirrored, p)
		}
	}
	if len(mirrored) != 1 {
		t.Fatalf("mirrored budget_warning parts = %d, want 1 (parts: %+v)", len(mirrored), userMessageParts(t, store))
	}
	if mirrored[0]["text"] != want || mirrored[0]["source"] != injectSourceBudgetWarning {
		t.Errorf("mirrored part = %v, want text/source parity with the ladder message", mirrored[0])
	}
}
