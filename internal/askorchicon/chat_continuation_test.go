package askorchicon

import (
	"log/slog"
	"testing"
	"time"
)

// runContinuation drives the collector: feed(1) is delivered after the first send is accepted; if
// second != nil it is delivered after a second send (the continuation). Returns reply + the sends.
func runContinuation(t *testing.T, first, second func(f *fakeBusSub), wantSends int) (string, []sentMessage) {
	t.Helper()
	client := &fakeSessionClient{}
	opts := turnCollectOpts{client: client, sessionID: "ses_1", reuseSystem: "R", modelRef: "opencode/x/y", userMsg: "hello"}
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
	waitForSend(t, client, 1)
	first(client.sub)
	if second != nil {
		waitForSend(t, client, 2)
		second(client.sub)
	}
	select {
	case o := <-done:
		if o.err != nil {
			t.Fatalf("collect: %v", o.err)
		}
		client.mu.Lock()
		defer client.mu.Unlock()
		if len(client.sendCalls) != wantSends {
			t.Fatalf("sends = %d, want %d: %+v", len(client.sendCalls), wantSends, client.sendCalls)
		}
		return o.reply, append([]sentMessage(nil), client.sendCalls...)
	case <-time.After(10 * time.Second):
		t.Fatal("collector did not return")
	}
	return "", nil
}

// A turn that goes idle straight after a tool result is re-prompted ONCE, and the continuation's
// answer is the turn's answer.
func TestTurnEndedOnToolResultIsReprompted(t *testing.T) {
	reply, sends := runContinuation(t,
		func(f *fakeBusSub) {
			f.feed(busToolWithArgs("ses_1", "read", map[string]any{"path": "a"}))
			f.feed(busIdle("ses_1"))
		},
		func(f *fakeBusSub) {
			f.feed(busText("ses_1", "here is the answer"))
			f.feed(busIdle("ses_1"))
		}, 2)
	if reply != "here is the answer" {
		t.Errorf("reply = %q", reply)
	}
	if sends[1].text != endedOnToolContinuationPrompt || sends[1].sessionID != "ses_1" {
		t.Errorf("continuation send = %+v", sends[1])
	}
}

// The budget is one: a model that stops again after the re-prompt ends the turn, no loop.
func TestTurnContinuationIsBounded(t *testing.T) {
	end := func(f *fakeBusSub) {
		f.feed(busToolWithArgs("ses_1", "read", map[string]any{"path": "a"}))
		f.feed(busIdle("ses_1"))
	}
	runContinuation(t, end, end, 2)
}

// Text after the tool means the turn answered: no re-prompt.
func TestTurnEndedWithTextIsNotReprompted(t *testing.T) {
	reply, _ := runContinuation(t, func(f *fakeBusSub) {
		f.feed(busToolWithArgs("ses_1", "read", map[string]any{"path": "a"}))
		f.feed(busText("ses_1", "done"))
		f.feed(busIdle("ses_1"))
	}, nil, 1)
	if reply != "done" {
		t.Errorf("reply = %q", reply)
	}
}

// ask_user legitimately ends a turn.
func TestTurnEndedOnAskUserIsNotReprompted(t *testing.T) {
	runContinuation(t, func(f *fakeBusSub) {
		f.feed(busToolWithArgs("ses_1", "mcp_orchicon_ask_user", map[string]any{}))
		f.feed(busIdle("ses_1"))
	}, nil, 1)
}

// The guard can be disabled.
func TestTurnContinuationDisabledByEnv(t *testing.T) {
	t.Setenv("ORCHICON_ASK_ENDED_ON_TOOL_CONTINUATIONS", "0")
	runContinuation(t, func(f *fakeBusSub) {
		f.feed(busToolWithArgs("ses_1", "read", map[string]any{}))
		f.feed(busIdle("ses_1"))
	}, nil, 1)
}
