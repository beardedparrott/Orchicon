package orchicon

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// speed_drain_test.go — AC6: the orchicon-native worker AND Ask rows carry speed.
//
// The worker stamps its per-turn clock inside drain (Begin at the request hand-off, Token on every
// generated delta, Done at the stream's end); the Ask round stamps inside drainOneRound and the marks
// ride the Finish event's Usage out to askUsageSink. The `now` seam makes the instants exact.

// speedTurnStream is a scripted TurnStream: it emits the given events then ends.
type speedTurnStream struct {
	events []Event
	i      int
}

func (s *speedTurnStream) Next(context.Context) (Event, bool, error) {
	if s.i >= len(s.events) {
		return nil, false, nil
	}
	e := s.events[s.i]
	s.i++
	return e, true, nil
}

func (s *speedTurnStream) Close() error { return nil }

func speedDrainSession(t *testing.T, seq []time.Time) *Session {
	t.Helper()
	tr, err := openTranscript(filepath.Join(t.TempDir(), "s.jsonl"))
	if err != nil {
		t.Fatalf("openTranscript: %v", err)
	}
	i := 0
	return &Session{
		id:         "exec_speed",
		log:        testLogger(),
		output:     &strings.Builder{},
		pm:         newProgressMonitor("exec_speed", stallWindows{}),
		transcript: tr,
		now: func() time.Time {
			v := seq[i]
			i++
			return v
		},
	}
}

// TestOrchiconWorkerDrainCarriesTiming drives one worker turn — two text deltas then Finish — through
// the real drain loop and asserts the turn's Usage carries exact marks, and that the single mapper's
// reduction of them yields non-nil duration/ttft/decode milliseconds.
func TestOrchiconWorkerDrainCarriesTiming(t *testing.T) {
	base := time.Date(2026, 7, 13, 14, 0, 0, 0, time.UTC)
	first := base.Add(400 * time.Millisecond)
	second := base.Add(900 * time.Millisecond)
	fin := base.Add(1500 * time.Millisecond)

	s := speedDrainSession(t, []time.Time{first, second, fin})
	var clk speed.Clock
	clk.Begin(base) // the request hand-off stamp Run would have made

	_, _, _, _, usage, err := s.drain(context.Background(), &recordedCallback{}, &speedTurnStream{events: []Event{
		TextDelta{Text: "he"},
		TextDelta{Text: "llo"},
		Finish{StopReason: StopReason("stop"), Usage: Usage{InputTokens: 100, OutputTokens: 50}},
	}}, &clk)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}

	tm := usage.Timing
	if !tm.Start.Equal(base) {
		t.Errorf("Timing.Start = %v, want %v", tm.Start, base)
	}
	if !tm.FirstToken.Equal(first) {
		t.Errorf("Timing.FirstToken = %v, want %v", tm.FirstToken, first)
	}
	if !tm.LastToken.Equal(second) {
		t.Errorf("Timing.LastToken = %v, want the last generated token %v", tm.LastToken, second)
	}

	d := speed.Measure(tm)
	if d.DurationMs == nil || *d.DurationMs != 900 {
		t.Errorf("DurationMs = %v, want 900", d.DurationMs)
	}
	if d.TTFTMs == nil || *d.TTFTMs != 400 {
		t.Errorf("TTFTMs = %v, want 400", d.TTFTMs)
	}
	if d.DecodeMs == nil || *d.DecodeMs <= 0 {
		t.Errorf("DecodeMs = %v, want a positive decode window", d.DecodeMs)
	}
}

// TestOrchiconWorkerDrainWithoutActivityIsNull: a turn that streamed no deltas still records its
// usage, but every speed window lands NULL — never a fabricated zero.
func TestOrchiconWorkerDrainWithoutActivityIsNull(t *testing.T) {
	s := &Session{log: testLogger()}
	var clk speed.Clock // never Begun: Start stays zero

	_, _, _, _, usage, err := s.drain(context.Background(), &recordedCallback{}, &speedTurnStream{events: []Event{
		Finish{StopReason: StopReason("stop"), Usage: Usage{InputTokens: 10, OutputTokens: 5}},
	}}, &clk)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}

	tm := usage.Timing
	if !tm.Start.IsZero() || !tm.FirstToken.IsZero() {
		t.Errorf("Timing = %+v, want zero marks", tm)
	}
	d := speed.Measure(tm)
	if d.DurationMs != nil || d.TTFTMs != nil || d.DecodeMs != nil {
		t.Errorf("durations = %+v, want all NULL", d)
	}
}

// TestOrchiconAskRoundCarriesTiming drives one Ask round through drainOneRound and then the REAL
// askUsageSink, asserting the recorded row carries the round's marks end to end.
func TestOrchiconAskRoundCarriesTiming(t *testing.T) {
	base := time.Date(2026, 7, 13, 14, 0, 0, 0, time.UTC)
	first := base.Add(300 * time.Millisecond)
	second := base.Add(700 * time.Millisecond)
	fin := base.Add(1200 * time.Millisecond)

	var got []scheduler.UsageRecord
	b := &NativeBridge{log: testLogger()}
	// The seam serves the drain's stamps in order.
	seq := []time.Time{first, second, fin}
	i := 0
	b.now = func() time.Time {
		v := seq[i]
		i++
		return v
	}
	b.usageRecorder = func(_ context.Context, r scheduler.UsageRecord) error {
		got = append(got, r)
		return nil
	}

	var clk speed.Clock
	clk.Begin(base)
	var reply, reasoning, rr strings.Builder
	roundDone, _, usage, aborted := b.drainOneRound(context.Background(), newChatBus(),
		&speedTurnStream{events: []Event{
			TextDelta{Text: "he"},
			TextDelta{Text: "llo"},
			Finish{StopReason: StopReason("stop"), Usage: Usage{InputTokens: 100, OutputTokens: 50}},
		}},
		&reply, &reasoning, &rr, &clk)
	if !roundDone || aborted {
		t.Fatalf("roundDone=%v aborted=%v, want a completed round", roundDone, aborted)
	}

	sink := b.askUsageSink(nil, "tnt_dev", "conv-1", "ses-1", "orchicon/deepseek/deepseek-flash", "deepseek", "deepseek-flash")
	if sink == nil {
		t.Fatal("a wired recorder must produce a sink")
	}
	sink(context.Background(), usage)

	if len(got) != 1 {
		t.Fatalf("recorded %d samples, want 1", len(got))
	}
	tm := got[0].Timing
	if !tm.Start.Equal(base) {
		t.Errorf("Timing.Start = %v, want %v", tm.Start, base)
	}
	if !tm.FirstToken.Equal(first) {
		t.Errorf("Timing.FirstToken = %v, want %v", tm.FirstToken, first)
	}
	d := speed.Measure(tm)
	if d.DurationMs == nil || *d.DurationMs != 700 {
		t.Errorf("DurationMs = %v, want 700", d.DurationMs)
	}
	if d.TTFTMs == nil || *d.TTFTMs != 300 {
		t.Errorf("TTFTMs = %v, want 300", d.TTFTMs)
	}
	if d.DecodeMs == nil || *d.DecodeMs <= 0 {
		t.Errorf("DecodeMs = %v, want a positive decode window", d.DecodeMs)
	}
}

// TestOrchiconWorkerDrainServerTimingOverlaysBufferedToolCall verifies that server-reported
// prefill/decode durations (e.g. Ollama's prompt_eval_duration and eval_duration) prevent a
// buffered ToolCall at the end of a turn from collapsing decode to a few milliseconds.
func TestOrchiconWorkerDrainServerTimingOverlaysBufferedToolCall(t *testing.T) {
	base := time.Date(2026, 7, 13, 14, 0, 0, 0, time.UTC)
	atEnd := base.Add(20 * time.Second)
	fin := atEnd.Add(5 * time.Millisecond)

	s := speedDrainSession(t, []time.Time{atEnd, fin})
	var clk speed.Clock
	clk.Begin(base)

	_, _, _, calls, usage, err := s.drain(context.Background(), &recordedCallback{}, &speedTurnStream{events: []Event{
		ToolCall{Index: 0, ToolCallID: "call_1", Name: "bash", ArgsJSON: `{"cmd":"ls"}`},
		Finish{
			StopReason: StopToolUse,
			Usage: Usage{
				InputTokens:   80000,
				OutputTokens:  1200,
				ServerPrefill: 2 * time.Second,
				ServerDecode:  18 * time.Second,
			},
		},
	}}, &clk)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}

	d := speed.Measure(usage.Timing)
	if d.TTFTMs == nil || *d.TTFTMs != 2000 {
		t.Errorf("TTFTMs = %v, want 2000", d.TTFTMs)
	}
	if d.DecodeMs == nil || *d.DecodeMs != 18000 {
		t.Errorf("DecodeMs = %v, want 18000", d.DecodeMs)
	}
	if d.DurationMs == nil || *d.DurationMs < 20000 {
		t.Errorf("DurationMs = %v, want >= 20000", d.DurationMs)
	}
}
