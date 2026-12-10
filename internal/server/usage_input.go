package server

import (
	"github.com/beardedparrott/orchicon/internal/aigateway"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// usageInputFromRecord maps a scheduler.UsageRecord (worker execution or Ask turn) onto the
// recorder's input. It is the pure, unit-testable heart of the usageRecorderFn closure wired into
// the adapter, claude and agy bridges: the closure itself needs a live plane (pool, gateway), but
// the FIELD MAPPING is where the attribution bugs lived, so it is pinned here.
//
// THE MAPPING LIVES IN ONE PLACE: aigateway.UsageInputFromRecord. This function is a thin delegate,
// kept because call sites and tests already name it. There used to be a SECOND, hand-written copy of
// the same field list inline in the nativeBridge.SetUsageRecorder closure in server.go — the two had
// already drifted — so a new usage field (the speed columns, for one) now has exactly one place to be
// added, and no producer can quietly opt out of it.
//
// The per-field reasoning (adapter parity, SessionID for Ask rows, Billing for plan-quota rows, and
// the speed reduction through speed.Measure) is documented on aigateway.UsageInputFromRecord.
func usageInputFromRecord(in scheduler.UsageRecord) aigateway.UsageInput {
	return aigateway.UsageInputFromRecord(in)
}
