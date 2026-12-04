package orchicon

// Part 2 of the native budget-ladder contract: every dimension fires exactly once per (dimension,
// tier) with no thrash, the ladder is decoupled from the compaction guards, and a queued budget
// warning never re-opens a session that has already signed off.

import (
	"context"
	"strings"
	"testing"
	"time"
)

// allDimBudgets configures all four dimensions with the same 50/75/90 ladder and a per-dimension
// message, so a test can see which dimensions fired and how often.
const allDimBudgets = `{
	"tokens":1000,"cost_usd":1.0,"tool_call_count":10,"wall_clock_seconds":100,
	"warnings":{"fractions":{
		"tokens":[0.5,0.75,0.9],"cost_usd":[0.5,0.75,0.9],
		"tool_call_count":[0.5,0.75,0.9],"wall_clock_seconds":[0.5,0.75,0.9]},
	"messages":{
		"tokens":["TOKENS {pct}","TOKENS-E","TOKENS-F"],
		"cost_usd":["COST {pct}","COST-E","COST-F"],
		"tool_call_count":["TOOLS {pct}","TOOLS-E","TOOLS-F"],
		"wall_clock_seconds":["TIME {pct}","TIME-E","TIME-F"]}}}`

// mustLoad reads the session's JSONL transcript, failing the test on I/O error.
func mustLoad(t *testing.T, s *Session) []replayEvent {
	t.Helper()
	evs, err := Load(s.TranscriptPath())
	if err != nil {
		t.Fatalf("Load transcript: %v", err)
	}
	return evs
}

// AC2: all four dimensions are evaluated, and when several are above the SAME tier each fires exactly
// once — a second evaluation of the same state injects nothing (the single-string latch used to
// thrash here).
func TestNativeBudgetWarningAllDimensionsOncePerTier(t *testing.T) {
	prov := &mockProvider{}
	s, _, _ := budgetSession(t, allDimBudgets, prov, nil)

	// Drive all four dimensions to exactly 50% of their limits simultaneously.
	setToolUses(s, 5)                               // tool_call_count 5/10
	s.startedAt = time.Now().Add(-50 * time.Second) // wall_clock_seconds 50/100
	usage := Usage{InputTokens: 500, CostUSD: 0.5}  // tokens 500/1000, cost_usd 0.5/1.0

	if res := s.maybeCompact(context.Background(), 3, usage); res != "" {
		t.Fatalf("maybeCompact = %q, want no compaction at the warn tier", res)
	}
	queued := queueInjections(s)
	if len(queued) != 4 {
		t.Fatalf("queued warnings = %d, want 4 (one per dimension): %+v", len(queued), queued)
	}
	got := map[string]string{}
	for _, m := range queued {
		if m.source != injectSourceBudgetWarning {
			t.Errorf("queued source = %q, want %q", m.source, injectSourceBudgetWarning)
		}
		got[m.text] = m.source
	}
	for _, want := range []string{"TOKENS 50", "COST 50", "TOOLS 50", "TIME 50"} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing queued warning %q; got %v", want, queued)
		}
	}

	// Re-evaluating the same state must inject NOTHING (per-(dimension,tier) latch).
	if res := s.maybeCompact(context.Background(), 4, Usage{}); res != "" {
		t.Fatalf("second maybeCompact = %q, want empty", res)
	}
	if n := len(queueInjections(s)); n != 4 {
		t.Errorf("queued after re-evaluation = %d, want 4 (warnings must not re-fire each turn)", n)
	}

	// Crossing escalate on ONE dimension adds exactly ONE more warning: the ladder reports the tier the
	// dimension is CURRENTLY in (opencode's levelFor parity), so a jump straight to escalate does not
	// replay the warn text.
	s.noteMu.Lock()
	s.toolUses = 8 // 8/10 → escalate on tool_call_count only
	s.noteMu.Unlock()
	if res := s.maybeCompact(context.Background(), 5, Usage{}); strings.HasPrefix(res, "budget_abort:") {
		t.Fatalf("maybeCompact = %q, want no abort at 80%%", res)
	}
	after := queueInjections(s)
	if len(after) != 5 {
		t.Fatalf("queued after escalate = %d, want 5 (4 warn + 1 escalate): %+v", len(after), after)
	}
	if last := after[len(after)-1]; last.text != "TOOLS-E" || last.source != injectSourceBudgetWarning {
		t.Errorf("escalate entry = %+v, want the tool-call escalate text", last)
	}
}

// AC2 (single dimension): wall_clock_seconds alone fires its time warning — the dimension the old
// 3-dimension loop omitted entirely.
func TestNativeBudgetWarningWallClockDimensionFires(t *testing.T) {
	const budgets = `{"wall_clock_seconds":100,
		"warnings":{"fractions":{"wall_clock_seconds":[0.5,0.75,0.9]},
		"messages":{"wall_clock_seconds":["TIME {pct}","TIME-E","TIME-F"]}}}`
	s, _, _ := budgetSession(t, budgets, &mockProvider{}, nil)
	s.startedAt = time.Now().Add(-76 * time.Second) // 76% → the escalate tier
	if res := s.maybeCompact(context.Background(), 3, Usage{}); res != "" {
		t.Fatalf("maybeCompact = %q, want empty", res)
	}
	queued := queueInjections(s)
	if len(queued) != 1 {
		t.Fatalf("queued = %d, want 1 (the time dimension fired its escalate warning): %+v", len(queued), queued)
	}
	if queued[0].text != "TIME-E" || queued[0].source != injectSourceBudgetWarning {
		t.Errorf("queued = %+v, want the wall_clock escalate text with source budget_warning", queued[0])
	}

	// And the warn tier on the SAME dimension is its own latch entry: drop back to 55% and it fires.
	s.cs.mu.Lock()
	s.cs.firedWarn = map[string]bool{"wall_clock_seconds:escalate": true}
	s.cs.mu.Unlock()
	s.startedAt = time.Now().Add(-55 * time.Second)
	if res := s.maybeCompact(context.Background(), 4, Usage{}); res != "" {
		t.Fatalf("maybeCompact = %q, want empty", res)
	}
	if q := queueInjections(s); len(q) != 2 || q[1].text != "TIME 55" {
		t.Fatalf("queued after 55%% = %+v, want the warn text appended", q)
	}
}

// AC3: the ladder is EVALUATED regardless of the compaction guards. Each of the three historical
// early-returns must neither suppress the warning nor the abort.
func TestNativeBudgetWarningDecoupledFromCompactionGuards(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, s *Session)
	}{
		{
			name: "context_compaction disabled",
			setup: func(t *testing.T, s *Session) {
				t.Helper()
				if s.cp.Enabled {
					t.Fatalf("policy.Enabled = true, want the disabled policy from the budget JSON")
				}
			},
		},
		{
			name: "ORCHICON_COMPACT_MAX reached",
			setup: func(t *testing.T, s *Session) {
				t.Helper()
				t.Setenv("ORCHICON_COMPACT_MAX", "0")
				s.cs.compactions = 0
			},
		},
		{
			name: "occupancy <= 0 with a resolved window",
			setup: func(t *testing.T, s *Session) {
				t.Helper()
				if hint := s.resolveContextWindow(context.Background()); !hint.Ok || hint.Tokens <= 0 {
					t.Fatalf("context window hint did not resolve: %+v", hint)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			budgets := `{"tool_call_count":10,"context_compaction":{"enabled":false},
				"warnings":{"fractions":{"tool_call_count":[0.5,0.75,0.9]},
				"messages":{"tool_call_count":["TOOLS {pct}","TOOLS-E","TOOLS-F"]}}}`
			// A resolved window makes the occupancy guard reachable; usage below carries zero occupancy.
			prov := &ctxModelProvider{ctxTokens: 100_000}
			m := testManifest("orchicon/mockprov/deepseek-v4-flash")
			m.Budgets = []byte(budgets)
			s, err := NewSession(SessionConfig{
				ExecRow:    testExecRow("exec_test"),
				Manifest:   m,
				ProjectDir: t.TempDir(),
				Provider:   prov,
			})
			if err != nil {
				t.Fatalf("NewSession: %v", err)
			}
			tc.setup(t, s)

			// Warn tier: the warning must still be queued.
			setToolUses(s, 5)
			if res := s.maybeCompact(context.Background(), 3, Usage{}); res != "" {
				t.Fatalf("maybeCompact = %q, want no compaction", res)
			}
			if queued := queueInjections(s); len(queued) != 1 || queued[0].text != "TOOLS 50" {
				t.Fatalf("queued = %+v, want the 50%% tool warning", queued)
			}

			// Abort tier: the terminal abort must still be returned.
			setToolUses(s, 10)
			if res := s.maybeCompact(context.Background(), 4, Usage{}); res != "budget_abort:tool_call_count" {
				t.Fatalf("maybeCompact = %q, want budget_abort:tool_call_count", res)
			}
		})
	}
}

// AC4(b): on StopStop, a queued budget warning does NOT re-open a turn that already carries
// ORCHICON WORKER SUMMARY — but a queued HUMAN message still does.
func TestNativeBudgetWarningDoesNotReopenSignedOffTurn(t *testing.T) {
	const budgets = `{"tool_call_count":10,
		"warnings":{"fractions":{"tool_call_count":[0.5,0.75,0.9]},
		"messages":{"tool_call_count":["TOOLS {pct}","TOOLS-E","TOOLS-F"]}}}`

	t.Run("budget warning only — settles", func(t *testing.T) {
		prov := &mockProvider{turns: []scriptedTurn{
			{events: []Event{TextDelta{Text: "All done."}}, finish: StopStop, usage: Usage{InputTokens: 10}},
		}}
		s, _, _ := budgetSession(t, budgets, prov, nil)
		setToolUses(s, 5) // the turn crosses the 50% tool tier
		if err := s.Run(context.Background(), &recordedCallback{}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if n := prov.requestCount(); n != 1 {
			t.Fatalf("provider turns = %d, want 1 (a budget warning must not re-open a signed-off turn)", n)
		}
		for _, e := range mustLoad(t, s) {
			if e.Type == TransUserMessage && strings.Contains(string(e.Data), injectSourceBudgetWarning) {
				t.Fatalf("discarded budget warning still reached the transcript: %s", e.Data)
			}
		}
	})

	t.Run("human message — re-opens", func(t *testing.T) {
		prov := &mockProvider{turns: []scriptedTurn{
			{events: []Event{TextDelta{Text: "All done."}}, finish: StopStop, usage: Usage{InputTokens: 10}},
			{events: []Event{TextDelta{Text: "Answered."}}, finish: StopStop, usage: Usage{InputTokens: 10}},
		}}
		s, _, _ := budgetSession(t, budgets, prov, nil)
		s.queueInjected("please also do X")
		if err := s.Run(context.Background(), &recordedCallback{}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if n := prov.requestCount(); n != 2 {
			t.Fatalf("provider turns = %d, want 2 (a human message must still re-open the turn)", n)
		}
	})
}
