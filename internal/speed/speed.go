// Package speed is the ONE place where request speed is measured and reduced to numbers.
//
// WHY A LEAF PACKAGE. Speed telemetry is needed by every adapter (opencode, orchicon-native, claude,
// antigravity), by the usage write path (internal/aigateway), by the scheduler record that carries it,
// and by the clients that render it. Those packages import each other in a graph where `scheduler` must
// not depend on `aigateway`, so the math lives here instead: this package imports only `time` and
// `math`, so anybody can import it and nothing can cycle.
//
// THE DIVISION OF LABOUR:
//
//   - Adapters observe INSTANTS into a Clock and hand out a Marks. They never do arithmetic — an
//     adapter that "helpfully" converts a duration to milliseconds is how the same turn ends up with
//     two different numbers depending on who read it.
//   - Measure reduces a Marks to nullable milliseconds (DurationMs, TTFTMs, DecodeMs).
//   - Compute turns milliseconds plus token counts into tokens/second for decode and prefill.
//
// NULL MEANS NOT MEASURED. Every duration and every rate is a pointer: nil means "this run did not
// observe that", never 0. A zero rate would be read as "the model was infinitely slow", and a zero
// duration as "instant". Inf and NaN are refused on the way out too (see finitePtr), because a NaN
// cost or speed column poisons every aggregate that touches it.
package speed

import (
	"math"
	"time"
)

// Marks is what an adapter OBSERVES for one usage row. A zero time.Time means "not observed".
//
// The granularity of one Marks is one model request whenever the adapter can tell us that (opencode
// and orchicon-native emit a usage row per model request); adapters that aggregate a whole
// tool-calling turn into one row (claude, antigravity) say so through adapter.TimingSupport, which is
// what decides whether a prefill rate is honest for that row.
type Marks struct {
	// Start is the instant Orchicon handed the request to the model: the provider StreamTurn call,
	// opencode's step_start event receipt, the claude stdin write, the agy session/prompt send.
	Start time.Time
	// FirstToken is the first generated token of any kind (text, reasoning, or tool-call arguments).
	// Zero when the adapter cannot observe a first token — a non-streaming call, or a CLI that only
	// reports final totals.
	FirstToken time.Time
	// LastToken is the last generated token. When no delta was observable it is the completion
	// instant (the result/finish event), which still yields an honest completion time.
	LastToken time.Time
	// Streaming is the summed streaming spans for adapters whose row covers more than one model
	// request with tool-execution gaps in between (claude). Zero means "use LastToken − FirstToken".
	// Excluding the gaps is the point: a turn that waits three seconds for a shell command to finish
	// was not decoding for three seconds.
	Streaming time.Duration
	// NoDecode declares the decode window unmeasurable for this row. antigravity sets it: agy runs
	// many internal model requests per session/prompt, does not stream tool-call arguments as chunks,
	// and its output-token count includes them, so dividing by chunk spans would inflate decode.
	NoDecode bool
}

// Clock is a small helper an adapter embeds (usually a field on a struct that already has a mutex —
// the Clock itself takes no lock, so its owner owns the locking). It accumulates the instants of one
// model request, or of one turn made of several, and hands back a Marks.
//
// The zero Clock is ready to use. Callers Reset it between rows.
type Clock struct {
	m         Marks
	spanFirst time.Time
	spanLast  time.Time
	spans     time.Duration
}

// Begin marks the request start. It is a no-op when a start is already recorded, so a second Begin
// (a retry, a re-entrant call) cannot move the start earlier or later.
func (c *Clock) Begin(t time.Time) {
	if c.m.Start.IsZero() {
		c.m.Start = t
	}
}

// Token records one generated token at time t. The first call also fixes FirstToken; every call moves
// LastToken forward and extends the currently open streaming span.
func (c *Clock) Token(t time.Time) {
	if c.m.FirstToken.IsZero() {
		c.m.FirstToken = t
	}
	if c.m.LastToken.IsZero() || t.After(c.m.LastToken) {
		c.m.LastToken = t
	}
	if c.spanFirst.IsZero() {
		c.spanFirst, c.spanLast = t, t
		return
	}
	if t.After(c.spanLast) {
		c.spanLast = t
	}
}

// Gap closes the streaming span that is open now: everything between this span's last token and the
// next one (a tool call executing, the user waiting on an approval) is NOT decode time and is dropped
// from the streaming total. Adapters whose row is one model request never call this.
func (c *Clock) Gap() {
	if !c.spanFirst.IsZero() && c.spanLast.After(c.spanFirst) {
		c.spans += c.spanLast.Sub(c.spanFirst)
	}
	c.spanFirst, c.spanLast = time.Time{}, time.Time{}
}

// Done closes the row and returns the observed Marks. When no token was ever seen, t (the
// completion/finish instant) becomes LastToken — that is what keeps completion time measurable for an
// adapter that only reports a final result. The clock is NOT reset here; the caller calls Reset.
func (c *Clock) Done(t time.Time) Marks {
	m := c.m
	if m.FirstToken.IsZero() {
		m.LastToken = t
	}
	c.Gap()
	// Streaming is the summed streaming spans. For a row with no gap it is exactly
	// LastToken − FirstToken, so Measure's fallback and this value agree; for a row split by tool
	// calls it is the honest decode window.
	if c.spans > 0 {
		m.Streaming = c.spans
	}
	return m
}

// Reset clears the clock for the next row.
func (c *Clock) Reset() { *c = Clock{} }

// Started reports whether a request start has been recorded.
func (c *Clock) Started() bool { return !c.m.Start.IsZero() }

// Durations are the timestamp reduction of a Marks, in milliseconds. nil = not measured.
type Durations struct {
	// DurationMs is request start to last token: how long the caller waited.
	DurationMs *int64
	// TTFTMs is request start to first token: prefill latency plus queueing.
	TTFTMs *int64
	// DecodeMs is the decode window: the streaming spans (or first→last token), tool gaps excluded.
	DecodeMs *int64
}

// Measure reduces observed instants to nullable milliseconds. This is the only timestamp arithmetic in
// the telemetry path.
//
// Anything shorter than a millisecond — including a negative span from clock oddities — is nil rather
// than 0: a sub-millisecond measurement is measurement noise, and 0 would be a claim.
func Measure(m Marks) Durations {
	var d Durations
	if !m.Start.IsZero() && !m.LastToken.IsZero() {
		d.DurationMs = msPtr(m.LastToken.Sub(m.Start))
	}
	if !m.Start.IsZero() && !m.FirstToken.IsZero() {
		d.TTFTMs = msPtr(m.FirstToken.Sub(m.Start))
	}
	if !m.NoDecode && !m.FirstToken.IsZero() {
		span := m.Streaming
		if span <= 0 {
			span = m.LastToken.Sub(m.FirstToken)
		}
		d.DecodeMs = msPtr(span)
	}
	return d
}

// msPtr converts a duration to nullable whole milliseconds, or nil when it is under 1ms (noise) or
// negative (a clock that moved backwards).
func msPtr(d time.Duration) *int64 {
	if d < time.Millisecond {
		return nil
	}
	v := d.Milliseconds()
	return &v
}

// Input is what Compute consumes: the measured durations plus the token counts of the same sample,
// and whether the sample is one model request.
type Input struct {
	Durations
	PromptTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	CompletionTokens int64
	// PerRequest says the row is exactly one model request, so TTFT covers the whole prefill of the
	// prompt the completion was generated from. It is false for adapters whose row aggregates a
	// tool-calling turn: there, prompt tokens are cumulative across requests while TTFT belongs to the
	// first one, and dividing them would fabricate a prefill speed. Adapters declare this through
	// adapter.TimingSupportFor(kind).PerRequest.
	PerRequest bool
}

// Result is the speed math: the durations as measured, plus the two tokens/second figures.
type Result struct {
	Durations
	// DecodeTPS is CompletionTokens over the decode window. nil = not computable.
	DecodeTPS *float64
	// PrefillTPS is non-cached prompt tokens (PromptTokens + CacheWriteTokens, EXCLUDING cache reads)
	// over TTFT. nil = not computable or not honest for this row.
	PrefillTPS *float64
}

// Compute is THE speed math, pure: fixed in, fixed out, no clock, no I/O. Clients that only have the
// stored millisecond columns can rebuild the rates with it (see Of).
//
// Cache-read tokens are excluded from the prefill numerator on purpose: a cache read is a token the
// model did NOT process through prefill this time, so counting it inflates the figure by whatever the
// cache hit rate happens to be. Cache-write tokens ARE counted: they were prefilled and then written
// to the cache.
func Compute(in Input) Result {
	r := Result{Durations: in.Durations}

	if in.DecodeMs != nil && in.CompletionTokens > 0 {
		if secs := seconds(*in.DecodeMs); secs > 0 {
			r.DecodeTPS = finitePtr(float64(in.CompletionTokens) / secs)
		}
	}

	if in.PerRequest && in.TTFTMs != nil {
		// Non-cached prompt: input tokens plus cache writes. Cache reads excluded (above).
		if prefill := in.PromptTokens + in.CacheWriteTokens; prefill > 0 {
			if secs := seconds(*in.TTFTMs); secs > 0 {
				r.PrefillTPS = finitePtr(float64(prefill) / secs)
			}
		}
	}
	return r
}

// Of measures a Marks and computes the rates in one call — the convenience form for a caller that has
// both the instants and the token counts.
func Of(m Marks, in Input) Result {
	in.Durations = Measure(m)
	return Compute(in)
}

// seconds converts whole milliseconds to seconds for a rate division.
func seconds(ms int64) float64 { return float64(ms) / 1000.0 }

// finitePtr returns a pointer to v only when v is a finite, positive, representable float; anything
// else is nil. A NaN or Inf in a rate column is worse than a blank: it propagates through every sum
// and average that touches it and cannot be filtered out afterwards.
func finitePtr(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return nil
	}
	return &v
}
