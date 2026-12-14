// prefs_test.go — AC3: the preset matrix (important/everything/off, per-class override, project
// filter) drives the real pipeline through n.Handle.
package notifier

import (
	"context"
	"testing"
	"time"
)

// handleOne runs one event through a fresh notifier configured with the given prefs/project and
// returns how many messages the sender got. bound=false means the run has NO work item, so the
// event classifies as run_succeeded/run_failed rather than work_item.
func handleOne(t *testing.T, prefs, eventProject string, bound bool, event map[string]any) int {
	t.Helper()
	sub := newMemSub()
	sender := newFakeSender()
	store := newMemStore()
	clk := &fakeClock{t: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)}
	link := testLink(prefs, "", "", "")
	store.addLink(link)
	n := New(Options{
		Sub: sub, Store: store, Sender: sender, Signer: testSigner,
		Enricher: fakeEnricher{fn: func(ev *Event) {
			ev.ProjectID = eventProject
			if bound {
				ev.WorkItemID = "wi_1"
			}
			ev.Title = "Item"
			ev.Status, _ = event["run_status"].(string)
		}},
		Authz:         newFakeAuthz(),
		Now:           clk.Now,
		FlushInterval: time.Hour,
	})
	n.Handle(context.Background(), sub.build(t, "workflow.run_completed", "evt_x", event))
	time.Sleep(30 * time.Millisecond)
	return len(sender.sent())
}

func TestPresetMatrix(t *testing.T) {
	unboundRun := func(status string) map[string]any {
		return map[string]any{
			"event_type": "workflow.run_" + status, "tenant_id": "tnt_1",
			"workflow_run_id": "run_1", "workflow_id": "wf_1", "run_status": status,
		}
	}
	cases := []struct {
		name    string
		prefs   string
		project string
		bound   bool
		event   map[string]any
		want    int
	}{
		{"important drops run_succeeded", `{"preset":"important"}`, "p1", false, unboundRun("completed"), 0},
		{"important keeps run_failed", `{"preset":"important"}`, "p1", false, unboundRun("failed"), 1},
		{"everything keeps run_succeeded", `{"preset":"everything"}`, "p1", false, unboundRun("completed"), 1},
		{"off drops run_failed", `{"preset":"off"}`, "p1", false, unboundRun("failed"), 0},
		{"off drops approval", `{"preset":"off"}`, "p1", false, approvalEvent(), 0},
		{"class override beats preset", `{"preset":"important","classes":{"run_succeeded":true}}`, "p1", false, unboundRun("completed"), 1},
		{"project filter excludes p2", `{"preset":"important","project_ids":["p1"]}`, "p2", false, unboundRun("failed"), 0},
		{"project filter includes p1", `{"preset":"important","project_ids":["p1"]}`, "p1", false, unboundRun("failed"), 1},
		{"empty prefs behave as important", `{}`, "p1", false, unboundRun("completed"), 0},
		{"junk prefs behave as important", `{"alerts":true}`, "p1", false, unboundRun("failed"), 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := handleOne(t, tc.prefs, tc.project, tc.bound, tc.event); got != tc.want {
				t.Errorf("sent %d messages, want %d", got, tc.want)
			}
		})
	}
}

func approvalEvent() map[string]any {
	return map[string]any{
		"event_type": "workflow.step_approval_pending", "tenant_id": "tnt_1",
		"workflow_run_id": "run_1", "workflow_id": "wf_1", "step_id": "s1",
	}
}

// TestPrefsWants is the pure table behind Wants.
func TestPrefsWants(t *testing.T) {
	p := ParsePrefs([]byte(`{"preset":"important","classes":{"run_succeeded":true},"project_ids":["p1"]}`))
	if !p.Wants(ClassRunSucceeded, "p1") {
		t.Error("override true must beat the important preset")
	}
	if p.Wants(ClassRunSucceeded, "p2") {
		t.Error("project filter must exclude p2")
	}
	off := ParsePrefs([]byte(`{"preset":"off"}`))
	if off.Wants(ClassWorkItem, "p1") || off.Wants(ClassApproval, "p1") {
		t.Error("off must drop everything")
	}
	every := ParsePrefs([]byte(`{"preset":"everything"}`))
	if !every.Wants(ClassStalled, "p1") || !every.Wants(ClassRunSucceeded, "p1") {
		t.Error("everything must keep all classes")
	}
	imp := ParsePrefs(nil)
	if imp.Wants(ClassStalled, "p1") || imp.Wants(ClassRunSucceeded, "p1") || !imp.Wants(ClassRecovery, "p1") {
		t.Error("empty prefs must behave as the important preset")
	}
}
