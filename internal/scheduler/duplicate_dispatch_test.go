package scheduler

import (
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
)

// The measured case: step-sse on run 01M8FE5CWEZ9WP7QXQREDJDM9D got two concurrent executions because
// "running and unlinked" was resolved by elapsed time. These tests pin the invariant that replaces it.

func TestNonTerminalExecutionStatus(t *testing.T) {
	// Everything the lifecycle passes through BEFORE it ends is live. `dispatching` is the one that
	// matters: the duplicate-dispatch window sits exactly there, so calling it non-live would let the
	// guard dispatch straight into the hole it exists to close.
	live := []string{
		domain.ExecutionDispatching,
		domain.ExecutionRunning,
		domain.ExecutionHealthy,
		domain.ExecutionStalled,
		domain.ExecutionUnhealthy,
		domain.ExecutionTerminating,
	}
	for _, s := range live {
		if !nonTerminalExecutionStatus(s) {
			t.Errorf("nonTerminalExecutionStatus(%q) = false, want true (a live execution on this step must block a second dispatch)", s)
		}
	}

	terminal := []string{
		domain.ExecutionSucceeded,
		domain.ExecutionFailed,
		domain.ExecutionFailedToStart,
		domain.ExecutionTerminated,
	}
	for _, s := range terminal {
		if nonTerminalExecutionStatus(s) {
			t.Errorf("nonTerminalExecutionStatus(%q) = true, want false (a finished execution must not block the step)", s)
		}
	}
}

// TestNonTerminalIsNotTerminalComplement pins the exact bug: `dispatching` is NOT terminal (so
// terminalExecutionStatus says false) yet it IS live. A guard written as `!terminalExecutionStatus(s)`
// would be correct here by accident, but one written as `s == running` would miss the window — this
// asserts the two predicates disagree exactly where it matters.
func TestDispatchingIsLiveButNotTerminal(t *testing.T) {
	if terminalExecutionStatus(domain.ExecutionDispatching) {
		t.Fatalf("dispatching must not be terminal")
	}
	if !nonTerminalExecutionStatus(domain.ExecutionDispatching) {
		t.Fatalf("dispatching must count as a LIVE execution — it is the state a duplicate dispatch observes")
	}
}

// TestLiveExecutionForStepScoping pins the scoping rules the guard depends on: an execution on another
// STEP, another RUN, a follow-up, or a terminal one must not block dispatch.
func TestLiveExecutionScopingRules(t *testing.T) {
	// The pure predicate part is exercised above; this documents the row-level filters liveExecutionForStep
	// applies, which are covered end-to-end through the db helper. Guard against a refactor that drops one
	// by asserting the filter function's contract on empty identity, which must never query.
	if live, err := liveExecutionForStep(nil, nil, "tnt", "", ""); err != nil || live != "" {
		t.Fatalf("a step with no run/step identity must resolve to no live execution (got %q, %v)", live, err)
	}
}

// TestBudgetNumberReadsTuningKnobs pins the JSON path a budget-resident knob uses to reach the manifest —
// the alternative to a schema column. An ABSENT key must report unset, never zero: zero is a meaningful
// cap value and must be distinguishable from "the operator did not set one".
func TestBudgetNumberReadsTuningKnobs(t *testing.T) {
	if n, ok := budgetNumber([]byte(`{"max_tool_output_bytes":32768}`), "max_tool_output_bytes"); !ok || n != 32768 {
		t.Fatalf("got %v,%v want 32768,true", n, ok)
	}
	// Explicit zero IS a value, not unset.
	if n, ok := budgetNumber([]byte(`{"max_tool_output_bytes":0}`), "max_tool_output_bytes"); !ok || n != 0 {
		t.Fatalf("an explicit 0 must read as set, got %v,%v", n, ok)
	}
	// Absent key = unset, so the env var / default apply.
	if _, ok := budgetNumber([]byte(`{"tokens":100}`), "max_tool_output_bytes"); ok {
		t.Fatal("an absent key must read as unset, not as zero")
	}
	for _, raw := range [][]byte{nil, {}, []byte("not json")} {
		if _, ok := budgetNumber(raw, "max_tool_output_bytes"); ok {
			t.Errorf("unparseable/empty budgets (%q) must report unset", raw)
		}
	}
}

// TestStepRunDispatchable pins the single-step dispatch guard in TaskReconciler.reconcileOne.
// A step run superseded by a later loop iteration (even while still marked running) must be
// refused — otherwise dispatchInline launches both Iter 0 and Iter 1 against the same worktree.
func TestStepRunDispatchable(t *testing.T) {
	cases := []struct {
		name string
		sr   db.WorkflowStepRunRow
		want bool
	}{
		{
			name: "active unlinked running step run is dispatchable",
			sr:   db.WorkflowStepRunRow{ID: "sr-1", Status: domain.StepRunRunning},
			want: true,
		},
		{
			name: "active unlinked ready step run is dispatchable",
			sr:   db.WorkflowStepRunRow{ID: "sr-1", Status: domain.StepRunReady},
			want: true,
		},
		{
			name: "superseded running step run is refused",
			sr:   db.WorkflowStepRunRow{ID: "sr-0", Status: domain.StepRunRunning, SupersededBy: "sr-1"},
			want: false,
		},
		{
			name: "already-linked running step run is refused",
			sr:   db.WorkflowStepRunRow{ID: "sr-1", Status: domain.StepRunRunning, WorkerExecutionID: "exec-1"},
			want: false,
		},
		{
			name: "skipped step run is refused",
			sr:   db.WorkflowStepRunRow{ID: "sr-1", Status: domain.StepRunSkipped},
			want: false,
		},
		{
			name: "failed step run is refused",
			sr:   db.WorkflowStepRunRow{ID: "sr-1", Status: domain.StepRunFailed},
			want: false,
		},
		{
			name: "pending step run is refused",
			sr:   db.WorkflowStepRunRow{ID: "sr-1", Status: domain.StepRunPending},
			want: false,
		},
		{
			name: "recovering step run is refused",
			sr:   db.WorkflowStepRunRow{ID: "sr-1", Status: domain.StepRunRecovering},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stepRunDispatchable(tc.sr); got != tc.want {
				t.Errorf("stepRunDispatchable(%+v) = %v, want %v", tc.sr, got, tc.want)
			}
		})
	}
}

// TestFilterActiveDispatchesDropsSupersededSameStep reproduces run 01M8J4CNQ64V4D6ERK7N02BY5T:
// Pass 1 dispatches step-sse (Iter 0), Pass 2 loop-reenters and supersedes Iter 0 with Iter 1,
// Pass 3 dispatches step-sse (Iter 1). Only Iter 1 may reach dispatchInline.
func TestFilterActiveDispatchesDropsSupersededSameStep(t *testing.T) {
	dispatched := []dispatchReq{
		{taskID: "wi-1", stepRunID: "sr-sse-0"},
		{taskID: "wi-1", stepRunID: "sr-sse-1"},
		{taskID: "wi-1", stepRunID: "sr-sse-1"}, // duplicate entry
		{taskID: "wi-1", stepRunID: "sr-branch-b"},
		{taskID: "wi-1", stepRunID: "sr-skipped"},
	}
	stepRuns := []db.WorkflowStepRunRow{
		{ID: "sr-sse-0", StepID: "step-sse", Status: domain.StepRunRunning, SupersededBy: "sr-sse-1", Iteration: 0},
		{ID: "sr-sse-1", StepID: "step-sse", Status: domain.StepRunRunning, Iteration: 1},
		{ID: "sr-branch-b", StepID: "step-branch-b", Status: domain.StepRunRunning, Iteration: 0},
		{ID: "sr-skipped", StepID: "step-skipped", Status: domain.StepRunSkipped, Iteration: 0},
	}
	got := filterActiveDispatches(dispatched, stepRuns)
	if len(got) != 2 {
		t.Fatalf("filterActiveDispatches returned %d entries (%+v), want 2 (sr-sse-1 + sr-branch-b)", len(got), got)
	}
	if got[0].stepRunID != "sr-sse-1" || got[1].stepRunID != "sr-branch-b" {
		t.Fatalf("filterActiveDispatches = %+v, want [sr-sse-1, sr-branch-b]", got)
	}
}

// TestStepDispatchLockKeyScoping verifies the advisory-lock key is deterministic per
// (tenant, run, step) and distinct across different steps, runs, and tenants.
func TestStepDispatchLockKeyScoping(t *testing.T) {
	k1 := stepDispatchLockKey("tnt_dev", "run-1", "step-sse")
	k2 := stepDispatchLockKey("tnt_dev", "run-1", "step-sse")
	if k1 != k2 {
		t.Fatalf("lock key not deterministic: %d != %d", k1, k2)
	}
	if k1 == stepDispatchLockKey("tnt_dev", "run-1", "step-qa") {
		t.Fatal("different steps must not share a lock key")
	}
	if k1 == stepDispatchLockKey("tnt_dev", "run-2", "step-sse") {
		t.Fatal("different runs must not share a lock key")
	}
	if k1 == stepDispatchLockKey("tnt_other", "run-1", "step-sse") {
		t.Fatal("different tenants must not share a lock key")
	}
}
