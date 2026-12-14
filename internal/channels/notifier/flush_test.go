// flush_test.go — AC4 (quiet hours → exactly one digest, approvals ❗ first), AC5 (a burst of 8
// produces ≤ 2 messages; a redelivery sends nothing) and AC6 (an unauthorized project is not
// delivered). Every test pins the clock and the timezone.
package notifier

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
)

// quietNotifier wires a link with the given quiet window; the fake clock starts at 22:00 UTC.
func quietNotifier(t *testing.T, prefs, qhStart, qhEnd, qhTZ string, enrich func(ev *Event)) (*Notifier, *fakeSender, *memStore, *fakeClock) {
	t.Helper()
	sub := newMemSub()
	sender := newFakeSender()
	store := newMemStore()
	clk := &fakeClock{t: time.Date(2026, 12, 17, 22, 0, 0, 0, time.UTC)}
	store.addLink(testLink(prefs, qhStart, qhEnd, qhTZ))
	n := New(Options{
		Sub: sub, Store: store, Sender: sender, Signer: testSigner,
		Enricher:      fakeEnricher{fn: enrich},
		Authz:         newFakeAuthz(),
		Now:           clk.Now,
		FlushInterval: time.Hour,
	})
	return n, sender, store, clk
}

func runEvent(i int) (string, map[string]any) {
	return itoa(i), map[string]any{
		"event_type": "workflow.run_completed", "tenant_id": "tnt_1",
		"workflow_run_id": "run_" + itoa(i), "workflow_id": "wf_1", "run_status": "completed",
	}
}

func itoa(i int) string { return string(rune('0' + i)) }

func TestQuietHoursHoldThenDigest(t *testing.T) {
	// Quiet window 22:00→06:00 America/New_York. The clock is 17:00 UTC = 12:00 EST — outside —
	// so set it inside instead: 03:00 UTC = 22:00 EST the previous day, inside the window.
	n, sender, store, clk := quietNotifier(t, `{"preset":"important"}`, "22:00", "06:00", "America/New_York",
		func(ev *Event) {
			ev.ProjectID = "p1"
			ev.Status = "completed"
			ev.WorkItemID = "wi_1" // bound run ⇒ work_item class (kept by "important")
			if ev.Type == domain.WorkflowEventStepApproval {
				ev.Title = "Deploy gate"
			} else {
				ev.Title = "Item"
			}
		})
	// 2026-12-18 03:30 UTC = 2026-12-17 22:30 EST — inside the window.
	clk.set(time.Date(2026, 12, 18, 3, 30, 0, 0, time.UTC))

	sub := newMemSub() // the tests drive Handle directly; no Run goroutine is needed
	ctx := context.Background()

	// Two run successes and one approval — all inside the window.
	for i := 0; i < 2; i++ {
		id, ev := runEvent(i)
		n.Handle(ctx, sub.build(t, "workflow.run_completed", "evt_r"+id, ev))
	}
	n.Handle(ctx, sub.build(t, "workflow.step_approval_pending", "evt_a1", map[string]any{
		"event_type": "workflow.step_approval_pending", "tenant_id": "tnt_1",
		"workflow_run_id": "run_9", "workflow_id": "wf_1", "step_id": "s1",
	}))

	if got := len(sender.sent()); got != 0 {
		t.Fatalf("DMs during the quiet window = %d, want 0", got)
	}

	// Nothing due yet (flush_at is 06:00 EST = 11:00 UTC).
	if err := n.FlushDue(ctx); err != nil {
		t.Fatalf("FlushDue: %v", err)
	}
	if got := len(sender.sent()); got != 0 {
		t.Fatalf("messages before window end = %d, want 0", got)
	}

	// At window end: exactly ONE digest, approvals flagged ❗ before the count line.
	clk.set(time.Date(2026, 12, 18, 11, 0, 1, 0, time.UTC))
	if err := n.FlushDue(ctx); err != nil {
		t.Fatalf("FlushDue: %v", err)
	}
	msgs := waitSent(t, sender, 1)
	time.Sleep(30 * time.Millisecond)
	if got := len(sender.sent()); got != 1 {
		t.Fatalf("messages at window end = %d, want exactly 1 digest", got)
	}
	digest := msgs[0].Text
	if !strings.Contains(digest, "While you were away") {
		t.Errorf("digest missing the 'While you were away' header: %q", digest)
	}
	idxApproval := strings.Index(digest, "❗")
	idxCount := strings.Index(digest, "2 items succeeded")
	if idxApproval < 0 || idxCount < 0 || idxApproval > idxCount {
		t.Errorf("approvals must be flagged ❗ at the top, before the counts: %q", digest)
	}
	if !strings.Contains(digest, "1 approvals") {
		t.Errorf("digest counts must include the approval: %q", digest)
	}
	if !strings.HasPrefix(msgs[0].SourceID, "alert-digest:quiet:") {
		t.Errorf("digest source = %q", msgs[0].SourceID)
	}

	// A second flush is a no-op (rows flushed; the delivery index dedupes anyway).
	if err := n.FlushDue(ctx); err != nil {
		t.Fatalf("second FlushDue: %v", err)
	}
	if got := len(sender.sent()); got != 1 {
		t.Fatalf("messages after a second flush = %d, want 1", got)
	}
	_ = store
}

func TestQuietHoursWindowMaths(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("no tzdata: %v", err)
	}
	qh := QuietHours{Start: "22:00", End: "06:00", TZ: "America/New_York"}
	inside := time.Date(2026, 12, 17, 23, 30, 0, 0, ny)
	outside := time.Date(2026, 12, 18, 10, 0, 0, 0, ny)
	got, end, ok := qh.Window(inside)
	if !ok || !got || end.Year() != 2026 {
		t.Fatalf("inside window = %v (end %v, ok %v)", got, end, ok)
	}
	if end.UTC().Hour() != 11 { // 06:00 EST == 11:00 UTC
		t.Errorf("window end = %v, want 11:00 UTC", end.UTC())
	}
	if got, _, ok := qh.Window(outside); !ok || got {
		t.Fatalf("outside window = %v (ok %v), want false", got, ok)
	}
	if _, _, ok := (QuietHours{Start: "", End: "", TZ: ""}).Window(inside); ok {
		t.Error("empty quiet hours must be ignored, not treated as always-on")
	}
	if _, _, ok := (QuietHours{Start: "25:00", End: "06:00", TZ: "America/New_York"}).Window(inside); ok {
		t.Error("a bad format must be ignored")
	}
}

func TestBurstCollapsesAndRedeliveryIsSilent(t *testing.T) {
	n, sender, store, clk := quietNotifier(t, `{"preset":"everything"}`, "", "", "",
		func(ev *Event) { ev.ProjectID = "p1"; ev.Status = "completed"; ev.Title = "Item" })
	sub := newMemSub()
	ctx := context.Background()

	// 8 events inside 60s: the first sends, the rest hold as a burst.
	for i := 0; i < 8; i++ {
		id, ev := runEvent(i)
		n.Handle(ctx, sub.build(t, "workflow.run_completed", "evt_b"+id, ev))
	}
	waitSent(t, sender, 1)
	time.Sleep(30 * time.Millisecond)
	if got := len(sender.sent()); got > 2 {
		t.Fatalf("burst produced %d messages, want ≤ 2", got)
	}

	// At the burst-window end the held rows collapse into one digest: total ≤ 2.
	clk.advance(3 * time.Minute)
	if err := n.FlushDue(ctx); err != nil {
		t.Fatalf("FlushDue: %v", err)
	}
	if got := len(sender.sent()); got > 2 {
		t.Fatalf("burst+digest produced %d messages, want ≤ 2", got)
	}

	// Redelivering an already-handled event id sends nothing more.
	sent := len(sender.sent())
	_, ev := runEvent(0)
	n.Handle(ctx, sub.build(t, "workflow.run_completed", "evt_b0", ev))
	time.Sleep(30 * time.Millisecond)
	if got := len(sender.sent()); got != sent {
		t.Fatalf("redelivery sent %d new messages, want 0 (total %d → %d)", got-sent, sent, got)
	}
	_ = store
}

func TestUnauthorizedProjectIsNotDelivered(t *testing.T) {
	sub := newMemSub()
	sender := newFakeSender()
	store := newMemStore()
	clk := &fakeClock{t: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)}
	store.addLink(testLink(`{"preset":"important"}`, "", "", ""))
	authz := newFakeAuthz()
	authz.deny["usr_1|p-secret"] = true
	n := New(Options{
		Sub: sub, Store: store, Sender: sender, Signer: testSigner,
		Enricher:      fakeEnricher{fn: func(ev *Event) { ev.ProjectID = "p-secret"; ev.Title = "Secret item"; ev.Status = "failed" }},
		Authz:         authz,
		Now:           clk.Now,
		FlushInterval: time.Hour,
	})
	n.Handle(context.Background(), sub.build(t, "workflow.run_failed", "evt_deny", map[string]any{
		"event_type": "workflow.run_failed", "tenant_id": "tnt_1",
		"workflow_run_id": "run_1", "workflow_id": "wf_1", "run_status": "failed",
	}))
	time.Sleep(30 * time.Millisecond)
	if got := len(sender.sent()); got != 0 {
		t.Fatalf("unauthorized project delivered %d messages, want 0", got)
	}
	if authz.seenD == 0 {
		t.Error("the authorization check was never consulted")
	}
	// And no alert-event row was claimed for the denied link either.
	store.mu.Lock()
	rows := len(store.rows)
	store.mu.Unlock()
	if rows != 0 {
		t.Fatalf("denied event claimed %d alert rows, want 0", rows)
	}

	// A project the user CAN read is delivered.
	n.opts.Enricher = fakeEnricher{fn: func(ev *Event) { ev.ProjectID = "p1"; ev.Title = "Open item"; ev.Status = "failed" }}
	n.Handle(context.Background(), sub.build(t, "workflow.run_failed", "evt_allow", map[string]any{
		"event_type": "workflow.run_failed", "tenant_id": "tnt_1",
		"workflow_run_id": "run_2", "workflow_id": "wf_1", "run_status": "failed",
	}))
	waitSent(t, sender, 1)

	// A project the event never resolved is dropped fail-closed before authorization.
	n.opts.Enricher = fakeEnricher{fn: func(ev *Event) { ev.ProjectID = ""; ev.Title = "Orphan"; ev.Status = "failed" }}
	n.Handle(context.Background(), sub.build(t, "workflow.run_failed", "evt_orphan", map[string]any{
		"event_type": "workflow.run_failed", "tenant_id": "tnt_1",
		"workflow_run_id": "run_3", "workflow_id": "wf_1", "run_status": "failed",
	}))
	time.Sleep(30 * time.Millisecond)
	if got := len(sender.sent()); got != 1 {
		t.Fatalf("orphan-project event delivered; total = %d, want 1", got)
	}
	var _ db.MessagingLinkRow
}
