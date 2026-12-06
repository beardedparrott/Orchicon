package aigateway

import (
	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// usage_input.go — THE one scheduler.UsageRecord→UsageInput mapping in the repository.
//
// WHY THIS FILE EXISTS. There were two hand-written copies of this mapping: one in
// internal/server/usage_input.go (used by the worker adapter's usageRecorderFn) and one inline in
// internal/server/server.go's nativeBridge.SetUsageRecorder closure (used by the orchicon-native
// worker path). They had already drifted — the server.go copy carried no blank-adapter-kind default —
// and the moment speed arrived, drift meant one adapter's rows getting timings and the other's not, with
// nothing in the schema to explain the difference. A new field now has exactly one place to be added,
// and a producer cannot accidentally opt out of it.
//
// So: every UsageInput that comes from a scheduler.UsageRecord is built here. Nothing else in the
// repository maps one onto the other.
//
// Adapter parity: attribute the sample to the adapter that ACTUALLY drove the model call, defaulting a
// blank kind to "opencode" (the historic worker shape).
//
// SessionID is carried through so ONE callback serves both shapes: a worker execution leaves it empty
// (execution-scoped), while an Ask turn carries the conversation id. Dropping it orphans every
// non-native Ask usage row (session_id persists as "") so GetUsage({SessionId}) — the query both the GUI
// and the TUI composer stat strips use — never sees those turns.
//
// Billing is carried through so a plan-quota turn keeps its zero cost: the recorder skips catalog
// pricing for it, and the cost explorer can say "included in plan" rather than "$0.0000".
//
// SPEED is the reason this is one function and not two. UsageInputFromRecord reduces the record's
// speed.Marks through speed.Measure, so the three millisecond columns are derived identically for every
// adapter, and an adapter that observed nothing leaves them NULL rather than zero.
func UsageInputFromRecord(in scheduler.UsageRecord) UsageInput {
	adapterKind := in.AdapterKind
	if adapterKind == "" {
		adapterKind = "opencode"
	}

	// The ONLY timestamp arithmetic on this path: instants in (what the adapter observed), nullable
	// milliseconds out. Any window the adapter could not observe comes back nil and stays NULL in the
	// table.
	durations := speed.Measure(in.Timing)

	return UsageInput{
		TenantID:         in.TenantID,
		ProjectID:        in.ProjectID,
		TaskID:           in.TaskID,
		ExecutionID:      in.ExecutionID,
		WorkerID:         in.WorkerID,
		Provider:         in.Provider,
		Model:            in.Model,
		PromptTokens:     in.PromptTokens,
		CacheReadTokens:  in.CacheReadTokens,
		CacheWriteTokens: in.CacheWriteTokens,
		CompletionTokens: in.CompletionTokens,
		ReasoningTokens:  in.ReasoningTokens,
		CostUSD:          in.CostUSD,
		AdapterKind:      adapterKind,
		SessionID:        in.SessionID,
		CorrelationID:    in.CorrelationID,
		TraceID:          in.TraceID,
		WorkflowRunID:    in.WorkflowRunID,
		Billing:          in.Billing,
		ContextTokens:    in.ContextTokens,
		DurationMs:       durations.DurationMs,
		TTFTMs:           durations.TTFTMs,
		DecodeMs:         durations.DecodeMs,
	}
}
