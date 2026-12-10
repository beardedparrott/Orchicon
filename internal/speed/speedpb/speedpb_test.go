package speedpb

import (
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/speed"
)

func f64(v float64) *float64 { return &v }
func i64(v int64) *int64     { return &v }

// TestFoldNoRowsIsUnset is the "never 0" contract on the wire: an empty scope must leave the message
// ABSENT (nil), not a zero-valued SpeedSummary that a client would read as "0 tok/s".
func TestFoldNoRowsIsUnset(t *testing.T) {
	if got := Fold(nil); got != nil {
		t.Errorf("Fold(nil) = %+v, want nil (unset, never a zero figure)", got)
	}
	if got := Fold([]speed.Sample{}); got != nil {
		t.Errorf("Fold(empty) = %+v, want nil", got)
	}
}

// TestFoldMeasuredRows carries the averages through, and the per-figure counts with them.
func TestFoldMeasuredRows(t *testing.T) {
	got := Fold([]speed.Sample{
		{
			Key: speed.Key{WorkerID: "w1", WorkerName: "Alice", AdapterKind: "opencode", Provider: "anthropic", Model: "m1"},
			Input: speed.Input{
				Durations:        speed.Durations{DurationMs: i64(2000), TTFTMs: i64(500), DecodeMs: i64(1500)},
				CompletionTokens: 1500, PromptTokens: 500, PerRequest: true,
			},
		},
		{
			Key: speed.Key{WorkerID: "w1", WorkerName: "Alice", AdapterKind: "opencode", Provider: "anthropic", Model: "m1"},
			Input: speed.Input{
				Durations:        speed.Durations{DurationMs: i64(4000), TTFTMs: i64(1500), DecodeMs: i64(2500)},
				CompletionTokens: 2500, PromptTokens: 1500, PerRequest: true,
			},
		},
	})
	if got == nil {
		t.Fatal("Fold returned nil for measured rows")
	}
	if got.Samples != 2 {
		t.Errorf("Samples = %d, want 2", got.Samples)
	}
	if got.AvgDecodeTps == nil || *got.AvgDecodeTps != 1000 {
		t.Errorf("AvgDecodeTps = %v, want 1000", got.AvgDecodeTps)
	}
	if got.AvgPrefillTps == nil || *got.AvgPrefillTps != 1000 {
		t.Errorf("AvgPrefillTps = %v, want 1000", got.AvgPrefillTps)
	}
	if got.AvgDurationMs == nil || *got.AvgDurationMs != 3000 {
		t.Errorf("AvgDurationMs = %v, want 3000", got.AvgDurationMs)
	}
	// TTFT is averaged for EVERY kind, so it is present here even though this adapter can produce
	// rates: (500+1500)/2. Fold returns the wire type, so asserting these pins the speed.Summary ->
	// apiv1.SpeedSummary mapping for both new fields in one step.
	if got.TtftSamples != 2 {
		t.Errorf("TtftSamples = %d, want 2", got.TtftSamples)
	}
	if got.AvgTtftMs == nil || *got.AvgTtftMs != 1000 {
		t.Errorf("AvgTtftMs = %v, want 1000", got.AvgTtftMs)
	}
	// The uniform key survives the fold, so a client can name the scope it folded.
	if got.AdapterKind != "opencode" || got.Provider != "anthropic" || got.Model != "m1" {
		t.Errorf("uniform key lost: %+v", got)
	}
}

// TestFoldUnmeasuredRowsStillReport is the partial state: rows exist, none has timings. The summary is
// NON-nil (the scope was seen) with every average nil — a client shows the em dash and can still tell
// "not measured yet" from "no rows".
func TestFoldUnmeasuredRowsStillReport(t *testing.T) {
	got := Fold([]speed.Sample{{
		Key:   speed.Key{AdapterKind: "opencode", Provider: "anthropic", Model: "m1"},
		Input: speed.Input{CompletionTokens: 10, PromptTokens: 5},
	}})
	if got == nil {
		t.Fatal("Fold returned nil for rows with no timings; want a present-but-unmeasured summary")
	}
	if got.AvgTtftMs != nil || got.AvgDurationMs != nil || got.AvgDecodeTps != nil || got.AvgPrefillTps != nil {
		t.Errorf("averages must be unset, never 0: %v %v %v", got.AvgDurationMs, got.AvgDecodeTps, got.AvgPrefillTps)
	}
	if got.Samples != 0 || got.DurationSamples != 0 || got.TtftSamples != 0 ||
		got.DecodeSamples != 0 || got.PrefillSamples != 0 {
		t.Errorf("counts = %d/%d/%d/%d/%d, want all 0", got.Samples, got.DurationSamples,
			got.TtftSamples, got.DecodeSamples, got.PrefillSamples)
	}
}

// TestToProtoNilIsNil keeps the mapper total: a nil Summary must not panic and must stay nil.
func TestToProtoNilIsNil(t *testing.T) {
	if got := ToProto(nil); got != nil {
		t.Errorf("ToProto(nil) = %+v, want nil", got)
	}
}

// TestGroupByEnumRoundTrip covers every wire value, so a new grouping cannot be added on one side only.
func TestGroupByEnumRoundTrip(t *testing.T) {
	cases := map[apiv1.SpeedGroupBy]speed.GroupBy{
		apiv1.SpeedGroupBy_SPEED_GROUP_BY_UNSPECIFIED:          speed.GroupWorkerAdapterModel,
		apiv1.SpeedGroupBy_SPEED_GROUP_BY_WORKER_ADAPTER_MODEL: speed.GroupWorkerAdapterModel,
		apiv1.SpeedGroupBy_SPEED_GROUP_BY_WORKER:               speed.GroupWorker,
		apiv1.SpeedGroupBy_SPEED_GROUP_BY_MODEL:                speed.GroupModel,
		apiv1.SpeedGroupBy_SPEED_GROUP_BY_ADAPTER:              speed.GroupAdapter,
		apiv1.SpeedGroupBy_SPEED_GROUP_BY_ADAPTER_MODEL:        speed.GroupAdapterModel,
		apiv1.SpeedGroupBy_SPEED_GROUP_BY_ALL:                  speed.GroupAll,
	}
	for wire, want := range cases {
		if got := GroupByFromProto(wire); got != want {
			t.Errorf("GroupByFromProto(%v) = %v, want %v", wire, got, want)
		}
	}
	// Every aggregate dimension must map back to a real wire value.
	for _, g := range []speed.GroupBy{
		speed.GroupWorkerAdapterModel, speed.GroupWorker, speed.GroupModel,
		speed.GroupAdapter, speed.GroupAdapterModel, speed.GroupAll,
	} {
		if got := GroupByToProto(g); got == apiv1.SpeedGroupBy_SPEED_GROUP_BY_UNSPECIFIED && g != speed.GroupWorkerAdapterModel {
			t.Errorf("GroupByToProto(%v) = UNSPECIFIED", g)
		}
		if back := GroupByFromProto(GroupByToProto(g)); back != g && g != speed.GroupWorkerAdapterModel {
			t.Errorf("round trip %v → %v → %v", g, GroupByToProto(g), back)
		}
	}
	if got := GroupByFromProto(GroupByToProto(speed.GroupAll)); got != speed.GroupAll {
		t.Errorf("GroupAll round trip broke: %v", got)
	}
}
