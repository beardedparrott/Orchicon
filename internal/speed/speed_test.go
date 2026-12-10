package speed

import (
	"math"
	"testing"
	"time"
)

// Fixed instants for the whole file: an "epoch-ish" base so the numbers are readable and no test
// depends on the wall clock.
var (
	t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at = func(d time.Duration) time.Time { return t0.Add(d) }
)

func ms(v int64) *int64 { return &v }

func f(v float64) *float64 { return &v }

// TestMeasureFixedInstants pins the timestamp reduction with literal numbers: start at 0, first token
// at 400ms, last token at 2400ms.
func TestMeasureFixedInstants(t *testing.T) {
	got := Measure(Marks{
		Start:      at(0),
		FirstToken: at(400 * time.Millisecond),
		LastToken:  at(2400 * time.Millisecond),
	})
	assertIntPtr(t, "DurationMs", got.DurationMs, 2400)
	assertIntPtr(t, "TTFTMs", got.TTFTMs, 400)
	assertIntPtr(t, "DecodeMs", got.DecodeMs, 2000)
}

// TestComputeFixedRates asserts the two tokens/second figures against hand-computed values, and — the
// part that is easy to get wrong — that CACHE-READ tokens are excluded from the prefill numerator.
func TestComputeFixedRates(t *testing.T) {
	in := Input{
		Durations: Durations{
			DurationMs: ms(2400),
			TTFTMs:     ms(400),
			DecodeMs:   ms(2000),
		},
		PromptTokens:     1000, // non-cached input
		CacheReadTokens:  9000, // served from cache: NOT prefilled this request
		CacheWriteTokens: 200,  // prefilled, then written to cache
		CompletionTokens: 500,
		PerRequest:       true,
	}
	got := Compute(in)

	// decode: 500 tokens / 2.000s
	assertFloatPtr(t, "DecodeTPS", got.DecodeTPS, 250)
	// prefill: (1000 + 200) / 0.400s = 3000 tok/s. Counting the cache reads would give 10200/0.4 =
	// 25500, which is the inflation this test exists to catch.
	assertFloatPtr(t, "PrefillTPS", got.PrefillTPS, 3000)
	if got.PrefillTPS != nil && *got.PrefillTPS >= 10000 {
		t.Errorf("PrefillTPS = %v — cache-read tokens look like they were counted in the numerator", *got.PrefillTPS)
	}
	// Durations are passed through untouched by Compute.
	assertIntPtr(t, "DurationMs", got.DurationMs, 2400)
	assertIntPtr(t, "TTFTMs", got.TTFTMs, 400)
	assertIntPtr(t, "DecodeMs", got.DecodeMs, 2000)
}

// TestComputeStreamingOverride covers the tool-gap case: a turn whose row spans several model requests
// reports the summed streaming spans, not first→last, so a shell command running between tokens does
// not get billed to the decoder.
func TestComputeStreamingOverride(t *testing.T) {
	m := Marks{
		Start:      at(0),
		FirstToken: at(400 * time.Millisecond),
		LastToken:  at(6400 * time.Millisecond), // 4s of that is a tool executing
		Streaming:  1500 * time.Millisecond,
	}
	got := Measure(m)
	assertIntPtr(t, "DecodeMs", got.DecodeMs, 1500)
	assertIntPtr(t, "DurationMs", got.DurationMs, 6400)

	res := Compute(Input{Durations: got, CompletionTokens: 300, PerRequest: true})
	assertFloatPtr(t, "DecodeTPS", res.DecodeTPS, 200) // 300 / 1.5s
}

// TestComputeNilAndZeroCases is the honesty table: every input that must yield NULL, and never a 0,
// never an Inf, never a NaN.
func TestComputeNilAndZeroCases(t *testing.T) {
	base := func(d Durations) Input {
		return Input{Durations: d, PromptTokens: 1000, CompletionTokens: 500, PerRequest: true}
	}

	tests := []struct {
		name string
		in   Input
		want Durations // durations after Compute (pass-through)
		dep  *float64  // expected DecodeTPS (nil = must be nil)
		pre  *float64  // expected PrefillTPS (nil = must be nil)
	}{
		{
			name: "no first token (non-streaming) yields nil TTFT and nil decode",
			in: base(Durations{
				DurationMs: ms(2400),
				DecodeMs:   nil, // Measure already refuses without a FirstToken
			}),
			want: Durations{DurationMs: ms(2400)},
			dep:  nil, pre: nil,
		},
		{
			name: "first==last token yields nil decode (zero-duration window)",
			in:   base(Durations{DurationMs: ms(2400), TTFTMs: ms(400), DecodeMs: nil}),
			want: Durations{DurationMs: ms(2400), TTFTMs: ms(400)},
			dep:  nil,
			pre:  f(2500), // prefill is unaffected by a zero decode window: 1000 / 0.4s
		},
		{
			name: "zero completion tokens yields nil decode TPS but a live decode window",
			in: Input{
				Durations:        Durations{DurationMs: ms(2400), TTFTMs: ms(400), DecodeMs: ms(2000)},
				PromptTokens:     1000,
				CompletionTokens: 0,
				PerRequest:       true,
			},
			want: Durations{DurationMs: ms(2400), TTFTMs: ms(400), DecodeMs: ms(2000)},
			dep:  nil,
			pre:  f(2500), // 1000 / 0.4s
		},
		{
			name: "zero prompt tokens yields nil prefill TPS",
			in: Input{
				Durations:        Durations{DurationMs: ms(2400), TTFTMs: ms(400), DecodeMs: ms(2000)},
				PromptTokens:     0,
				CompletionTokens: 500,
				PerRequest:       true,
			},
			want: Durations{DurationMs: ms(2400), TTFTMs: ms(400), DecodeMs: ms(2000)},
			dep:  f(250),
			pre:  nil,
		},
		{
			name: "only cache reads is not a prefill: nil prefill TPS",
			in: Input{
				Durations:        Durations{DurationMs: ms(2400), TTFTMs: ms(400), DecodeMs: ms(2000)},
				CacheReadTokens:  9000,
				CompletionTokens: 500,
				PerRequest:       true,
			},
			want: Durations{DurationMs: ms(2400), TTFTMs: ms(400), DecodeMs: ms(2000)},
			dep:  f(250),
			pre:  nil,
		},
		{
			name: "not a per-request row: prefill TPS nil even with a TTFT (would be fabricated)",
			in: Input{
				Durations:        Durations{DurationMs: ms(2400), TTFTMs: ms(400), DecodeMs: ms(2000)},
				PromptTokens:     1000,
				CompletionTokens: 500,
				PerRequest:       false,
			},
			want: Durations{DurationMs: ms(2400), TTFTMs: ms(400), DecodeMs: ms(2000)},
			dep:  f(250),
			pre:  nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Compute(tc.in)
			assertIntPtr(t, "DurationMs", got.DurationMs, intPtrVal(tc.want.DurationMs))
			assertIntPtr(t, "TTFTMs", got.TTFTMs, intPtrVal(tc.want.TTFTMs))
			assertIntPtr(t, "DecodeMs", got.DecodeMs, intPtrVal(tc.want.DecodeMs))
			assertFloatPtr(t, "DecodeTPS", got.DecodeTPS, floatPtrVal(tc.dep))
			assertFloatPtr(t, "PrefillTPS", got.PrefillTPS, floatPtrVal(tc.pre))
			assertNoPathologicalFloats(t, got)
		})
	}
}

// TestMeasureDegenerateCoversNoDecodeAndBadClock covers the two Marks-level refusals: an adapter that
// declares decode unmeasurable (antigravity), and a clock that moved backwards.
func TestMeasureDegenerateCoversNoDecodeAndBadClock(t *testing.T) {
	t.Run("NoDecode yields nil decode window but keeps duration and TTFT", func(t *testing.T) {
		got := Measure(Marks{
			Start:      at(0),
			FirstToken: at(400 * time.Millisecond),
			LastToken:  at(2400 * time.Millisecond),
			NoDecode:   true,
		})
		assertIntPtr(t, "DurationMs", got.DurationMs, 2400)
		assertIntPtr(t, "TTFTMs", got.TTFTMs, 400)
		assertIntPtr(t, "DecodeMs", got.DecodeMs, 0 /* means nil here */)
		if got.DecodeMs != nil {
			t.Errorf("DecodeMs = %d, want nil — the adapter declared decode unmeasurable", *got.DecodeMs)
		}
	})

	t.Run("LastToken before Start is nil, never negative", func(t *testing.T) {
		got := Measure(Marks{
			Start:      at(2 * time.Second),
			FirstToken: at(3 * time.Second),
			LastToken:  at(1 * time.Second),
		})
		if got.DurationMs != nil {
			t.Errorf("DurationMs = %d, want nil for a backwards clock", *got.DurationMs)
		}
	})

	t.Run("sub-millisecond spans are nil, not 0", func(t *testing.T) {
		got := Measure(Marks{
			Start:      at(0),
			FirstToken: at(500 * time.Microsecond),
			LastToken:  at(900 * time.Microsecond),
		})
		if got.TTFTMs != nil || got.DecodeMs != nil {
			t.Errorf("TTFTMs=%v DecodeMs=%v, want both nil — 0.5ms is measurement noise", got.TTFTMs, got.DecodeMs)
		}
	})

	t.Run("empty marks yield all nil", func(t *testing.T) {
		got := Measure(Marks{})
		if got.DurationMs != nil || got.TTFTMs != nil || got.DecodeMs != nil {
			t.Errorf("Measure(zero Marks) = %+v, want all nil", got)
		}
	})
}

// TestComputeNeverReturnsNonFinite floats is the guard against the whole class of bug where a rate
// becomes +Inf (zero divide) or NaN and then poisons every average taken over the column.
func TestComputeNeverReturnsNonFinite(t *testing.T) {
	inputs := []Input{
		{Durations: Durations{DecodeMs: ms(0), TTFTMs: ms(0)}, PromptTokens: 1, CompletionTokens: 1, PerRequest: true},
		{Durations: Durations{DecodeMs: ms(-5), TTFTMs: ms(-5)}, PromptTokens: 1, CompletionTokens: 1, PerRequest: true},
		{Durations: Durations{DecodeMs: ms(1), TTFTMs: ms(1)}, PromptTokens: 1 << 40, CompletionTokens: 1 << 40, PerRequest: true},
		{},
	}
	for i, in := range inputs {
		got := Compute(in)
		assertNoPathologicalFloats(t, got)
		_ = i
	}
}

// TestClockSingleSpan checks the plain one-request path: Begin, a run of Tokens, Done.
func TestClockSingleSpan(t *testing.T) {
	var c Clock
	c.Begin(at(0))
	if !c.Started() {
		t.Fatal("Started() = false after Begin")
	}
	c.Token(at(400 * time.Millisecond))
	c.Token(at(900 * time.Millisecond))
	c.Token(at(1200 * time.Millisecond))
	m := c.Done(at(1300 * time.Millisecond))

	assertTime(t, "Start", m.Start, at(0))
	assertTime(t, "FirstToken", m.FirstToken, at(400*time.Millisecond))
	assertTime(t, "LastToken", m.LastToken, at(1200*time.Millisecond))
	// With no gap the summed spans ARE last−first, so Measure's fallback and this agree.
	if m.Streaming != 800*time.Millisecond {
		t.Errorf("Streaming = %v, want 800ms for a single-span row", m.Streaming)
	}
	got := Measure(m)
	assertIntPtr(t, "TTFTMs", got.TTFTMs, 400)
	assertIntPtr(t, "DecodeMs", got.DecodeMs, 800)
}

// TestClockTwoSpansExcludesTheToolGap is the claude shape: tokens, a tool executing for seconds, more
// tokens. The decode window must be the SUM OF THE SPANS, and the duration must still cover the gap.
func TestClockTwoSpansExcludesTheToolGap(t *testing.T) {
	var c Clock
	c.Begin(at(0))
	c.Token(at(400 * time.Millisecond))
	c.Token(at(600 * time.Millisecond)) // first span = 200ms
	c.Gap()                             // tool executes for 5s
	c.Token(at(5600 * time.Millisecond))
	c.Token(at(5800 * time.Millisecond)) // second span = 200ms
	m := c.Done(at(5900 * time.Millisecond))

	if m.Streaming != 400*time.Millisecond {
		t.Errorf("Streaming = %v, want 400ms (two 200ms spans, the 5s tool gap excluded)", m.Streaming)
	}
	got := Measure(m)
	assertIntPtr(t, "DurationMs", got.DurationMs, 5800)
	assertIntPtr(t, "TTFTMs", got.TTFTMs, 400)
	assertIntPtr(t, "DecodeMs", got.DecodeMs, 400)
}

// TestClockNoTokenFallsBackToCompletionInstant covers the CLI that only reports a final total: no
// delta was ever observable, so TTFT and decode are NULL while the completion time still is not.
func TestClockNoTokenFallsBackToCompletionInstant(t *testing.T) {
	var c Clock
	c.Begin(at(0))
	m := c.Done(at(2400 * time.Millisecond))
	assertTime(t, "LastToken", m.LastToken, at(2400*time.Millisecond))
	if !m.FirstToken.IsZero() {
		t.Error("FirstToken was set although no token was observed")
	}
	got := Measure(m)
	assertIntPtr(t, "DurationMs", got.DurationMs, 2400)
	if got.TTFTMs != nil || got.DecodeMs != nil {
		t.Errorf("TTFTMs=%v DecodeMs=%v, want nil — nothing was streamed", got.TTFTMs, got.DecodeMs)
	}
}

// TestClockResetBetweenRows guards the reuse case: an adapter that embeds a Clock must not carry the
// previous request's start into the next row.
func TestClockResetBetweenRows(t *testing.T) {
	var c Clock
	c.Begin(at(0))
	c.Token(at(10 * time.Millisecond))
	c.Done(at(20 * time.Millisecond))
	c.Reset()
	if c.Started() {
		t.Fatal("Started() = true after Reset")
	}
	c.Begin(at(time.Second))
	c.Token(at(1100 * time.Millisecond))
	m := c.Done(at(1200 * time.Millisecond))
	assertTime(t, "Start", m.Start, at(time.Second))
	got := Measure(m)
	assertIntPtr(t, "TTFTMs", got.TTFTMs, 100)
}

// TestOfCombinesMeasureAndCompute.
func TestOfCombinesMeasureAndCompute(t *testing.T) {
	got := Of(Marks{
		Start:      at(0),
		FirstToken: at(400 * time.Millisecond),
		LastToken:  at(2400 * time.Millisecond),
	}, Input{PromptTokens: 1000, CacheWriteTokens: 200, CacheReadTokens: 9000, CompletionTokens: 500, PerRequest: true})
	assertFloatPtr(t, "DecodeTPS", got.DecodeTPS, 250)
	assertFloatPtr(t, "PrefillTPS", got.PrefillTPS, 3000)
}

// --- assertions ---

func assertIntPtr(t *testing.T, name string, got *int64, want int64) {
	t.Helper()
	if want == 0 {
		if got != nil {
			t.Errorf("%s = %d, want nil", name, *got)
		}
		return
	}
	if got == nil {
		t.Errorf("%s = nil, want %d", name, want)
		return
	}
	if *got != want {
		t.Errorf("%s = %d, want %d", name, *got, want)
	}
}

func assertFloatPtr(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if want == 0 {
		if got != nil {
			t.Errorf("%s = %v, want nil", name, *got)
		}
		return
	}
	if got == nil {
		t.Errorf("%s = nil, want %v", name, want)
		return
	}
	if math.Abs(*got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", name, *got, want)
	}
}

func assertNoPathologicalFloats(t *testing.T, r Result) {
	t.Helper()
	for name, v := range map[string]*float64{"DecodeTPS": r.DecodeTPS, "PrefillTPS": r.PrefillTPS} {
		if v == nil {
			continue
		}
		if math.IsNaN(*v) || math.IsInf(*v, 0) || *v <= 0 {
			t.Errorf("%s = %v — a rate must be finite and positive, or nil", name, *v)
		}
	}
}

func assertTime(t *testing.T, name string, got, want time.Time) {
	t.Helper()
	if !got.Equal(want) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func intPtrVal(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func floatPtrVal(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}
