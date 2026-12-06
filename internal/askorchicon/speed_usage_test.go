package askorchicon

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// speed_usage_test.go — AC6: the opencode (serve-backed) Ask row carries speed.
//
// The Ask collector stamps its clock at the send (Begin), on every generated delta (Token) and at the
// step boundary (Done), and the marks ride the step_finish's usage row out through the single mapper
// (aigateway.UsageInputFromRecord). The `now` seam makes the instants exact.

func TestAskOrchiconUsageCarriesSpeed(t *testing.T) {
	base := time.Date(2026, 7, 13, 14, 0, 0, 0, time.UTC)
	first := base.Add(1000 * time.Millisecond)
	fin := base.Add(3000 * time.Millisecond)

	var mu sync.Mutex
	seq := []time.Time{base, first, fin, fin.Add(time.Second)}
	i := 0
	nowSeam := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		v := seq[i]
		i++
		return v
	}

	client := &fakeSessionClient{}
	spy := &spyUsageRecorder{}
	s := &Service{log: slog.Default(), turns: newTurnRegistry(), usageRecorder: spy, now: nowSeam}
	t.Setenv("ORCHICON_ASK_REATTACH_BACKOFF", "1ms")

	opts := turnCollectOpts{
		client: client, tenantID: "tnt_ask", convID: "conv_speed", sessionID: "ses_1",
		reuseSystem: "REUSE_SYSTEM", modelRef: "opencode/deepseek/deepseek-flash", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		// One generated delta fixes TTFT, then the step boundary closes the clock and emits the row.
		client.sub.feed(busDelta("ses_1", "tok"))
		client.sub.feed(busStepFinish("ses_1", map[string]any{
			"input":  float64(120),
			"output": float64(45),
		}, 0.01))
		client.sub.feed(busIdle("ses_1"))
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _, _ = s.collectConversationReply(context.Background(), opts)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("collectConversationReply did not return within 10s")
	}

	got := spy.inputs()
	if len(got) != 1 {
		t.Fatalf("usage samples = %d, want 1 (one step_finish)", len(got))
	}
	in := got[0]

	// Only ONE delta arrived, so LastToken == FirstToken and the decode span is sub-millisecond: the
	// honest answer is NULL, not 0 (speed.Measure drops sub-ms noise).
	if in.DurationMs == nil || *in.DurationMs != 1000 {
		t.Errorf("DurationMs = %v, want 1000 (send→last token)", in.DurationMs)
	}
	if in.TTFTMs == nil || *in.TTFTMs != 1000 {
		t.Errorf("TTFTMs = %v, want 1000 (send→first delta)", in.TTFTMs)
	}
	if in.DecodeMs != nil {
		t.Errorf("DecodeMs = %v, want NULL for a single-delta step", *in.DecodeMs)
	}

}
