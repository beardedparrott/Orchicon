package overview

// opsdeck_render.go — the PURE half of the Ops Deck source: every function here is a table-testable
// transformation of a value into text. No model, no RPC, no clock read (`now` is always a parameter),
// so the layout rules (elision, bead chains, relative times, the braille sparkline) are asserted
// directly instead of through a rendered terminal.

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// sparkLevels are the braille cells for 0..4 filled rows — a column height ramp drawn in one rune per
// bucket, so a 12-bucket series is 12 cells wide whatever the numbers are.
var sparkLevels = []rune{'⠀', '⣀', '⣤', '⣶', '⣿'}

// sparkBraille renders a token series as a braille sparkline, one cell per bucket, oldest first.
// An all-zero (or empty) series is blank cells rather than a missing line: the axis is the window, not
// the data, so 12 buckets always occupy 12 cells and the header never jitters as traffic idles.
func sparkBraille(series []int64) string {
	if len(series) == 0 {
		return ""
	}
	var max int64
	for _, v := range series {
		if v > max {
			max = v
		}
	}
	var b strings.Builder
	b.Grow(len(series) * 3) // braille runes are 3 bytes
	for _, v := range series {
		if v <= 0 || max <= 0 {
			b.WriteRune(sparkLevels[0])
			continue
		}
		lvl := int(math.Ceil(float64(v) * 4 / float64(max)))
		if lvl < 1 {
			lvl = 1
		}
		if lvl > 4 {
			lvl = 4
		}
		b.WriteRune(sparkLevels[lvl])
	}
	return b.String()
}

// beadGlyph is the step-status glyph: the single glyph source for both the bead chain and the detail
// step list, so the two can never disagree about what a step looks like.
func beadGlyph(st apiv1.StepRunStatus) rune {
	switch st {
	case apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED,
		apiv1.StepRunStatus_STEP_RUN_STATUS_SKIPPED:
		return '●'
	case apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING:
		return '◉'
	case apiv1.StepRunStatus_STEP_RUN_STATUS_FAILED,
		apiv1.StepRunStatus_STEP_RUN_STATUS_BLOCKED:
		return '✕'
	case apiv1.StepRunStatus_STEP_RUN_STATUS_APPROVAL_PENDING:
		return '◈'
	default:
		return '○'
	}
}

// beadDone reports whether a bead joins LEFT with the heavy rule (its work is behind us).
func beadDone(st apiv1.StepRunStatus) bool {
	return st == apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED ||
		st == apiv1.StepRunStatus_STEP_RUN_STATUS_SKIPPED
}

// beadChain draws the lane's progress as `●━●━◉┄○┄○`: the join AFTER a bead is heavy while the
// workflow is still travelling forward through done steps, and light once it has passed the running
// bead. That makes the running bead read as the boundary — everything left of it is history.
func beadChain(steps []*apiv1.OpsStepBead) string {
	if len(steps) == 0 {
		return ""
	}
	var b strings.Builder
	for i, s := range steps {
		b.WriteRune(beadGlyph(s.GetStatus()))
		if i == len(steps)-1 {
			break
		}
		// Heavy join after a DONE bead; light once we are at/past the frontier.
		if beadDone(s.GetStatus()) {
			b.WriteRune('━')
		} else {
			b.WriteRune('┄')
		}
	}
	return b.String()
}

// relTime renders an instant relative to now: `now` for anything in the past or within the minute,
// `+15m`, `+2h`, `+3d`. INCOMING rows are always future-or-now, so the sign is always `+`.
func relTime(t time.Time, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := t.Sub(now)
	if d <= time.Minute {
		return "now"
	}
	switch {
	case d < time.Hour:
		return fmt.Sprintf("+%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("+%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("+%dd", int(d.Hours()/24))
	}
}

// incomingGlyph names the queue kind: waiting for a slot, scheduled for a clock time, or a recurrence.
func incomingGlyph(kind string) rune {
	switch kind {
	case "queued":
		return '⏳'
	case "scheduled":
		return '◷'
	case "recurring":
		return '↻'
	default:
		return '·'
	}
}

// attentionGlyph names the attention kind, matching the row's leading marker.
func attentionGlyph(kind string) rune {
	switch kind {
	case "step_approval", "tool_approval":
		return '⚠'
	case "blocked_run", "unhealthy_execution":
		return '⛔'
	default: // stalled_execution, unknown
		return '◌'
	}
}

// attentionLabel is the word after the glyph (`⚠ approval · …`).
func attentionLabel(kind string) string {
	switch kind {
	case "step_approval":
		return "approval"
	case "tool_approval":
		return "tool approval"
	case "blocked_run":
		return "blocked"
	case "unhealthy_execution":
		return "unhealthy"
	case "stalled_execution":
		return "stalled"
	default:
		if kind == "" {
			return "attention"
		}
		return kind
	}
}

// crumbTitles flattens a breadcrumb to its titles (root → leaf).
func crumbTitles(crumbs []*apiv1.OpsCrumb) []string {
	out := make([]string, 0, len(crumbs))
	for _, c := range crumbs {
		if t := c.GetTitle(); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// fullBreadcrumb is the detail pane's form: every segment, no elision — the operator asked to see it.
func fullBreadcrumb(crumbs []*apiv1.OpsCrumb) string {
	return strings.Join(crumbTitles(crumbs), " › ")
}

// elideCrumbs joins a breadcrumb within `budget` cells, dropping MIDDLE segments for `…` (the leaf and
// the root are what identify the row; the ancestors in between are what you can live without). When
// even `A › … › Z` does not fit, the leaf itself is truncated with a trailing `…`.
//
// The invariant every branch keeps: the result is never wider than budget (budget < 1 → "").
func elideCrumbs(crumbs []*apiv1.OpsCrumb, budget int) string {
	titles := crumbTitles(crumbs)
	return elideTitles(titles, budget)
}

// elideTitles is elideCrumbs over plain strings (tests and callers that have no proto).
func elideTitles(titles []string, budget int) string {
	const sep = " › "
	if budget <= 0 || len(titles) == 0 {
		return ""
	}
	full := strings.Join(titles, sep)
	if fitWidth(full) <= budget {
		return full
	}
	if len(titles) >= 2 {
		// Keep the root and the leaf, collapse everything between — the two segments that identify
		// the row. This is the shape that reads as "elided", not "broken".
		joined := titles[0] + sep + "…" + sep + titles[len(titles)-1]
		if fitWidth(joined) <= budget {
			return joined
		}
	}
	// Even root › … › leaf does not fit: clip the whole breadcrumb, still marked with an `…`.
	return truncEllipsis(full, budget)
}

// truncEllipsis clips s to `budget` cells, marking the cut with `…` (never a silent clip, and never a
// bare `…` where nothing of the original survives).
func truncEllipsis(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if fitWidth(s) <= budget {
		return s
	}
	if budget == 1 {
		return "…"
	}
	r := []rune(s)
	if len(r) <= budget-1 {
		return s
	}
	// Trim a space that would otherwise sit under the ellipsis: "Ops Deck …" reads like a typo.
	cut := strings.TrimRight(string(r[:budget-1]), " ")
	return cut + "…"
}

// fitWidth is the cell width of a plain (unstyled) string. The ops-deck rows are built from plain
// text and styled AFTER the budget is applied, so rune count is the cell count here.
func fitWidth(s string) int { return len([]rune(s)) }

// fmtCost / fmtTokens already live in screen.go (Cost Explorer) — the vitals header reuses them so the
// Ops Deck and the cost panes can never format the same number two different ways.

// elapsed renders a run's age as `4m`, `1h12m`, `3d` (empty when started_at is unset).
func elapsed(started *timestamppb.Timestamp, now time.Time) string {
	if started == nil || !started.IsValid() {
		return ""
	}
	d := now.Sub(started.AsTime())
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// statusWord lowercases a run-status enum into prose ("running", "paused").
func statusWord(st apiv1.WorkflowRunStatus) string {
	s := strings.TrimPrefix(st.String(), "WORKFLOW_RUN_STATUS_")
	return strings.ToLower(s)
}

// stepStatusWord lowercases a step-status enum into prose ("running", "approval pending").
func stepStatusWord(st apiv1.StepRunStatus) string {
	s := strings.TrimPrefix(st.String(), "STEP_RUN_STATUS_")
	s = strings.ReplaceAll(s, "_", " ")
	return strings.ToLower(s)
}

// sortIncomingAsc is the defensive re-sort of INCOMING rows: the server already emits soonest-first,
// but the row order drives the detail pane's index and the tests' "soonest first" claim, so order is
// asserted here rather than trusted.
func sortIncomingAsc(rows []*apiv1.OpsIncoming, now time.Time) []*apiv1.OpsIncoming {
	out := make([]*apiv1.OpsIncoming, len(rows))
	copy(out, rows)
	sort.SliceStable(out, func(i, j int) bool {
		return incomingAt(out[i]).Before(incomingAt(out[j]))
	})
	return out
}

// incomingAt is an incoming row's instant (zero for a nil/unset timestamp, which sorts first — an
// undated queued item is the most overdue thing on the board).
func incomingAt(r *apiv1.OpsIncoming) time.Time {
	if r == nil || r.GetAt() == nil || !r.GetAt().IsValid() {
		return time.Time{}
	}
	return r.GetAt().AsTime()
}
