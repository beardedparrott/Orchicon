package opencode

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// speed_capture_test.go — AC6: the opencode worker row carries speed.
//
// The worker's capture chain is: execStreamState stamps a speed.Clock (step_start → first token →
// step_finish), the step_finish event drives parseEvent → recordUsage, and the record rides its
// Timing out to the recorder. These tests drive the REAL chain — the clock seam stands in for the
// wall clock only, so the instants are exact and the assertions are deterministic.

func speedTestAdapter(t *testing.T, recs *[]scheduler.UsageRecord) *Adapter {
	t.Helper()
	a := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.SetUsageRecorder(func(_ context.Context, r scheduler.UsageRecord) error {
		*recs = append(*recs, r)
		return nil
	})
	return a
}

// TestOpencodeWorkerStepCarriesTiming drives one complete step — start, two generated tokens, finish —
// through the real clock and the real recordUsage, and asserts the recorded row's Timing reduces to
// non-nil duration/ttft/decode milliseconds.
func TestOpencodeWorkerStepCarriesTiming(t *testing.T) {
	base := time.Date(2026, 7, 13, 14, 0, 0, 0, time.UTC)
	instants := []time.Time{
		base,                                // step_start
		base.Add(300 * time.Millisecond),    // first token
		base.Add(900 * time.Millisecond),    // second token
		base.Add(2 * time.Second),           // step_finish
	}
	i := 0
	stats := &execStreamState{clockNowFunc: func() time.Time {
		v := instants[i]
		i++
		return v
	}}
	stats.noteStepStart()
	stats.noteToken()
	stats.noteToken()

	var recs []scheduler.UsageRecord
	a := speedTestAdapter(t, &recs)
	a.parseEvent(context.Background(),
		db.ExecutionRow{ID: "exec_oc_speed", TenantID: "tnt_oc"},
		scheduler.ExecutionManifest{ModelRef: "opencode/anthropic/claude-test", WorkerID: "wrk_oc"},
		map[string]any{"type": "step_finish", "part": map[string]any{
			"tokens": map[string]any{"input": float64(100), "output": float64(50)},
			"cost":   float64(0.01),
		}},
		nil, nil, &strings.Builder{}, nil, new(int), stats, nil)

	if len(recs) != 1 {
		t.Fatalf("usage records = %d, want 1", len(recs))
	}
	tm := recs[0].Timing
	if !tm.Start.Equal(base) {
		t.Errorf("Timing.Start = %v, want %v", tm.Start, base)
	}
	if !tm.FirstToken.Equal(instants[1]) {
		t.Errorf("Timing.FirstToken = %v, want %v", tm.FirstToken, instants[1])
	}
	// When tokens WERE observed, LastToken is the last generated token, not the step_finish arrival:
	// the finish instant is overhead, not generation (speed.Clock.Done's documented contract).
	if !tm.LastToken.Equal(instants[2]) {
		t.Errorf("Timing.LastToken = %v, want the last token %v", tm.LastToken, instants[2])
	}

	// The reduction the single mapper performs: all three windows were observed.
	d := speed.Measure(tm)
	if d.DurationMs == nil || *d.DurationMs != 900 {
		t.Errorf("DurationMs = %v, want 900", d.DurationMs)
	}
	if d.TTFTMs == nil || *d.TTFTMs != 300 {
		t.Errorf("TTFTMs = %v, want 300", d.TTFTMs)
	}
	if d.DecodeMs == nil || *d.DecodeMs != 600 {
		t.Errorf("DecodeMs = %v, want 600", d.DecodeMs)
	}
}

// TestOpencodeWorkerStepWithoutClockActivityIsNull is the NULL half: a step whose stream produced no
// observable instants (no step_start, no deltas) still records its tokens, but the speed columns are
// NULL — never a fabricated zero.
func TestOpencodeWorkerStepWithoutClockActivityIsNull(t *testing.T) {
	var recs []scheduler.UsageRecord
	a := speedTestAdapter(t, &recs)
	stats := &execStreamState{} // no clock activity at all

	a.parseEvent(context.Background(),
		db.ExecutionRow{ID: "exec_oc_null", TenantID: "tnt_oc"},
		scheduler.ExecutionManifest{ModelRef: "opencode/anthropic/claude-test"},
		map[string]any{"type": "step_finish", "part": map[string]any{
			"tokens": map[string]any{"input": float64(10), "output": float64(5)},
			"cost":   float64(0.0),
		}},
		nil, nil, &strings.Builder{}, nil, new(int), stats, nil)

	if len(recs) != 1 {
		t.Fatalf("usage records = %d, want 1", len(recs))
	}
	if !recs[0].Timing.Start.IsZero() || !recs[0].Timing.FirstToken.IsZero() {
		t.Errorf("Timing = %+v, want zero marks", recs[0].Timing)
	}
	d := speed.Measure(recs[0].Timing)
	if d.DurationMs != nil || d.TTFTMs != nil || d.DecodeMs != nil {
		t.Errorf("durations = %+v, want all NULL for an unmeasured step", d)
	}
}
