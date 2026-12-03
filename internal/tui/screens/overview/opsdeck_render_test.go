package overview

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

func TestSparkBraille(t *testing.T) {
	allZero := make([]int64, 12)
	cases := []struct {
		name   string
		series []int64
		want   string
	}{
		{"known 12 buckets", []int64{0, 1, 2, 3, 4, 5, 6, 7, 8, 4, 0, 8}, "⠀⣀⣀⣤⣤⣶⣶⣿⣿⣤⠀⣿"},
		{"empty", nil, ""},
		{"all zero", allZero, "⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀"},
		{"single", []int64{5}, "⣿"},
		{"two buckets", []int64{10, 0}, "⣿⠀"},
	}
	for _, tc := range cases {
		got := sparkBraille(tc.series)
		t.Logf("%s: sparkBraille(%v) = %q (want %q)", tc.name, tc.series, got, tc.want)
		if got != tc.want {
			t.Errorf("%s: sparkBraille(%v) = %q, want %q", tc.name, tc.series, got, tc.want)
		}
	}
}

// bead builds one step bead for the chain tests.
func bead(st apiv1.StepRunStatus) *apiv1.OpsStepBead {
	return &apiv1.OpsStepBead{Status: st}
}

func TestBeadChain(t *testing.T) {
	succeeded := apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED
	running := apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING
	pending := apiv1.StepRunStatus_STEP_RUN_STATUS_PENDING

	cases := []struct {
		name  string
		steps []*apiv1.OpsStepBead
		want  string
	}{
		{"done done running pending pending", []*apiv1.OpsStepBead{bead(succeeded), bead(succeeded), bead(running), bead(pending), bead(pending)}, "●━●━◉┄○┄○"},
		{"failed", []*apiv1.OpsStepBead{bead(succeeded), bead(apiv1.StepRunStatus_STEP_RUN_STATUS_FAILED)}, "●━✕"},
		{"approval pending", []*apiv1.OpsStepBead{bead(succeeded), bead(apiv1.StepRunStatus_STEP_RUN_STATUS_APPROVAL_PENDING), bead(pending)}, "●━◈┄○"},
		{"empty", nil, ""},
		{"single", []*apiv1.OpsStepBead{bead(running)}, "◉"},
	}
	for _, tc := range cases {
		got := beadChain(tc.steps)
		t.Logf("%s: beadChain = %q (want %q)", tc.name, got, tc.want)
		if got != tc.want {
			t.Errorf("%s: beadChain = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRelTime(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		at   time.Time
		want string
	}{
		{"now", now, "now"},
		{"past clamps to now", now.Add(-5 * time.Minute), "now"},
		{"+15m", now.Add(15 * time.Minute), "+15m"},
		{"+40s", now.Add(40 * time.Second), "now"},
		{"+2h", now.Add(2 * time.Hour), "+2h"},
		{"+3d", now.Add(72 * time.Hour), "+3d"},
	}
	for _, tc := range cases {
		got := relTime(tc.at, now)
		t.Logf("%s: relTime = %q (want %q)", tc.name, got, tc.want)
		if got != tc.want {
			t.Errorf("%s: relTime = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestElideCrumbs(t *testing.T) {
	cases := []struct {
		name   string
		titles []string
		budget int
		want   string
	}{
		{"fits", []string{"Orchicon", "Ops Deck", "TUI source"}, 60, "Orchicon › Ops Deck › TUI source"},
		{"exact fit", []string{"A", "B"}, 7, "A › B"},
		{"middle elided", []string{"Orchicon", "Ops Deck — tenant-wide live operations view", "TUI source"}, 30, "Orchicon › … › TUI source"},
		{"clipped when root-leaf still too wide", []string{"Orchicon", "Ops Deck", "TUI source"}, 20, "Orchicon › Ops Deck…"},
		{"zero budget", []string{"Q", "S"}, 0, ""},
		{"no crumb", nil, 40, ""},
	}
	for _, tc := range cases {
		got := elideTitles(tc.titles, tc.budget)
		t.Logf("%s: elideTitles(%v, %d) = %q", tc.name, tc.titles, tc.budget, got)
		if got != tc.want {
			t.Errorf("%s: elideTitles(%v, %d) = %q, want %q", tc.name, tc.titles, tc.budget, got, tc.want)
		}
		if tc.budget > 0 && fitWidth(got) > tc.budget {
			t.Errorf("%s: result %q is wider than budget %d", tc.name, got, tc.budget)
		}
	}
}

// TestElideCrumbsAlwaysFits is the invariant test at every budget from 0 to the full width: no budget
// may produce a line wider than itself (that is what makes AC7's "no line exceeds the width" true).
func TestElideCrumbsAlwaysFits(t *testing.T) {
	titles := []string{"Orchicon", "Ops Deck", "Ops Deck 3/5 — TUI: Ops Deck source on the Overview screen"}
	full := len([]rune("Orchicon › Ops Deck › Ops Deck 3/5 — TUI: Ops Deck source on the Overview screen"))
	for budget := 0; budget <= full+2; budget++ {
		got := elideTitles(titles, budget)
		if fitWidth(got) > budget {
			t.Fatalf("budget %d: %q is %d cells wide", budget, got, fitWidth(got))
		}
	}
	t.Logf("all budgets 0..%d keep the elision within budget", full+2)
}

func TestFullBreadcrumbKeepsEverySegment(t *testing.T) {
	crumbs := []*apiv1.OpsCrumb{
		{Id: "p1", Title: "Orchicon", Kind: "project"},
		{Id: "w1", Title: "Ops Deck", Kind: "workflow"},
		{Id: "i1", Title: "TUI source", Kind: "work_item"},
	}
	got := fullBreadcrumb(crumbs)
	want := "Orchicon › Ops Deck › TUI source"
	t.Logf("fullBreadcrumb = %q", got)
	if got != want {
		t.Errorf("fullBreadcrumb = %q, want %q", got, want)
	}
}

func TestSortIncomingAsc(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	rows := []*apiv1.OpsIncoming{
		{Kind: "scheduled", At: timestamppb.New(now.Add(2 * time.Hour))},
		{Kind: "queued", At: timestamppb.New(now.Add(15 * time.Minute))},
		{Kind: "queued", At: timestamppb.New(now.Add(40 * time.Second))},
	}
	rows = sortIncomingAsc(rows, now) // returns a sorted COPY, so the result must be taken
	got := []time.Duration{incomingAt(rows[0]).Sub(now), incomingAt(rows[1]).Sub(now), incomingAt(rows[2]).Sub(now)}
	t.Logf("sorted incoming offsets: %v", got)
	if got[0] > got[1] || got[1] > got[2] {
		t.Errorf("incoming not soonest-first: %v", got)
	}
}

func TestElapsed(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		at   *timestamppb.Timestamp
		want string
	}{
		{"nil", nil, ""},
		{"30s", timestamppb.New(now.Add(-30 * time.Second)), "30s"},
		{"4m", timestamppb.New(now.Add(-4 * time.Minute)), "4m"},
		{"1h12m", timestamppb.New(now.Add(-72 * time.Minute)), "1h12m"},
		{"3d", timestamppb.New(now.Add(-75 * time.Hour)), "3d"},
	}
	for _, tc := range cases {
		got := elapsed(tc.at, now)
		t.Logf("%s: elapsed = %q (want %q)", tc.name, got, tc.want)
		if got != tc.want {
			t.Errorf("%s: elapsed = %q, want %q", tc.name, got, tc.want)
		}
	}
}
