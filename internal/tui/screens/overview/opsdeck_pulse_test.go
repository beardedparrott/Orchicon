package overview

// opsdeck_pulse_test.go — criterion 8 of feature D4: the TUI's LIVE "doing now".
//
// The deck's activity tail used to be only as fresh as the last snapshot (≤5s, and only the last DURABLE
// text block). The pulse stream fixes that — but a live feed on a 5s refetch cadence would be pointless,
// and a feed that refetched on every batch would be the per-poke RPC storm the workflow-event coalescer
// exists to prevent. So the thing to prove is precisely the negative: AN ARRIVING PULSE MUST NOT CAUSE A
// SNAPSHOT RPC. The row repaints from state the deck already holds.
//
// A terminal pulse is the one exception, and it gets exactly one refetch (the lane is about to change
// shape), coalesced through the same gate as the workflow-event pokes.

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/subs"
)

// pulseBatch is the shape the server sends: one response, the executions that changed this window.
func pulseBatch(ps ...*apiv1.OpsPulse) *apiv1.StreamOpsPulseResponse {
	return &apiv1.StreamOpsPulseResponse{Pulses: ps}
}

// laneTail is the activity text the deck renders for a lane right now — read from the ROWS, which is what
// the operator actually sees (not from the map the feed wrote).
func laneTail(t *testing.T, m *Model, runID string) string {
	t.Helper()
	for _, it := range m.Base.SourceItems(srcOpsDeck) {
		if it.ID == lanePrefix+runID+"#2" {
			return it.Title
		}
	}
	t.Fatalf("no second row for lane %q; rows = %v", runID, rows(m))
	return ""
}

// AC8 (a) — an ops-pulse message updates the LIVE row's activity tail WITHOUT a GetOpsSnapshot call.
func TestOpsPulseUpdatesLaneTailWithoutRefetch(t *testing.T) {
	m, rec := opsModel(t, fakeSnapshot(), 200)
	m.reg = subs.NewRegistry()
	// A non-blocking waiter: the real one blocks on the registry channel and drive() runs commands
	// synchronously, so it would park the test forever. What is under test is the DATA path, not the
	// channel's patience.
	m.ops.pokeFn = func(string) tea.Cmd { return func() tea.Msg { return nil } }

	if cmd := m.Init(); cmd == nil {
		t.Fatal("Init should arm the stream waiters")
	}

	// Baseline: the snapshot's own last_activity is on screen.
	if tail := laneTail(t, m, "run-1"); !contains(tail, "editing internal/tui/screens/overview/opsdeck.go") {
		t.Fatalf("before any pulse the tail must be the snapshot's last_activity, got %q", tail)
	}
	before := len(rec.snapReqs)

	// A pulse batch for that lane's active execution, as the stream callback would deliver it — the
	// callback runs on the STREAM goroutine and can only touch state, so it is called directly here.
	m.ingestOpsPulse(pulseBatch(&apiv1.OpsPulse{
		ExecutionId:   "exec-1",
		WorkflowRunId: "run-1",
		ProjectId:     "proj-1",
		Status:        "running",
		Activity:      "running go test ./internal/tui/... — 2143 tests",
		ToolName:      "bash",
		At:            timestamppb.New(fixedNow),
	}))

	// The poke is what repaints; NO Cmd in the batch may be a fetch.
	mm, cmd := m.Update(subs.EventPokeMsg{Name: "ops-pulse"})
	m = mm.(*Model)
	if cmd != nil {
		m = drive(t, m, cmd)
	}

	if got := len(rec.snapReqs) - before; got != 0 {
		t.Fatalf("a pulse must repaint from held state: want 0 GetOpsSnapshot calls, got %d", got)
	}
	tail := laneTail(t, m, "run-1")
	if !contains(tail, "running go test ./internal/tui/...") {
		t.Fatalf("the LIVE row's activity tail must show the pulse, got %q", tail)
	}
	if contains(tail, "editing internal/tui/screens/overview/opsdeck.go") {
		t.Fatalf("the stale snapshot activity is still on screen: %q", tail)
	}
	t.Logf("AC8 no-refetch: %d GetOpsSnapshot calls after a pulse; tail = %q", len(rec.snapReqs)-before, tail)
}

// AC8 (b) — a TERMINAL pulse triggers exactly one refetch, and the lane falls back to the snapshot text
// (the execution is no longer live, so its pulse is dropped).
func TestOpsPulseTerminalTriggersExactlyOneRefetch(t *testing.T) {
	m, rec := opsModel(t, fakeSnapshot(), 200)
	m.reg = subs.NewRegistry()
	m.ops.pokeFn = func(string) tea.Cmd { return func() tea.Msg { return nil } }
	if cmd := m.Init(); cmd == nil {
		t.Fatal("Init should arm the stream waiters")
	}

	m.ingestOpsPulse(pulseBatch(&apiv1.OpsPulse{
		ExecutionId: "exec-1", WorkflowRunId: "run-1", Status: "running",
		Activity: "about to finish", At: timestamppb.New(fixedNow),
	}))
	mm, cmd := m.Update(subs.EventPokeMsg{Name: "ops-pulse"})
	m = mm.(*Model)
	if cmd != nil {
		m = drive(t, m, cmd)
	}

	before := len(rec.snapReqs)
	m.ingestOpsPulse(pulseBatch(&apiv1.OpsPulse{
		ExecutionId: "exec-1", WorkflowRunId: "run-1", Status: "succeeded",
		Activity: "shipped", Terminal: true, At: timestamppb.New(fixedNow),
	}))

	mm, cmd = m.Update(subs.EventPokeMsg{Name: "ops-pulse"})
	m = mm.(*Model)
	if cmd == nil {
		t.Fatal("a terminal pulse must schedule a refetch")
	}
	m = drive(t, m, cmd)

	if got := len(rec.snapReqs) - before; got != 1 {
		t.Fatalf("a terminal pulse must cost EXACTLY ONE refetch, got %d", got)
	}
	// The finished execution is out of the live map, so the tail is the snapshot's again — never the
	// last pulse it sent, which would leave a dead execution "doing" something forever.
	if p := m.pulseFor("exec-1"); p != nil {
		t.Fatalf("a terminal execution must leave the pulse map, still holds %+v", p)
	}
	if tail := laneTail(t, m, "run-1"); !contains(tail, "editing internal/tui/screens/overview/opsdeck.go") {
		t.Fatalf("after a terminal pulse the tail must fall back to the snapshot, got %q", tail)
	}

	// A BATCH carrying several terminal pulses is ONE window and must cost ONE refetch — the server
	// sends them together, and a wave of run completions is exactly when the plane is busiest.
	before = len(rec.snapReqs)
	m.ingestOpsPulse(pulseBatch(
		&apiv1.OpsPulse{ExecutionId: "exec-1", Terminal: true},
		&apiv1.OpsPulse{ExecutionId: "exec-2", Terminal: true},
		&apiv1.OpsPulse{ExecutionId: "exec-3", Terminal: true},
		&apiv1.OpsPulse{ExecutionId: "exec-4", Terminal: true},
		&apiv1.OpsPulse{ExecutionId: "exec-5", Terminal: true},
	))
	mm, cmd = m.Update(subs.EventPokeMsg{Name: "ops-pulse"})
	m = mm.(*Model)
	if cmd != nil {
		m = drive(t, m, cmd)
	}
	// The 5s fallback tick is NOT armed in this test, so nothing else can refetch; a batch of 5 terminal
	// pulses must not become 5 RPCs.
	if got := len(rec.snapReqs) - before; got != 1 {
		t.Fatalf("a 5-terminal-pulse batch cost %d refetches, want exactly 1", got)
	}
	t.Logf("AC8 terminal: %d refetches for a 5-terminal batch", len(rec.snapReqs)-before)
}

// AC8 (c) — the pulse map is bounded by what the server sends and drops terminal entries; a pulse for an
// execution no lane is showing must not corrupt or evict the others.
func TestOpsPulseMapKeepsOtherLanes(t *testing.T) {
	m, _ := opsModel(t, fakeSnapshot(), 200)
	m.ingestOpsPulse(pulseBatch(
		&apiv1.OpsPulse{ExecutionId: "exec-1", Activity: "lane one work"},
		&apiv1.OpsPulse{ExecutionId: "exec-other", Activity: "an execution no lane shows"},
	))
	if p := m.pulseFor("exec-1"); p == nil || p.GetActivity() != "lane one work" {
		t.Fatalf("exec-1 pulse = %+v", p)
	}
	if p := m.pulseFor("exec-other"); p == nil {
		t.Fatal("a pulse for an unrendered execution is still tracked (a lane may appear for it)")
	}
	if got := m.pulseLaneActivity(m.ops.snap.GetLanes()[0]); got != "lane one work" {
		t.Fatalf("lane activity = %q, want the pulse's", got)
	}
}

// AC8 (d) — Close() releases the pulse subscription, and EnsureSubscriptions is idempotent about it.
func TestOpsPulseSubscriptionLifecycle(t *testing.T) {
	m := New(nil, subs.NewRegistry(), "tenant-1")
	m.SetSize(160, 40)
	m.EnsureSubscriptions()
	if m.ops.pulseSub == nil {
		t.Fatal("EnsureSubscriptions must open the ops-pulse stream")
	}
	first := m.ops.pulseSub
	m.EnsureSubscriptions()
	if m.ops.pulseSub != first {
		t.Fatal("EnsureSubscriptions must be idempotent — a second call must not open a second stream")
	}

	m.Close()
	if m.ops.pulseSub != nil {
		t.Error("Close() must release the ops-pulse subscription")
	}
	if m.wfSub != nil || m.sub != nil {
		t.Error("Close() must still release the other two handles")
	}
	// And it can be re-armed after a tab switch (the shell calls EnsureSubscriptions on every switch).
	m.EnsureSubscriptions()
	if m.ops.pulseSub == nil {
		t.Fatal("EnsureSubscriptions after Close must re-open the stream")
	}
	if m.ops.pulseSub == first {
		t.Fatal("the re-opened stream must be a NEW subscription, not the closed one")
	}
}

// The status line reports the pulse stream, so a dead feed is visible rather than a silently frozen tail.
func TestOpsPulseStatusIsReported(t *testing.T) {
	m := New(nil, subs.NewRegistry(), "tenant-1")
	m.SetSize(160, 40)
	_, cmd := m.Update(subs.StatusMsg{Name: "ops-pulse", Status: "reconnecting"})
	if cmd == nil {
		t.Fatal("a status message must re-arm the status waiter")
	}
	var got string
	for _, st := range m.Base.ReportStatus() {
		if st.Name == "ops-pulse" {
			got = st.Status
		}
	}
	if got != "reconnecting" {
		t.Fatalf("ops-pulse status = %q, want reconnecting (the deck's live tail would be frozen)", got)
	}
}

// contains is a readable wrapper so the assertions above read as prose.
func contains(s, sub string) bool { return strings.Contains(s, sub) }

// ---- Speed on the pulse (child 3, AC6) --------------------------------

// laneSpeedText returns every speed row a lane is painting right now, joined — the operator's view,
// read from the ROWS rather than from the held snapshot.
func laneSpeedText(t *testing.T, m *Model, runID string) string {
	t.Helper()
	_, joined := speedRowsOf(t, m, runID)
	return joined
}

// TestOpsPulseSpeedUnsetThenSnapshotRefreshed is AC6's TUI half: a lane with NO tokens yet shows the
// em dash, a pulse repaints the activity tail WITHOUT touching the figure, and the figure only changes
// on a snapshot refetch — the cadence D9 fixed, because speed is an average over usage rows and a
// pulse carries activity text, not tokens.
func TestOpsPulseSpeedUnsetThenSnapshotRefreshed(t *testing.T) {
	// A lane whose execution has produced no usage rows at all: cost and tokens are zero AND speed is
	// unset. That is the state a freshly started worker is in for its first few seconds.
	unset := fakeSnapshot()
	unset.Lanes[0].Active[0].Speed = nil
	unset.Lanes[0].Speed = nil

	m, rec := opsModel(t, unset, 200)
	m.reg = subs.NewRegistry()
	m.ops.pokeFn = func(string) tea.Cmd { return func() tea.Msg { return nil } }
	if cmd := m.Init(); cmd == nil {
		t.Fatal("Init should arm the stream waiters")
	}

	// (1) NO TOKENS YET ⇒ the em dash, in BOTH scopes, and never a zero.
	before := laneSpeedText(t, m, "run-1")
	if !strings.Contains(before, "now "+FormatSpeed(nil)) {
		t.Fatalf("a lane with no usage rows must show the unset figure for this execution, got %q", before)
	}
	if !strings.Contains(before, "run "+FormatSpeed(nil)) {
		t.Fatalf("a lane with no usage rows must show the unset figure for the run, got %q", before)
	}
	if strings.Contains(before, "0 tok/s") || strings.Contains(before, "0ms") {
		t.Fatalf("an unmeasured lane printed a zero: %q", before)
	}
	t.Logf("AC6 unset: %q", before)

	// (2) A PULSE repaints the tail and leaves the FIGURE ALONE, and costs no snapshot RPC. A pulse
	//     carries activity text; turning it into a speed change would need a usage read per pulse.
	m.ingestOpsPulse(pulseBatch(&apiv1.OpsPulse{
		ExecutionId: "exec-1", WorkflowRunId: "run-1", Status: "running",
		Activity: "still writing the lane rows", At: timestamppb.New(fixedNow),
	}))
	mm, cmd := m.Update(subs.EventPokeMsg{Name: "ops-pulse"})
	m = mm.(*Model)
	if cmd != nil {
		m = drive(t, m, cmd)
	}
	if got := len(rec.snapReqs) - 1; got != 0 {
		t.Fatalf("a non-terminal pulse must cost no snapshot refetch, got %d", got)
	}
	if tail := laneTail(t, m, "run-1"); !contains(tail, "still writing the lane rows") {
		t.Errorf("the pulse should have repainted the activity tail, got %q", tail)
	}
	if after := laneSpeedText(t, m, "run-1"); after != before {
		t.Errorf("a pulse changed the speed figure %q → %q; speed refreshes on the SNAPSHOT, not the pulse",
			before, after)
	}

	// (3) The figure changes when the snapshot does. Serve the same deck with a measured summary and
	//     re-fetch through the real loader — this is the 5s refetch a terminal/completion pulse causes.
	measured := fakeSnapshot()
	measured.Lanes[0].Active[0].Speed = speedFixture()
	measured.Lanes[0].Speed = speedFixture()
	bindRecorder(m, measured)
	m = drive(t, m, m.Base.Refresh(srcOpsDeck))

	after := laneSpeedText(t, m, "run-1")
	for _, want := range FormatSpeedSegments(speedFixture()) {
		if !strings.Contains(after, want) {
			t.Errorf("after a refetch the figure is still %q; missing %q", after, want)
		}
	}
	if after == before {
		t.Fatalf("the speed figure did not change across a snapshot refetch: %q", after)
	}
	if strings.Contains(after, "speed "+FormatSpeed(nil)+" · run") && !strings.Contains(after, "run "+FormatSpeed(speedFixture())) {
		t.Errorf("the run scope was left unset after a refetch: %q", after)
	}
	t.Logf("AC6 refreshed: %q", after)
}
