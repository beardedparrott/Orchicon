package tui

// opsdeck_jump_exec_menu_test.go — the Ops Deck's cross-tab `enter` jump must not REPLACE the
// Execution screen with the Overview screen.
//
// THE BUG THIS PINS. `enter` on a LIVE lane calls the shell's JumpToRun SYNCHRONOUSLY from inside the
// Overview screen's Update. JumpToRun calls SwitchTo(TabExecution), so m.active changes while
// passToScreen is still holding the Overview model — and passToScreen stored its result under
// m.screens[m.active], which by then was the EXECUTION tab. The Overview model (sitting on its Ops
// Deck source) therefore became the Execution tab's screen: every Execution page painted the Ops
// Deck, and selecting any Execution source (Executions / Workflow Runs / Schedules / …) called
// SelectSource on a model that only knows Dashboard / Ops Deck / Telemetry / Cost / Usage, so every
// menu item was a silent no-op.
//
// The assertion is on the SCREEN IDENTITY, not just the tab, because the tab was always right; what
// was wrong was which model lived behind it.

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/client"
	"github.com/beardedparrott/orchicon/internal/tui/screens/execution"
	"github.com/beardedparrott/orchicon/internal/tui/screens/overview"
)

// opsDeckJumpSnapshot is one live lane, which is all the jump needs.
func opsDeckJumpSnapshot() *apiv1.OpsSnapshot {
	now := time.Now()
	return &apiv1.OpsSnapshot{
		GeneratedAt:      timestamppb.New(now),
		LookaheadSeconds: 21600,
		Vitals:           &apiv1.OpsVitals{LiveRuns: 1, ExecutingWorkers: 1},
		Lanes: []*apiv1.OpsLane{{
			Run: &apiv1.WorkflowRun{
				Id:        "run-1",
				Status:    apiv1.WorkflowRunStatus_WORKFLOW_RUN_STATUS_RUNNING,
				StartedAt: timestamppb.New(now.Add(-5 * time.Minute)),
			},
			WorkflowName: "Feature Delivery",
			ProjectId:    "proj-1",
			ProjectName:  "Orchicon",
		}},
	}
}

func TestOpsDeckJumpKeepsTheExecutionScreenAndItsMenu(t *testing.T) {
	m := newTestApp()
	m.setFocus(focusContent)

	ov := overview.New(&client.Clients{}, m.reg, "")
	ov.SetSize(m.contentWidth(), m.screenRows())
	ov.LoadOpsSnapshotForTest(opsDeckJumpSnapshot())
	m.RegisterScreen(TabOverview, ov)

	ex := execution.New(&client.Clients{}, m.reg, "")
	ex.SetSize(m.contentWidth(), m.screenRows())
	m.RegisterScreen(TabExecution, ex)

	// Land on the Ops Deck source, as /ops-deck does.
	m.SwitchTo(TabOverview)
	ov.SelectSource("ops-deck")
	if !ov.SelectItem("ops-deck", "lane:run-1") {
		t.Fatalf("could not select the lane row; rows=%v", ov.Base.SourceItems("ops-deck"))
	}
	if it, ok := ov.Base.ActiveItem(); !ok || it.ID == "" {
		t.Fatal("no lane under the cursor")
	}

	// Enter on the live lane: the synchronous cross-tab jump.
	nm, _ := m.dispatch(keyFor("enter"))
	m = nm
	if m.active != TabExecution {
		t.Fatalf("enter did not jump to Execution: active=%q", m.active)
	}
	if got := ex.ActiveSourceName(); got != "runs" {
		t.Fatalf("execution source after jump = %q, want runs", got)
	}

	// The Execution tab must still be the EXECUTION screen. If the Overview model was filed here,
	// this is false and the menu sweep below silently does nothing.
	if m.screens[TabExecution] != Screen(ex) {
		t.Fatalf("Execution tab holds %T, not the execution screen — passToScreen filed the Overview "+
			"model under the tab it switched to", m.screens[TabExecution])
	}

	// Every entry in the Execution dropdown must focus its own source on this screen.
	for _, e := range m.navEntries(TabExecution) {
		m.openTabMenu(TabExecution)
		tm := m.TabMenu()
		if tm == nil {
			t.Fatalf("%s: menu did not open", e.Cmd)
		}
		tm.Sel = -1
		for i, ent := range tm.Entries {
			if ent.Cmd == e.Cmd {
				tm.Sel = i
				break
			}
		}
		if tm.Sel < 0 {
			t.Fatalf("%s: not in the Execution menu (%+v)", e.Cmd, tm.Entries)
		}
		m.MenuSelect()
		if m.active != TabExecution {
			t.Fatalf("selecting %s switched tab to %q", e.Cmd, m.active)
		}
		if got := ex.ActiveSourceName(); got != e.Source {
			t.Fatalf("selecting %s focused %q, want %q", e.Cmd, got, e.Source)
		}
		if m.menuOpen != "" {
			t.Fatalf("selecting %s left the menu open (%q)", e.Cmd, m.menuOpen)
		}
	}

	// And returning to Overview must still find the Ops Deck model (the old tab keeps its own model).
	m.SwitchTo(TabOverview)
	if m.screens[TabOverview] != Screen(ov) {
		t.Fatalf("Overview tab lost its model after the jump: holds %T", m.screens[TabOverview])
	}
}
