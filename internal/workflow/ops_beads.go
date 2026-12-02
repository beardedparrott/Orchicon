package workflow

import (
	"encoding/json"
	"sort"
	"strings"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// The Ops Deck step beads must read IDENTICALLY to the GUI's Heads-Up tiles, so the two
// rules that shape them are ported here verbatim from
// frontend/src/components/workflow-runs/headsUp.ts rather than re-invented:
//
//   - computeQueueOrder: DAG depth from depends_on, ties by canvas order, unknown deps
//     ignored, cycles guarded (a corrupt DAG can never hang the view).
//   - buildHeadsUpTiles: latest NON-superseded step run per step, highest iteration winning.
//   - loopOutcomeTag: the loop_decision outcome tag.
//
// The parity is pinned by ops_snapshot_test.go's table test.

// opsQueueOrder returns the step ids in DAG (queue) order: longest depends_on chain first,
// ties broken by canvas order. Unknown deps are ignored and dependency cycles are treated as
// depth 0, exactly as computeQueueOrder does.
func opsQueueOrder(steps []StepWire) []string {
	byID := make(map[string]*StepWire, len(steps))
	for i := range steps {
		byID[steps[i].ID] = &steps[i]
	}
	memo := make(map[string]int, len(steps))
	visiting := make(map[string]bool, len(steps))

	var depth func(id string) int
	depth = func(id string) int {
		if d, ok := memo[id]; ok {
			return d
		}
		if visiting[id] {
			return 0 // cycle guard
		}
		visiting[id] = true
		d := 0
		if s, ok := byID[id]; ok {
			for _, dep := range s.DependsOn {
				if _, known := byID[dep]; !known {
					continue
				}
				if dd := depth(dep) + 1; dd > d {
					d = dd
				}
			}
		}
		delete(visiting, id)
		memo[id] = d
		return d
	}

	type entry struct {
		id string
		d  int
		i  int
	}
	entries := make([]entry, 0, len(steps))
	for i, s := range steps {
		entries = append(entries, entry{id: s.ID, d: depth(s.ID), i: i})
	}
	sort.SliceStable(entries, func(a, b int) bool {
		if entries[a].d != entries[b].d {
			return entries[a].d < entries[b].d
		}
		return entries[a].i < entries[b].i
	})
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.id)
	}
	return out
}

// opsLoopOutcomeTag mirrors headsUp.ts loopOutcomeTag: only loop_decision steps (kind 8) carry
// a tag. The cases are checked in the same order — an explicit `loop`/`decision` in the result
// outranks the status-derived fallback.
func opsLoopOutcomeTag(sr stepRunView) string {
	if sr.Kind != apiv1.StepKind_STEP_KIND_LOOP_DECISION {
		return ""
	}
	var parsed map[string]any
	if len(sr.Result) > 0 {
		if err := json.Unmarshal(sr.Result, &parsed); err != nil {
			return ""
		}
	}
	if parsed != nil {
		if v, ok := parsed["loop"]; ok && v != nil {
			if s, isStr := v.(string); isStr {
				if s == "re-ask" {
					return "re-ask reviewer"
				}
				if len(s) > 16 {
					s = s[:16]
				}
				return "loop → " + s
			}
			return "loop → " + stringify(parsed["loop"])
		}
		if v, ok := parsed["decision"]; ok && v != nil {
			return "decision: " + stringify(v)
		}
		switch sr.Status {
		case apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED:
			return "decision made"
		case apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING:
			return "evaluating…"
		case apiv1.StepRunStatus_STEP_RUN_STATUS_FAILED:
			return "max iterations reached"
		}
		return ""
	}
	switch sr.Status {
	case apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED:
		return "decision made"
	case apiv1.StepRunStatus_STEP_RUN_STATUS_FAILED:
		return "max iterations reached"
	}
	return ""
}

// stringify renders a JSON scalar the way the TS template literal would for the common
// string/number cases (enough for the outcome tag, never a panic).
func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		b, err := json.Marshal(t)
		if err != nil {
			return ""
		}
		return string(b)
	case bool:
		if t {
			return "true"
		}
		return "false"
	}
	return ""
}

// stepRunView is the minimum a bead rule needs from a step run, so the rules stay testable
// without a DB row.
type stepRunView struct {
	ID           string
	StepID       string
	Iteration    int
	SupersededBy string
	Status       apiv1.StepRunStatus
	Kind         apiv1.StepKind
	Result       []byte
}

// opsLatestByStep picks, per step id, the latest NON-superseded step run with the highest
// iteration — the rule buildHeadsUpTiles applies so a loop re-ask that superseded the prior
// row cannot shadow the new run's status. Ties on iteration fall back to the first-seen
// (input order) row, matching the stable sort in TS.
func opsLatestByStep(runs []stepRunView) map[string]stepRunView {
	sorted := make([]stepRunView, len(runs))
	copy(sorted, runs)
	sort.SliceStable(sorted, func(a, b int) bool {
		return sorted[a].Iteration > sorted[b].Iteration
	})
	out := make(map[string]stepRunView, len(sorted))
	for _, r := range sorted {
		if r.SupersededBy != "" {
			continue
		}
		if _, seen := out[r.StepID]; seen {
			continue
		}
		out[r.StepID] = r
	}
	return out
}

// opsExtractLastTextBlock mirrors headsUp.ts extractLastTextBlock: the newest `text` part whose
// payload carries a non-blank part.text, trimmed and capped. The GUI reads only the TAIL (the
// whole transcript per tile is what hung the UI); parts must therefore arrive newest-first.
func opsExtractLastTextBlock(payloads [][]byte, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 2000
	}
	for _, raw := range payloads {
		var pl struct {
			Part struct {
				Text string `json:"text"`
			} `json:"part"`
		}
		if err := json.Unmarshal(raw, &pl); err != nil {
			continue
		}
		text := strings.TrimSpace(pl.Part.Text)
		if text == "" {
			continue
		}
		if len(text) > maxChars {
			return text[:maxChars] + "…"
		}
		return text
	}
	return ""
}

// opsDispatchWaitReason mirrors headsUp.ts dispatchWaitReason: the per-worker concurrency gate's
// `_dispatch_wait` note on an upcoming step run, or "" when the wait is undiagnosed.
func opsDispatchWaitReason(result []byte) string {
	if len(result) == 0 {
		return ""
	}
	var r struct {
		DispatchWait string `json:"_dispatch_wait"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return ""
	}
	return r.DispatchWait
}
