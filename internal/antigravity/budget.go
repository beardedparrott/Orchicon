package antigravity

// budget.go is the Antigravity adapter's budget-ladder enforcement: warnings, hard aborts and the
// wall-clock deadline.
//
// THE ACP CONSTRAINT THAT SHAPES THIS FILE. `agy` runs an entire multi-tool turn inside ONE blocking
// `session/prompt` and defines no ACP method to inject a message into a running turn (session.go
// behaviour 1). So enforcement splits in two by what is actually observable at each moment:
//
//   - MID-TURN, in real time: the update pump sees every `tool_call` the agent emits, and a deadline on
//     the prompt's context is honoured by acp.Session.awaitPrompt (which sends `session/cancel` and then
//     waits out the grace window). The two HARD aborts — tool_call_count and wall_clock_seconds — must
//     therefore fire the instant they are crossed, not at the next turn boundary: a worker that has
//     burned its tool-call allowance is not one more turn's work away from recovery.
//
//   - AT THE TURN BOUNDARY, after the prompt has answered: the turn's billed usage is the only moment a
//     tokens/cost figure exists. There the spend is folded into the shared accumulator and all four
//     dimensions are evaluated. `warn`/`escalate`/`final` latch ONCE per (dimension, tier) and queue the
//     ladder's OWN message as the next turn; a compaction tier queues `/compact` at the FRONT instead.
//
// THERE IS NO PARALLEL BUDGET IMPLEMENTATION HERE. Ladder parsing, the tier fractions and every message
// string come from internal/opencode (ParseBudgetLadder / BudgetSpend), so agy, claude and opencode can
// only ever disagree about the wiring, never about the policy.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/opencode"
)

// budgetDims are the spend dimensions the agy session evaluates on the shared ladder. All four are
// reachable here: tokens and cost_usd accumulate across turns, tool_call_count is counted live by the
// update pump, and wall_clock_seconds comes from the session's own start time.
var budgetDims = []string{"tokens", "cost_usd", "tool_call_count", "wall_clock_seconds"}

// budgetWarningKind tags the queued turn that carries a ladder warning, for the transcript.
const budgetWarningKind = "budget_warning"

// errors returned by armCompact. They carry no formatting: they are logged at debug beside the reason a
// compaction was attempted, and the caller does not branch on them.
var (
	// errNoLiveSessionForCompact is returned once the execution has finished.
	errNoLiveSessionForCompact = errors.New("no live session to compact")
	// errCompactUnsupported is returned when the execution has no budget ladder (nothing to compact for).
	errCompactUnsupported = errors.New("compaction is unsupported without a budget ladder")
	// errCompactNotReady is returned when a shared compaction guard refused this attempt.
	errCompactNotReady = errors.New("compaction guard refused")
)

// armBudget parses the merged budget JSON into the session's ladder and creates its spend accumulator.
//
// It is called ONLY for primary worker sessions: an Ask/ContinueSession Q&A is an interactive
// conversation with no budget, and arming one there would abort a human's follow-up question because
// the worker it resumed had already spent its allowance (ask_turn.go is deliberately excluded).
// A ladder is armed ONLY when the JSON actually configures a gate. ParseBudgetLadder always succeeds and
// always yields default tier FRACTIONS, so a nil check on its result would treat "tenant has no budget" as
// "tenant has a budget whose limits are zero" — the difference between a worker that runs unbudgeted and
// one that is aborted on its first turn. ladderConfigured asks the ladder which gates it resolved.
func (s *session) armBudget() {
	if s.followUp || len(s.manifest.Budgets) == 0 {
		return
	}
	ladder := opencode.ParseBudgetLadder(s.manifest.Budgets)
	if !ladderConfigured(ladder) {
		return
	}
	s.ladder = ladder
	s.spend = opencode.NewBudgetSpend()
	s.startedAt = time.Now()
	s.tierLatch = map[string]bool{}
}

// ladderConfigured reports whether the ladder resolved at least one real gate. The shared facade reports
// ok=false for an absent OR explicitly disabled (<= 0) limit, so this is exactly "the operator asked for a
// budget" rather than "a JSON blob exists".
func ladderConfigured(l *opencode.BudgetLadder) bool {
	if l == nil {
		return false
	}
	for _, ok := range []bool{
		resolved(l.EffectiveTokens()),
		resolved(l.EffectiveCost()),
		resolved(l.EffectiveToolCalls()),
		resolved(l.EffectiveWallClock()),
		resolvedInt(l.CompactMaxTurns()),
	} {
		if ok {
			return true
		}
	}
	return false
}

// resolved reports the ok half of a (value, ok) gate pair.
func resolved(_ float64, ok bool) bool { return ok }

// resolvedInt reports the ok half of a turn-count gate pair.
func resolvedInt(_ int, ok bool) bool { return ok }

// hasBudget reports whether a ladder is armed for this session.
func (s *session) hasBudget() bool { return s.ladder != nil }

// armWallClock records the ABSOLUTE wall-clock deadline wall_clock_seconds implies, measured from when the
// budget was armed. It stores the instant rather than wrapping ctx because the prompt is called once per
// turn: deriving a fresh context per turn from ONE deadline is what makes the limit apply to the
// execution rather than restarting on every turn.
//
// The deadline is deliberately NOT put on the reporting context. A wall-clock expiry is the most common
// way a budgeted session ends, and an expired context cannot record the terminal result — the failure the
// worker is being aborted to report would be swallowed by the very deadline that caused it.
func (s *session) armWallClock() {
	if s.ladder == nil {
		return
	}
	sec, ok := s.ladder.EffectiveWallClock()
	if !ok || sec <= 0 {
		return
	}
	s.wallDeadline = s.startedAt.Add(secondsToDuration(sec))
	s.wallClockArmed = true
}

// promptContext bounds ONE prompt call by the execution's wall-clock deadline.
//
// agy honours a cancelled prompt context by sending `session/cancel` and then waiting out CancelGrace
// (acp.Session.awaitPrompt), so a deadline is the only lever that can stop a single over-long turn: agy
// defines no method to inject an interrupt into a running turn.
func (s *session) promptContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if !s.wallClockArmed || s.wallDeadline.IsZero() {
		return ctx, func() {}
	}
	return context.WithDeadline(ctx, s.wallDeadline)
}

// secondsToDuration converts the ladder's fractional seconds to a Duration without overflowing on a
// pathological budget (a float too large for int64 becomes a no-op floor).
func secondsToDuration(sec float64) time.Duration {
	const maxSeconds = float64(1<<62) / float64(time.Second)
	if sec >= maxSeconds {
		return time.Duration(1 << 62)
	}
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec * float64(time.Second))
}

// endReason names WHY a run ended early, and it is given the answer to the wall-clock question rather than
// re-deriving it, because the obvious derivation is WRONG here: the per-turn prompt context is cancelled as
// soon as the prompt returns (to release the timer), and a cancelled context reports context.Canceled
// regardless of whether its deadline had already fired. wallClockExpired is captured BEFORE that release, so
// a budget expiry is still attributable to `budget_abort:wall_clock_seconds` (opencode parity) instead of
// being reported as a generic cancellation — which is exactly the bug this function exists to avoid.
func (s *session) endReason(ctx context.Context, wallClockExpired bool) string {
	if wallClockExpired {
		return "budget_abort:wall_clock_seconds"
	}
	if ctx.Err() == nil {
		return ""
	}
	if isDeadlineExceeded(ctx) {
		// A deadline the ladder did not arm keeps the older wording: it is the CALLER's gate, not a budget.
		return "wall_clock_timeout"
	}
	return "execution cancelled"
}

// isDeadlineExceeded reports whether the context ended because its deadline passed, as opposed to being
// cancelled. Written through errors.Is so a wrapped deadline (which is how an ACP prompt returns it) is
// still recognised.
func isDeadlineExceeded(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// wallClockExpired reports whether the ladder's own wall-clock deadline is what stopped this prompt.
//
// IT MUST BE CALLED BEFORE THE PER-TURN CONTEXT IS CANCELLED: cancelling sets context.Canceled, which erases
// the DeadlineExceeded evidence and would turn every budget expiry into a plain cancellation.
func (s *session) wallClockExpired(promptCtx context.Context) bool {
	return s.wallClockArmed && s.ladder != nil && promptCtx != nil && isDeadlineExceeded(promptCtx)
}

// wallClockDue reports whether the absolute wall-clock deadline has already passed. It is the check for the
// turn-boundary drain, where the per-turn context has been released and its error is no longer evidence.
func (s *session) wallClockDue() bool {
	return s.wallClockArmed && s.ladder != nil && !s.wallDeadline.IsZero() && !time.Now().Before(s.wallDeadline)
}

// observeToolCall is the MID-TURN hook, driven by the update pump for every tool call agy emits.
//
// It must be cheap and non-blocking: it runs on the goroutine that is mapping the live update stream, so
// a stall here stalls the whole turn. The abort itself is called outside the session lock (s.abort takes
// it and then talks to the wire).
func (s *session) observeToolCall() {
	if s.ladder == nil {
		return
	}
	s.mu.Lock()
	s.toolUses++
	uses := s.toolUses
	s.mu.Unlock()

	frac := s.spend.Fraction(s.ladder, "tool_call_count", 0, uses)
	if frac < 0 {
		return // the dimension has no effective limit
	}
	if s.ladder.LevelName("tool_call_count", frac) != "abort" {
		return
	}
	s.b.log.Warn("antigravity: tool_call_count budget exhausted mid-turn — cancelling the session",
		"execution", s.execID, "tool_uses", uses)
	s.abort("budget_abort:tool_call_count")
}

// observeTurnBudget folds one completed turn's billed usage into the shared spend accumulator, then
// evaluates every ladder dimension. A non-empty return is TERMINAL: the caller fails the execution with
// it rather than running another turn.
func (s *session) observeTurnBudget(ctx context.Context) string {
	if s.ladder == nil {
		return ""
	}
	s.mu.Lock()
	s.step++
	step := s.step
	s.mu.Unlock()

	// The turn's own usage, as agy reported it. agy bills no money figure of its own (docs §8 row 8), so
	// the cost contribution is 0 and the cost_usd dimension stays at zero spend — honest, and identical to
	// what the usage row records. On plan quota there is no per-token price to add.
	if usage, cost, ok := s.mapper.TurnUsage(); ok {
		s.spend.AddFromUsage(usage.InputTokens, usage.OutputTokens, usage.ThoughtTokens, usage.CachedReadTokens, cost)
	}

	if reason := s.enforceLadder(ctx, step); reason != "" {
		return reason
	}
	s.maybeTurnCountCompact(ctx, step)
	return ""
}

// enforceLadder walks the shared ladder for the accumulated spend: the abort tier is terminal, and each
// warn/escalate/final tier injects the ladder's OWN message exactly once.
func (s *session) enforceLadder(ctx context.Context, step int) string {
	if s.ladder == nil {
		return ""
	}
	elapsed := time.Since(s.startedAt)
	s.mu.Lock()
	uses := s.toolUses
	s.mu.Unlock()

	for _, dim := range budgetDims {
		frac := s.spend.Fraction(s.ladder, dim, elapsed, uses)
		if frac < 0 {
			continue // the dimension has no effective limit
		}
		lvl := s.ladder.LevelName(dim, frac)
		switch lvl {
		case "none":
			continue
		case "abort":
			// Terminal, and NOT a compaction (opencode budget_abort parity).
			s.b.log.Warn("antigravity: budget exhausted at the turn boundary — failing the execution",
				"execution", s.execID, "dimension", dim, "fraction", frac, "step", step)
			return "budget_abort:" + dim
		}
		// THE WARNING IS ONE-SHOT PER (dimension, tier), but the COMPACTION is not: a tier that wanted to
		// compact but was refused by the turn floor must still be able to compact on a later turn, so the two
		// are evaluated independently. armCompact dedupes on its own (once per step, never past the cap).
		if !s.latchTier(dim, lvl) {
			if msg := s.ladder.Message(dim, frac); msg != "" {
				s.injectLadderMessage(ctx, dim, frac, msg)
			}
		}
		if s.ladder.CompactsAt(lvl) && s.ladder.CompactsDim(dim) {
			s.doCompact(ctx, "budget:"+dim+":"+lvl, dim, step)
		}
	}
	return ""
}

// injectLadderMessage queues one ladder warning as the next turn and records it durably.
//
// A WORKER THAT HAS ALREADY CONCLUDED IS NOT NAGGED: once the output carries the platform's verdict
// marker there is nothing left for the warning to change, and queueing it would only prolong an
// execution that has already reported its result.
func (s *session) injectLadderMessage(ctx context.Context, dim string, frac float64, msg string) {
	if s.workerConcluded() {
		return
	}
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return
	}
	s.turns = append(s.turns, queuedTurn{text: msg, kind: budgetWarningKind})
	s.mu.Unlock()

	s.b.log.Info("antigravity: budget warning queued for the live session",
		"execution", s.execID, "dimension", dim, "fraction", frac)
	s.recordPart(ctx, db.SessionPartUserMessage, map[string]any{
		"text":       msg,
		"source":     budgetWarningKind,
		"dimension":  dim,
		"fraction":   frac,
		"level":      s.ladder.LevelName(dim, frac),
		"waiting_on": "next turn boundary",
	})
	s.kick()
}

// workerConcluded reports whether the worker has already emitted its platform verdict.
func (s *session) workerConcluded() bool {
	return containsWorkerSummary(s.mapper.Output())
}

// containsWorkerSummary is the ONE place that decides what "the worker has concluded" means, so the
// budget ladder and the summary-continuation logic in driveTurns cannot disagree about it. The marker is
// matched case-insensitively against upper-cased output (agy varies its casing).
func containsWorkerSummary(output string) bool {
	return strings.Contains(strings.ToUpper(output), workerSummaryMarker)
}

// latchTier reports whether this (dimension, tier) pair already fired, latching it on the first call.
func (s *session) latchTier(dim, lvl string) bool {
	key := dim + ":" + lvl
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tierLatch == nil {
		s.tierLatch = map[string]bool{}
	}
	if s.tierLatch[key] {
		return true
	}
	s.tierLatch[key] = true
	return false
}

// maybeTurnCountCompact applies the orthogonal turn-count context-hygiene gate (compact_max_turns, read
// from the SAME merged budget JSON), subject to the shared floor and cap.
func (s *session) maybeTurnCountCompact(ctx context.Context, step int) {
	if s.ladder == nil {
		return
	}
	maxTurns, ok := s.ladder.CompactMaxTurns()
	if !ok || maxTurns <= 0 {
		return
	}
	s.mu.Lock()
	turns := step
	if s.lastCompactStep > 0 {
		turns = step - s.lastCompactStep
	}
	s.mu.Unlock()
	if turns >= maxTurns {
		s.doCompact(ctx, "turn_count", "", step)
	}
}

// doCompact fires agy's own `/compact` subject to the shared compaction guards.
func (s *session) doCompact(ctx context.Context, reason, dim string, step int) bool {
	if err := s.armCompact(step); err != nil {
		s.b.log.Debug("antigravity: compaction not armed",
			"execution", s.execID, "reason", reason, "error", err)
		return false
	}
	s.b.log.Info("antigravity: compaction queued ahead of work",
		"execution", s.execID, "reason", reason, "step", step)
	if err := s.Compact(ctx, "budget", dim, ""); err != nil {
		s.b.log.Warn("antigravity: budget compaction could not be queued",
			"execution", s.execID, "reason", reason, "error", err)
		return false
	}
	return true
}

// armCompact applies every shared compaction guard and latches the compaction when it passes:
//   - never at session start (the ladder's min-turn floor),
//   - at most ONCE per step,
//   - never closer together than the floor,
//   - never past the per-execution cap (ORCHICON_COMPACT_MAX; 0 disables).
func (s *session) armCompact(step int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return errNoLiveSessionForCompact
	}
	if s.ladder == nil {
		return errCompactUnsupported
	}
	floor := s.ladder.CompactionTurnFloor()
	if step < floor {
		return errCompactNotReady
	}
	if s.lastCompactStep == step {
		return errCompactNotReady
	}
	if s.lastCompactStep > 0 && step-s.lastCompactStep < floor {
		return errCompactNotReady
	}
	if maxC := s.ladder.CompactionMax(); maxC <= 0 || s.compactions >= maxC {
		return errCompactNotReady
	}
	s.lastCompactStep = step
	s.compactions++
	return nil
}

// compactMaxSteps is the number of compactions this session has fired (test/telemetry surface).
func (s *session) compactionsSoFar() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compactions
}

// ladderFor exposes the parsed ladder (test surface: it proves the ladder came from the SAME merged
// budget JSON the opencode adapter reads).
func (s *session) ladderFor() *opencode.BudgetLadder { return s.ladder }

// spendFor exposes the shared spend accumulator (test/telemetry surface).
func (s *session) spendFor() *opencode.BudgetSpend { return s.spend }
