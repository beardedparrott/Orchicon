package askorchicon

// AC3 regression tests for turn-boundary-queued adapters (scheduler.SessionQueuesTurns, i.e.
// claude). Two layers:
//
//  1. The registry accounting: noteInjection(queuedAsTurn=true) owes exactly one further idle, and
//     absorbQueuedInjection consumes it — so the collector can tell the FIRST turn's idle from the
//     QUEUED turn's idle.
//  2. The collector: a claude-shaped adapter whose queued prompts run as their own turns must not
//     finalize on the first turn's idle when it lands more than injectionIdleGrace (2s) after the
//     injection was accepted; it must wait for the queued turn's own output and idle and collect
//     BOTH turns' text into the one reply.

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// claudeQueuedAdapter is a fake session client on an adapter whose queued prompts run as their OWN
// turns (claude CLI): it declares both queueing capabilities.
type claudeQueuedAdapter struct{ *fakeSessionClient }

func (claudeQueuedAdapter) QueuesPrompts() bool           { return true }
func (claudeQueuedAdapter) QueuedPromptsRunAsTurns() bool { return true }

var (
	_ scheduler.SessionQueuesPrompts = claudeQueuedAdapter{}
	_ scheduler.SessionQueuesTurns   = claudeQueuedAdapter{}
)

// TestNoteInjectionOwedIsAbsorbedOnePerIdle pins the registry half: a queued injection is owed
// exactly one idle, absorbQueuedInjection decrements it, and a second idle has nothing left to
// absorb (the turn is final).
func TestNoteInjectionOwedIsAbsorbedOnePerIdle(t *testing.T) {
	reg := newTurnRegistry()
	token, ok := reg.register("conv_1", "tnt_dev", "msg_1", func(error) {})
	if !ok {
		t.Fatal("register failed")
	}

	// The injection is accepted and counted as owed a turn (queuedAsTurn=true).
	reg.noteInjection("conv_1", token, true)
	if seq := reg.injectionSeq("conv_1", token); seq != 1 {
		t.Fatalf("injection counter = %d, want 1", seq)
	}
	if at := reg.injectionAcceptedAt("conv_1", token); at.IsZero() {
		t.Fatal("injectionAcceptedAt is zero after noteInjection")
	}

	// The FIRST idle (the first turn's own completion) is ABSORBED: it consumes the owed idle, so
	// the collector must keep collecting for the queued turn.
	if absorbed := reg.absorbQueuedInjection("conv_1", token); !absorbed {
		t.Fatal("absorbQueuedInjection did not absorb the owed idle — the collector would finalize on the FIRST turn's idle and drop the queued turn")
	}
	// The QUEUED turn's own idle has nothing left to absorb: the turn is FINAL.
	if absorbed := reg.absorbQueuedInjection("conv_1", token); absorbed {
		t.Fatal("absorbQueuedInjection absorbed a second idle — the turn would never end")
	}
}

// TestAnIdleAfterAnAcceptedInjectionIsAbsorbedForQueuedTurnAdapters pins AC3 end to end: the
// collector runs against a claude-shaped adapter; after an injection is accepted and MORE THAN
// injectionIdleGrace passes, the first turn's idle must NOT finalize the turn — the collector keeps
// waiting and collects the queued turn's text and idle into one reply.
func TestAnIdleAfterAnAcceptedInjectionIsAbsorbedForQueuedTurnAdapters(t *testing.T) {
	fake := &fakeSessionClient{}
	s := &Service{log: slog.Default(), turns: newTurnRegistry()}
	t.Setenv("ORCHICON_ASK_REATTACH_BACKOFF", "1ms")

	token, ok := s.turns.register("conv_1", "tnt_dev", "msg_1", func(error) {})
	if !ok {
		t.Fatal("register failed")
	}

	opts := turnCollectOpts{
		client:                 claudeQueuedAdapter{fake},
		tenantID:               "tnt_dev",
		convID:                 "conv_1",
		token:                  token,
		assistantMsgID:         "msg_1",
		sessionID:              "ses_1",
		modelRef:               "claude/test-model",
		reuseSystem:            "R",
		userMsg:                "first",
		stallNoProgressSeconds: i64(60),
		stall:                  askStallSettings{NudgeMax: i32(2)},
	}

	type collectOut struct {
		reply string
		err   error
	}
	done := make(chan collectOut, 1)
	go func() {
		r, _, _, err := s.collectConversationReply(t.Context(), opts)
		done <- collectOut{r, err}
	}()

	waitForSend(t, fake, 1)

	// Some output from the first turn, then the injection is ACCEPTED: noteInjection with
	// queuedAsTurn=true, exactly what deliverInjection does after a successful send on an adapter
	// that declares QueuedPromptsRunAsTurns (chat.go: the owed count is taken at acceptance).
	fake.sub.feed(busText("ses_1", "working on it"))
	s.turns.noteInjection("conv_1", token, true)
	if seq := s.turns.injectionSeq("conv_1", token); seq != 1 {
		t.Fatalf("injection counter = %d, want 1", seq)
	}

	// THE CRUX: the FIRST turn's idle arrives MORE THAN injectionIdleGrace (2s) after the injection
	// was accepted. The 2s grace below can only defer an idle for as long as the injection is fresh,
	// so on the old code this idle was taken as a stale-but-final completion and the turn closed
	// before the queued prompt ever ran. The owed count must absorb it instead.
	time.Sleep(injectionIdleGrace + 500*time.Millisecond)
	fake.sub.feed(busIdle("ses_1"))
	time.Sleep(500 * time.Millisecond)
	select {
	case o := <-done:
		t.Fatalf("the collector finalized on the FIRST turn's idle (reply=%q err=%v) — the queued turn was dropped", o.reply, o.err)
	default:
	}

	// The QUEUED turn's own output, then its idle. The owed count is spent, so this idle is final —
	// and the reply must carry BOTH turns' text.
	fake.sub.feed(busText("ses_1", "and the logs are clean"))
	fake.sub.feed(busIdle("ses_1"))

	select {
	case o := <-done:
		if o.err != nil {
			t.Fatalf("collect error: %v", o.err)
		}
		if !strings.Contains(o.reply, "working on it") || !strings.Contains(o.reply, "and the logs are clean") {
			t.Errorf("reply = %q, want BOTH turns' output collected", o.reply)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the collector never finalized after the queued turn's idle")
	}
}
