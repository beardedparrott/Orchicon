package antigravity

import (
	"context"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// speed_capture_test.go — AC6: the antigravity worker AND Ask rows carry speed.
//
// agy's ACP stream gives the first chunk time (noteToken on every session/update chunk) and the
// PromptResult closes the completion window — but the decode RATE is deliberately NULL: agy runs many
// internal model requests per prompt and does not stream tool-call arguments, so a chunk-span decode
// would be fabricated. finishTiming sets NoDecode, and these tests pin that contract.

func TestAntigravityWorkerTurnCarriesTiming(t *testing.T) {
	base := time.Date(2026, 7, 13, 14, 0, 0, 0, time.UTC)
	first := base.Add(500 * time.Millisecond)
	second := base.Add(1100 * time.Millisecond)
	fin := base.Add(2000 * time.Millisecond)

	h := newHarness(t)
	var recorded []scheduler.UsageRecord
	m := NewMapper("exe_ag_speed", h.cbs, MapperDeps{
		TenantID:      "tnt_ag",
		ExecDir:       h.worktree,
		Model:         "gemini-test",
		Manifest:      h.manifest,
		AuthMethod:    "oauth-personal",
		Log:           quiet(),
		UsageRecorder: func(_ context.Context, rec scheduler.UsageRecord) error { recorded = append(recorded, rec); return nil },
	})
	seq := []time.Time{first, second, fin}
	i := 0
	m.now = func() time.Time {
		v := seq[i]
		i++
		return v
	}

	m.noteBegin(base)
	m.noteToken()
	m.noteToken()
	m.RecordTurn(context.Background(), &acp.PromptResult{
		Usage: acp.Usage{InputTokens: 100, OutputTokens: 50, TotalTokens: 150},
	})

	if len(recorded) != 1 {
		t.Fatalf("usage rows = %d, want 1", len(recorded))
	}
	tm := recorded[0].Timing
	if !tm.Start.Equal(base) {
		t.Errorf("Timing.Start = %v, want %v", tm.Start, base)
	}
	if !tm.FirstToken.Equal(first) {
		t.Errorf("Timing.FirstToken = %v, want %v", tm.FirstToken, first)
	}
	if !tm.LastToken.Equal(second) {
		t.Errorf("Timing.LastToken = %v, want the last chunk %v", tm.LastToken, second)
	}

	d := speed.Measure(tm)
	if d.DurationMs == nil || *d.DurationMs != 1100 {
		t.Errorf("DurationMs = %v, want 1100", d.DurationMs)
	}
	if d.TTFTMs == nil || *d.TTFTMs != 500 {
		t.Errorf("TTFTMs = %v, want 500", d.TTFTMs)
	}
	// THE DECLARED NULL: agy cannot honestly expose a decode rate (many internal model requests per
	// prompt, no streamed tool-call arguments), so decode is NULL by declaration — never fabricated.
	if d.DecodeMs != nil {
		t.Errorf("DecodeMs = %v, want NULL (NoDecode declared for antigravity)", *d.DecodeMs)
	}
}

// TestAntigravityWorkerTurnWithoutClockIsNull: a turn with no clock activity still records its tokens,
// but every speed window lands NULL.
func TestAntigravityWorkerTurnWithoutClockIsNull(t *testing.T) {
	h := newHarness(t)
	var recorded []scheduler.UsageRecord
	m := NewMapper("exe_ag_null", h.cbs, MapperDeps{
		TenantID:      "tnt_ag",
		ExecDir:       h.worktree,
		Model:         "gemini-test",
		Manifest:      h.manifest,
		AuthMethod:    "oauth-personal",
		Log:           quiet(),
		UsageRecorder: func(_ context.Context, rec scheduler.UsageRecord) error { recorded = append(recorded, rec); return nil },
	})

	m.RecordTurn(context.Background(), &acp.PromptResult{
		Usage: acp.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
	})

	if len(recorded) != 1 {
		t.Fatalf("usage rows = %d, want 1", len(recorded))
	}
	tm := recorded[0].Timing
	if !tm.Start.IsZero() || !tm.FirstToken.IsZero() {
		t.Errorf("Timing = %+v, want zero marks", tm)
	}
	d := speed.Measure(tm)
	if d.DurationMs != nil || d.TTFTMs != nil || d.DecodeMs != nil {
		t.Errorf("durations = %+v, want all NULL", d)
	}
}

// TestAntigravityAskTurnCarriesTiming drives the Ask mapper's real timing chain — noteBegin, the
// per-chunk noteToken stamps, finishTiming — and asserts the recorded row's marks.
func TestAntigravityAskTurnCarriesTiming(t *testing.T) {
	base := time.Date(2026, 7, 13, 14, 0, 0, 0, time.UTC)
	first := base.Add(600 * time.Millisecond)
	second := base.Add(1400 * time.Millisecond)
	fin := base.Add(2500 * time.Millisecond)

	var got []scheduler.UsageRecord
	b := New(quiet())
	b.SetUsageRecorder(func(_ context.Context, rec scheduler.UsageRecord) error { got = append(got, rec); return nil })
	m := newAskMapper(b, "conv_ag_speed")
	seq := []time.Time{first, second, fin}
	i := 0
	m.now = func() time.Time {
		v := seq[i]
		i++
		return v
	}

	m.noteBegin(base)
	m.noteToken()
	m.noteToken()
	// recordUsage needs a session only for model/project/tenant lookups; zero values are fine.
	m.recordUsage(context.Background(), &askSession{}, &acp.PromptResult{
		Usage: acp.Usage{InputTokens: 100, OutputTokens: 50, TotalTokens: 150},
	}, 0, 0, m.finishTiming())

	if len(got) != 1 {
		t.Fatalf("usage rows = %d, want 1", len(got))
	}
	tm := got[0].Timing
	if !tm.Start.Equal(base) {
		t.Errorf("Timing.Start = %v, want %v", tm.Start, base)
	}
	if !tm.FirstToken.Equal(first) {
		t.Errorf("Timing.FirstToken = %v, want %v", tm.FirstToken, first)
	}
	d := speed.Measure(tm)
	if d.DurationMs == nil || *d.DurationMs != 1400 {
		t.Errorf("DurationMs = %v, want 1400", d.DurationMs)
	}
	if d.TTFTMs == nil || *d.TTFTMs != 600 {
		t.Errorf("TTFTMs = %v, want 600", d.TTFTMs)
	}
	if d.DecodeMs != nil {
		t.Errorf("DecodeMs = %v, want NULL (NoDecode declared for antigravity)", *d.DecodeMs)
	}
}
