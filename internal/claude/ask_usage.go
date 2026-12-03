package claude

import (
	"context"
	"strings"

	"github.com/beardedparrott/orchicon/internal/aigateway"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// ASK USAGE — the token, cost and context figures an Ask conversation's meter reads.
//
// Worker executions record usage on the terminal `result` through the shared recorder (parse.go
// recordUsage). The Ask session handled `result` as "emit idle" and dropped the line's usage and
// total_cost_usd, and the shared Ask collector only records usage from opencode-shaped step_finish events,
// which this adapter never emits — so a claude Ask conversation produced NO usage rows, and the composer
// showed no tokens, no cost and no context fill. The path below records one row per turn under the
// conversation id, the way the antigravity Ask mapper does.

// contextOccupancy is how full the model's window was on ONE request: everything sent as input, fresh or
// cached. It is read from the LAST assistant message of the turn, because the `result` line's usage is the
// CUMULATIVE spend across every request the turn made (a tool loop of eight calls re-bills the context eight
// times), and a client that read that as occupancy would show a window several times over-full.
func contextOccupancy(u Usage) int64 {
	return u.InputTokens + u.CacheReadTokens + u.CacheCreationTokens
}

// noteRequestContext remembers the latest request's occupancy. Called for every full assistant message.
func (s *askSession) noteRequestContext(u Usage) {
	if n := contextOccupancy(u); n > 0 {
		s.mu.Lock()
		s.lastCtx = n
		s.mu.Unlock()
	}
}

// askUsageRecord builds the usage row for one finished Ask turn. ok is false when there is nothing to record.
func askUsageRecord(tenantID, projectID, convID, modelID string, u Usage, costUSD float64, ctxTokens int64) (scheduler.UsageRecord, bool) {
	if u == (Usage{}) && costUSD == 0 {
		return scheduler.UsageRecord{}, false
	}
	model := strings.TrimSpace(modelID)
	if i := strings.LastIndex(model, "/"); i >= 0 {
		model = model[i+1:]
	}
	if model == "" {
		model = "unknown"
	}
	canon := aigateway.UsageFromAnthropic(aigateway.AnthropicUsage{
		InputTokens:              u.InputTokens,
		CacheReadInputTokens:     u.CacheReadTokens,
		CacheCreationInputTokens: u.CacheCreationTokens,
		OutputTokens:             u.OutputTokens,
	}, aigateway.UsageInput{
		TenantID:    tenantID,
		ProjectID:   projectID,
		Provider:    "anthropic",
		Model:       model,
		AdapterKind: adapterKindClaude,
		CostUSD:     costUSD,
		SessionID:   convID,
	})
	return scheduler.UsageRecord{
		TenantID:         canon.TenantID,
		ProjectID:        canon.ProjectID,
		Provider:         canon.Provider,
		Model:            canon.Model,
		PromptTokens:     canon.PromptTokens,
		CacheReadTokens:  canon.CacheReadTokens,
		CacheWriteTokens: canon.CacheWriteTokens,
		CompletionTokens: canon.CompletionTokens,
		ReasoningTokens:  canon.ReasoningTokens,
		CostUSD:          canon.CostUSD,
		AdapterKind:      canon.AdapterKind,
		SessionID:        canon.SessionID,
		ContextTokens:    ctxTokens,
	}, true
}

// recordTurnUsage records the turn's usage on its terminal `result`, then clears the per-turn occupancy.
func (s *askSession) recordTurnUsage(ctx context.Context, ev StreamEvent) {
	s.mu.Lock()
	ctxTokens, tenantID, projectID, model := s.lastCtx, s.tenantID, s.projectID, s.model
	s.lastCtx = 0
	s.mu.Unlock()
	if s.b == nil || s.b.usageRecorder == nil || !ev.UsagePresent {
		return
	}
	rec, ok := askUsageRecord(tenantID, projectID, s.convID, model, ev.Usage, ev.TotalCostUSD, ctxTokens)
	if !ok {
		return
	}
	if err := s.b.usageRecorder(context.WithoutCancel(ctx), rec); err != nil {
		s.b.log.Warn("claude ask: record usage failed", "conversation", s.convID, "error", err)
	}
}
