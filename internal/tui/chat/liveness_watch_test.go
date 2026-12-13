package chat

// liveness_watch_test.go — A STREAM THAT DIES SILENTLY MUST STILL BE RE-DIALLED.

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// A STREAM WITH NO EVENTS GOES STALE, and a stream that keeps receiving heartbeats does not.
func TestStalenessIsMeasuredFromActivityIncludingHeartbeats(t *testing.T) {
	c := NewController(nil)

	// Pin the wall clock for the whole test: the fixture and streamIsStale must read the SAME
	// millisecond. Without this the "exactly the timeout" case below is a race — one tick between
	// the two reads moves the boundary by a millisecond and the assertion flips. The package runs
	// its tests sequentially (no t.Parallel), and the defer restores the real clock.
	pinned := now()
	real := now
	now = func() int64 { return pinned }
	defer func() { now = real }()

	// Nothing heard for longer than the timeout → stale.
	c.state["c1"] = &convState{streaming: true, lastActivity: now() - askStreamStallTimeout.Milliseconds() - 1}
	if !c.streamIsStale("c1") {
		t.Error("a stream with no event for longer than the timeout is not considered stale — this is the " +
			"streaming bug: the TUI would wait forever while the GUI re-attached")
	}

	// A heartbeat one moment ago → live, however long the turn has been running.
	c.state["c1"] = &convState{streaming: true, lastActivity: now() - 1}
	if c.streamIsStale("c1") {
		t.Error("a stream that just received an event is considered stale — a long-thinking turn would be " +
			"torn down and re-dialled for no reason")
	}

	// Exactly the timeout is still live; the check is strictly greater, so the boundary cannot
	// flicker between two ticks of the watchdog.
	c.state["c1"] = &convState{streaming: true, lastActivity: now() - askStreamStallTimeout.Milliseconds()}
	if c.streamIsStale("c1") {
		t.Error("a stream at exactly the timeout is stale — the boundary should not be inclusive")
	}
}

// A STREAM THAT HAS NOT DELIVERED ITS FIRST EVENT IS NOT STALE.
func TestAStreamThatHasNotStartedIsNotStale(t *testing.T) {
	c := NewController(nil)
	c.state["c1"] = &convState{streaming: true} // lastActivity unset
	if c.streamIsStale("c1") {
		t.Error("a stream whose first event has not arrived is reported stale — it would be re-dialled " +
			"before it ever ran")
	}
}

// SILENCE IS ONLY A FAULT WHILE STREAMING, which is what keeps a finished turn from being re-dialled.
func TestAFinishedTurnIsNeverStale(t *testing.T) {
	c := NewController(nil)
	c.state["c1"] = &convState{streaming: false, lastActivity: now() - 10*askStreamStallTimeout.Milliseconds()}
	if c.streamIsStale("c1") {
		t.Error("a turn that is no longer streaming is reported stale — the watchdog would re-dial a " +
			"completed turn forever")
	}
	if c.streamIsStale("nope") {
		t.Error("an unknown conversation is reported stale")
	}
}

// AND A STALLED STREAM TAKES THE SAME RE-DIAL PATH AS A BROKEN SOCKET.
func TestAStalledStreamGoesReconnectingAndQueuesARedial(t *testing.T) {
	c := NewController(nil)
	cmds := make(chan tea.Cmd, 4) // bounded like the shell's own channel
	c.Bind(&recorder{conn: map[string]bool{}}, cmds)

	// An ACKED, streaming turn that has gone quiet — the operator's situation.
	c.state["c1"] = &convState{
		streaming:      true,
		pendingReplyID: "a1",
		lastActivity:   now() - askStreamStallTimeout.Milliseconds() - 1,
	}
	if !c.streamIsStale("c1") {
		t.Fatal("fixture: the slot is not stale, so this test would measure nothing")
	}

	c.dropStream("c1", 0, errStreamStalled)

	st := c.state["c1"]
	if !st.streaming {
		t.Error("the slot stopped streaming — the server-side collector is still running, so the TUI would " +
			"show the turn as over while the reply was still being produced")
	}
	if !st.reconnecting {
		t.Error("a stalled stream did not go RECONNECTING, so the pane shows no connection banner and the " +
			"operator is left with a bare 'thinking' notice and no explanation")
	}
	if len(cmds) == 0 {
		t.Error("no re-dial command was queued — with a dead socket and no Watch, nothing would ever bring " +
			"the stream back, which is exactly the bug: the turn completed server-side and only reappeared on " +
			"re-entering the conversation")
	}
}

// A STALL BEFORE THE ACK IS TORN DOWN RATHER THAN RE-DIALLED, matching the rule a broken socket
// follows: there is no assistant message to watch, so waiting on one would hang forever.
func TestAStallBeforeTheAckTearsTheTurnDown(t *testing.T) {
	c := NewController(nil)
	cmds := make(chan tea.Cmd, 4)
	c.Bind(&recorder{conn: map[string]bool{}}, cmds)

	c.state["c1"] = &convState{streaming: true, pendingReplyID: "", lastActivity: now()}
	c.dropStream("c1", 0, errStreamStalled)

	if c.state["c1"].streaming {
		t.Error("a pre-ack stream that died left the slot streaming — nothing will ever resolve it, so the " +
			"composer keeps its stop affordance for a turn that is not running")
	}
	if c.state["c1"].reconnecting {
		t.Error("a pre-ack stream was marked RECONNECTING with no assistant message to watch")
	}
}

// THE AGE THE ACTIVITY LINE SHOWS COMES FROM THIS CLOCK, so the two cannot disagree.
func TestSilenceSinceReportsOnlyRealSilence(t *testing.T) {
	c := NewController(nil)

	// No slot at all: no information, not "silent forever".
	if got := c.SilenceSince("unknown"); got != 0 {
		t.Errorf("SilenceSince on an unknown conversation = %v, want 0", got)
	}
	// Present but finished: silence is not a fault once nothing is streaming.
	c.state["c1"] = &convState{streaming: false, lastActivity: now() - time.Minute.Milliseconds()}
	if got := c.SilenceSince("c1"); got != 0 {
		t.Errorf("SilenceSince on a non-streaming conversation = %v, want 0", got)
	}
	// Streaming with no event yet: an unstarted stream is not silence (the same distinction
	// livenessCheck makes, and for the same reason).
	c.state["c1"] = &convState{streaming: true}
	if got := c.SilenceSince("c1"); got != 0 {
		t.Errorf("SilenceSince before the first event = %v, want 0", got)
	}
	// An event just now.
	c.state["c1"] = &convState{streaming: true, lastActivity: now()}
	if got := c.SilenceSince("c1"); got < 0 || got > time.Second {
		t.Errorf("SilenceSince after an immediate event = %v, want a moment", got)
	}
	// A 30s silence reports as ~30s, which is what the notice band renders.
	c.state["c1"] = &convState{streaming: true, lastActivity: now() - 30*time.Second.Milliseconds()}
	if got := c.SilenceSince("c1"); got < 29*time.Second || got > 31*time.Second {
		t.Errorf("SilenceSince after a 30s gap = %v, want ~30s", got)
	}
	// A clock that stepped backwards is not a silence — otherwise the notice would print a negative
	// age, and the watchdog's comparison would invert.
	c.state["c1"] = &convState{streaming: true, lastActivity: now() + time.Hour.Milliseconds()}
	if got := c.SilenceSince("c1"); got != 0 {
		t.Errorf("SilenceSince with a future timestamp = %v, want 0", got)
	}
}
