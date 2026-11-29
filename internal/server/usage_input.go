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
// Adapter parity: attribute the sample to the adapter that ACTUALLY drove the model call, defaulting
// a blank kind to "opencode" (the historic worker shape).
//
// SessionID is carried through so ONE callback serves both shapes: a worker execution leaves it
// empty (execution-scoped), while an Ask turn carries the conversation id. Dropping it orphans
// every non-native Ask usage row (session_id persists as "") so GetUsage({SessionId}) — the query
// both the GUI and the TUI composer stat strips use — never sees those turns.
//
// Billing is carried through so a plan-quota turn keeps its zero cost: the recorder skips catalog
// pricing for it, and the cost explorer can say "included in plan" rather than "$0.0000".
func usageInputFromRecord(in scheduler.UsageRecord) aigateway.UsageInput {
	adapterKind := in.AdapterKind
	if adapterKind == "" {
		adapterKind = "opencode"
	}
	return aigateway.UsageInput{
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
	}
}
