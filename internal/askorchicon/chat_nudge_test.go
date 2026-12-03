package askorchicon

import (
	"log/slog"
	"testing"
	"time"
)

// queuingClient is the fake session client on an adapter that can take a message mid-turn.
type queuingClient struct{ *fakeSessionClient }

func (queuingClient) QueuesPrompts() bool { return true }

func i64(v int64) *int64 { return &v }
func i32(v int32) *int32 { return &v }

type nudgeRun struct {
	reply   string
	err     error
	sends   []sentMessage
	aborted int
}

// runStalled drives the collector with a 1s stall window. afterNudge, when non-nil, runs once the
// second send (the nudge) arrives.
func runStalled(t *testing.T, queues bool, nudgeMax int32, afterNudge func(f *fakeBusSub)) nudgeRun {
	t.Helper()
	fake := &fakeSessionClient{}
	opts := turnCollectOpts{
		sessionID: "ses_1", reuseSystem: "R", modelRef: "opencode/x/y", userMsg: "hello",
		stallNoProgressSeconds: i64(1),
		stall:                  askStallSettings{NoToolSeconds: i64(1), NudgeMax: i32(nudgeMax), NudgeReplyWindowSecs: i64(1)},
	}
	if queues {
		opts.client = queuingClient{fake}
	} else {
		opts.client = fake
	}
	type out struct {
		reply string
		err   error
	}
	done := make(chan out, 1)
	s := &Service{log: slog.Default(), turns: newTurnRegistry()}
	go func() {
		r, _, _, err := s.collectConversationReply(t.Context(), opts)
		done <- out{r, err}
	}()
	waitForSend(t, fake, 1)
	if afterNudge != nil {
		waitForSend(t, fake, 2)
		afterNudge(fake.sub)
	}
	select {
	case o := <-done:
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return nudgeRun{reply: o.reply, err: o.err, sends: append([]sentMessage(nil), fake.sendCalls...), aborted: len(fake.aborted)}
	case <-time.After(20 * time.Second):
		t.Fatal("collector did not return")
	}
	return nudgeRun{}
}

// A silent turn is nudged (hidden, into the live session) and the model's answer to the nudge is the
// turn's answer — no abort.
func TestStalledTurnIsNudgedAndRecovers(t *testing.T) {
	r := runStalled(t, true, 2, func(f *fakeBusSub) {
		f.feed(busText("ses_1", "back again"))
		f.feed(busIdle("ses_1"))
	})
	if r.err != nil || r.reply != "back again" {
		t.Fatalf("reply=%q err=%v", r.reply, r.err)
	}
	if len(r.sends) != 2 || r.sends[1].text != askStallNudgeMessages[0] || r.sends[1].sessionID != "ses_1" {
		t.Fatalf("sends = %+v", r.sends)
	}
	if r.aborted != 0 {
		t.Errorf("aborted %d times, want 0", r.aborted)
	}
}

// Silence through the whole nudge budget still ends the turn with the retryable stall error.
func TestStalledTurnAbortsWhenNudgesAreSpent(t *testing.T) {
	r := runStalled(t, true, 1, func(f *fakeBusSub) { /* the model stays silent */ })
	if r.err == nil {
		t.Fatalf("want a stall error, got reply %q", r.reply)
	}
	if len(r.sends) != 2 {
		t.Errorf("sends = %d, want 2 (message + one nudge)", len(r.sends))
	}
	if r.aborted == 0 {
		t.Error("the session was not aborted once the budget was spent")
	}
}

// stall_nudge_max = 0 turns nudging off: straight to the abort.
func TestStalledTurnNudgeMaxZeroAborts(t *testing.T) {
	r := runStalled(t, true, 0, nil)
	if r.err == nil || len(r.sends) != 1 || r.aborted == 0 {
		t.Fatalf("err=%v sends=%d aborted=%d", r.err, len(r.sends), r.aborted)
	}
}

// An adapter with no prompt queue cannot take a nudge, so it keeps the old behaviour.
func TestStalledTurnWithoutPromptQueueAborts(t *testing.T) {
	r := runStalled(t, false, 2, nil)
	if r.err == nil || len(r.sends) != 1 || r.aborted == 0 {
		t.Fatalf("err=%v sends=%d aborted=%d", r.err, len(r.sends), r.aborted)
	}
}

// The tenant's Ask windows override the defaults, and 0 disables.
func TestMonitorConfigureAppliesTenantWindows(t *testing.T) {
	m := newChatStallMonitor("m", nil)
	m.configure(askStallSettings{NoToolSeconds: i64(45), ToolWedgeSeconds: i64(33), RepetitionCount: i32(9), RepetitionSeconds: i64(77)})
	if m.noToolWindow == nil || *m.noToolWindow != 45*time.Second || m.toolWedgeWindow != 33*time.Second ||
		m.repetitionCount != 9 || m.repetitionWindow != 77*time.Second {
		t.Fatalf("not applied: %+v", m)
	}
	if m.nudgeMax != defaultAskNudgeMax || m.nudgeReplyWindow != defaultAskNudgeReplyWindow {
		t.Errorf("nudge defaults = %d / %s", m.nudgeMax, m.nudgeReplyWindow)
	}
	off := newChatStallMonitor("m", nil)
	off.configure(askStallSettings{NoToolSeconds: i64(0), ToolWedgeSeconds: i64(0)})
	clock := time.Now()
	off.now = func() time.Time { return clock }
	off.lastActivity = clock
	clock = clock.Add(24 * time.Hour)
	if r := off.stallReason(); r != "" {
		t.Errorf("an explicit no-tool window of 0 disables the silence trip; got %q", r)
	}
}

// After a nudge the reply window — not the full stall window — bounds the silence, and any activity
// hands the turn back to the normal window.
func TestNudgeReplyWindowBoundsSilenceThenActivityClearsIt(t *testing.T) {
	m := newChatStallMonitor("m", i64(600))
	m.configure(askStallSettings{NoToolSeconds: i64(600), NudgeReplyWindowSecs: i64(30)})
	clock := time.Now()
	m.now = func() time.Time { return clock }
	m.lastActivity = clock
	m.nudged()
	clock = clock.Add(31 * time.Second)
	if m.stallReason() == "" {
		t.Fatal("silence past the reply window should trip again")
	}
	m2 := newChatStallMonitor("m", i64(600))
	m2.configure(askStallSettings{NoToolSeconds: i64(600), NudgeReplyWindowSecs: i64(30)})
	c2 := time.Now()
	m2.now = func() time.Time { return c2 }
	m2.lastActivity = c2
	m2.nudged()
	c2 = c2.Add(10 * time.Second)
	m2.observe("text", nil)
	c2 = c2.Add(100 * time.Second)
	if r := m2.stallReason(); r != "" {
		t.Errorf("after activity the normal window applies; got %q", r)
	}
}
