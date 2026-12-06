package aigateway

import (
	"context"
	"math"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// usage_speed_metrics_test.go — AC3: the three speed histograms are recorded beside the existing usage
// metrics, labelled by adapter kind, provider and model.
//
// WHY A HISTOGRAM AND NOT A GAUGE. A speed gauge overwrites the previous turn's speed, so the
// dashboard can only ever show the last request. A histogram keeps the distribution, so p95 decode
// speed is answerable — which is the question an operator actually asks ("why is THIS worker slow"),
// not "what was the last number".
//
// The NULL rule is asserted too: a row with no measurement records NOTHING. A recorded 0 would sit at
// the bottom of every quantile and read as "the model answered instantly", which is exactly the
// misreading the nullable columns exist to prevent.

// histogramPoints collects every float64 histogram data point under a metric name.
func histogramPoints(t *testing.T, tm *testMeter, name string) []metricdata.HistogramDataPoint[float64] {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := tm.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var out []metricdata.HistogramDataPoint[float64]
	for _, scope := range rm.ScopeMetrics {
		for _, mt := range scope.Metrics {
			if mt.Name != name {
				continue
			}
			h, ok := mt.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("metric %s is %T, want Histogram[float64]", name, mt.Data)
			}
			out = append(out, h.DataPoints...)
		}
	}
	return out
}

func speedRow(adapter, provider, model string, dur, ttft, decode *int64) *db.UsageRecordRow {
	return &db.UsageRecordRow{
		ID: "speed-metrics-row", TenantID: "tnt_speed_metrics", ProjectID: "prj_1", WorkerID: "wrk_1",
		AdapterKind: adapter, Provider: provider, Model: model,
		PromptTokens: 1000, CacheReadTokens: 0, CacheWriteTokens: 0,
		CompletionTokens: 800, TotalTokens: 1800, CostUSD: 0.05,
		DurationMs: dur, TTFTMs: ttft, DecodeMs: decode,
	}
}

func i64p(v int64) *int64 { return &v }

func TestEmitSpeedHistogramsCarryAdapterProviderModel(t *testing.T) {
	tm := newTestMeter(t)
	defer tm.restore()

	row := speedRow("orchicon", "anthropic", "claude-x",
		i64p(2000), i64p(500), i64p(1500))

	m := newUsageMetrics(discardLogger())
	m.emit(context.Background(), row)

	// Completion time: exactly one sample, value 2000ms.
	cts := histogramPoints(t, tm, "orchicon_turn_completion_time")
	if len(cts) != 1 {
		t.Fatalf("orchicon_turn_completion_time data points = %d (%v), want 1", len(cts), cts)
	}
	dp := cts[0]
	if dp.Count != 1 {
		t.Errorf("completion time count = %d, want 1", dp.Count)
	}
	if dp.Sum != 2000 {
		t.Errorf("completion time sum = %v, want 2000", dp.Sum)
	}
	assertSpeedAttrs(t, dp.Attributes, "orchicon", "anthropic", "claude-x")

	// Decode rate: 800 tokens / 1.5s = 533.33 tok/s.
	dec := histogramPoints(t, tm, "orchicon_decode_tokens_per_second")
	if len(dec) != 1 || dec[0].Count != 1 {
		t.Fatalf("orchicon_decode_tokens_per_second = %d points, want 1", len(dec))
	}
	if want := 800.0 / 1.5; math.Abs(dec[0].Sum-want) > 1e-6 {
		t.Errorf("decode sum = %v, want %.6f", dec[0].Sum, want)
	}
	assertSpeedAttrs(t, dec[0].Attributes, "orchicon", "anthropic", "claude-x")

	// Prefill rate: 1000 non-cached prompt tokens / 0.5s = 2000 tok/s (orchicon is per-request).
	pre := histogramPoints(t, tm, "orchicon_prefill_tokens_per_second")
	if len(pre) != 1 || pre[0].Count != 1 {
		t.Fatalf("orchicon_prefill_tokens_per_second = %d points, want 1", len(pre))
	}
	if pre[0].Sum != 2000 {
		t.Errorf("prefill sum = %v, want 2000", pre[0].Sum)
	}
	assertSpeedAttrs(t, pre[0].Attributes, "orchicon", "anthropic", "claude-x")
}

func assertSpeedAttrs(t *testing.T, set attribute.Set, kind, provider, model string) {
	t.Helper()
	for key, want := range map[string]string{
		"adapter_kind": kind,
		"provider":     provider,
		"model":        model,
		"tenant":       "tnt_speed_metrics",
	} {
		if !attrHas(set, key, want) {
			t.Errorf("data point is missing %s=%q (has %v)", key, want, set.ToSlice())
		}
	}
}

// TestEmitSpeedHistogramsSkipUnmeasurableFigures is the partial state: claude's row is one turn, not
// one request, so the prefill rate must not be recorded at all (never a fabricated 0), while the
// completion time and the decode rate are.
func TestEmitSpeedHistogramsSkipUnmeasurableFigures(t *testing.T) {
	tm := newTestMeter(t)
	defer tm.restore()

	m := newUsageMetrics(discardLogger())
	m.emit(context.Background(), speedRow("claude", "anthropic", "claude-x",
		i64p(9000), i64p(1200), i64p(6000)))

	if got := len(histogramPoints(t, tm, "orchicon_turn_completion_time")); got != 1 {
		t.Errorf("completion time points = %d, want 1", got)
	}
	if got := len(histogramPoints(t, tm, "orchicon_decode_tokens_per_second")); got != 1 {
		t.Errorf("decode points = %d, want 1", got)
	}
	if got := histogramPoints(t, tm, "orchicon_prefill_tokens_per_second"); len(got) != 0 {
		t.Errorf("prefill recorded %d data points for a per-turn row, want none (PerRequest=false)", len(got))
	}
}

// TestEmitSpeedHistogramsSkipAllNullRows is the no-data state: a row the adapter could not time
// records nothing at all, so no dashboard can read a 0.
func TestEmitSpeedHistogramsSkipAllNullRows(t *testing.T) {
	tm := newTestMeter(t)
	defer tm.restore()

	m := newUsageMetrics(discardLogger())
	m.emit(context.Background(), speedRow("antigravity", "google", "gemini-x", nil, nil, nil))

	for _, name := range []string{
		"orchicon_turn_completion_time",
		"orchicon_decode_tokens_per_second",
		"orchicon_prefill_tokens_per_second",
	} {
		if got := histogramPoints(t, tm, name); len(got) != 0 {
			t.Errorf("%s recorded %d data points for an all-NULL row, want none", name, len(got))
		}
	}
}
