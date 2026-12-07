package speed

import (
	"math"
	"testing"
)

func i64(v int64) *int64     { return &v }
func f64(v float64) *float64 { return &v }
func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// TestAggregateIgnoresNullRowsAndCountsPerFigure is AC1's core claim: a group with a mix of measured
// and unmeasured rows averages only over the measured rows, and each figure has its own count.
func TestAggregateIgnoresNullRowsAndCountsPerFigure(t *testing.T) {
	samples := []Sample{
		{
			Key: Key{AdapterKind: "opencode", Provider: "anthropic", Model: "m1"},
			Input: Input{
				Durations:        Durations{DurationMs: i64(2000), TTFTMs: i64(500), DecodeMs: i64(1500)},
				CompletionTokens: 1500, PromptTokens: 500, PerRequest: true,
			},
		},
		{
			Key: Key{AdapterKind: "opencode", Provider: "anthropic", Model: "m1"},
			Input: Input{
				Durations:        Durations{DurationMs: i64(4000), TTFTMs: i64(1500), DecodeMs: i64(2500)},
				CompletionTokens: 2500, PromptTokens: 1500, PerRequest: true,
			},
		},
		{ // a row with no timing columns at all: still the same group, counts nothing
			Key:   Key{AdapterKind: "opencode", Provider: "anthropic", Model: "m1"},
			Input: Input{CompletionTokens: 999, PromptTokens: 999},
		},
	}
	got := Aggregate(samples, GroupAdapterModel)
	if len(got) != 1 {
		t.Fatalf("got %d groups, want 1: %+v", len(got), got)
	}
	g := got[0]
	if g.Samples != 2 {
		t.Errorf("Samples = %d, want 2 (the NULL row must not count)", g.Samples)
	}
	if g.DurationSamples != 2 || g.DecodeSamples != 2 || g.PrefillSamples != 2 {
		t.Errorf("per-figure counts = %d/%d/%d, want 2/2/2", g.DurationSamples, g.DecodeSamples, g.PrefillSamples)
	}
	// decode: 1500tok/1.5s = 1000, 2500tok/2.5s = 1000 → 1000
	if g.AvgDecodeTPS == nil || !near(*g.AvgDecodeTPS, 1000) {
		t.Errorf("AvgDecodeTPS = %v, want 1000", g.AvgDecodeTPS)
	}
	// prefill: (500+0)/0.5s = 1000, (1500+0)/1.5s = 1000 → 1000
	if g.AvgPrefillTPS == nil || !near(*g.AvgPrefillTPS, 1000) {
		t.Errorf("AvgPrefillTPS = %v, want 1000", g.AvgPrefillTPS)
	}
	if g.AvgDurationMs == nil || !near(*g.AvgDurationMs, 3000) {
		t.Errorf("AvgDurationMs = %v, want 3000", g.AvgDurationMs)
	}
}

// TestAggregateAllNullGroupIsUnsetNotZero is the "never 0" half of AC1: the group is RETURNED (it was
// seen) with zero counts and nil averages.
func TestAggregateAllNullGroupIsUnsetNotZero(t *testing.T) {
	got := Aggregate([]Sample{
		{Key: Key{WorkerID: "w1", WorkerName: "Worker One", AdapterKind: "agy", Provider: "google", Model: "gemini"}},
		{Key: Key{WorkerID: "w1", WorkerName: "Worker One", AdapterKind: "agy", Provider: "google", Model: "gemini"}},
	}, GroupWorkerAdapterModel)
	if len(got) != 1 {
		t.Fatalf("got %d groups, want 1 (an all-NULL group must still be returned)", len(got))
	}
	g := got[0]
	if g.Samples != 0 || g.DurationSamples != 0 || g.DecodeSamples != 0 || g.PrefillSamples != 0 {
		t.Errorf("counts = %d/%d/%d/%d, want 0/0/0/0", g.Samples, g.DurationSamples, g.DecodeSamples, g.PrefillSamples)
	}
	if g.AvgDurationMs != nil || g.AvgDecodeTPS != nil || g.AvgPrefillTPS != nil {
		t.Errorf("averages must be unset (nil), got %v/%v/%v", g.AvgDurationMs, g.AvgDecodeTPS, g.AvgPrefillTPS)
	}
	if g.Key.WorkerID != "w1" || g.Key.WorkerName != "Worker One" {
		t.Errorf("key lost: %+v", g.Key)
	}
}

// TestAggregateSameModelTwoAdapters is why the composer groups by adapter as well as model: one model
// served by two adapters is two groups with different numbers.
func TestAggregateSameModelTwoAdapters(t *testing.T) {
	mk := func(kind string, dur, ttft, decode int64, comp int64, perReq bool) Sample {
		return Sample{
			Key: Key{AdapterKind: kind, Provider: "anthropic", Model: "claude-x"},
			Input: Input{
				Durations:        Durations{DurationMs: i64(dur), TTFTMs: i64(ttft), DecodeMs: i64(decode)},
				CompletionTokens: comp, PromptTokens: 1000, PerRequest: perReq,
			},
		}
	}
	got := Aggregate([]Sample{
		mk("opencode", 2000, 500, 1500, 1500, true),
		mk("claude", 4000, 1000, 3000, 3000, false),
	}, GroupAdapterModel)
	if len(got) != 2 {
		t.Fatalf("got %d groups, want 2 (one per adapter)", len(got))
	}
	byKind := map[string]Summary{}
	for _, g := range got {
		byKind[g.AdapterKind] = g
	}
	// opencode: 1500/1.5 = 1000 tok/s, prefill 1000/0.5 = 2000
	if g := byKind["opencode"]; g.AvgDecodeTPS == nil || !near(*g.AvgDecodeTPS, 1000) {
		t.Errorf("opencode decode = %v, want 1000", g.AvgDecodeTPS)
	} else if g.AvgPrefillTPS == nil || !near(*g.AvgPrefillTPS, 2000) {
		t.Errorf("opencode prefill = %v, want 2000", g.AvgPrefillTPS)
	}
	// claude: PerRequest=false → no prefill figure at all (never fabricated), decode 3000/3 = 1000
	if g := byKind["claude"]; g.AvgPrefillTPS != nil {
		t.Errorf("claude prefill = %v, want unset (PerRequest=false)", g.AvgPrefillTPS)
	} else if g.AvgDecodeTPS == nil || !near(*g.AvgDecodeTPS, 1000) {
		t.Errorf("claude decode = %v, want 1000", g.AvgDecodeTPS)
	}
}

// TestAggregateGroupings covers every GroupBy: worker, model, adapter and the composer's adapter+model.
func TestAggregateGroupings(t *testing.T) {
	s := func(worker, kind, prov, model string, dur int64) Sample {
		return Sample{
			Key:   Key{WorkerID: worker, WorkerName: "n-" + worker, AdapterKind: kind, Provider: prov, Model: model},
			Input: Input{Durations: Durations{DurationMs: i64(dur)}},
		}
	}
	samples := []Sample{
		s("w1", "opencode", "anthropic", "m1", 1000),
		s("w1", "claude", "anthropic", "m1", 2000),
		s("w2", "opencode", "google", "m2", 3000),
	}

	t.Run("worker", func(t *testing.T) {
		got := Aggregate(samples, GroupWorker)
		if len(got) != 2 {
			t.Fatalf("want 2 worker groups, got %d", len(got))
		}
		for _, g := range got {
			if g.AdapterKind != "" || g.Provider != "" || g.Model != "" {
				t.Errorf("worker group carries a non-worker key: %+v", g.Key)
			}
		}
		// w1 has 2 samples, so it sorts first (most samples first).
		if got[0].WorkerID != "w1" || !near(*got[0].AvgDurationMs, 1500) {
			t.Errorf("first group = %+v", got[0])
		}
	})

	t.Run("model", func(t *testing.T) {
		got := Aggregate(samples, GroupModel)
		if len(got) != 2 {
			t.Fatalf("want 2 model groups, got %d: %+v", len(got), got)
		}
		if got[0].Provider != "anthropic" || got[0].Model != "m1" || !near(*got[0].AvgDurationMs, 1500) {
			t.Errorf("anthropic/m1 = %+v", got[0])
		}
	})

	t.Run("adapter", func(t *testing.T) {
		got := Aggregate(samples, GroupAdapter)
		if len(got) != 2 {
			t.Fatalf("want 2 adapter groups, got %d", len(got))
		}
		if got[0].AdapterKind != "opencode" || got[0].Samples != 2 {
			t.Errorf("first group = %+v", got[0])
		}
	})

	t.Run("adapter_model", func(t *testing.T) {
		got := Aggregate(samples, GroupAdapterModel)
		// (opencode, anthropic/m1), (claude, anthropic/m1), (opencode, google/m2): three — the worker
		// is folded away but the model still separates, which is what makes this the composer's view.
		if len(got) != 3 {
			t.Fatalf("want 3 adapter+model groups, got %d", len(got))
		}
		for _, g := range got {
			if g.WorkerID != "" || g.WorkerName != "" {
				t.Errorf("adapter+model group carries a worker key: %+v", g.Key)
			}
		}
	})
}

// TestAggregateEmpty is the trivial case: no samples, no groups (NOT one empty group).
func TestAggregateEmpty(t *testing.T) {
	if got := Aggregate(nil, GroupWorkerAdapterModel); len(got) != 0 {
		t.Fatalf("got %d groups for no samples, want 0", len(got))
	}
}

// TestAggregateDurationOnlyGroupHasNilRates is the partial state: a row with a duration but no decode
// window and no prefill gives a completion time and NO rate (never 0).
func TestAggregateDurationOnlyGroupHasNilRates(t *testing.T) {
	got := Aggregate([]Sample{{
		Key:   Key{AdapterKind: "agy", Provider: "google", Model: "gemini-3"},
		Input: Input{Durations: Durations{DurationMs: i64(6100)}},
	}}, GroupAdapterModel)
	g := got[0]
	if g.Samples != 1 || g.DurationSamples != 1 {
		t.Errorf("counts = %d/%d, want 1/1", g.Samples, g.DurationSamples)
	}
	if g.AvgDurationMs == nil || !near(*g.AvgDurationMs, 6100) {
		t.Errorf("avg duration = %v, want 6100", g.AvgDurationMs)
	}
	if g.DecodeSamples != 0 || g.PrefillSamples != 0 {
		t.Errorf("decode/prefill counts = %d/%d, want 0/0", g.DecodeSamples, g.PrefillSamples)
	}
	if g.AvgDecodeTPS != nil || g.AvgPrefillTPS != nil {
		t.Errorf("rates must be unset, got %v/%v", g.AvgDecodeTPS, g.AvgPrefillTPS)
	}
}

// TestAggregateKeepsTTFTWhenBothRatesAreWithheld is the operator's report, pinned.
//
// An adapter kind that can observe a first token but has no honest prefill RATE (antigravity:
// {TTFT: true, Decode: false, PerRequest: false} in internal/adapter/timing.go) used to aggregate
// down to a bare completion time — `avg 10s · n=4` — because speed.Compute spends TTFT only as the
// prefill denominator and then drops that rate, and the measurement went with it. The average LATENCY
// is now carried separately, so the same rows render `avg 10s · ttft 1.3s · n=4`.
//
// The rendering itself is pinned by the SHARED vector file both clients read
// (internal/tui/screens/overview/testdata/speed_format_vectors.json, whose second vector is this
// exact case); this test pins the MATH, which the formatter package cannot assert without inverting
// the speed <- overview import edge.
func TestAggregateKeepsTTFTWhenBothRatesAreWithheld(t *testing.T) {
	got := Aggregate([]Sample{
		{
			Key:   Key{AdapterKind: "agy", Provider: "google", Model: "gemini-3"},
			Input: Input{Durations: Durations{DurationMs: i64(9800), TTFTMs: i64(1100)}},
		},
		{
			Key:   Key{AdapterKind: "agy", Provider: "google", Model: "gemini-3"},
			Input: Input{Durations: Durations{DurationMs: i64(10200), TTFTMs: i64(1500)}},
		},
	}, GroupAdapterModel)
	if len(got) != 1 {
		t.Fatalf("got %d groups, want 1", len(got))
	}
	g := got[0]
	if g.TTFTSamples != 2 {
		t.Errorf("TTFT count = %d, want 2", g.TTFTSamples)
	}
	if g.AvgTTFTMs == nil || !near(*g.AvgTTFTMs, 1300) {
		t.Errorf("avg TTFT = %v, want 1300", g.AvgTTFTMs)
	}
	if g.AvgDurationMs == nil || !near(*g.AvgDurationMs, 10000) {
		t.Errorf("avg duration = %v, want 10000", g.AvgDurationMs)
	}
	// The rates this adapter cannot honestly produce must STAY unset — the aggregate gained a
	// latency, it did not invent a rate.
	if g.AvgDecodeTPS != nil || g.AvgPrefillTPS != nil {
		t.Errorf("rates must be unset, got %v/%v", g.AvgDecodeTPS, g.AvgPrefillTPS)
	}
	// The Summary -> wire mapping for these two fields is pinned in speedpb's own test: importing
	// speedpb from here would be an import cycle (speedpb imports internal/speed).
}

// TestAggregateGroupAllFoldsEverythingIs the "this execution" / "whole run" shape: three rows across
// two models and two workers land in ONE summary, and the figures are the mean over all measured rows.
func TestAggregateGroupAllFoldsEverything(t *testing.T) {
	samples := []Sample{
		{
			Key: Key{WorkerID: "w1", WorkerName: "Alice", AdapterKind: "opencode", Provider: "anthropic", Model: "m1"},
			Input: Input{
				Durations:        Durations{DurationMs: i64(2000), TTFTMs: i64(500), DecodeMs: i64(1500)},
				CompletionTokens: 1500, PromptTokens: 500, PerRequest: true,
			},
		},
		{ // same adapter, DIFFERENT model: still one GroupAll summary
			Key: Key{WorkerID: "w1", WorkerName: "Alice", AdapterKind: "opencode", Provider: "anthropic", Model: "m2"},
			Input: Input{
				Durations:        Durations{DurationMs: i64(4000), TTFTMs: i64(1500), DecodeMs: i64(2500)},
				CompletionTokens: 2500, PromptTokens: 1500, PerRequest: true,
			},
		},
		{ // a row with nothing measured: same group, counts nothing
			Key:   Key{WorkerID: "w2", WorkerName: "Bob", AdapterKind: "opencode", Provider: "anthropic", Model: "m2"},
			Input: Input{CompletionTokens: 10},
		},
	}
	got := Aggregate(samples, GroupAll)
	if len(got) != 1 {
		t.Fatalf("got %d groups, want exactly 1 (GroupAll folds everything): %+v", len(got), got)
	}
	g := got[0]
	if g.Samples != 2 || g.DurationSamples != 2 {
		t.Errorf("counts = %d/%d, want 2/2", g.Samples, g.DurationSamples)
	}
	// The two models agree on adapter+provider but not on model, so Model must be cleared and the
	// two workers disagree, so the worker fields must be cleared (D4).
	if g.AdapterKind != "opencode" {
		t.Errorf("AdapterKind = %q, want the uniform \"opencode\"", g.AdapterKind)
	}
	if g.Provider != "anthropic" {
		t.Errorf("Provider = %q, want the uniform \"anthropic\"", g.Provider)
	}
	if g.Model != "" {
		t.Errorf("Model = %q, want \"\" (two models disagree)", g.Model)
	}
	if g.WorkerID != "" || g.WorkerName != "" {
		t.Errorf("worker = %q/%q, want cleared (two workers disagree)", g.WorkerID, g.WorkerName)
	}
}

// TestAggregateGroupAllEchoesUniformKey is the other half: when every row agrees, the key SURVIVES,
// which is what lets the execution page learn the execution's adapter/provider/model from the very
// response that produced its headline figure (the UsageRecord proto has no adapter_kind field).
func TestAggregateGroupAllEchoesUniformKey(t *testing.T) {
	samples := []Sample{
		{
			Key: Key{WorkerID: "w1", WorkerName: "Alice", AdapterKind: "claude", Provider: "anthropic", Model: "opus"},
			Input: Input{
				Durations:        Durations{DurationMs: i64(1000), TTFTMs: i64(200), DecodeMs: i64(800)},
				CompletionTokens: 800, PromptTokens: 100, PerRequest: false,
			},
		},
		{
			Key: Key{WorkerID: "w1", WorkerName: "Alice", AdapterKind: "claude", Provider: "anthropic", Model: "opus"},
			Input: Input{
				Durations:        Durations{DurationMs: i64(3000), TTFTMs: i64(600), DecodeMs: i64(2400)},
				CompletionTokens: 2400, PromptTokens: 300, PerRequest: false,
			},
		},
	}
	got := Aggregate(samples, GroupAll)
	if len(got) != 1 {
		t.Fatalf("got %d groups, want 1", len(got))
	}
	g := got[0]
	if g.AdapterKind != "claude" || g.Provider != "anthropic" || g.Model != "opus" {
		t.Errorf("uniform key not echoed: %+v", g.Key)
	}
	if g.WorkerID != "w1" || g.WorkerName != "Alice" {
		t.Errorf("uniform worker not echoed: %+v", g.Key)
	}
	// claude declares PerRequest=false, so the prefill figure is withheld even though TTFT was measured.
	if g.AvgPrefillTPS != nil {
		t.Errorf("AvgPrefillTPS = %v, want nil (claude is not per-request)", *g.AvgPrefillTPS)
	}
	if g.AvgDecodeTPS == nil || !near(*g.AvgDecodeTPS, 1000) {
		t.Errorf("AvgDecodeTPS = %v, want 1000", g.AvgDecodeTPS)
	}
}

// TestAggregateGroupAllAllNullRows is the "never 0" guarantee on the fold: a scope with no measured
// row still yields ONE summary with every average nil, so a client renders the em dash.
func TestAggregateGroupAllAllNullRows(t *testing.T) {
	got := Aggregate([]Sample{{
		Key:   Key{AdapterKind: "opencode", Provider: "anthropic", Model: "m1"},
		Input: Input{CompletionTokens: 42},
	}}, GroupAll)
	if len(got) != 1 {
		t.Fatalf("got %d groups, want 1 (the group exists, its rows just are not measured)", len(got))
	}
	g := got[0]
	if g.Samples != 0 || g.DurationSamples != 0 || g.DecodeSamples != 0 || g.PrefillSamples != 0 {
		t.Errorf("counts = %d/%d/%d/%d, want all 0", g.Samples, g.DurationSamples, g.DecodeSamples, g.PrefillSamples)
	}
	if g.AvgDurationMs != nil || g.AvgDecodeTPS != nil || g.AvgPrefillTPS != nil {
		t.Errorf("averages must be nil (unset), never 0: %v %v %v", g.AvgDurationMs, g.AvgDecodeTPS, g.AvgPrefillTPS)
	}
}
