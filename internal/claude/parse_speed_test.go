package claude

import (
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/adapter"
	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// parse_speed_test.go — AC6: the claude worker row carries speed.
//
// claude's row is emitted once, on the terminal `result`, and its marks come from the turn's clock:
// Begin at the stdin write (noteBegin), Token on every generated delta, Done at the result. The
// `now` seam makes the instants exact; noteBegin takes its instant explicitly.

// TestClaudeWorkerTurnCarriesTiming drives one turn — begin, one assistant text delta, terminal result —
// through the real Handle path and asserts the recorded row's Timing.
func TestClaudeWorkerTurnCarriesTiming(t *testing.T) {
	base := time.Date(2026, 7, 13, 14, 0, 0, 0, time.UTC)
	first := base.Add(400 * time.Millisecond)
	second := base.Add(900 * time.Millisecond)
	fin := base.Add(1500 * time.Millisecond)

	m, rec := newTestMapper(t, scheduler.ExecutionManifest{ModelRef: "claude/anthropic/claude-test"})
	seq := []time.Time{first, second, fin}
	i := 0
	m.now = func() time.Time {
		v := seq[i]
		i++
		return v
	}
	m.noteBegin(base)

	feed(t, m,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}`,
		claudeResultUsage,
	)

	if len(rec.usage) != 1 {
		t.Fatalf("usage records = %d, want 1", len(rec.usage))
	}
	tm := rec.usage[0].Timing
	if !tm.Start.Equal(base) {
		t.Errorf("Timing.Start = %v, want %v", tm.Start, base)
	}
	if !tm.FirstToken.Equal(first) {
		t.Errorf("Timing.FirstToken = %v, want %v", tm.FirstToken, first)
	}
	// LastToken is the last GENERATED token, not the terminal-result instant (speed.Clock.Done only
	// falls back to its argument when no token was ever observed).
	if !tm.LastToken.Equal(second) {
		t.Errorf("Timing.LastToken = %v, want the last token %v", tm.LastToken, second)
	}

	d := speed.Measure(tm)
	if d.DurationMs == nil || *d.DurationMs != 900 {
		t.Errorf("DurationMs = %v, want 900", d.DurationMs)
	}
	if d.TTFTMs == nil || *d.TTFTMs != 400 {
		t.Errorf("TTFTMs = %v, want 400", d.TTFTMs)
	}
	if d.DecodeMs == nil || *d.DecodeMs != 500 {
		t.Errorf("DecodeMs = %v, want 500", d.DecodeMs)
	}

	// The declaration: claude measures TTFT and decode, but its row aggregates the whole tool loop,
	// so a prefill RATE would be fabricated — PerRequest must stay false.
	sup, ok := adapter.TimingSupportFor(adapter.KindClaude)
	if !ok || !sup.TTFT || !sup.Decode || sup.PerRequest {
		t.Errorf("claude timing support = %+v ok=%v, want TTFT+Decode measured and PerRequest false", sup, ok)
	}
}

// TestClaudeWorkerTurnWithoutBeginIsNull: a terminal result with no clock start recorded (no stdin
// write stamped) still records tokens, but every speed window lands NULL.
func TestClaudeWorkerTurnWithoutBeginIsNull(t *testing.T) {
	m, rec := newTestMapper(t, scheduler.ExecutionManifest{ModelRef: "claude/anthropic/claude-test"})
	m.now = func() time.Time { return time.Date(2026, 7, 13, 14, 0, 5, 0, time.UTC) }

	feed(t, m, claudeResultUsage)

	if len(rec.usage) != 1 {
		t.Fatalf("usage records = %d, want 1", len(rec.usage))
	}
	tm := rec.usage[0].Timing
	if !tm.Start.IsZero() || !tm.FirstToken.IsZero() {
		t.Errorf("Timing = %+v, want zero marks", tm)
	}
	d := speed.Measure(tm)
	if d.DurationMs != nil || d.TTFTMs != nil || d.DecodeMs != nil {
		t.Errorf("durations = %+v, want all NULL", d)
	}
}
