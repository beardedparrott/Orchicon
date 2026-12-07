package speedpb

// speedpb.go — THE mapping between the shared speed aggregate and the wire message.
//
// WHY THIS IS A PACKAGE OF ITS OWN. `internal/speed` is the math and imports nothing but the standard
// library; `internal/aigateway` owns the RPC and the DB pool; `internal/workflow` assembles the Ops
// snapshot. All three need the same two translations (Summary → SpeedSummary on the wire, and the
// wire's GroupBy enum → the aggregate's dimension), and neither aigateway nor workflow may import the
// other. So the translations live in a leaf that imports ONLY apiv1 + speed: one Summary→proto body,
// not two that can disagree about a field name.
//
// `Fold` is the entry point every "this thing's speed" figure goes through — the execution page's
// headline, OpsActiveExecution.speed and OpsLane.speed — so the SAME numbers come out of the SAME call
// (speed.Aggregate(rows, GroupAll)) on every surface.

import (
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// ToProto maps one aggregated group onto the wire. Every average is copied only when set, so a group
// with no measured row serialises with those fields ABSENT — the wire has three states (measured,
// partially measured, nothing recorded) and proto3 `optional` carries all three. Nothing here may
// substitute 0 for nil: 0 tok/s means "instant", which is a different and wrong claim.
func ToProto(s *speed.Summary) *apiv1.SpeedSummary {
	if s == nil {
		return nil
	}
	return &apiv1.SpeedSummary{
		WorkerId:        s.WorkerID,
		WorkerName:      s.WorkerName,
		AdapterKind:     s.AdapterKind,
		Provider:        s.Provider,
		Model:           s.Model,
		Samples:         int32(s.Samples),
		DurationSamples: int32(s.DurationSamples),
		TtftSamples:     int32(s.TTFTSamples),
		DecodeSamples:   int32(s.DecodeSamples),
		PrefillSamples:  int32(s.PrefillSamples),
		AvgDurationMs:   s.AvgDurationMs,
		AvgTtftMs:       s.AvgTTFTMs,
		AvgDecodeTps:    s.AvgDecodeTPS,
		AvgPrefillTps:   s.AvgPrefillTPS,
	}
}

// GroupByFromProto maps the wire enum onto the aggregate's dimension. UNSPECIFIED behaves as the
// worker×adapter×model table, which is what an older client expects from an unspecified grouping.
func GroupByFromProto(g apiv1.SpeedGroupBy) speed.GroupBy {
	switch g {
	case apiv1.SpeedGroupBy_SPEED_GROUP_BY_WORKER:
		return speed.GroupWorker
	case apiv1.SpeedGroupBy_SPEED_GROUP_BY_MODEL:
		return speed.GroupModel
	case apiv1.SpeedGroupBy_SPEED_GROUP_BY_ADAPTER:
		return speed.GroupAdapter
	case apiv1.SpeedGroupBy_SPEED_GROUP_BY_ADAPTER_MODEL:
		return speed.GroupAdapterModel
	case apiv1.SpeedGroupBy_SPEED_GROUP_BY_ALL:
		return speed.GroupAll
	default:
		return speed.GroupWorkerAdapterModel
	}
}

// GroupByToProto is GroupByFromProto inverted, for a server that echoes the grouping it applied.
func GroupByToProto(g speed.GroupBy) apiv1.SpeedGroupBy {
	switch g {
	case speed.GroupWorker:
		return apiv1.SpeedGroupBy_SPEED_GROUP_BY_WORKER
	case speed.GroupModel:
		return apiv1.SpeedGroupBy_SPEED_GROUP_BY_MODEL
	case speed.GroupAdapter:
		return apiv1.SpeedGroupBy_SPEED_GROUP_BY_ADAPTER
	case speed.GroupAdapterModel:
		return apiv1.SpeedGroupBy_SPEED_GROUP_BY_ADAPTER_MODEL
	case speed.GroupAll:
		return apiv1.SpeedGroupBy_SPEED_GROUP_BY_ALL
	default:
		return apiv1.SpeedGroupBy_SPEED_GROUP_BY_WORKER_ADAPTER_MODEL
	}
}

// Fold reduces a scope's raw usage rows to ONE wire summary — the "this execution" or "whole run"
// figure. It is the only speed call new surfaces make: no surface may re-implement the average.
//
// nil means NO ROWS AT ALL, which is the wire's "unset": the field stays absent and every client
// renders its em dash. A scope that HAS rows but none measured returns a non-nil summary with zero
// counts and nil averages — "recorded, not measured" — which the formatter renders `speed —` too, but
// a caller can tell apart from "nothing recorded yet".
func Fold(samples []speed.Sample) *apiv1.SpeedSummary {
	if len(samples) == 0 {
		return nil
	}
	out := speed.Aggregate(samples, speed.GroupAll)
	if len(out) == 0 {
		return nil
	}
	return ToProto(&out[0])
}
