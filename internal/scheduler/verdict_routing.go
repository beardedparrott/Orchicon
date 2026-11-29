package scheduler

import (
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/workflow"
)

// verdict_routing.go — WHAT HAPPENS WHEN A STEP FAILS BECAUSE A WORKER DELIVERED A VERDICT.
//
// A worker that ran to completion and wrote `ORCHICON WORKER SUMMARY: failure` has DELIVERED ITS
// JUDGEMENT. It is not a crash, a stall or an environment fault, and there is exactly one thing the
// workflow can usefully do with it: route it. `upstreamFaultedByInfra` (workflow_reconciler.go)
// already encodes that distinction, and two call sites already consult it — the loop's hold gate
// (`loopDecisionUpstreamFailed`) and the loop chain (`:anyFailed`). The two that did NOT are the ones
// this file exists for:
//
//  1. the point where RECOVERY IS CHOSEN (pollTaskStep) — which charged a delivered verdict against
//     `max_attempts` and, with `summarize_restart`, resumed the SAME step on the SAME work item until
//     the budget was gone. Measured on run 01M8B2A33SB9WDKDB98GQQKV0G: six QA executions, 15 seconds
//     apart, `CheckpointRef: null`, no worktree, an `Output` byte-identical to the first — ~1.13M
//     tokens to re-reach a conclusion already reached at attempt one. The earlier run
//     01M8AYA1V9RMJ35MK7XZ04HAB8 did it fourteen times.
//
//  2. the RUN SETTLE — `anyFailed` treated that failed step as a run failure and skipped every
//     not-yet-dispatched step, INCLUDING the loop_decision that was supposed to route it. So even
//     after the hold gate was relaxed (see the comment on loopDecisionUpstreamFailed), the loop was
//     killed before it could fire.
//
// THE SCOPE IS DELIBERATELY NARROW. Both rules apply only where a loop_decision is genuinely waiting
// to route on that failed step: below it in the graph, and not yet terminal. A failed step with no
// such loop keeps today's behaviour exactly — recovery, attempts and run failure all unchanged. That
// keeps the blast radius on workflows that already opted into looping.

// stepRunsByStepIDFunc lists every step run of ONE step id within a run, including superseded
// iterations. Injected so these rules are unit-testable without a database.
type stepRunsByStepIDFunc func(stepID string) ([]db.WorkflowStepRunRow, error)

// loopStillRouting reports whether ld is a loop_decision step that has not decided yet, and is
// therefore still owed its chance to route on an upstream failure.
//
// "Not decided yet" is read from the loop step's own run: while it is pending, ready, running or
// recovering it still has work to do. Once it is stored (succeeded/failed/skipped) it has decided,
// and it must stop holding the run open — otherwise a routed-then-failed run could never fail.
func loopStillRouting(ld workflow.StepWire, runsOf stepRunsByStepIDFunc) bool {
	if ld.Kind != domain.StepKindLoopDecision || runsOf == nil {
		return false
	}
	rows, err := runsOf(ld.ID)
	if err != nil {
		// A listing failure must not silently disable the rule in either direction. Treat it as "not
		// routing": the conservative behaviour is today's, i.e. recover and fail as before.
		return false
	}
	if len(rows) == 0 {
		// Never dispatched. It is owed a turn.
		return true
	}
	for _, sr := range rows {
		if sr.SupersededBy != "" {
			continue
		}
		switch sr.Status {
		case domain.StepRunSucceeded, domain.StepRunFailed, domain.StepRunSkipped:
			// Decided.
		default:
			return true
		}
	}
	return false
}

// verdictRoutedLoop returns the id of a loop_decision step that is still waiting to route on
// failedStepID's verdict, and whether one exists.
//
// "A LOOP STEP IT WILL REACH" — the walk is TRANSITIVE, because the seeded SDLC graph puts a PR
// Reviewer between a failure and the loop that consumes it: step-qa fails, step-b2bmqv2p
// (loop_branch: step-sse) routes it, and step-9gfybwnv sits one hop further on still waiting for that
// routing to happen. A direct-dependency-only rule would miss the very workflow this was measured on
// and fix nothing.
func verdictRoutedLoop(failedStepID string, allSteps []workflow.StepWire, runsOf stepRunsByStepIDFunc) (string, bool) {
	for _, ld := range loopStepsDownstreamOf(allSteps, failedStepID) {
		if loopStillRouting(ld, runsOf) {
			return ld.ID, true
		}
	}
	return "", false
}

// loopDesiredDownstreams returns every step id that a still-routing loop_decision is owed, so the run
// settle can set those aside instead of skipping them — the half that let the loop die unrun.
//
// It deliberately does NOT include the loop step's upstream: those already ran. It stops expanding at
// a nested loop_decision (it is included, its own downstream is that loop's business).
func loopDesiredDownstreams(allSteps []workflow.StepWire, runsOf stepRunsByStepIDFunc) map[string]bool {
	out := make(map[string]bool)
	children := childrenByStep(allSteps)
	for _, ld := range allSteps {
		if !loopStillRouting(ld, runsOf) {
			continue
		}
		queue := append([]string(nil), children[ld.ID]...)
		seen := map[string]bool{ld.ID: true}
		for len(queue) > 0 {
			id := queue[0]
			queue = queue[1:]
			if seen[id] {
				continue
			}
			seen[id] = true
			out[id] = true
			queue = append(queue, children[id]...)
		}
		out[ld.ID] = true
	}
	return out
}

// loopStepsDownstreamOf returns every loop_decision step reachable from stepID, breadth-first.
func loopStepsDownstreamOf(allSteps []workflow.StepWire, stepID string) []workflow.StepWire {
	children := childrenByStep(allSteps)
	byID := make(map[string]workflow.StepWire, len(allSteps))
	for _, s := range allSteps {
		byID[s.ID] = s
	}
	var found []workflow.StepWire
	seen := map[string]bool{stepID: true}
	queue := append([]string(nil), children[stepID]...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		if byID[id].Kind == domain.StepKindLoopDecision {
			found = append(found, byID[id])
			// A nested loop's own downstream is its business, not this search's.
			continue
		}
		queue = append(queue, children[id]...)
	}
	return found
}

// loopOwesVerdictRouting reports whether the run's failed active step(s) are ALL verdict-routable
// by a still-live direct loop_decision step (and at least one such failed step exists).
//
// Why this cannot merely ask "is any loop_decision still pending": on a workflow like SDLC, if
// step-sse (or step-q4xlbg6v) fails with an infrastructure/stall fault whose recovery stopped, all
// three downstream loop_decision steps are still `pending`. Returning true for those loops spared
// them from the failure sweep while skipping step-pr-reviewer, then wedged step-9gfybwnv in `ready`
// forever with the workflow run stuck `running` (measured on run 01M8J4CNQ64V4D6ERK7N02BY5T).
func loopOwesVerdictRouting(
	allSteps []workflow.StepWire,
	stepRuns []db.WorkflowStepRunRow,
	runsOf stepRunsByStepIDFunc,
	verdictFor func(db.WorkflowStepRunRow) string,
) bool {
	hasDirectLiveLoop := func(failedStepID string) bool {
		for _, ld := range allSteps {
			if ld.Kind != domain.StepKindLoopDecision {
				continue
			}
			directDep := false
			for _, dep := range ld.DependsOn {
				if dep == failedStepID {
					directDep = true
					break
				}
			}
			if directDep && loopStillRouting(ld, runsOf) {
				return true
			}
		}
		return false
	}
	routable := false
	for _, sr := range stepRuns {
		if sr.SupersededBy != "" || sr.Status != domain.StepRunFailed {
			continue
		}
		verdict := ""
		if verdictFor != nil {
			verdict = verdictFor(sr)
		}
		if upstreamFaultedByInfra(sr.Status, verdict) {
			return false
		}
		if !hasDirectLiveLoop(sr.StepID) {
			return false
		}
		routable = true
	}
	return routable
}

// runHasUnroutableFailure reports whether the run already has an active failed or blocked step
// that no live loop_decision is going to route on.
//
// When true, the DAG progression loop must not promote unrelated pending steps to ready/running:
// otherwise a skipped intermediate step (e.g. a loop_decision marked skipped by hasSkippedUpstream)
// satisfies depsSatisfied (which treats skipped as terminal-success) and dispatches downstream
// steps onto an already-failed run before the settle sweep runs (measured on run
// 01M8J4CNQ64V4D6ERK7N02BY5T, where step-9gfybwnv being skipped unblocked step-qa even though
// step-sse had already failed without a verdict).
func runHasUnroutableFailure(
	allSteps []workflow.StepWire,
	stepRuns []db.WorkflowStepRunRow,
	runsOf stepRunsByStepIDFunc,
	verdictFor func(db.WorkflowStepRunRow) string,
) bool {
	hasFailure := false
	for _, sr := range stepRuns {
		if sr.SupersededBy != "" {
			continue
		}
		if sr.Status == domain.StepRunFailed || sr.Status == domain.StepRunBlocked {
			hasFailure = true
			break
		}
	}
	if !hasFailure {
		return false
	}
	return !loopOwesVerdictRouting(allSteps, stepRuns, runsOf, verdictFor)
}

// isDirectLoopForFailedDep reports whether step is a loop_decision whose direct upstream dependency
// is currently active and in StepRunFailed — the narrow case where a loop_decision still needs to
// transition pending→ready so its upstream-failure recovery hook can run.
func isDirectLoopForFailedDep(step workflow.StepWire, runs map[string]db.WorkflowStepRunRow) bool {
	if step.Kind != domain.StepKindLoopDecision {
		return false
	}
	for _, dep := range step.DependsOn {
		sr, ok := runs[dep]
		if ok && sr.SupersededBy == "" && sr.Status == domain.StepRunFailed {
			return true
		}
	}
	return false
}

// stepBlocksRunFailureSettle reports whether a running step run represents real in-flight work
// that must finish before a failing workflow run settles to `failed`.
//
// A `loop_decision` in `StepRunRunning` is NOT a live worker execution — it is a chain wait-handle
// set by loopDecisionReenter while waiting for its loop chain to finish. Treating it as anyRunning
// wedged run 01M8J4CNQ64V4D6ERK7N02BY5T in `running` forever when step-sse failed mid-chain while
// step-b2bmqv2p was waiting. When another step fails without a routable verdict, a waiting
// loop_decision belongs in nonTerminal so the failure sweep skips it (and when a verdict-routable
// loop IS owed, oweLoop spares it and loopOwesRouting keeps the run open).
func stepBlocksRunFailureSettle(sr db.WorkflowStepRunRow) bool {
	return sr.Status == domain.StepRunRunning && sr.StepKind != domain.StepKindLoopDecision
}

// loopChainStepReady reports whether a chain step inside pollLoopDecisionChain has reached a state
// that allows the waiting loop_decision to re-evaluate.
//
// Intermediate steps in the chain must have succeeded. The loop_decision's own direct upstream
// dependencies (e.g. step-qa for step-b2bmqv2p) may be either succeeded OR failed — a reviewer that
// rejects work on Iteration 1 ends StepRunFailed with a delivered verdict, and refusing StepRunFailed
// here prevented Iteration 2 from ever firing.
func loopChainStepReady(stepDef workflow.StepWire, chainStepID, status string) bool {
	if status == domain.StepRunSucceeded {
		return true
	}
	if status == domain.StepRunFailed {
		for _, dep := range stepDef.DependsOn {
			if dep == chainStepID {
				return true
			}
		}
	}
	return false
}

// childrenByStep indexes every step by the steps that depend on it.
func childrenByStep(allSteps []workflow.StepWire) map[string][]string {
	children := make(map[string][]string, len(allSteps))
	for _, s := range allSteps {
		for _, dep := range s.DependsOn {
			children[dep] = append(children[dep], s.ID)
		}
	}
	return children
}
