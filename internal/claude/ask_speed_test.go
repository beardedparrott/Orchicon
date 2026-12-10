package claude

import (
	"context"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/speed"
)

// ask_speed_test.go — AC6: the claude Ask row carries speed.
//
// The Ask path stamps noteBegin at the stdin write and noteToken on every generated delta; the marks
// ride out on the terminal `result` through recordTurnUsage. noteBegin takes an explicit instant, so
// the start is exact; the delta stamps use the wall clock, hence the deliberately-past begin.

const askResultWithUsage = `{"type":"result","subtype":"success","result":"done","is_error":false,` +
	`"num_turns":1,"total_cost_usd":0.001,"usage":{"input_tokens":10,"output_tokens":5}}`

func TestClaudeAskTurnCarriesTiming(t *testing.T) {
	sink := &usageSink{}
	s := newUsageSession(sink)

	begin := time.Now().Add(-80 * time.Millisecond)
	s.noteBegin(begin)
	s.handleLine(context.Background(), []byte(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}}`))
	s.handleLine(context.Background(), []byte(askResultWithUsage))

	if len(sink.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(sink.rows))
	}
	tm := sink.rows[0].Timing
	if !tm.Start.Equal(begin) {
		t.Errorf("Timing.Start = %v, want the stdin-write instant %v", tm.Start, begin)
	}
	if tm.FirstToken.IsZero() {
		t.Error("Timing.FirstToken is zero — the text delta was not stamped")
	}

	// The begin is 80ms in the past and the delta arrived after it, so duration and TTFT are real;
	// decode is not asserted (a single delta gives a sub-millisecond span, honestly NULL).
	d := speed.Measure(tm)
	if d.DurationMs == nil || *d.DurationMs < 50 {
		t.Errorf("DurationMs = %v, want a real (>=50ms) value", d.DurationMs)
	}
	if d.TTFTMs == nil || *d.TTFTMs < 50 {
		t.Errorf("TTFTMs = %v, want a real (>=50ms) value", d.TTFTMs)
	}
}
