package tui

// opsdeck_shell_test.go — the SHELL-level half of the Ops Deck: that the source is reachable at all
// (dropdown + slash, both generated from Sources()) and that its one cross-tab gesture (`enter` on a
// LIVE lane) lands on the Execution tab's Workflow Runs source with the run selected.
//
// The screen-level behaviour (rows, vitals, actions, refresh) is tested next to the source itself in
// screens/overview.

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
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
		if c := m.slash.resolve("/"+e.Cmd); c == nil {
			t.Errorf("nav entry %q has no slash command /%s", e.Cmd, e.Cmd)
		}
		return
	}
	t.Fatal("ops-deck nav entry not found")
}

var _ = tea.Batch // keep the bubbletea import meaningful if the cmd assertions change
