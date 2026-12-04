package antigravity

// budget_test.go exercises the agy adapter's budget ladder: parsing, the mid-turn tool-call abort, the
// wall-clock deadline, the turn-boundary warning/abort/compaction evaluation and the turn-count hygiene
// gate.
//
// The ladder itself is shared with opencode (opencode.ParseBudgetLadder), so these tests deliberately
// assert on the WIRING — that agy arms it, advances it from the right observations, and reports the right
// terminal reason — rather than re-testing the policy math opencode already owns.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/opencode"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// budgets renders a budget JSON as the merged `manifest.Budgets` blob, which is what the scheduler's
// mergeBudgets hands an adapter.
func budgets(v map[string]any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// ladderSession builds a bare session enough to exercise the budget wiring without spawning anything.
func ladderSession(t *testing.T, b []byte) *session {
	t.Helper()
	h := newHarness(t)
	s := &session{b: h.b, execID: "exe_agy_budget", manifest: h.manifest, mapper: &Mapper{}}
	s.manifest.Budgets = b
	s.armBudget()
	return s
}

// TestBudgetLadderIsParsedFromManifest proves the ladder comes from manifest.Budgets via the SHARED parser,
// and that a session with no budget gets no ladder at all (so nothing else in this file can be a no-op
// that merely looks enforced).
func TestBudgetLadderIsParsedFromManifest(t *testing.T) {
	s := ladderSession(t, budgets(map[string]any{"tokens": 1000, "wall_clock_seconds": 60}))
	if s.ladderFor() == nil {
		t.Fatal("manifest.Budgets was not parsed into a ladder")
	}
	if s.spendFor() == nil {
		t.Fatal("a parsed ladder did not come with a spend accumulator")
	}
	if s.spendFor().TotalTokens() != 0 {
		t.Fatalf("a fresh session should have zero spend, got %v", s.spendFor().TotalTokens())
	}

	// No budget JSON at all must not conjure a ladder.
	empty := ladderSession(t, nil)
	if empty.ladderFor() != nil {
		t.Fatal("a session with no manifest.Budgets must not be budgeted")
	}
	// And an unbudgeted session must not arm a wall clock.
	empty.armWallClock()
	if empty.wallClockArmed {
		t.Fatal("an unbudgeted session armed a wall-clock deadline")
	}
}

// TestBudgetLadderMatchesSharedParser proves the agy adapter reads the SAME ladder opencode does: the
// numbers it enforces are the numbers the shared parser produced, not an agy-specific reinterpretation.
func TestBudgetLadderMatchesSharedParser(t *testing.T) {
	blob := budgets(map[string]any{
		"tokens":          2000,
		"tool_call_count": 10,
		"warnings": map[string]any{
			"fractions": map[string]any{
				"tokens": []float64{0.5, 0.8, 0.95},
			},
		},
	})
	s := ladderSession(t, blob)
	shared := opencode.ParseBudgetLadder(blob)

	// 1000 of a 2000-token budget is exactly the 0.5 warning tier both must place there.
	for _, frac := range []float64{0.49, 0.5, 0.8, 0.95, 1.0} {
		got := s.ladderFor().LevelName("tokens", frac)
		want := shared.LevelName("tokens", frac)
		if got != want {
			t.Fatalf("tier at fraction %.2f: agy ladder says %q, shared parser says %q", frac, got, want)
		}
	}
	if s.ladderFor().LevelName("tokens", 0.8) != "escalate" {
		t.Fatalf("expected 0.8 to be the escalate tier, got %q", s.ladderFor().LevelName("tokens", 0.8))
	}
	if s.ladderFor().LevelName("tokens", 1.0) != "abort" {
		t.Fatalf("expected 1.0 to be the abort tier, got %q", s.ladderFor().LevelName("tokens", 1.0))
	}
}

// TestWallClockDeadlineIsArmedAndBounded proves wall_clock_seconds turns into an absolute deadline, and
// that each turn's prompt context is bounded by that SAME instant rather than restarting the clock.
func TestWallClockDeadlineIsArmedAndBounded(t *testing.T) {
	s := ladderSession(t, budgets(map[string]any{"wall_clock_seconds": 1}))
	s.armWallClock()
	if !s.wallClockArmed {
		t.Fatal("wall_clock_seconds was configured but no deadline was armed")
	}
	if s.wallDeadline.IsZero() {
		t.Fatal("armWallClock set the armed flag but no deadline instant")
	}
	// The deadline is measured from when the budget was armed, ~1s out.
	if d := time.Until(s.wallDeadline); d > 2*time.Second || d < -time.Second {
		t.Fatalf("deadline is %v away, expected about 1s", d)
	}

	// The second prompt context must carry the SAME instant, not a fresh 1s.
	first, cancelFirst := s.promptContext(context.Background())
	firstDeadline, ok := first.Deadline()
	cancelFirst()
	if !ok {
		t.Fatal("promptContext returned a context with no deadline")
	}
	time.Sleep(10 * time.Millisecond)
	second, cancelSecond := s.promptContext(context.Background())
	secondDeadline, _ := second.Deadline()
	cancelSecond()
	if !secondDeadline.Equal(firstDeadline) {
		t.Fatalf("turn 2 deadline %v restarted instead of reusing turn 1's %v", secondDeadline, firstDeadline)
	}
}

// TestEndReasonDistinguishesBudgetExpiryFromCancel pins the reporting contract: a budget wall-clock expiry is
// named after the DIMENSION (`budget_abort:wall_clock_seconds`), a caller's own deadline keeps the older
// `wall_clock_timeout` wording, and a plain cancel is a cancellation.
func TestEndReasonDistinguishesBudgetExpiryFromCancel(t *testing.T) {
	armed := ladderSession(t, budgets(map[string]any{"wall_clock_seconds": 1}))
	armed.armWallClock()

	if got := armed.endReason(context.Background(), true); got != "budget_abort:wall_clock_seconds" {
		t.Fatalf("budget expiry reported as %q", got)
	}
	if got := armed.endReason(context.Background(), false); got != "" {
		t.Fatalf("a live context reported %q, expected no reason", got)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if got := armed.endReason(cancelled, false); got != "execution cancelled" {
		t.Fatalf("a cancel reported as %q", got)
	}

	// A deadline the ladder did not arm: the caller's gate, reported with the older wording.
	caller, callerCancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer callerCancel()
	<-caller.Done()
	if got := armed.endReason(caller, false); got != "wall_clock_timeout" {
		t.Fatalf("a caller deadline reported as %q", got)
	}
}

// TestObserveToolCallAbortsAtLimit proves the MID-TURN hook fires the abort from the tool-call counter and
// does not fire early.
func TestObserveToolCallAbortsAtLimit(t *testing.T) {
	h := newHarness(t)
	h.serve(script{hang: true})
	s := &session{
		b:        h.b,
		execID:   h.manifest.ExecutionID,
		manifest: h.manifest,
		mapper:   &Mapper{},
	}
	s.manifest.Budgets = budgets(map[string]any{"tool_call_count": 3})
	s.armBudget()
	// abort() talks to the acp session; with none attached it must be a harmless latch rather than a panic.
	s.conv = nil

	s.observeToolCall()
	s.observeToolCall()
	if s.isAborted() {
		t.Fatal("the tool_call_count abort fired before the limit was reached")
	}
	s.observeToolCall()
	if !s.isAborted() {
		t.Fatal("crossing tool_call_count did not abort the session")
	}
	if got := s.abortReason(); got != "budget_abort:tool_call_count" {
		t.Fatalf("abort reason is %q", got)
	}
}

// TestTurnCountCompactHonoursFloorAndCap proves compact_max_turns queues a compaction only past the shared
// floor, at most once per step, and never past the per-execution cap.
func TestTurnCountCompactHonoursFloorAndCap(t *testing.T) {
	h := newHarness(t)
	s := &session{
		b:        h.b,
		execID:   h.manifest.ExecutionID,
		manifest: h.manifest,
		mapper:   &Mapper{},
	}
	s.manifest.Budgets = budgets(map[string]any{"compact_max_turns": 3})
	s.armBudget()

	floor := s.ladderFor().CompactionTurnFloor()
	if s.ladderFor().CompactionMax() <= 0 {
		t.Skip("compaction is disabled in this environment (ORCHICON_COMPACT_MAX=0)")
	}

	// Below the floor nothing may be armed, whatever compact_max_turns says.
	if err := s.armCompact(floor - 1); err == nil {
		t.Fatalf("a compaction was armed at step %d, before the floor of %d", floor-1, floor)
	}
	if err := s.armCompact(floor); err != nil {
		t.Fatalf("a compaction was refused at the floor (%d): %v", floor, err)
	}
	// At most once per step.
	if err := s.armCompact(floor); err == nil {
		t.Fatal("a second compaction was armed for the same step")
	}
	if s.compactionsSoFar() != 1 {
		t.Fatalf("expected 1 compaction after one successful arm, got %d", s.compactionsSoFar())
	}

	// Past the per-execution cap nothing may fire.
	capMax := s.ladderFor().CompactionMax()
	for i := 0; i < capMax+2; i++ {
		_ = s.armCompact(floor + 10 + i)
	}
	if got := s.compactionsSoFar(); got > capMax {
		t.Fatalf("fired %d compactions past a cap of %d", got, capMax)
	}
}

// TestTurnCountCompactQueuesWhenConfigured proves the gate actually queues when the turn count is reached,
// which is what the AC asks for ("compact_max_turns ... queuing /compact").
func TestTurnCountCompactQueuesWhenConfigured(t *testing.T) {
	h := newHarness(t)
	s := &session{
		b:        h.b,
		execID:   h.manifest.ExecutionID,
		manifest: h.manifest,
		mapper:   &Mapper{},
	}
	s.manifest.Budgets = budgets(map[string]any{"compact_max_turns": 2})
	s.armBudget()
	floor := s.ladderFor().CompactionTurnFloor()

	// A turn below the threshold arms nothing. The gate counts turns SINCE the last compaction, and one turn
	// must be below a compact_max_turns of 2.
	s.maybeTurnCountCompact(context.Background(), floor-1)
	before := s.compactionsSoFar()
	if before != 0 {
		t.Fatalf("a compaction fired after %d turn(s), before compact_max_turns=2", floor-1)
	}

	// Enough turns since the last compaction must trip the gate.
	s.maybeTurnCountCompact(context.Background(), floor-1+2)
	if s.compactionsSoFar() <= before {
		t.Fatalf("compact_max_turns=%d did not trigger after 2 turns", 2)
	}
}

// TestWorkerConcludedSuppressesWarnings proves a worker that already emitted its verdict is not nagged by a
// ladder warning, which is the AC's "unless the worker already emitted ORCHICON WORKER SUMMARY:".
func TestWorkerConcludedSuppressesWarnings(t *testing.T) {
	h := newHarness(t)
	m := &Mapper{}
	m.out.WriteString("work done\n" + workerSummaryMarker + ": success — shipped it\n")
	s := &session{
		b:        h.b,
		execID:   h.manifest.ExecutionID,
		manifest: h.manifest,
		mapper:   m,
		turns:    nil,
	}
	s.manifest.Budgets = budgets(map[string]any{"tokens": 100})
	s.armBudget()

	if !s.workerConcluded() {
		t.Fatal("a worker that printed the summary marker was not treated as concluded")
	}
	s.injectLadderMessage(context.Background(), "tokens", 0.9, "please wrap up")
	if len(s.turns) != 0 {
		t.Fatalf("a concluded worker was queued %d extra turn(s)", len(s.turns))
	}

	// A worker that has NOT concluded does get the message, tagged for the transcript.
	m2 := &Mapper{}
	s2 := &session{b: h.b, execID: h.manifest.ExecutionID, manifest: h.manifest, mapper: m2}
	s2.manifest.Budgets = budgets(map[string]any{"tokens": 100})
	s2.armBudget()
	s2.injectLadderMessage(context.Background(), "tokens", 0.9, "please wrap up")
	if len(s2.turns) != 1 {
		t.Fatalf("expected 1 queued warning turn, got %d", len(s2.turns))
	}
	if s2.turns[0].kind != budgetWarningKind {
		t.Fatalf("queued warning has kind %q, want %q", s2.turns[0].kind, budgetWarningKind)
	}
	if !strings.Contains(s2.turns[0].text, "wrap up") {
		t.Fatalf("queued warning text is %q", s2.turns[0].text)
	}
}

// TestLatchFiresOncePerDimTier proves the one-shot latch: repeat crossings of the SAME (dimension, tier) do
// not re-fire, while a different tier still does.
func TestLatchFiresOncePerDimTier(t *testing.T) {
	h := newHarness(t)
	m := &Mapper{}
	s := &session{b: h.b, execID: h.manifest.ExecutionID, manifest: h.manifest, mapper: m}
	s.manifest.Budgets = budgets(map[string]any{"tokens": 100})
	s.armBudget()

	if s.latchTier("tokens", "warn") {
		t.Fatal("the first warn tier was already latched")
	}
	if !s.latchTier("tokens", "warn") {
		t.Fatal("the warn tier did not latch")
	}
	if s.latchTier("tokens", "escalate") {
		t.Fatal("a different tier on the same dimension must fire independently")
	}
	if s.latchTier("cost_usd", "warn") {
		t.Fatal("the same tier on a different dimension must fire independently")
	}
}

// TestSpendAccumulatesAcrossTurns proves turn usage folds into the shared accumulator, so the ladder is
// evaluated against the EXECUTION's spend and not just the latest turn.
func TestSpendAccumulatesAcrossTurns(t *testing.T) {
	s := ladderSession(t, budgets(map[string]any{"tokens": 1000}))
	s.spendFor().AddFromUsage(300, 100, 0, 0, 0)
	s.spendFor().AddFromUsage(300, 100, 0, 0, 0)
	if got := s.spendFor().TotalTokens(); got != 800 {
		t.Fatalf("two turns of 400 tokens accumulated to %v, want 800", got)
	}
	// 800/1000 is past the default warn tier but short of abort.
	if lvl := s.ladderFor().LevelName("tokens", s.spendFor().Fraction(s.ladderFor(), "tokens", 0, 0)); lvl == "abort" {
		t.Fatalf("800 of 1000 tokens reported as %q", lvl)
	}
}

// --- end-to-end: the fake ACP harness drives a real session through the ladder -----------------------

// runBudgeted drives one whole execution with the given budget JSON and script, and returns the terminal
// result. It is the shared setup for the AC tests below: everything is real except the agy child.
func runBudgeted(t *testing.T, b []byte, sc script) (*harness, recordedResult) {
	t.Helper()
	h := newHarness(t)
	h.manifest.Budgets = b
	h.serve(sc)
	h.startAndWait()
	return h, h.awaitResult()
}

// TestBudget_ToolCallCountAbortsMidTurn is AC2. The tool_call_count hard abort must fire MID-TURN — the
// prompt is still in flight when the allowance is crossed — so the turn is cancelled rather than being
// allowed to finish and be judged afterwards.
func TestBudget_ToolCallCountAbortsMidTurn(t *testing.T) {
	// Two tool calls against an allowance of 1: the second one crosses the line while the prompt hangs.
	sc := script{
		hang: true,
		updates: []string{
			updateUsage(0, 1048576),
			updateToolCall("call_1", "read_file", "read", "read a.txt", "completed",
				map[string]any{"AbsolutePath": "/tmp/a.txt"}),
			updateToolCall("call_2", "read_file", "read", "read b.txt", "completed",
				map[string]any{"AbsolutePath": "/tmp/b.txt"}),
		},
	}
	h, res := runBudgeted(t, budgets(map[string]any{"tool_call_count": 1}), sc)

	if res.OK {
		t.Fatalf("the execution succeeded despite the tool_call_count abort: %+v", res)
	}
	if !strings.Contains(res.ErrMsg, "budget_abort:tool_call_count") {
		t.Fatalf("ErrMsg = %q, want it to name budget_abort:tool_call_count", res.ErrMsg)
	}
	// The child must have SEEN the cancel: that is what "hard abort" means for agy, whose only lever is
	// session/cancel.
	if !h.sawCancel() {
		t.Fatal("no session/cancel reached the child — the abort was recorded but not delivered")
	}
}

// TestBudget_TurnBoundaryTierQueuesWarning is AC3(b): a warn tier queues the ladder's own message as a
// follow-up turn, records it as a user-message part with source "budget_warning", and does so EXACTLY ONCE
// even though the tier is still crossed on the following turn (the one-shot latch).
//
// The budget is on tool_call_count rather than tokens on purpose: tokens accumulate monotonically, so any
// turn-1 crossing of the warn tier puts turn 2 past 100% and the run would abort before the latch could be
// observed. A turn-2 that emits NO tool calls holds the fraction still, which is exactly the repeat-crossing
// the latch has to absorb.
func TestBudget_TurnBoundaryTierQueuesWarning(t *testing.T) {
	const warnMsg = "You are halfway through your tool-call budget — start wrapping up."
	read := func(id string) string {
		return updateToolCall(id, "read_file", "read", "read "+id, "completed",
			map[string]any{"AbsolutePath": "/tmp/" + id + ".txt"})
	}
	sc := script{
		updates: []string{
			updateUsage(0, 1048576),
			read("call_1"), read("call_2"), read("call_3"), read("call_4"), read("call_5"),
			updateMessage("working"),
		},
		// Turn 2 emits NO tool call, so the cumulative fraction stays at 0.5 and the warn tier is crossed
		// again — the latch must absorb it rather than queue a second warning.
		nextUpdates: [][]string{
			{updateUsage(0, 1048576), updateMessage("wrapping up\n" + workerSummaryMarker + ": success — done")},
		},
	}
	b := budgets(map[string]any{
		"tool_call_count": 10,
		"warnings": map[string]any{
			"fractions": map[string]any{"tool_call_count": []float64{0.5, 0.75, 0.9}},
			"messages":  map[string]any{"tool_call_count": []string{warnMsg, "escalate", "final"}},
		},
	})
	h, res := runBudgeted(t, b, sc)

	if !res.OK {
		t.Fatalf("a turn-boundary WARNING must not fail the execution: %+v", res)
	}
	var warned int
	for _, p := range h.partsOfKind(db.SessionPartUserMessage) {
		var env struct {
			Source string `json:"source"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal(p.Payload, &env); err != nil {
			t.Fatalf("user-message part is not JSON: %v (%s)", err, p.Payload)
		}
		if env.Source != "budget_warning" {
			continue
		}
		warned++
		if !strings.Contains(env.Text, "wrapping up") {
			t.Errorf("budget_warning part text = %q, want the ladder's own message", env.Text)
		}
	}
	if warned != 1 {
		t.Fatalf("recorded %d budget_warning user-message parts, want exactly 1 (one-shot latch)", warned)
	}
	// The warning must have been DELIVERED as a turn, not merely recorded.
	if !h.promptSeen(warnMsg) {
		t.Fatal("the ladder warning was recorded but never sent to the child as a turn")
	}
}

// TestBudget_AbortTierFailsExecution is AC3(a): crossing an abort tier at the turn boundary fails the
// execution naming the dimension, with no further turn.
func TestBudget_AbortTierFailsExecution(t *testing.T) {
	sc := script{
		updates: []string{updateUsage(0, 1048576), updateMessage("working")},
		// 2000 of a 1000-token budget: past 100%, i.e. the abort tier.
		usage: &acp.Usage{InputTokens: 1500, OutputTokens: 500, TotalTokens: 2000},
	}
	_, res := runBudgeted(t, budgets(map[string]any{"tokens": 1000}), sc)

	if res.OK {
		t.Fatalf("the execution succeeded despite crossing the token abort tier: %+v", res)
	}
	if !strings.Contains(res.ErrMsg, "budget_abort:tokens") {
		t.Fatalf("ErrMsg = %q, want it to name budget_abort:tokens", res.ErrMsg)
	}
}

// TestBudget_CompactionQueuedAtCompactTier is AC3(c): when the crossed tier compacts and the dimension is
// permitted to, /compact is queued ahead of work and the compaction part is recorded.
//
// The budget is on tool_call_count for the same reason as the warning test, plus one more: the shared turn
// floor refuses a compaction on the FIRST turn (CompactionTurnFloor), so the gate can only be observed at a
// turn boundary past it — which needs a second turn that does not advance the fraction.
func TestBudget_CompactionQueuedAtCompactTier(t *testing.T) {
	read := func(id string) string {
		return updateToolCall(id, "read_file", "read", "read "+id, "completed",
			map[string]any{"AbsolutePath": "/tmp/" + id + ".txt"})
	}
	sc := script{
		updates: []string{
			updateUsage(0, 1048576),
			read("call_1"), read("call_2"), read("call_3"), read("call_4"), read("call_5"),
			updateMessage("working"),
		},
		nextUpdates: [][]string{
			{updateUsage(0, 1048576), updateMessage("compacted\n" + workerSummaryMarker + ": success")},
			{updateUsage(0, 1048576), updateMessage("done\n" + workerSummaryMarker + ": success")},
		},
	}
	b := budgets(map[string]any{
		"tool_call_count": 10,
		"compact_tiers":   []bool{true, true, true},
		"compact_dims":    []string{"tool_call_count"},
	})
	h, _ := runBudgeted(t, b, sc)

	if len(h.partsOfKind(db.SessionPartCompacted)) == 0 {
		t.Fatal("no compaction part was recorded for a tier configured to compact")
	}
	if !h.promptSeen(compactPrompt) {
		t.Fatal("the /compact turn was never sent to the child")
	}
}

// TestBudget_NoBudgetMeansNoEnforcement is the counter-test that keeps the rest honest: an unbudgeted
// execution must run a normal turn and finish OK, so every abort above is caused by the budget and not by
// the harness.
func TestBudget_NoBudgetMeansNoEnforcement(t *testing.T) {
	sc := script{updates: []string{
		updateUsage(0, 1048576),
		updateMessage("done\n" + workerSummaryMarker + ": success — finished"),
	}}
	_, res := runBudgeted(t, nil, sc)
	if !res.OK {
		t.Fatalf("an UNBUDGETED execution failed: %+v", res)
	}
	if res.ErrMsg != "" {
		t.Fatalf("an unbudgeted execution reported %q", res.ErrMsg)
	}
}

// TestTurnUsageDoesNotRepeatAcrossTurns is the double-counting guard: a second turn that reports no usage
// (a /compact turn does exactly this) must report ok=false, not repeat turn 1's tokens. If the figures were
// sticky, the ladder would charge the same allowance twice and abort a session that had barely spent.
func TestTurnUsageDoesNotRepeatAcrossTurns(t *testing.T) {
	m := NewMapper("exec-usage", &followUpCallbacks{log: quiet(), execID: "exec-usage"}, MapperDeps{
		TenantID: "tnt_usage",
		Model:    "gemini-4-carbon-high",
		// recordUsage only publishes a turn's figures when a usage row is actually written, so the
		// recorder must exist for this test to observe TurnUsage at all.
		UsageRecorder: func(context.Context, scheduler.UsageRecord) error { return nil },
		Log:           quiet(),
	})

	m.RecordTurn(context.Background(), &acp.PromptResult{Usage: acp.Usage{InputTokens: 900, OutputTokens: 100}})
	if u, _, ok := m.TurnUsage(); !ok || u.InputTokens != 900 || u.OutputTokens != 100 {
		t.Fatalf("turn 1 usage = %+v ok=%v, want 900/100 reported", u, ok)
	}

	// Turn 2 reports nothing: an all-zero usage object means "no figure", not "the same figure again".
	m.RecordTurn(context.Background(), &acp.PromptResult{Usage: acp.Usage{}})
	if u, _, ok := m.TurnUsage(); ok {
		t.Fatalf("turn 2 reported ok=true with %+v; turn 1's usage leaked into a turn that billed nothing", u)
	}
}
