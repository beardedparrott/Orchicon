package adapter

// timing.go — the DECLARED speed-timing support of every adapter kind.
//
// WHY THIS IS A DECLARATION AND NOT A RUNTIME PROBE. Whether a first-token time exists for a given
// adapter is a property of how that CLI streams, and it cannot be probed: a non-streaming call and a
// CLI that only reports final totals look identical from the outside until you read its parser. So
// each kind states what it can observe, WHY, and whether a usage row is exactly one model request.
// The honest answers are recorded here rather than guessed per call site, which is the only way the
// NULLs in usage_records.duration_ms/ttft_ms/decode_ms stay explainable months later.
//
// The consumer is internal/aigateway.UsageInputFromRecord (the ONE scheduler.UsageRecord→UsageInput
// mapper), which asks TimingSupportFor(kind).PerRequest before turning a TTFT into a prefill rate, and
// the adapters themselves, which observe instants into a speed.Clock per the table below.
//
// TOTALITY: internal/adapter/timing_totality_test.go fails when a kind is added to the builtin
// catalog without an entry here, so a new adapter cannot silently ship with unexplained NULL timings.

import "fmt"

// TimingSupport is what one adapter kind can observe for a usage row.
type TimingSupport struct {
	// TTFT is true when the adapter observes the first generated token, so time-to-first-token is
	// measured rather than NULL.
	TTFT bool
	// Decode is true when the adapter observes a decode window (the streaming span between the first
	// and the last generated token), so tokens/second during decode is measured.
	Decode bool
	// PerRequest is true when ONE usage row is exactly ONE model request. It is required for a
	// prefill rate: a row that aggregates a whole tool-calling turn has cumulative prompt tokens while
	// its TTFT belongs to the first request only, and dividing the two would fabricate a speed.
	PerRequest bool
	// Reason states WHY a flag is false, in words a reviewer and an operator can read. It is REQUIRED
	// whenever any flag is false — an unexplained NULL is indistinguishable from a bug.
	Reason string
}

// timingSupport is the declaration table, keyed by adapter kind. Every kind in
// BuiltinAdapterKinds() must appear; the totality test enforces that in both directions.
var timingSupport = map[string]TimingSupport{
	// opencode streams a step's deltas on its event bus (token deltas and tool-input parts) and emits
	// one usage record per STEP, so a step is one model request: TTFT, decode and prefill are all
	// observable.
	KindOpencode: {TTFT: true, Decode: true, PerRequest: true},

	// orchicon-native drives the provider's own streaming loop, so it sees every text/reasoning/
	// tool-call delta, and one usage row is emitted per provider round.
	KindOrchicon: {TTFT: true, Decode: true, PerRequest: true},

	// claude runs the Claude Code CLI, whose stream-json is consumed turn by turn: the row's token
	// totals are the `result` aggregate across every request in the tool loop, while the deltas it
	// streamed give a real TTFT and a real (tool-gap-excluding) decode window. The prompt side is
	// cumulative, so a prefill RATE would be fabricated.
	KindClaude: {
		TTFT:       true,
		Decode:     true,
		PerRequest: false,
		Reason: "one usage row per claude turn: the `result` aggregate covers every model request in the " +
			"tool loop, so its cumulative prompt tokens cannot be divided by the first request's TTFT " +
			"without inventing a prefill speed",
	},

	// antigravity (agy) is the weakest observable case. It runs many internal model requests per
	// session/prompt, delivers agent message/thought chunks through an in-process ACP queue, and does
	// NOT stream tool-call arguments as chunks — yet its output-token count includes them. So the
	// first chunk time is honest (TTFT) and the whole turn is measurable (duration), but neither a
	// decode rate nor a prefill rate can be derived without inflating one of them.
	KindAntigravity: {
		TTFT:       true,
		Decode:     false,
		PerRequest: false,
		Reason: "agy runs many internal model requests per session/prompt and does not stream tool-call " +
			"arguments as chunks while its output-token count includes them, so chunk spans cannot yield " +
			"an honest decode window and cumulative prompt tokens cannot yield an honest prefill",
	},
}

// TimingSupportFor returns the declared timing support of an adapter kind. ok is false for a kind with
// no declaration — which the totality test treats as a build-time failure, and which callers must
// treat as "nothing measurable, and no reason on record".
func TimingSupportFor(kind string) (support TimingSupport, ok bool) {
	s, ok := timingSupport[kind]
	return s, ok
}

// PerRequestTiming answers the ONE question every read-side speed figure needs: "may this adapter's
// usage row be divided by its own first-request TTFT to produce a prefill rate?" It is a single
// function so the write side (UsageInputFromRecord) and every read side (GetSpeedSummary, the Ops
// snapshot) resolve the same rows the same way — an unknown kind and a nil resolver both answer false,
// which WITHHOLDS the prefill figure rather than inventing it. Decode and completion time do not
// depend on this, so a withheld answer never costs those two.
func PerRequestTiming(kind string) bool {
	support, ok := TimingSupportFor(kind)
	return ok && support.PerRequest
}

// MustTimingSupportFor is TimingSupportFor with the miss turned into an error, for call sites that
// would rather report than silently store NULLs.
func MustTimingSupportFor(kind string) (TimingSupport, error) {
	s, ok := timingSupport[kind]
	if !ok {
		return TimingSupport{}, fmt.Errorf("adapter kind %q declares no timing support — add it to internal/adapter/timing.go", kind)
	}
	return s, nil
}
