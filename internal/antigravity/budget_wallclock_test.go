package antigravity

import (
	"testing"
)

// TestBudget_WallClockAbortsLiveSession is AC1's end-to-end evidence: a session whose manifest carries a
// one-second `wall_clock_seconds` budget against a prompt that never answers must abort BY ITSELF (the
// scheduler sets no deadline of its own here) and be reported as a FAILURE naming the budget dimension —
// not as a plain cancellation, which is the failure mode the distinct reason exists to prevent.
func TestBudget_WallClockAbortsLiveSession(t *testing.T) {
	h := newHarness(t)
	h.manifest.Budgets = budgets(map[string]any{"wall_clock_seconds": 1})
	// The child accepts the prompt and then says nothing at all: only the armed wall clock can end this.
	h.serveHanging()
	h.startAndWait()
	res := h.awaitResult()

	if res.OK {
		t.Fatalf("the execution succeeded despite the wall-clock budget: %+v", res)
	}
	if res.ErrMsg != "budget_abort:wall_clock_seconds" {
		t.Fatalf("execution error = %q, want budget_abort:wall_clock_seconds", res.ErrMsg)
	}
	// The abort must reach the CHILD, not merely end the Go side: agy keeps burning a turn otherwise.
	if !h.sawCancel() {
		t.Error("no session/cancel was sent to the child when the wall clock expired")
	}
}

// TestBudget_WallClockDoesNotDisturbUnbudgetedSessions guards the negative: arming the deadline must be a
// no-op when no wall-clock budget is configured, so the reason can only come from a real budget.
func TestBudget_WallClockDoesNotDisturbUnbudgetedSessions(t *testing.T) {
	sc := script{updates: []string{
		updateMessage("done\n" + workerSummaryMarker + ": success — finished"),
	}}
	_, res := runBudgeted(t, budgets(map[string]any{"tokens": 100000}), sc)
	if !res.OK {
		t.Fatalf("a token-only budget failed the run: %+v", res)
	}
	if res.ErrMsg != "" {
		t.Fatalf("execution reported %q with no wall-clock budget", res.ErrMsg)
	}
}
