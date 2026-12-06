package overview

// speed_format.go — THE shared speed formatter (child 2 of speed telemetry).
//
// WHY IT LIVES HERE. `fmtCost` and `fmtTokens` already live in this file's package (screen.go:910+),
// and the Ask composer in internal/tui imports `overview` already (app.go), so a formatter here is
// reachable by the composer without a new import edge. Child 3 (execution page + Ops Deck) reuses the
// SAME functions: five clients formatting "42 tok/s" five ways is five bug reports.
//
// THE CONTRACT, in the order the segments appear:
//
//	~42 tok/s · avg 6.1s · prefill 1.8k tok/s · n=5
//	 │            │            │                  └ sample count, ALWAYS LAST
//	 │            │            └ only when the adapter can measure a prefill rate
//	 │            └ only when a completion time was measured
//	└ only when a decode rate was measured; "~" marks it as an AVERAGE, not a live rate
//
// The sample count is last so a renderer can style it by index without searching the slice — the
// thin-count warning (fewer than 3 samples) styles that segment alone.
//
// UNSET IS AN EM DASH, NEVER A ZERO. A summary with nothing measured renders "speed —". A row that
// could not be timed is not a model that answered instantly, and `0 tok/s` reads as "infinitely
// slow" — the one number this feature must never print.

import (
	"fmt"
	"math"
	"strings"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// LowSampleThreshold is the count below which an average is flagged as indicative. One or two samples
// say "this one turn was fast", which is not a speed; the UI says so rather than letting the number
// imply a measurement it is not.
const LowSampleThreshold = 3

const (
	// speedUnset is what a group with nothing measured renders as.
	speedUnset = "speed —"
	// speedLoading is the placeholder while the request is in flight: distinct from unset so the
	// composer does not briefly claim "no data" for a conversation it has simply not read yet.
	speedLoading = "speed …"
	// speedSegmentSep joins the segments.
	speedSegmentSep = " · "
)

// FormatSpeedSegments renders one speed summary as its display segments, in the order above.
//
// nil, Samples == 0, or a summary whose averages are all unset all give exactly one segment:
// "speed —". A summary with a measured figure gets that figure's segment plus the trailing "n=<count>".
func FormatSpeedSegments(s *apiv1.SpeedSummary) []string {
	if s == nil || s.Samples == 0 {
		return []string{speedUnset}
	}
	segs := make([]string, 0, 4)
	// A figure that is present but not a positive measurement (a 0 that reached the wire from an old
	// row, or a NaN) is treated as unset: `~0 tok/s` is the misreading this feature exists to prevent,
	// so the formatter refuses to print it whatever the caller passed in.
	if measured(s.AvgDecodeTps) {
		segs = append(segs, "~"+FormatRate(*s.AvgDecodeTps)+" tok/s")
	}
	if measured(s.AvgDurationMs) {
		segs = append(segs, "avg "+FormatAvgDuration(*s.AvgDurationMs))
	}
	if measured(s.AvgPrefillTps) {
		segs = append(segs, "prefill "+FormatRate(*s.AvgPrefillTps)+" tok/s")
	}
	if len(segs) == 0 {
		// A group that exists but measured nothing (all timing columns NULL): unset, never 0.
		return []string{speedUnset}
	}
	return append(segs, fmt.Sprintf("n=%d", s.Samples))
}

// FormatSpeed is the single-string form of FormatSpeedSegments, for callers that render one line.
func FormatSpeed(s *apiv1.SpeedSummary) string {
	return strings.Join(FormatSpeedSegments(s), speedSegmentSep)
}

// IsThinSpeed reports whether the summary carries a count too small to call a speed. nil and the
// unset case are NOT thin — they are "no data", which the caller renders differently.
func IsThinSpeed(s *apiv1.SpeedSummary) bool {
	return s != nil && s.Samples > 0 && s.Samples < LowSampleThreshold
}

// FormatRate renders a tokens-per-second figure: a whole number below 1000, then one decimal with a
// `k` suffix ("1.2k"). Rounding is half-up via floor(x+0.5) rather than fmt's %.0f, which rounds
// half-to-even: %.0f turns 42.5 into "42" and 43.5 into "44", and the TypeScript client
// (frontend/src/lib/speed-format.ts) must produce byte-identical output. Both implementations pin
// the same rule and are checked against the same vector file.
func FormatRate(tps float64) string {
	if !isFinitePositive(tps) {
		return "0"
	}
	if tps < 1000 {
		return fmt.Sprintf("%d", int64(math.Floor(tps+0.5)))
	}
	// One decimal, half-up: 1234 → "1.2k", 1800 → "1.8k", 12345 → "12.3k".
	return fmt.Sprintf("%.1fk", math.Floor(tps/100+0.5)/10)
}

// FormatAvgDuration renders a completion time: "850ms" under a second, one decimal under ten
// seconds ("6.1s"), whole seconds under a minute ("42s"), then "2m05s".
func FormatAvgDuration(ms float64) string {
	if !isFinitePositive(ms) {
		return "0ms"
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", int64(math.Floor(ms+0.5)))
	}
	if ms < 10000 {
		return fmt.Sprintf("%.1fs", math.Floor(ms/100+0.5)/10)
	}
	if ms < 60000 {
		return fmt.Sprintf("%ds", int64(math.Floor(ms/1000+0.5)))
	}
	total := int64(math.Floor(ms / 1000))
	return fmt.Sprintf("%dm%02ds", total/60, total%60)
}

// isFinitePositive guards every format call: a NaN or Inf from a bad row would otherwise render as
// "NaN tok/s" — and unlike a zero, it is not even a wrong number, it is noise.
func isFinitePositive(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

// measured reports whether an optional figure carries a real measurement. Absent, zero, NaN and Inf
// all read as "not measured" so no caller can print `~0 tok/s` by accident.
func measured(v *float64) bool {
	return v != nil && isFinitePositive(*v)
}
