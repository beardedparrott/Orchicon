package overview

// opsdeck_test.go — the Ops Deck source's own tests (the shell-level nav/jump tests live in
// internal/tui/opsdeck_shell_test.go). Every plane call goes through the ops thunks, so these drive the
// whole source — fetch, rows, keys, actions — with no server and no stream.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
	"github.com/beardedparrott/orchicon/internal/tui/screens/screenkit"
	"github.com/beardedparrott/orchicon/internal/tui/subs"
)

// fixedNow is the instant every ops test renders against.
var fixedNow = time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)

// opsRecorder records every RPC the deck issues, so an action test asserts the CALL, not the voice.
type opsRecorder struct {
	snapReqs []*apiv1.GetOpsSnapshotRequest

	approvals []approveCall
	pauses    []string
	resumes   []string
	messages  []messageCall
	releases  []string
}

type approveCall struct {
	stepRunID string
	approved  bool
	reason    string
}

type messageCall struct {
	execID  string
	message string
}

// bindRecorder points every thunk at the recorder and returns the fake snapshot.
func bindRecorder(m *Model, snap *apiv1.OpsSnapshot) *opsRecorder {
	r := &opsRecorder{}
	m.ops.now = func() time.Time { return fixedNow }
	m.ops.rpcSnapshot = func(_ context.Context, req *apiv1.GetOpsSnapshotRequest) (*apiv1.OpsSnapshot, error) {
		r.snapReqs = append(r.snapReqs, req)
		return snap, nil
	}
	m.ops.rpcApprove = func(_ context.Context, stepRunID string, approved bool, reason string) error {
		r.approvals = append(r.approvals, approveCall{stepRunID, approved, reason})
		return nil
	}
	m.ops.rpcPause = func(_ context.Context, runID string) error {
		r.pauses = append(r.pauses, runID)
		return nil
	}
	m.ops.rpcResume = func(_ context.Context, runID string) error {
		r.resumes = append(r.resumes, runID)
		return nil
	}
	m.ops.rpcMessage = func(_ context.Context, execID, msg string) error {
		r.messages = append(r.messages, messageCall{execID, msg})
		return nil
	}
	m.ops.rpcRelease = func(_ context.Context, projectID string) error {
		r.releases = append(r.releases, projectID)
		return nil
	}
	m.ops.rpcProjects = func(context.Context) ([]opsProject, error) { return nil, nil }
	// The fallback tick is a real tea.Tick in production; a synchronous drive() would sleep through it,
	// so tests arm nothing and drive opsTickMsg directly when they mean to exercise it.
	m.ops.tickFn = func(int) tea.Cmd { return nil }
	return r
}

// crumb builds a breadcrumb chain: "id|title|kind,id|title|kind,…".
func crumb(spec string) []*apiv1.OpsCrumb {
	var out []*apiv1.OpsCrumb
	for _, part := range strings.Split(spec, ",") {
		f := strings.Split(part, "|")
		c := &apiv1.OpsCrumb{Id: f[0], Title: f[1]}
		if len(f) > 2 {
			c.Kind = f[2]
		}
		out = append(out, c)
	}
	return out
}

// fakeSnapshot is the board every ops test renders: one live lane mid-DAG, one approval, and one queued
// plus one scheduled item deliberately OUT of time order (so soonest-first sorting is observable).
func fakeSnapshot() *apiv1.OpsSnapshot {
	return &apiv1.OpsSnapshot{
		GeneratedAt:      timestamppb.New(fixedNow),
		LookaheadSeconds: 21600,
		Vitals: &apiv1.OpsVitals{
			LiveRuns: 1, ExecutingWorkers: 2, Queued: 2, NeedsAttention: 1,
			SpendUsdLastHour: 3.12, TokensLastHour: 48000,
			TokensPerBucket: []int64{0, 100, 500, 900, 1300, 1700, 2100, 2500, 2100, 1700, 900, 400},
		},
		Lanes: []*apiv1.OpsLane{{
			Run: &apiv1.WorkflowRun{
				Id:        "run-1",
				Status:    apiv1.WorkflowRunStatus_WORKFLOW_RUN_STATUS_RUNNING,
				StartedAt: timestamppb.New(fixedNow.Add(-12*time.Minute - 30*time.Second)),
			},
			WorkflowName: "Feature Delivery",
			ProjectId:    "proj-1",
			ProjectName:  "Orchicon",
			Breadcrumb: crumb("wi-1|Orchicon|project,wi-2|Ops Deck: TUI source|work_item," +
				"wi-3|Render the deck|subtask"),
			Steps: []*apiv1.OpsStepBead{
				{StepId: "s1", Name: "plan", Status: apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED, QueueIndex: 0},
				{StepId: "s2", Name: "implement", Status: apiv1.StepRunStatus_STEP_RUN_STATUS_SUCCEEDED, QueueIndex: 1},
				{StepId: "s3", Name: "review", Status: apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING, QueueIndex: 2},
				{StepId: "s4", Name: "qa", Status: apiv1.StepRunStatus_STEP_RUN_STATUS_PENDING, QueueIndex: 3},
				{StepId: "s5", Name: "merge", Status: apiv1.StepRunStatus_STEP_RUN_STATUS_PENDING, QueueIndex: 4},
			},
			Active: []*apiv1.OpsActiveExecution{{
				ExecutionId: "exec-1", StepRunId: "sr-3", WorkerId: "w-1", WorkerName: "engineer",
				WorkerVersion: 7, Status: "running", StartedAt: timestamppb.New(fixedNow.Add(-4 * time.Minute)),
				LastActivity: "editing internal/tui/screens/overview/opsdeck.go",
			}},
			CostUsd: 1.23, TotalTokens: 45600,
		}},
		Attention: []*apiv1.OpsAttention{{
			Kind: "step_approval", Severity: 2, ProjectId: "proj-1", WorkflowRunId: "run-1",
			StepRunId: "sr-4", Detail: "review passed",
			CreatedAt:  timestamppb.New(fixedNow.Add(-2 * time.Minute)),
			Breadcrumb: crumb("wi-1|Orchicon|project,wi-2|Ops Deck: TUI source|work_item"),
		}},
		Incoming: []*apiv1.OpsIncoming{
			{
				Kind: "scheduled", WorkItemId: "wi-9", ProjectId: "proj-1", WorkflowId: "wf-1",
				WorkflowName: "Feature Delivery", At: timestamppb.New(fixedNow.Add(2 * time.Hour)),
				Breadcrumb: crumb("wi-1|Orchicon|project,wi-9|Nightly audit|work_item"),
			},
			{
				Kind: "queued", WorkItemId: "wi-8", ProjectId: "proj-1", WorkflowId: "wf-1",
				WorkflowName: "Feature Delivery", At: timestamppb.New(fixedNow.Add(15 * time.Minute)),
				WaitReason: "waiting for a free worker slot",
				Breadcrumb: crumb("wi-1|Orchicon|project,wi-8|Ship the deck|work_item"),
			},
		},
	}
}

// opsModel is an Overview model with the Ops Deck focused, sized, and loaded from `snap`.
func opsModel(t *testing.T, snap *apiv1.OpsSnapshot, w int) (*Model, *opsRecorder) {
	t.Helper()
	m := New(nil, subs.NewRegistry(), "tenant-1")
	m.SetSize(w, 40)
	rec := bindRecorder(m, snap)
	m.Base.SetSourceEmpty(srcOpsDeck, opsEmptyText("6h"))
	m.Base.SelectSource(srcOpsDeck)
	if snap != nil {
		// Fetch through the REAL loader (Base.Refresh → fetchOpsDeck → fetchedMsg), so every test sees
		// the request the source actually sends and the rows it actually builds.
		m = drive(t, m, m.Base.Refresh(srcOpsDeck))
	}
	return m, rec
}

// rows returns the ops-deck rows as `id|title`, in order.
func rows(m *Model) []string {
	var out []string
	for _, it := range m.Base.SourceItems(srcOpsDeck) {
		out = append(out, it.ID+"|"+it.Title)
	}
	return out
}

// selectRow moves the ops-deck cursor onto the row whose id starts with prefix.
func selectRow(t *testing.T, m *Model, prefix string) {
	t.Helper()
	for _, it := range m.Base.SourceItems(srcOpsDeck) {
		if strings.HasPrefix(it.ID, prefix) {
			if !m.Base.SelectItem(srcOpsDeck, it.ID) {
				t.Fatalf("could not select row %q", it.ID)
			}
			return
		}
	}
	t.Fatalf("no row starting with %q in\n%s", prefix, strings.Join(rows(m), "\n"))
}

// press sends one key through the real Update path and drains everything it produced.
func press(t *testing.T, m *Model, key string) *Model {
	t.Helper()
	_, c := m.Update(keyMsgOf(key))
	return drive(t, m, c)
}

func keyMsgOf(key string) tea.KeyMsg {
	switch key {
	case "ctrl+s":
		return tea.KeyMsg{Type: tea.KeyCtrlS}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
}

// AC2 — groups render NEEDS YOU → LIVE → INCOMING, and a LIVE lane's two lines carry the breadcrumb and
// the bead chain with the running bead, the worker and its version.
func TestOpsDeckRowsGroupsAndLaneLines(t *testing.T) {
	m, _ := opsModel(t, fakeSnapshot(), 160)

	var order []string
	for _, r := range rows(m) {
		switch {
		case strings.HasPrefix(r, opsVitalsRow):
			order = append(order, "vitals")
		case strings.HasPrefix(r, screenkit.GroupRowID(grpNeeds)+"|"):
			order = append(order, "NEEDS YOU")
		case strings.HasPrefix(r, screenkit.GroupRowID(grpLive)+"|"):
			order = append(order, "LIVE")
		case strings.HasPrefix(r, screenkit.GroupRowID(grpIncoming)+"|"):
			order = append(order, "INCOMING")
		}
	}
	want := []string{"vitals", "NEEDS YOU", "LIVE", "INCOMING"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("group order = %v, want %v\n%s", order, want, strings.Join(rows(m), "\n"))
	}

	l1, l2 := laneRowTexts(t, m)
	t.Logf("LIVE line 1: %s", l1)
	t.Logf("LIVE line 2: %s", l2)
	for _, want := range []string{"Orchicon › Ops Deck: TUI source › Render the deck", "12m"} {
		if !strings.Contains(l1, want) {
			t.Errorf("line 1 missing %q: %s", want, l1)
		}
	}
	for _, want := range []string{"●━●━◉┄○", "⚙ engineer v7"} {
		if !strings.Contains(l2, want) {
			t.Errorf("line 2 missing %q: %s", want, l2)
		}
	}
	if strings.Count(l2, "◉") != 1 {
		t.Errorf("exactly one running bead expected on line 2: %s", l2)
	}

	attRow := rowWithPrefix(t, m, attPrefix)
	t.Logf("NEEDS YOU row: %s", attRow)
	for _, want := range []string{"⚠ approval ·", "Orchicon › Ops Deck: TUI source"} {
		if !strings.Contains(attRow, want) {
			t.Errorf("attention row missing %q: %s", want, attRow)
		}
	}
}

// laneRowTexts returns the LIVE lane's two rendered rows.
func laneRowTexts(t *testing.T, m *Model) (string, string) {
	t.Helper()
	var l1, l2 string
	for _, it := range m.Base.SourceItems(srcOpsDeck) {
		switch it.ID {
		case lanePrefix + "run-1":
			l1 = it.Title
		case lanePrefix + "run-1#2":
			l2 = it.Title
		}
	}
	if l1 == "" || l2 == "" {
		t.Fatalf("lane rows missing in\n%s", strings.Join(rows(m), "\n"))
	}
	return l1, l2
}

func rowWithPrefix(t *testing.T, m *Model, prefix string) string {
	t.Helper()
	for _, it := range m.Base.SourceItems(srcOpsDeck) {
		if strings.HasPrefix(it.ID, prefix) {
			return it.Title
		}
	}
	t.Fatalf("no row with prefix %q in\n%s", prefix, strings.Join(rows(m), "\n"))
	return ""
}

// AC3 — incoming rows are soonest-first with relative times, and `w` cycles 6h → 24h → 7d, sending
// lookahead_seconds 21600 → 86400 → 604800.
func TestOpsDeckIncomingOrderAndLookaheadCycle(t *testing.T) {
	m, rec := opsModel(t, fakeSnapshot(), 160)

	var incoming []string
	for _, it := range m.Base.SourceItems(srcOpsDeck) {
		if strings.HasPrefix(it.ID, incPrefix) {
			incoming = append(incoming, it.Title)
		}
	}
	if len(incoming) != 2 {
		t.Fatalf("want 2 incoming rows, got %v", incoming)
	}
	t.Logf("incoming[0]: %s", incoming[0])
	t.Logf("incoming[1]: %s", incoming[1])
	if !strings.Contains(incoming[0], "+15m") || !strings.Contains(incoming[0], "Ship the deck") {
		t.Errorf("soonest row should be the +15m queued item: %s", incoming[0])
	}
	if !strings.Contains(incoming[1], "+2h") || !strings.Contains(incoming[1], "Nightly audit") {
		t.Errorf("second row should be the +2h scheduled item: %s", incoming[1])
	}
	if !strings.Contains(incoming[0], "waiting for a free worker slot") {
		t.Errorf("queued row should carry its wait reason: %s", incoming[0])
	}

	if len(rec.snapReqs) == 0 || rec.snapReqs[0].GetLookaheadSeconds() != 21600 {
		t.Fatalf("initial lookahead = %v, want 21600", rec.snapReqs)
	}
	m = press(t, m, "w")
	m = press(t, m, "w")
	m = press(t, m, "w")
	var cycles []int64
	for _, r := range rec.snapReqs {
		v := r.GetLookaheadSeconds()
		if len(cycles) == 0 || cycles[len(cycles)-1] != v {
			cycles = append(cycles, v)
		}
	}
	t.Logf("lookahead_seconds sent (collapsed): %v", cycles)
	if fmt.Sprint(cycles) != "[21600 86400 604800 21600]" {
		t.Errorf("lookahead cycle = %v, want [21600 86400 604800 21600]", cycles)
	}
}

// AC4 — every action calls the RIGHT RPC with the RIGHT ids, only after confirmation, and cancelling
// calls nothing.
func TestOpsDeckActionsCallRPCAfterConfirmation(t *testing.T) {
	t.Run("a approves the step", func(t *testing.T) {
		m, rec := opsModel(t, fakeSnapshot(), 160)
		selectRow(t, m, attPrefix)
		m = press(t, m, "a")
		if len(rec.approvals) != 0 {
			t.Fatalf("the dialog must gate the RPC, got %v", rec.approvals)
		}
		m = press(t, m, "enter") // the dialog's first button is the OK label
		if len(rec.approvals) != 1 {
			t.Fatalf("want 1 ApproveStep, got %v", rec.approvals)
		}
		if got := rec.approvals[0]; got.stepRunID != "sr-4" || !got.approved || got.reason != "" {
			t.Errorf("ApproveStep = %+v, want {sr-4 true \"\"}", got)
		}
	})

	t.Run("x rejects with a reason", func(t *testing.T) {
		m, rec := opsModel(t, fakeSnapshot(), 160)
		selectRow(t, m, attPrefix)
		m = press(t, m, "x")
		if m.Base.DetailForm() == nil {
			t.Fatal("x should open the reason form")
		}
		m.Base.DetailForm().Values["reason"] = "the diff dropped the AC"
		m = press(t, m, "ctrl+s")
		m = drive(t, m, m.drainOpsPending())
		if len(rec.approvals) != 1 {
			t.Fatalf("want 1 ApproveStep, got %v", rec.approvals)
		}
		if got := rec.approvals[0]; got.stepRunID != "sr-4" || got.approved || got.reason != "the diff dropped the AC" {
			t.Errorf("ApproveStep = %+v, want {sr-4 false <reason>}", got)
		}
	})

	t.Run("cancelling the dialog calls nothing", func(t *testing.T) {
		m, rec := opsModel(t, fakeSnapshot(), 160)
		selectRow(t, m, attPrefix)
		m = press(t, m, "a")
		if m.Base.Open == nil {
			t.Fatal("a should open a confirm dialog")
		}
		m = press(t, m, "esc")
		if len(rec.approvals) != 0 {
			t.Errorf("a cancelled dialog must not call ApproveStep, got %v", rec.approvals)
		}
		if m.Base.Open != nil {
			t.Errorf("esc should close the dialog")
		}
	})

	t.Run("p pauses a running run", func(t *testing.T) {
		m, rec := opsModel(t, fakeSnapshot(), 160)
		selectRow(t, m, lanePrefix+"run-1")
		m = press(t, m, "p")
		if len(rec.pauses) != 0 {
			t.Fatalf("the dialog must gate the RPC, got %v", rec.pauses)
		}
		m = press(t, m, "enter")
		if fmt.Sprint(rec.pauses) != "[run-1]" {
			t.Errorf("PauseWorkflowRun = %v, want [run-1]", rec.pauses)
		}
		if len(rec.resumes) != 0 {
			t.Errorf("a RUNNING run must not be resumed: %v", rec.resumes)
		}
	})

	t.Run("p resumes a paused run", func(t *testing.T) {
		snap := fakeSnapshot()
		snap.Lanes[0].Run.Status = apiv1.WorkflowRunStatus_WORKFLOW_RUN_STATUS_PAUSED
		m, rec := opsModel(t, snap, 160)
		selectRow(t, m, lanePrefix+"run-1")
		m = press(t, m, "p")
		m = press(t, m, "enter")
		if fmt.Sprint(rec.resumes) != "[run-1]" {
			t.Errorf("ResumeWorkflowRun = %v, want [run-1]", rec.resumes)
		}
		if len(rec.pauses) != 0 {
			t.Errorf("a PAUSED run must not be paused again: %v", rec.pauses)
		}
	})

	t.Run("m messages the active execution", func(t *testing.T) {
		m, rec := opsModel(t, fakeSnapshot(), 160)
		selectRow(t, m, lanePrefix+"run-1")
		m = press(t, m, "m")
		if m.Base.DetailForm() == nil {
			t.Fatal("m should open the message form")
		}
		m.Base.DetailForm().Values["message"] = "please re-run the TUI gate"
		m = press(t, m, "ctrl+s")
		m = drive(t, m, m.drainOpsPending())
		if len(rec.messages) != 1 {
			t.Fatalf("want 1 SendExecutionMessage, got %v", rec.messages)
		}
		if got := rec.messages[0]; got.execID != "exec-1" || got.message != "please re-run the TUI gate" {
			t.Errorf("SendExecutionMessage = %+v", got)
		}
	})

	t.Run("R releases the run's project", func(t *testing.T) {
		snap := fakeSnapshot()
		snap.Lanes[0].BlockageKind = "stalled_execution"
		snap.Lanes[0].BlockageDetail = "no heartbeat for 9m"
		snap.Attention[0].Kind = "stalled_run"
		snap.Attention[0].Clearable = true
		m, rec := opsModel(t, snap, 160)
		selectRow(t, m, lanePrefix+"run-1")
		m = press(t, m, "R")
		if len(rec.releases) != 0 {
			t.Fatalf("the dialog must gate the RPC, got %v", rec.releases)
		}
		m = press(t, m, "enter")
		if fmt.Sprint(rec.releases) != "[proj-1]" {
			t.Errorf("ReleaseStuckExecutions = %v, want [proj-1]", rec.releases)
		}
	})
}

// AC6 — a burst of workflow-event pokes collapses to ONE ops-deck refetch, and Close() drops both
// subscriptions.
func TestOpsDeckPokeBurstCollapsesToOneRefetch(t *testing.T) {
	m, rec := opsModel(t, fakeSnapshot(), 160)
	m.reg = subs.NewRegistry()

	// The real poke waiter BLOCKS on the registry channel, and drive() runs commands synchronously, so
	// a real waiter would park the test forever. Substitute a non-blocking one — what the burst must
	// prove is that 10 pokes still cost ONE fetch and still re-arm the stream each time.
	var pokeArms int
	m.ops.pokeFn = func(string) tea.Cmd {
		pokeArms++
		return func() tea.Msg { return nil }
	}

	if cmd := m.Init(); cmd == nil {
		t.Fatal("Init should arm the stream waiters")
	}
	before := len(rec.snapReqs)
	pokeArms = 0

	var cmds []tea.Cmd
	for i := 0; i < 10; i++ {
		mm, c := m.Update(subs.EventPokeMsg{Name: "workflow-events"})
		m = mm.(*Model)
		cmds = append(cmds, c)
	}
	for _, c := range cmds {
		m = drive(t, m, c)
	}
	refetches := len(rec.snapReqs) - before
	t.Logf("snapshot RPCs after a 10-poke burst: %d", refetches)
	if refetches != 1 {
		t.Fatalf("a 10-poke burst must collapse to 1 ops-deck refetch, got %d", refetches)
	}
	// Every poke must still re-arm the waiter, or the stream dies after the first event.
	t.Logf("poke waiters re-armed by 10 pokes: %d", pokeArms)
	if pokeArms < 10 {
		t.Errorf("each of the 10 pokes must re-arm the waiter, armed %d", pokeArms)
	}

	m.EnsureSubscriptions()
	if m.wfSub == nil || m.sub == nil {
		t.Fatal("both subscriptions should be open")
	}
	m.Close()
	if m.sub != nil || m.wfSub != nil {
		t.Error("Close() must nil BOTH subscription handles")
	}
}

// AC7 — no rendered line exceeds the width at 80 or 160 columns, and at 80 the breadcrumb is elided
// with … rather than wrapped.
func TestOpsDeckLayoutAt80And160(t *testing.T) {
	for _, w := range []int{80, 160} {
		m, _ := opsModel(t, fakeSnapshot(), w)
		view := m.View()
		max := 0
		for _, line := range strings.Split(view, "\n") {
			if n := ansi.StringWidth(line); n > max {
				max = n
			}
		}
		t.Logf("width %3d: max rendered line width = %d", w, max)
		if max > w {
			t.Errorf("width %d: a line is %d wide\n%s", w, max, view)
		}
		lw := m.Base.ListPaneWidth()
		for _, it := range m.Base.SourceItems(srcOpsDeck) {
			if n := ansi.StringWidth(it.Title); n > lw {
				t.Errorf("width %d: row %q is %d wide (list %d)", w, it.ID, n, lw)
			}
		}
	}

	m, _ := opsModel(t, fakeSnapshot(), 80)
	l1, l2 := laneRowTexts(t, m)
	t.Logf("80-col LIVE line 1: %s", l1)
	t.Logf("80-col LIVE line 2: %s", l2)
	if !strings.Contains(l1, "…") {
		t.Errorf("at 80 columns the breadcrumb should be elided with …: %s", l1)
	}
	if strings.Contains(l1, "\n") || strings.Contains(l2, "\n") {
		t.Error("a LIVE lane row must stay on one line")
	}
}

// Empty and permission-denied states carry the source's own copy.
func TestOpsDeckEmptyAndPermissionStates(t *testing.T) {
	want := "nothing in flight — no live runs, nothing queued or scheduled in the next 6h"
	if got := opsEmptyText("6h"); got != want {
		t.Errorf("empty text = %q, want %q", got, want)
	}
	m := New(nil, subs.NewRegistry(), "tenant-1")
	m.ops.now = func() time.Time { return fixedNow }
	m.ops.rpcSnapshot = func(context.Context, *apiv1.GetOpsSnapshotRequest) (*apiv1.OpsSnapshot, error) {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("denied"))
	}
	if _, _, err := m.fetchOpsDeck(context.Background(), ""); err == nil ||
		!strings.Contains(err.Error(), "Ops Deck needs workflow:read") {
		t.Errorf("permission error = %v, want the workflow:read message", err)
	}
}

// The detail pane reads the SAME held snapshot and names real ids, the full step list and the worker.
func TestOpsDeckLaneDetail(t *testing.T) {
	m, _ := opsModel(t, fakeSnapshot(), 160)
	title, fields, body, err := m.opsDetail(lanePrefix + "run-1")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	t.Logf("detail title: %s", title)
	t.Logf("detail body:\n%s", body)
	if !strings.Contains(title, "Feature Delivery") || !strings.Contains(title, "run-1") {
		t.Errorf("title should name the workflow and run: %s", title)
	}
	var flat strings.Builder
	for _, f := range fields {
		flat.WriteString(f.Key + "=" + f.Value + "\n")
	}
	for _, want := range []string{"run=run-1", "status=running", "exec-1", "sr-3"} {
		if !strings.Contains(flat.String()+body, want) {
			t.Errorf("detail missing %q\n%s%s", want, flat.String(), body)
		}
	}
	for _, step := range []string{"plan", "implement", "review", "qa", "merge"} {
		if !strings.Contains(body, step) {
			t.Errorf("detail step list missing %q:\n%s", step, body)
		}
	}
	if !strings.Contains(body, "engineer v7") {
		t.Errorf("detail should name the active worker and version:\n%s", body)
	}
}

// kit2PadSanity keeps the hint-pad dependency honest: Pad is what holds the hint inside the frame.
func kit2PadSanity(t *testing.T) {
	t.Helper()
	if got := ansi.StringWidth(kit2.Pad("abc", 10)); got != 10 {
		t.Errorf("kit2.Pad width = %d, want 10", got)
	}
}

// ---- Speed rows (child 3, AC5/AC6) ------------------------------------

// speedFixture is one summary with every figure measured, shaped like the shared vector file's "full"
// case so the expected strings are the formatter's own output and not a literal.
func speedFixture() *apiv1.SpeedSummary {
	return &apiv1.SpeedSummary{
		AdapterKind: "opencode", Provider: "anthropic", Model: "claude-x",
		Samples: 5, DurationSamples: 5, DecodeSamples: 5, PrefillSamples: 5,
		AvgDurationMs: &fiveSecondsMs, AvgDecodeTps: &fortyTwoTps, AvgPrefillTps: &eighteenHundredTps,
	}
}

var (
	fiveSecondsMs      = 6100.0
	fortyTwoTps        = 42.0
	eighteenHundredTps = 1800.0
)

// speedSnapshot returns the deck's fake snapshot with speed on the one live lane (active + whole run)
// and a second lane that has measured NOTHING — the pair is the whole criterion: a figure where there is
// data, and an em dash where there is none.
func speedSnapshot(active, run *apiv1.SpeedSummary) *apiv1.OpsSnapshot {
	snap := fakeSnapshot()
	l := snap.Lanes[0]
	l.Active[0].Speed = active
	l.Speed = run
	// A second, queued-style lane with no active execution and no usage rows at all.
	snap.Lanes = append(snap.Lanes, &apiv1.OpsLane{
		Run: &apiv1.WorkflowRun{
			Id:        "run-2",
			Status:    apiv1.WorkflowRunStatus_WORKFLOW_RUN_STATUS_RUNNING,
			StartedAt: timestamppb.New(fixedNow.Add(-2 * time.Minute)),
		},
		WorkflowName: "Hotfix", ProjectId: "proj-2", ProjectName: "Orchicon",
		Breadcrumb: crumb("wi-1|Orchicon|project,wi-4|Untimed hotfix|work_item"),
		Steps: []*apiv1.OpsStepBead{{
			StepId: "h1", Name: "implement", Status: apiv1.StepRunStatus_STEP_RUN_STATUS_RUNNING, QueueIndex: 0,
		}},
		CostUsd: 0, TotalTokens: 0,
	})
	return snap
}

// speedRowsOf returns one lane's speed rows in render order, and the text they carry joined.
//
// The filter is the row's NUMERIC suffix, not the ⏱ glyph: a figure that wraps onto a second line has
// no icon on it, so keying off the glyph would silently compare only the first line and call a clipped
// render a pass.
func speedRowsOf(t *testing.T, m *Model, runID string) ([]string, string) {
	t.Helper()
	var titles []string
	for _, it := range m.Base.SourceItems(srcOpsDeck) {
		n, ok := speedRowNum(it.ID, runID)
		if ok && n >= 3 {
			titles = append(titles, it.Title)
		}
	}
	if len(titles) == 0 {
		t.Fatalf("lane %q drew no speed row at all; rows =\n%s", runID, strings.Join(rows(m), "\n"))
	}
	return titles, strings.Join(titles, "")
}

// speedRowNum parses a speed row's ordinal out of `lane:<run>#<n>`. The ordinal exists because the
// speed group is one item PER WRAPPED LINE (the chain row owns #2).
func speedRowNum(id, runID string) (int, bool) {
	prefix := lanePrefix + runID + "#"
	if !strings.HasPrefix(id, prefix) {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(id, prefix))
	if err != nil {
		return 0, false
	}
	return n, true
}

// TestOpsDeckLaneSpeedFitsAt40_60_80 is AC5's layout requirement: the figure WRAPS inside the lane's
// own width at the three widths the criterion names, and never clips. Clipping is invisible in a string
// that happens to fit, so the check is the same invariant the formatter's own tests use: every produced
// line fits the width, AND no character the formatter emitted was dropped (a rune-count comparison is
// immune to where a hard wrap fell, which an exact substring match is not).
func TestOpsDeckLaneSpeedFitsAt40_60_80(t *testing.T) {
	snap := speedSnapshot(speedFixture(), speedFixture())
	// The expected text is the FORMATTER'S OWN OUTPUT for both scopes, rendered at a width so large
	// that nothing wraps. If FormatSpeed or the row builder ever changes, this test moves with it
	// instead of asserting a stale literal — and because the comparison is over non-space runes, it
	// holds no matter where a hard wrap fell, which an exact substring match cannot.
	want := nonSpace(strings.Join(laneSpeedLines(snap.Lanes[0], 1000), ""))

	for _, w := range []int{40, 60, 80, 160} {
		m, _ := opsModel(t, snap, w)
		titles, joined := speedRowsOf(t, m, "run-1")

		for _, ln := range titles {
			if got := ansi.StringWidth(ln); got > w {
				t.Errorf("w=%d: speed row is %d columns, wider than the screen (%q)", w, got, ln)
			}
			if strings.Contains(ln, "…") {
				t.Errorf("w=%d: speed row %q was ELIDED — a figure may wrap, never truncate", w, ln)
			}
			if strings.Contains(ln, "0 tok/s") {
				t.Errorf("w=%d: speed row %q prints `0 tok/s`, which must never happen", w, ln)
			}
		}
		if got := nonSpace(joined); got != want {
			t.Errorf("w=%d: rendered %q, want every character of %q (no clip, no invention)", w, got, want)
		}

		// Both SCOPES are named. "now" is this execution, "run" is the whole run — the same two scopes
		// the GUI lane row names, which is what stops a figure from reading as the wrong one.
		if len(titles) > 0 && !strings.Contains(titles[0], "now ") {
			t.Errorf("w=%d: speed rows must name the this-execution scope first, got %q", w, titles[0])
		}
		if !strings.Contains(joined, "run ") {
			t.Errorf("w=%d: speed rows must name the whole-run scope, got %q", w, joined)
		}
	}
}

// TestOpsDeckLaneSpeedWideTerminalKeepsSegmentsIntact is the non-degenerate half: given room for a
// whole figure, each scope renders on its own row with its segments unbroken, rather than being
// hard-wrapped rune by rune.
func TestOpsDeckLaneSpeedWideTerminalKeepsSegmentsIntact(t *testing.T) {
	// A single wide-enough screen width that the list pane leaves ~70 columns for the lane content.
	m, _ := opsModel(t, speedSnapshot(speedFixture(), nil), 200)
	titles, _ := speedRowsOf(t, m, "run-1")
	if len(titles) != 1 {
		t.Fatalf("a lane that fits on one row drew %d speed rows: %q", len(titles), titles)
	}
	// The whole RUN has no speed here, so the run scope is the unset figure and the now scope is measured.
	for _, seg := range FormatSpeedSegments(speedFixture()) {
		if !strings.Contains(titles[0], seg) {
			t.Errorf("speed row %q lost the segment %q", titles[0], seg)
		}
	}
	if !strings.Contains(titles[0], "speed —") {
		t.Errorf("a lane with no run-level usage must show the unset figure, got %q", titles[0])
	}
}

// TestOpsDeckLaneSpeedUnsetAndPartial covers the two degraded states the criterion names: nothing
// measured at all, and an adapter that can measure a completion time but not a rate.
func TestOpsDeckLaneSpeedUnsetAndPartial(t *testing.T) {
	t.Run("nothing measured", func(t *testing.T) {
		m, _ := opsModel(t, speedSnapshot(nil, nil), 120)
		_, joined := speedRowsOf(t, m, "run-1")
		// BOTH scopes are the em dash, and neither prints a zero.
		if strings.Contains(joined, "0 tok/s") || strings.Contains(joined, "0ms") {
			t.Errorf("unmeasured lane printed a zero: %q", joined)
		}
		for _, want := range []string{"now " + FormatSpeed(nil), "run " + FormatSpeed(nil)} {
			if !strings.Contains(joined, want) {
				t.Errorf("speed rows %q missing %q", joined, want)
			}
		}
	})

	t.Run("partial: completion time only", func(t *testing.T) {
		// The agy shape: a completion time was measured, no decode or prefill rate could be.
		partial := &apiv1.SpeedSummary{
			AdapterKind: "agy", Provider: "google", Model: "gemini-2.5",
			Samples: 4, DurationSamples: 4, DecodeSamples: 0, PrefillSamples: 0,
			AvgDurationMs: &fiveSecondsMs,
		}
		m, _ := opsModel(t, speedSnapshot(partial, partial), 120)
		_, joined := speedRowsOf(t, m, "run-1")
		if strings.Contains(joined, "tok/s") {
			t.Errorf("an adapter that cannot measure a rate must not print `tok/s`: %q", joined)
		}
		for _, seg := range FormatSpeedSegments(partial) {
			if !strings.Contains(joined, seg) {
				t.Errorf("partial figure %q missing the segment %q", joined, seg)
			}
		}
	})

	t.Run("no active execution", func(t *testing.T) {
		// A queued run has no "now" scope to name — showing `now speed —` beside it would read as a
		// broken label rather than as "no worker is on this run".
		snap := speedSnapshot(nil, speedFixture())
		snap.Lanes[0].Active = nil
		m, _ := opsModel(t, snap, 120)
		_, joined := speedRowsOf(t, m, "run-1")
		if strings.Contains(joined, "now ") {
			t.Errorf("a run with no active execution must not name a this-execution scope: %q", joined)
		}
		if !strings.Contains(joined, "run "+FormatSpeed(speedFixture())) {
			t.Errorf("the whole-run figure is missing: %q", joined)
		}
	})
}

// TestOpsDeckLaneSpeedRowSelectsItsLane pins the row-id contract the extra rows introduce: a speed row
// carries a #3/#4… suffix, and selecting one must still open THAT LANE (opsRowKey cuts at the first '#').
func TestOpsDeckLaneSpeedRowSelectsItsLane(t *testing.T) {
	m, _ := opsModel(t, speedSnapshot(speedFixture(), speedFixture()), 120)
	var speedRowID string
	for _, it := range m.Base.SourceItems(srcOpsDeck) {
		if n, ok := speedRowNum(it.ID, "run-1"); ok && n >= 3 {
			speedRowID = it.ID
			break
		}
	}
	if speedRowID == "" {
		t.Fatalf("no speed row for run-1; rows =\n%s", strings.Join(rows(m), "\n"))
	}
	if got := opsRowKey(speedRowID); got != lanePrefix+"run-1" {
		t.Errorf("opsRowKey(%q) = %q, want the lane key %q", speedRowID, got, lanePrefix+"run-1")
	}
	if l, ok := m.opsLane(speedRowID); !ok || l.GetRun().GetId() != "run-1" {
		t.Errorf("selecting the speed row %q did not resolve to run-1", speedRowID)
	}
}

// TestOpsDeckLaneDetailSpeed asserts the DETAIL pane carries speed in both scopes through the shared
// formatter, with the three-cell breakdown rendering em dashes where a figure was not measured.
func TestOpsDeckLaneDetailSpeed(t *testing.T) {
	full := speedFixture()

	t.Run("measured", func(t *testing.T) {
		m, _ := opsModel(t, speedSnapshot(full, full), 160)
		_, fields, body, err := m.opsDetail(lanePrefix + "run-1")
		if err != nil {
			t.Fatalf("detail: %v", err)
		}
		var flat strings.Builder
		for _, f := range fields {
			flat.WriteString(f.Key + "=" + f.Value + "\n")
		}
		if !strings.Contains(flat.String(), "speed (whole run)="+FormatSpeed(full)) {
			t.Errorf("detail fields missing the whole-run figure:\n%s", flat.String())
		}
		if !strings.Contains(flat.String(), "decode / prefill / avg (run)="+laneSpeedCells(full)) {
			t.Errorf("detail fields missing the decode/prefill/avg cells:\n%s", flat.String())
		}
		// THIS execution's own figure, in the body beside the worker line.
		if !strings.Contains(body, "⏱ "+FormatSpeed(full)) {
			t.Errorf("detail body missing the active execution's figure:\n%s", body)
		}
	})

	t.Run("unmeasured: three dashes, never zeros", func(t *testing.T) {
		m, _ := opsModel(t, speedSnapshot(nil, nil), 160)
		_, fields, _, err := m.opsDetail(lanePrefix + "run-1")
		if err != nil {
			t.Fatalf("detail: %v", err)
		}
		var flat strings.Builder
		for _, f := range fields {
			flat.WriteString(f.Key + "=" + f.Value + "\n")
		}
		// A run that measured nothing: three dashes, and no `0` anywhere in the speed cells.
		if !strings.Contains(flat.String(), "decode / prefill / avg (run)=— · — · —") {
			t.Errorf("an unmeasured run should show three em dashes:\n%s", flat.String())
		}
		if strings.Contains(flat.String(), "0 tok/s") || strings.Contains(flat.String(), "0ms") {
			t.Errorf("speed detail printed a zero:\n%s", flat.String())
		}
	})

	t.Run("partial: rate not measured for every adapter kind", func(t *testing.T) {
		// The per-adapter shapes child 1 recorded: claude has decode but no prefill; antigravity can
		// prefill but not decode. In BOTH cases the missing column is an em dash, never a zero.
		claude := &apiv1.SpeedSummary{AdapterKind: "claude", Samples: 7, DurationSamples: 7,
			DecodeSamples: 7, AvgDurationMs: f64p(9200), AvgDecodeTps: f64p(87.4)}
		antigravity := &apiv1.SpeedSummary{AdapterKind: "antigravity", Samples: 3, DurationSamples: 3,
			PrefillSamples: 3, AvgDurationMs: f64p(6100), AvgPrefillTps: f64p(1800)}

		for name, s := range map[string]*apiv1.SpeedSummary{"claude": claude, "antigravity": antigravity} {
			m, _ := opsModel(t, speedSnapshot(s, s), 160)
			_, fields, _, err := m.opsDetail(lanePrefix + "run-1")
			if err != nil {
				t.Fatalf("detail: %v", err)
			}
			var flat strings.Builder
			for _, f := range fields {
				flat.WriteString(f.Key + "=" + f.Value + "\n")
			}
			got := flat.String()
			want := "decode / prefill / avg (run)=" + laneSpeedCells(s) + "\n"
			if !strings.Contains(got, want) {
				t.Errorf("%s: detail missing %q:\n%s", name, want, got)
			}
			if strings.Contains(got, "0 tok/s") || strings.Contains(got, "0ms") {
				t.Errorf("%s: partial breakdown printed a zero:\n%s", name, got)
			}
		}
		// The two adapters must DASH DIFFERENT COLUMNS — that is what "per adapter kind" means here.
		if laneSpeedCells(claude) == laneSpeedCells(antigravity) {
			t.Fatal("claude and antigravity rendered the same breakdown; the dash is not per-adapter")
		}
	})
}
