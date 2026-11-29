package scheduler

import (
	"os"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/workflow"
)

// WHY THIS FILE EXISTS.
//
// A worker that ran to completion and delivered `ORCHICON WORKER SUMMARY: failure` has JUDGED the work.
// The only useful thing a workflow can do with a judgement is ROUTE it: the engineer takes the notes
// and fixes, then the loop re-reviews. That is the whole point of a review/QA loop.
//
// Two code paths did not know that, and together they turned one QA verdict into six identical
// executions and ~1.13M tokens on run 01M8B2A33SB9WDKDB98GQQKV0G (and fourteen on
// 01M8AYA1V9RMJ35MK7XZ04HAB8), then failed the run without ever letting the loop fire:
//
//	1. pollTaskStep charged the verdict against `max_attempts` and resumed the same step on the same
//	   work item, with no checkpoint and no worktree, until the budget was gone.
//	2. the run settle marked every pending step `skipped` — the loop_decision among them — and flipped
//	   the run to failed, so the loop was never dispatched even after the budget was exhausted.
//
// The seeded SDLC graph is the exact shape that exposes it: step-qa fails, and the loop that routes it
// (step-b2bmqv2p) is one hop from QA while a SECOND loop (step-9gfybwnv) sits beyond it still waiting.
// A direct-dependency-only rule would miss QA's failure entirely, so the walk is transitive.

// sdlcSteps mirrors the seeded SDLC (Non-human) dependency graph, trimmed to the part under test.
func sdlcSteps() []workflow.StepWire {
	return []workflow.StepWire{
		{ID: "step-q4xlbg6v", Kind: domain.StepKindTask, Name: "Principal Software Architect"},
		{ID: "step-sse", Kind: domain.StepKindTask, Name: "Senior Software Engineer", DependsOn: []string{"step-q4xlbg6v"}},
		{ID: "step-pr-reviewer", Kind: domain.StepKindTask, Name: "PR Reviewer", DependsOn: []string{"step-sse"}},
		{ID: "step-9gfybwnv", Kind: domain.StepKindLoopDecision, Name: "Loop Decision", DependsOn: []string{"step-pr-reviewer"}},
		{ID: "step-qa", Kind: domain.StepKindTask, Name: "QA Engineer", DependsOn: []string{"step-9gfybwnv"}},
		{ID: "step-b2bmqv2p", Kind: domain.StepKindLoopDecision, Name: "Loop Decision", DependsOn: []string{"step-qa"}},
		{ID: "step-devops-pr", Kind: domain.StepKindTask, Name: "DevOps Engineer", DependsOn: []string{"step-b2bmqv2p"}},
		{ID: "step-3rplua0d", Kind: domain.StepKindLoopDecision, Name: "Loop Decision", DependsOn: []string{"step-devops-pr"}},
		{ID: "step-l32ezp4b", Kind: domain.StepKindEnd, Name: "End", DependsOn: []string{"step-3rplua0d"}},
	}
}

// runsFrom builds a lister over a fixed step-run set, so these rules need no database.
func runsFrom(byStep map[string][]db.WorkflowStepRunRow) stepRunsByStepIDFunc {
	return func(stepID string) ([]db.WorkflowStepRunRow, error) {
		return byStep[stepID], nil
	}
}

// TestVerdictRoutedLoopFindsTheLoopThroughAnIntermediateStep is the gap that made this a no-op before:
// QA's failure has NO loop_decision as a direct dependent — step-b2bmqv2p is one hop away and
// step-9gfybwnv one hop past that. A rule that only looked at direct dependents found nothing, which is
// why the QA verdict was recovered instead of routed.
func TestVerdictRoutedLoopFindsTheLoopThroughAnIntermediateStep(t *testing.T) {
	runs := runsFrom(map[string][]db.WorkflowStepRunRow{
		// step-b2bmqv2p has not decided — it is the loop that must route QA's verdict.
		"step-b2bmqv2p": {{ID: "sr-b2b", StepID: "step-b2bmqv2p", Status: domain.StepRunPending}},
		// step-9gfybwnv decided long ago (QA ran because of it); it must not be the reason.
		"step-9gfybwnv": {{ID: "sr-9gf", StepID: "step-9gfybwnv", Status: domain.StepRunSucceeded}},
	})

	id, ok := verdictRoutedLoop("step-qa", sdlcSteps(), runs)
	if !ok {
		t.Fatal("a failed QA step with a live loop_decision downstream must be routed, not recovered — " +
			"this is the exact case that burned six executions and then failed the run")
	}
	if id != "step-b2bmqv2p" {
		t.Fatalf("routed to %q, want step-b2bmqv2p — the first live loop downstream of step-qa", id)
	}
}

// TestVerdictRoutedLoopIgnoresDecidedLoops is the other edge: a loop that has ALREADY decided must not
// keep holding the run open, or a routed-then-failed run could never fail.
func TestVerdictRoutedLoopIgnoresDecidedLoops(t *testing.T) {
	runs := runsFrom(map[string][]db.WorkflowStepRunRow{
		"step-b2bmqv2p": {{ID: "sr-b2b", StepID: "step-b2bmqv2p", Status: domain.StepRunSucceeded}},
		"step-9gfybwnv": {{ID: "sr-9gf", StepID: "step-9gfybwnv", Status: domain.StepRunSucceeded}},
	})
	if id, ok := verdictRoutedLoop("step-qa", sdlcSteps(), runs); ok {
		t.Fatalf("loop %q already decided but was still treated as owed — the run could never fail", id)
	}
}

// TestVerdictRoutedLoopLeavesNonLoopWorkflowsAlone pins the blast radius: a failed step in a graph with
// no loop_decision keeps today's behaviour, because this fix must not change recovery for every
// workflow in the platform.
func TestVerdictRoutedLoopLeavesNonLoopWorkflowsAlone(t *testing.T) {
	steps := []workflow.StepWire{
		{ID: "a", Kind: domain.StepKindTask},
		{ID: "b", Kind: domain.StepKindTask, DependsOn: []string{"a"}},
	}
	runs := runsFrom(map[string][]db.WorkflowStepRunRow{})
	if id, ok := verdictRoutedLoop("a", steps, runs); ok {
		t.Fatalf("a workflow with no loop_decision reported an owed loop %q", id)
	}
}

// TestLoopDesiredDownstreamsCoversTheLoopsRemit asserts the run-settle exception set: the loop itself
// AND everything it is owed, so the sweep cannot bury the loop or the steps it routes to.
func TestLoopDesiredDownstreamsCoversTheLoopsRemit(t *testing.T) {
	runs := runsFrom(map[string][]db.WorkflowStepRunRow{
		"step-b2bmqv2p": {{ID: "sr-b2b", StepID: "step-b2bmqv2p", Status: domain.StepRunPending}},
		"step-9gfybwnv": {{ID: "sr-9gf", StepID: "step-9gfybwnv", Status: domain.StepRunSucceeded}},
		"step-q4xlbg6v": {{ID: "sr-q4x", StepID: "step-q4xlbg6v", Status: domain.StepRunSucceeded}},
	})
	got := loopDesiredDownstreams(sdlcSteps(), runs)

	for _, want := range []string{"step-b2bmqv2p", "step-devops-pr", "step-3rplua0d", "step-l32ezp4b"} {
		if !got[want] {
			t.Errorf("%s is downstream of a live loop and would be skipped by the failure sweep", want)
		}
	}
	for _, notWant := range []string{"step-qa", "step-sse", "step-q4xlbg6v", "step-pr-reviewer"} {
		if got[notWant] {
			t.Errorf("%s already ran (it is upstream of the loop) and must not be held dispatchable", notWant)
		}
	}
}

// TestLoopOwesVerdictRoutingDistinguishesVerdictFromInfraAndNonDirectFailures guards the exact
// livelock measured on run 01M8J4CNQ64V4D6ERK7N02BY5T: when step-sse failed with an infra/stall
// fault (no verdict) while downstream loop_decision steps were still pending, loopOwesRouting used
// to return true forever and wedge the workflow run in `running`.
func TestLoopOwesVerdictRoutingDistinguishesVerdictFromInfraAndNonDirectFailures(t *testing.T) {
	steps := sdlcSteps()
	allLoopsPending := runsFrom(map[string][]db.WorkflowStepRunRow{
		"step-9gfybwnv": {{ID: "sr-9gf", StepID: "step-9gfybwnv", Status: domain.StepRunPending}},
		"step-b2bmqv2p": {{ID: "sr-b2b", StepID: "step-b2bmqv2p", Status: domain.StepRunPending}},
		"step-3rplua0d": {{ID: "sr-3rp", StepID: "step-3rplua0d", Status: domain.StepRunPending}},
	})

	t.Run("infra failure on step-sse does not owe loop routing", func(t *testing.T) {
		sr := []db.WorkflowStepRunRow{
			{ID: "sr-arch", StepID: "step-q4xlbg6v", Status: domain.StepRunSucceeded},
			{ID: "sr-sse", StepID: "step-sse", Status: domain.StepRunFailed},
		}
		if loopOwesVerdictRouting(steps, sr, allLoopsPending, func(db.WorkflowStepRunRow) string { return "" }) {
			t.Fatal("infra-failed step-sse must NOT hold the run open for downstream pending loop_decision steps")
		}
	})

	t.Run("verdict failure on step-sse (non-direct upstream of loop) does not owe loop routing", func(t *testing.T) {
		sr := []db.WorkflowStepRunRow{
			{ID: "sr-sse", StepID: "step-sse", Status: domain.StepRunFailed},
		}
		if loopOwesVerdictRouting(steps, sr, allLoopsPending, func(db.WorkflowStepRunRow) string { return "failure" }) {
			t.Fatal("step-sse has task step-pr-reviewer between it and step-9gfybwnv — no direct loop can route it")
		}
	})

	t.Run("infra failure on step-qa (no verdict) does not owe loop routing", func(t *testing.T) {
		sr := []db.WorkflowStepRunRow{
			{ID: "sr-qa", StepID: "step-qa", Status: domain.StepRunFailed},
		}
		if loopOwesVerdictRouting(steps, sr, allLoopsPending, func(db.WorkflowStepRunRow) string { return "" }) {
			t.Fatal("infra-failed step-qa without a delivered verdict must NOT hold the run open")
		}
	})

	t.Run("verdict failure on step-qa owes routing to pending step-b2bmqv2p", func(t *testing.T) {
		sr := []db.WorkflowStepRunRow{
			{ID: "sr-qa", StepID: "step-qa", Status: domain.StepRunFailed},
		}
		if !loopOwesVerdictRouting(steps, sr, allLoopsPending, func(db.WorkflowStepRunRow) string { return "failure" }) {
			t.Fatal("verdict-failed step-qa MUST hold the run open so step-b2bmqv2p can route it back to SSE")
		}
	})

	t.Run("verdict failure on step-pr-reviewer owes routing to pending step-9gfybwnv", func(t *testing.T) {
		sr := []db.WorkflowStepRunRow{
			{ID: "sr-pr", StepID: "step-pr-reviewer", Status: domain.StepRunFailed},
		}
		if !loopOwesVerdictRouting(steps, sr, allLoopsPending, func(db.WorkflowStepRunRow) string { return "failure" }) {
			t.Fatal("verdict-failed step-pr-reviewer MUST hold the run open so step-9gfybwnv can route it back to SSE")
		}
	})

	t.Run("verdict failure on step-qa after step-b2bmqv2p already decided does not owe routing", func(t *testing.T) {
		decided := runsFrom(map[string][]db.WorkflowStepRunRow{
			"step-9gfybwnv": {{ID: "sr-9gf", StepID: "step-9gfybwnv", Status: domain.StepRunSucceeded}},
			"step-b2bmqv2p": {{ID: "sr-b2b", StepID: "step-b2bmqv2p", Status: domain.StepRunFailed}},
			"step-3rplua0d": {{ID: "sr-3rp", StepID: "step-3rplua0d", Status: domain.StepRunPending}},
		})
		sr := []db.WorkflowStepRunRow{
			{ID: "sr-qa", StepID: "step-qa", Status: domain.StepRunFailed},
		}
		if loopOwesVerdictRouting(steps, sr, decided, func(db.WorkflowStepRunRow) string { return "failure" }) {
			t.Fatal("once step-b2bmqv2p has decided (failed), step-qa must NOT keep holding the run open")
		}
	})
}

// TestVerdictRoutingWiredAtBothSites guards the wiring itself. These rules are worthless if nothing
// calls them — the failure mode this whole change exists to remove is a gate that is satisfied by its
// own neighbour. Asserted against source with comments stripped, because this file's prose names the
// same identifiers.
func TestVerdictRoutingWiredAtBothSites(t *testing.T) {
	src := readWorkflowReconcilerSource(t)

	if !strings.Contains(src, "verdictRoutedLoop(sr.StepID, allSteps, r.stepRunsOf(ctx, tx, tenantID, run.ID))") {
		t.Error("pollTaskStep no longer asks verdictRoutedLoop before choosing recovery, so a delivered " +
			"verdict is charged against max_attempts again and the step is resumed until the budget is gone")
	}
	if !strings.Contains(src, "loopDesiredDownstreams(steps, r.stepRunsOf(ctx, ttx.Tx, tenantID, runID))") {
		t.Error("the failure sweep no longer spares a live loop's steps, so the loop_decision is marked " +
			"skipped and the run fails without ever routing the verdict")
	}
	if !strings.Contains(src, "!r.loopOwesRouting(ctx, ttx.Tx, tenantID, runID, steps)") {
		t.Error("the run can settle to failed while a loop_decision is still owed its routing turn")
	}
}

// readWorkflowReconcilerSource reads workflow_reconciler.go (with comments stripped), which is where
// the routing lives — readReconcilerSource reads reconciler.go and would pass vacuously here.
func readWorkflowReconcilerSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("workflow_reconciler.go")
	if err != nil {
		t.Fatalf("read workflow_reconciler.go: %v", err)
	}
	return stripCommentsForGate(string(b))
}

// TestRunHasUnroutableFailureBlocksDownstreamAfterSkippedLoop reproduces the exact wedge follow-on
// on run 01M8J4CNQ64V4D6ERK7N02BY5T: after step-sse failed by infra fault (no verdict) and
// step-9gfybwnv was marked skipped because its upstream step-pr-reviewer was skipped, step-qa
// must NOT be promoted on the next DAG pass (even though depsSatisfied treats skipped as satisfied).
func TestRunHasUnroutableFailureBlocksDownstreamAfterSkippedLoop(t *testing.T) {
	steps := sdlcSteps()
	var qaStep, prLoopStep workflow.StepWire
	for _, s := range steps {
		switch s.ID {
		case "step-qa":
			qaStep = s
		case "step-9gfybwnv":
			prLoopStep = s
		}
	}

	t.Run("infra-failed SSE + skipped loop_decision blocks pending step-qa", func(t *testing.T) {
		rows := []db.WorkflowStepRunRow{
			{StepID: "step-q4xlbg6v", Status: domain.StepRunSucceeded},
			{StepID: "step-sse", Status: domain.StepRunFailed}, // infra stall, no verdict
			{StepID: "step-pr-reviewer", Status: domain.StepRunSkipped},
			{StepID: "step-9gfybwnv", Status: domain.StepRunSkipped},
			{StepID: "step-qa", Status: domain.StepRunPending},
			{StepID: "step-b2bmqv2p", Status: domain.StepRunPending},
		}
		runsByID := map[string]db.WorkflowStepRunRow{}
		for _, r := range rows {
			runsByID[r.StepID] = r
		}
		runsOf := func(id string) ([]db.WorkflowStepRunRow, error) {
			if r, ok := runsByID[id]; ok {
				return []db.WorkflowStepRunRow{r}, nil
			}
			return nil, nil
		}
		if !runHasUnroutableFailure(steps, rows, runsOf, func(db.WorkflowStepRunRow) string { return "" }) {
			t.Fatal("expected runHasUnroutableFailure=true when step-sse failed without a verdict")
		}
		if isDirectLoopForFailedDep(qaStep, runsByID) {
			t.Fatal("step-qa is not a loop_decision and must not bypass unroutableFailure hold")
		}
	})

	t.Run("verdict-failed QA with live loop_decision is routable (not unroutable)", func(t *testing.T) {
		rows := []db.WorkflowStepRunRow{
			{StepID: "step-q4xlbg6v", Status: domain.StepRunSucceeded},
			{StepID: "step-sse", Status: domain.StepRunSucceeded},
			{StepID: "step-pr-reviewer", Status: domain.StepRunSucceeded},
			{StepID: "step-9gfybwnv", Status: domain.StepRunSucceeded},
			{StepID: "step-qa", Status: domain.StepRunFailed},
			{StepID: "step-b2bmqv2p", Status: domain.StepRunPending},
		}
		runsOf := func(id string) ([]db.WorkflowStepRunRow, error) {
			for _, r := range rows {
				if r.StepID == id {
					return []db.WorkflowStepRunRow{r}, nil
				}
			}
			return nil, nil
		}
		verdictFor := func(sr db.WorkflowStepRunRow) string {
			if sr.StepID == "step-qa" {
				return "failure"
			}
			return ""
		}
		if runHasUnroutableFailure(steps, rows, runsOf, verdictFor) {
			t.Fatal("verdict-failed step-qa with pending step-b2bmqv2p is routable — must not be treated as unroutable")
		}
	})

	t.Run("direct loop_decision on infra-failed upstream still allowed for recovery hook", func(t *testing.T) {
		runsByID := map[string]db.WorkflowStepRunRow{
			"step-pr-reviewer": {StepID: "step-pr-reviewer", Status: domain.StepRunFailed},
			"step-9gfybwnv":    {StepID: "step-9gfybwnv", Status: domain.StepRunPending},
		}
		if !isDirectLoopForFailedDep(prLoopStep, runsByID) {
			t.Fatal("direct loop_decision whose upstream is StepRunFailed must stay eligible for upstream-failure recovery")
		}
	})

	t.Run("healthy run with skipped branch is not an unroutable failure", func(t *testing.T) {
		rows := []db.WorkflowStepRunRow{
			{StepID: "step-q4xlbg6v", Status: domain.StepRunSucceeded},
			{StepID: "step-sse", Status: domain.StepRunSkipped},
			{StepID: "step-pr-reviewer", Status: domain.StepRunPending},
		}
		if runHasUnroutableFailure(steps, rows, nil, nil) {
			t.Fatal("a healthy run with no failed/blocked steps must not report unroutableFailure")
		}
	})
}

// TestStepBlocksRunFailureSettle pins the wedge on run 01M8J4CNQ64V4D6ERK7N02BY5T: a
// loop_decision in StepRunRunning is a chain wait-handle, not a live worker execution, so it must
// NOT keep anyRunning=true when another step fails without a routable verdict.
func TestStepBlocksRunFailureSettle(t *testing.T) {
	if !stepBlocksRunFailureSettle(db.WorkflowStepRunRow{StepKind: domain.StepKindTask, Status: domain.StepRunRunning}) {
		t.Error("a running task step must hold anyRunning=true until its worker execution finishes")
	}
	if !stepBlocksRunFailureSettle(db.WorkflowStepRunRow{StepKind: domain.StepKindApproval, Status: domain.StepRunRunning}) {
		t.Error("a running worker-backed approval step must hold anyRunning=true")
	}
	if stepBlocksRunFailureSettle(db.WorkflowStepRunRow{StepKind: domain.StepKindLoopDecision, Status: domain.StepRunRunning}) {
		t.Error("a running loop_decision is a chain wait-handle, not a worker execution — holding anyRunning=true wedges failed runs forever")
	}
	if stepBlocksRunFailureSettle(db.WorkflowStepRunRow{StepKind: domain.StepKindTask, Status: domain.StepRunPending}) {
		t.Error("a non-running step must not hold anyRunning=true")
	}
}

// TestLoopChainStepReady pins pollLoopDecisionChain's chain completion rule: intermediate steps
// must have succeeded, while a direct upstream dependency of the loop_decision may also be failed
// so a second reviewer rejection wakes the loop and enters the next iteration.
func TestLoopChainStepReady(t *testing.T) {
	qaLoop := workflow.StepWire{
		ID:        "step-b2bmqv2p",
		Kind:      domain.StepKindLoopDecision,
		DependsOn: []string{"step-qa"},
	}
	if !loopChainStepReady(qaLoop, "step-sse", domain.StepRunSucceeded) {
		t.Error("succeeded intermediate step must be ready")
	}
	if loopChainStepReady(qaLoop, "step-sse", domain.StepRunFailed) {
		t.Error("failed intermediate step (step-sse) must NOT wake step-b2bmqv2p")
	}
	if loopChainStepReady(qaLoop, "step-qa", domain.StepRunPending) ||
		loopChainStepReady(qaLoop, "step-qa", domain.StepRunRunning) ||
		loopChainStepReady(qaLoop, "step-qa", domain.StepRunSkipped) {
		t.Error("non-terminal or skipped direct upstream must not wake the loop_decision")
	}
	if !loopChainStepReady(qaLoop, "step-qa", domain.StepRunFailed) {
		t.Error("failed direct upstream (e.g. QA rejecting work on Iteration 1) must wake step-b2bmqv2p so Iteration 2 can fire")
	}
	if !loopChainStepReady(qaLoop, "step-qa", domain.StepRunSucceeded) {
		t.Error("succeeded direct upstream must wake step-b2bmqv2p")
	}
}

func TestWorkflowReconcilerUsesLoopSettleAndChainHelpers(t *testing.T) {
	src := readWorkflowReconcilerSource(t)
	if !strings.Contains(src, "stepBlocksRunFailureSettle(") {
		t.Error("reconcileRun settle must gate anyRunning / failure-sweep skipping on stepBlocksRunFailureSettle")
	}
	if !strings.Contains(src, "loopChainStepReady(") {
		t.Error("pollLoopDecisionChain must use loopChainStepReady so direct-upstream rejection wakes Iteration 2+")
	}
}
