package speed

// aggregate.go — THE shared speed aggregation (child 2 of the speed-telemetry feature).
//
// WHY IT LIVES HERE AND NOWHERE ELSE. The Ask composer (GUI + TUI), the execution page, the Ops Deck
// and the Telemetry table all need "the average speed of this thing, with a sample count". Five
// copies of that average is five ways to disagree about it, and the clients are forbidden from
// disagreeing (a TUI showing 42 tok/s next to a GUI showing 0.0 is a bug report, not a difference of
// opinion). So the reduction is one pure function over samples that the caller has already fetched.
//
// The package still imports nothing but `time` and `math`: the ADAPTER KIND of a sample arrives as a
// plain string in Sample.Input's caller-resolved `PerRequest`, so this file never imports
// internal/adapter (which would be a cycle risk) and no DB.

import "sort"

// GroupBy is the dimension the Telemetry table / composer group by. Each value selects which Key
// fields are meaningful in a Summary; the rest come back empty.
type GroupBy int

const (
	// GroupWorkerAdapterModel is the Telemetry table: one row per worker × adapter × provider/model.
	GroupWorkerAdapterModel GroupBy = iota
	// GroupWorker is one row per worker (all adapters and models folded together).
	GroupWorker
	// GroupModel is one row per provider + model (the model's speed, across workers and adapters).
	GroupModel
	// GroupAdapter is one row per adapter kind.
	GroupAdapter
	// GroupAdapterModel is one row per adapter kind × provider/model — what the Ask composer asks
	// for: the speed of THIS model on THIS adapter, since the same model runs at a different speed on
	// a different adapter.
	GroupAdapterModel
	// GroupAll folds EVERY sample in scope into one Summary: the "this execution" and "whole run"
	// figures the Ops Deck lane shows, and the execution page's headline. It is the same call in all
	// three places, so the number cannot differ between surfaces. The Key fields are echoed only when
	// every sample in the group agrees on them (see foldUniform), which lets one response name the
	// execution's adapter/provider/model without inventing a query for it — and leaves them empty
	// rather than naming one arbitrary member when the group is genuinely mixed.
	GroupAll
)

// Key identifies a group. Only the fields the chosen GroupBy covers are populated in a Summary.
type Key struct {
	WorkerID    string
	WorkerName  string
	AdapterKind string
	Provider    string
	Model       string
}

// Sample is one usage row reduced to what the math needs. Input.PerRequest must already be resolved by
// the caller (adapter.TimingSupportFor(kind).PerRequest) — an unknown kind resolves to false, so no
// prefill figure is fabricated for an adapter that has not declared what it can observe.
type Sample struct {
	Key
	Input
}

// Summary is one group's averages, each with its OWN sample count.
//
// The counts are per figure because the figures are measurable for different subsets of a group's
// rows: a claude turn has a decode rate and no prefill rate, and a row whose timing columns are all
// NULL contributes to nothing. A single "samples" field would let a group of 100 rows — 99 of them
// unmeasured — read as a 100-sample average.
type Summary struct {
	Key
	// Samples is the number of rows with ANY timing column measured.
	Samples int
	// DurationSamples, TTFTSamples, DecodeSamples and PrefillSamples count the rows behind each
	// average.
	DurationSamples int
	TTFTSamples     int
	DecodeSamples   int
	PrefillSamples  int
	// AvgTTFTMs is the mean time to first token, averaged over EVERY adapter kind.
	//
	// WHY IT IS NOT DERIVED FROM THE PREFILL RATE. speed.Compute spends TTFT only as the DENOMINATOR
	// of the prefill rate and then withholds that rate for the kinds whose prompt size it cannot see
	// (claude, agy — internal/adapter/timing.go). Averaging the LATENCY separately is what keeps
	// those kinds from rendering as a bare completion time: they DID observe a first token, and
	// dropping it is the difference between "avg 10s · ttft 1.3s · n=4" and "avg 10s · n=4".
	//
	// AvgDurationMs, AvgDecodeTPS, AvgPrefillTPS are nil when that figure has no measured row.
	//
	// nil IS "not measured" and NEVER 0: a group with no measured rows is returned with every
	// average nil and every count zero, so a renderer can tell "nothing recorded yet" from "recorded
	// as instant".
	AvgDurationMs *float64
	AvgTTFTMs     *float64
	AvgDecodeTPS  *float64
	AvgPrefillTPS *float64
}

// Aggregate reduces samples to one Summary per group present.
//
// Each average is the arithmetic mean of the PER-ROW results of Compute — every rate therefore comes
// from the one function that defines the math, so a stored-column rebuild on the client and the
// server-side aggregate cannot drift. Rows whose timing columns are all NULL still create their group
// (with zero counts and nil averages), because "this worker has never been measured" is information.
//
// Output is deterministic: most samples first, then WorkerID, AdapterKind, Provider, Model ascending.
func Aggregate(samples []Sample, by GroupBy) []Summary {
	type acc struct {
		key             Key
		uniform         Key // GroupAll only: the fields every sample in the group agreed on
		haveUniform     bool
		samples         int
		durationSamples int
		durationSum     float64
		decodeSamples   int
		decodeSum       float64
		prefillSamples  int
		prefillSum      float64
		ttftSamples     int
		ttftSum         float64
	}
	byKey := map[Key]*acc{}
	var order []Key

	for _, s := range samples {
		k := keyFor(s.Key, by)
		a, ok := byKey[k]
		if !ok {
			a = &acc{key: k}
			byKey[k] = a
			order = append(order, k)
		}
		if by == GroupAll {
			if !a.haveUniform {
				a.uniform, a.haveUniform = s.Key, true
			} else {
				a.uniform = foldUniform(a.uniform, s.Key)
			}
		}

		r := Compute(s.Input)
		if s.Input.DurationMs == nil && s.Input.TTFTMs == nil && s.Input.DecodeMs == nil {
			// Nothing measured: the group still exists, the sample counts nothing.
			continue
		}
		a.samples++
		if s.Input.DurationMs != nil {
			a.durationSamples++
			a.durationSum += float64(*s.Input.DurationMs)
		}
		// Averaged for EVERY adapter kind, not only the per-request ones. Compute() spends TTFT as
		// the prefill denominator and then drops the rate for claude and agy, but the latency was
		// still observed and is honest on its own — so it is collected here instead of being lost
		// with the rate.
		if s.Input.TTFTMs != nil {
			a.ttftSamples++
			a.ttftSum += float64(*s.Input.TTFTMs)
		}
		if r.DecodeTPS != nil {
			a.decodeSamples++
			a.decodeSum += *r.DecodeTPS
		}
		if r.PrefillTPS != nil {
			a.prefillSamples++
			a.prefillSum += *r.PrefillTPS
		}
	}

	out := make([]Summary, 0, len(order))
	for _, k := range order {
		a := byKey[k]
		outKey := a.key
		if by == GroupAll {
			outKey = a.uniform // echoed only where every sample agreed (D4)
		}
		s := Summary{Key: outKey, Samples: a.samples,
			DurationSamples: a.durationSamples, TTFTSamples: a.ttftSamples,
			DecodeSamples: a.decodeSamples, PrefillSamples: a.prefillSamples}
		if a.durationSamples > 0 {
			v := a.durationSum / float64(a.durationSamples)
			s.AvgDurationMs = &v
		}
		if a.ttftSamples > 0 {
			v := a.ttftSum / float64(a.ttftSamples)
			s.AvgTTFTMs = &v
		}
		if a.decodeSamples > 0 {
			v := a.decodeSum / float64(a.decodeSamples)
			s.AvgDecodeTPS = &v
		}
		if a.prefillSamples > 0 {
			v := a.prefillSum / float64(a.prefillSamples)
			s.AvgPrefillTPS = &v
		}
		out = append(out, s)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Samples != out[j].Samples {
			return out[i].Samples > out[j].Samples
		}
		if out[i].WorkerID != out[j].WorkerID {
			return out[i].WorkerID < out[j].WorkerID
		}
		if out[i].AdapterKind != out[j].AdapterKind {
			return out[i].AdapterKind < out[j].AdapterKind
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// keyFor projects a sample's full Key onto the grouping dimension: the fields the group does NOT
// break down by are cleared, so two samples that differ only in a cleared field land in one group.
// WorkerName is never a grouping key (it is a label carried along with WorkerID).
func keyFor(k Key, by GroupBy) Key {
	switch by {
	case GroupAll:
		// One group, no breakdown: every sample lands on the zero Key. The scope the fold covers is
		// recovered from the uniform fields instead (foldUniform), which is what a mixed group needs —
		// a group key here would silently pick the first sample's identity.
		return Key{}
	case GroupWorker:
		return Key{WorkerID: k.WorkerID, WorkerName: k.WorkerName}
	case GroupModel:
		return Key{Provider: k.Provider, Model: k.Model}
	case GroupAdapter:
		return Key{AdapterKind: k.AdapterKind}
	case GroupAdapterModel:
		return Key{AdapterKind: k.AdapterKind, Provider: k.Provider, Model: k.Model}
	default: // GroupWorkerAdapterModel
		return Key{
			WorkerID: k.WorkerID, WorkerName: k.WorkerName,
			AdapterKind: k.AdapterKind, Provider: k.Provider, Model: k.Model,
		}
	}
}

// foldUniform intersects an accumulated Key with the next sample's, clearing every field the two
// disagree on (D4). It is what lets GroupAll name the scope it folded — "opencode/anthropic/claude-x"
// for a single-model execution — without a second query: when every row agrees, the field survives;
// when any two differ, the field is empty and the renderer says "mixed" instead of picking one at
// random. WorkerName is a label, not an identity, so it follows WorkerID rather than clearing on its
// own (a display-name change must not erase the model the execution page just matched on).
func foldUniform(acc, next Key) Key {
	out := acc
	if acc.WorkerID != next.WorkerID {
		out.WorkerID = ""
		out.WorkerName = ""
	}
	if acc.AdapterKind != next.AdapterKind {
		out.AdapterKind = ""
	}
	if acc.Provider != next.Provider {
		out.Provider = ""
		out.Model = "" // a provider we cannot name cannot name its model either
	}
	if acc.Model != next.Model {
		out.Model = ""
	}
	return out
}
