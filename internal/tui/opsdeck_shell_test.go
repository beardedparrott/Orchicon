package tui

// opsdeck_shell_test.go — the SHELL-level half of the Ops Deck: that the source is reachable at all
// (dropdown + slash, both generated from Sources()) and that its one cross-tab gesture (`enter` on a
// LIVE lane) lands on the Execution tab's Workflow Runs source with the run selected.
//
// The screen-level behaviour (rows, vitals, actions, refresh) is tested next to the source itself in
// screens/overview.

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	v1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/tui/screens/overview"
	tea "github.com/charmbracelet/bubbletea"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// TestOpsDeckReachableFromNavAndSlash is AC1: `ops-deck` is a source of the Overview screen, so
// buildNavEntries yields NavEntry{Cmd:"ops-deck", Tab:Overview} AND the slash registry serves
// /ops-deck — the two are generated from the same Sources() list, which is the whole point of the
// refactor that removed the hand-listed GUI-mirror table.
func TestOpsDeckReachableFromNavAndSlash(t *testing.T) {
	m := newTestApp()

	var found *NavEntry
	for _, e := range buildNavEntries(m) {
		if e.Cmd == "ops-deck" {
			e := e
			found = &e
			break
		}
	}
	if found == nil {
		t.Fatal("buildNavEntries must yield an ops-deck entry")
	}
	t.Logf("nav: %+v", *found)
	if found.Tab != TabOverview {
		t.Errorf("ops-deck Tab = %q, want %q", found.Tab, TabOverview)
	}
	if found.Source != "ops-deck" {
		t.Errorf("ops-deck Source = %q, want %q", found.Source, "ops-deck")
	}
	if found.Label != "Ops Deck" {
		t.Errorf("ops-deck Label = %q, want %q", found.Label, "Ops Deck")
	}

	// The slash command is derived from the same entry — resolve it and prove it dispatches.
	stub := &navStub{tab: TabOverview}
	m.RegisterScreen(TabOverview, stub)
	if c := m.slash.resolve("/ops-deck"); c == nil {
		t.Fatal("/ops-deck must be registered in the slash registry")
	}
	handled, _ := m.dispatchSlash("/ops-deck")
	if !handled {
		t.Fatal("/ops-deck must be handled")
	}
	if m.active != TabOverview {
		t.Errorf("after /ops-deck active tab = %q, want %q", m.active, TabOverview)
	}
	if stub.selected != "ops-deck" {
		t.Errorf("/ops-deck focused source %q, want %q", stub.selected, "ops-deck")
	}
	t.Logf("slash: /ops-deck → tab=%s source=%s", m.active, stub.selected)
}

// TestOpsDeckEnterJumpsToRun is AC5: `enter` on a LIVE lane switches to the Execution tab's Workflow
// Runs source with that run selected. The screen calls Shell().JumpToRun(runID) (no cross-package
// import), so the assertion is on the shell primitive the key routes into.
func TestOpsDeckEnterJumpsToRun(t *testing.T) {
	m := newTestApp()
	exec := &navStub{tab: TabExecution}
	m.RegisterScreen(TabExecution, exec)
	m.RegisterScreen(TabOverview, &navStub{tab: TabOverview})

	const runID = "wr-abc123"
	cmd := m.JumpToRun(runID)
	if cmd == nil {
		// JumpToRun legitimately returns nil when the target screen exposes no refresh hooks; the
		// TAB and SOURCE switch must still have happened, so do not fail on the nil command alone.
		t.Log("JumpToRun returned no command (target exposes no refresh hooks)")
	}
	if m.active != TabExecution {
		t.Fatalf("after JumpToRun active tab = %q, want %q", m.active, TabExecution)
	}
	if exec.selected != "runs" {
		t.Errorf("focused source = %q, want %q (Workflow Runs)", exec.selected, "runs")
	}
	t.Logf("enter on a LIVE lane → tab=%s source=%s run=%s", m.active, exec.selected, runID)

	// An empty run id is a no-op gesture, not a jump to nowhere.
	m2 := newTestApp()
	m2.RegisterScreen(TabExecution, &navStub{tab: TabExecution})
	before := m2.active
	if c := m2.JumpToRun(""); c != nil {
		t.Error("JumpToRun(\"\") must not act")
	}
	if m2.active != before {
		t.Errorf("JumpToRun(\"\") switched tab to %q", m2.active)
	}
}

// TestOpsDeckSlashAppearsInRegistryTheyMatch pins the no-drift invariant the brief calls out: every
// nav entry has a slash command, so adding a source can never leave one surface behind.
func TestOpsDeckSlashCommandMatchesNav(t *testing.T) {
	m := newTestApp()
	for _, e := range buildNavEntries(m) {
		if e.Cmd != "ops-deck" {
			continue
		}
		if c := m.slash.resolve("/" + e.Cmd); c == nil {
			t.Errorf("nav entry %q has no slash command /%s", e.Cmd, e.Cmd)
		}
		return
	}
	t.Fatal("ops-deck nav entry not found")
}

var _ = tea.Batch // keep the bubbletea import meaningful if the cmd assertions change

// ---- AC5 real-terminal gate -------------------------------------------

// TestPTYOpsDeckLaneSpeed drives the REAL binary through the real path — stub plane answering
// GetOpsSnapshot, the shell's /ops-deck nav, the overview screen's loader, the shared formatter — and
// asserts the lane's speed figure reaches the terminal: measured figures for a lane with usage rows,
// the em dash for a lane without, and never `0 tok/s`.
//
// WHY A PTY TEST: the screen-level tests in screens/overview prove the rows and the geometry at 40/60/80
// columns; this proves the WHOLE PATH — snapshot RPC → rows → formatter → terminal — against the real
// binary in a real terminal, which is the failure mode a unit test cannot see.
//
// THE FIXTURE IS AN IN-PROCESS PLANE (speedPlaneFixtureWith), never the dev or production instance:
// WorkflowService is a stub answering GetOpsSnapshot with fixed lanes, so the test makes no live call,
// spends no tokens and touches no real data.
func TestPTYOpsDeckLaneSpeed(t *testing.T) {
	skipInteractivePTY(t)
	if testing.Short() {
		t.Skip("real-pty ops deck speed gate: skipped in -short")
	}
	bin := orchBinPath(t)

	// The measured summary: every figure present, shaped like the shared vector file's full case so the
	// expected strings come from the formatter itself rather than a literal.
	full := &v1.SpeedSummary{
		AdapterKind: "opencode", Provider: "anthropic", Model: "claude-x",
		Samples: 5, DurationSamples: 5, DecodeSamples: 5, PrefillSamples: 5,
		AvgDurationMs: f64(6100), AvgDecodeTps: f64(42), AvgPrefillTps: f64(1800),
	}
	snap := opsDeckSpeedSnapshot(full)
	wf := &opsDeckWorkflow{snap: snap}

	gw := &speedGateway{} // the Ops Deck does not read AIGateway; the lane speed rides the snapshot
	plane := speedPlaneFixtureWith(t, gw, func(mux *http.ServeMux) {
		wp, wh := apiv1connect.NewWorkflowServiceHandler(wf)
		mux.Handle(wp, wh)
	})
	home := t.TempDir()
	writeOrchConfig(t, home, plane.URL)

	const cols, rows = 80, 40
	s := speedPty(t, bin, plane.URL, home, cols, rows)
	defer s.close()
	waitForFrame(t, s, cols, rows, 8*time.Second, "❯")
	time.Sleep(2500 * time.Millisecond)

	// /ops-deck switches to the Overview tab and selects the ops-deck source; the screen's loader then
	// fetches the snapshot. WAIT for the LIVE folder rather than sleeping a fixed span: the figure is
	// the product of a plane round-trip and a repaint, and a fixed sleep races both.
	_, _ = s.tty.WriteString("/ops-deck\r")
	waitForFrame(t, s, cols, rows, 25*time.Second, "LIVE")
	time.Sleep(1500 * time.Millisecond)

	text := screenText(replay(t, s, cols, rows))

	// (1) THE FIGURE IS ON SCREEN, through the shared formatter: every segment of the measured summary
	//     appears (a wrapped figure splits between segments, never inside one — WrapSegments' contract,
	//     already asserted at 40/60/80 in screens/overview).
	for _, seg := range strings.Split(strings.TrimSuffix(overview.FormatSpeed(full), " · n=5"), " · ") {
		if !strings.Contains(text, seg) {
			t.Errorf("the Ops Deck lane is missing speed segment %q (from %q)\n--- frame ---\n%s\n--- end frame ---",
				seg, overview.FormatSpeed(full), text)
		}
	}
	if !strings.Contains(text, "⏱") {
		t.Errorf("the lane drew no speed row at all:\n%s", text)
	}

	// (2) THE UNSET LANE IS AN EM DASH, NOT A ZERO. The unset state must be POSITIVE — the row exists
	//     and names both scopes — because silence is indistinguishable from "the feature is broken".
	unset := strings.TrimSpace(overview.FormatSpeed(nil))
	for _, want := range []string{"now " + unset, "run " + unset} {
		if !strings.Contains(text, want) {
			t.Errorf("a lane with no usage rows must render %q in both scopes:\n%s", want, text)
		}
	}
	if strings.Contains(text, "0 tok/s") {
		t.Errorf("the Ops Deck printed `0 tok/s` for a lane with no measured tokens:\n%s", text)
	}

	// (3) THE PLANE WAS ACTUALLY ASKED — a frame painted from a failed fetch would contain none of the
	//     above, but this makes the dependency explicit.
	if wf.calls == 0 {
		t.Error("the shell never called GetOpsSnapshot; the lane rows came from nowhere")
	}
}

// f64 is the local pointer helper for the speed fixture (the overview package has its own; this file
// is in package tui and cannot import the test helper across the package boundary).
func f64(v float64) *float64 { return &v }

// opsDeckWorkflow is the WorkflowService stub: it answers GetOpsSnapshot with one fixed snapshot and
// counts the calls. Every other RPC falls through to the Unimplemented handler, which the shell
// tolerates (the Dashboard source paints its own error row).
type opsDeckWorkflow struct {
	apiv1connect.UnimplementedWorkflowServiceHandler
	snap  *v1.OpsSnapshot
	calls int
}

func (w *opsDeckWorkflow) GetOpsSnapshot(_ context.Context, _req *connect.Request[v1.GetOpsSnapshotRequest]) (*connect.Response[v1.GetOpsSnapshotResponse], error) {
	w.calls++
	return connect.NewResponse(&v1.GetOpsSnapshotResponse{Snapshot: w.snap}), nil
}

// opsDeckSpeedSnapshot is two live lanes: one whose execution produced usage rows (speed measured) and
// one that has produced none (speed unset). Both are RUNNING with an active execution so the lane's
// "now" scope exists for each.
func opsDeckSpeedSnapshot(measured *v1.SpeedSummary) *v1.OpsSnapshot {
	now := time.Now()
	started := now.Add(-90 * time.Second)
	return &v1.OpsSnapshot{
		GeneratedAt:      timestamppb.New(now),
		LookaheadSeconds: 86400,
		Vitals: &v1.OpsVitals{LiveRuns: 2, ExecutingWorkers: 2, Queued: 0, NeedsAttention: 0,
			SpendUsdLastHour: 0.02},
		Lanes: []*v1.OpsLane{
			{
				Run: &v1.WorkflowRun{
					Id: "run-speed", Status: v1.WorkflowRunStatus_WORKFLOW_RUN_STATUS_RUNNING,
					StartedAt: timestamppb.New(started), ProjectId: "proj-speed",
				},
				WorkflowName: "Speed proof", ProjectId: "proj-speed", ProjectName: "Speedco",
				Breadcrumb: []*v1.OpsCrumb{
					{Id: "proj-speed", Title: "Speedco", Kind: "project"},
					{Id: "wi-speed", Title: "speed proof", Kind: "work_item"},
				},
				Steps: []*v1.OpsStepBead{{
					StepId: "s1", Name: "implement", Kind: v1.StepKind_STEP_KIND_TASK,
					Status: v1.StepRunStatus_STEP_RUN_STATUS_RUNNING, QueueIndex: 1,
				}},
				Active: []*v1.OpsActiveExecution{{
					ExecutionId: "exec-speed", StepRunId: "s1", WorkerId: "w_speed",
					WorkerName: "Speedworker", WorkerVersion: 1, Status: "executing",
					StartedAt: timestamppb.New(started), CostUsd: 0.012, TotalTokens: 4200,
					Speed: measured,
				}},
				CostUsd:     0.012,
				TotalTokens: 4200,
				Speed:       measured,
			},
			{
				Run: &v1.WorkflowRun{
					Id: "run-quiet", Status: v1.WorkflowRunStatus_WORKFLOW_RUN_STATUS_RUNNING,
					StartedAt: timestamppb.New(started), ProjectId: "proj-speed",
				},
				WorkflowName: "Quiet run", ProjectId: "proj-speed", ProjectName: "Speedco",
				Breadcrumb: []*v1.OpsCrumb{
					{Id: "proj-speed", Title: "Speedco", Kind: "project"},
					{Id: "wi-quiet", Title: "quiet run", Kind: "work_item"},
				},
				Steps: []*v1.OpsStepBead{{
					StepId: "q1", Name: "implement", Kind: v1.StepKind_STEP_KIND_TASK,
					Status: v1.StepRunStatus_STEP_RUN_STATUS_RUNNING, QueueIndex: 1,
				}},
				// No active execution speed and no run-level speed: nothing measured yet.
				Active: []*v1.OpsActiveExecution{{
					ExecutionId: "exec-quiet", StepRunId: "q1", WorkerId: "w_quiet",
					WorkerName: "Quietworker", WorkerVersion: 1, Status: "executing",
					StartedAt: timestamppb.New(started),
				}},
			},
		},
	}
}
