package claude

import (
	"context"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/aigateway"
	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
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
func askUsageRecord(tenantID, projectID, convID, modelID string, u Usage, costUSD float64, ctxTokens int64, timing speed.Marks) (scheduler.UsageRecord, bool) {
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
		// SPEED: the turn's observed instants. The single mapper reduces them to the row's nullable
		// duration/ttft/decode columns; a turn that streamed nothing lands as NULL rather than 0.
		Timing: timing,
	}, true
}

// noteBegin stamps the request start for the turn about to be written to the child. It cuts the clock
// over (Reset then Begin) so a second turn on the same conversation is measured on its own spans.
func (s *askSession) noteBegin(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock.Reset()
	s.clock.Begin(t)
}

// noteToken records one generated token (a text/reasoning delta, or a tool call being issued).
func (s *askSession) noteToken() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock.Token(time.Now())
}

// noteGap closes the open streaming span: a tool call's execution is not decode time.
func (s *askSession) noteGap() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock.Gap()
}

// finishTurnTiming closes the turn and returns its marks, cutting the clock over so the NEXT turn on
// this session is measured on its own spans.
func (s *askSession) finishTurnTiming() speed.Marks {
	s.mu.Lock()
	defer s.mu.Unlock()
	marks := s.clock.Done(time.Now())
	s.clock.Reset()
	return marks
}

// recordTurnUsage records the turn's usage on its terminal `result`, then clears the per-turn occupancy.
// `timing` is what the turn's stream observed about how fast it was.
func (s *askSession) recordTurnUsage(ctx context.Context, ev StreamEvent, timing speed.Marks) {
	s.mu.Lock()
	ctxTokens, tenantID, projectID, model := s.lastCtx, s.tenantID, s.projectID, s.model
	s.lastCtx = 0
	s.mu.Unlock()
	if s.b == nil || s.b.usageRecorder == nil || !ev.UsagePresent {
		return
	}
	rec, ok := askUsageRecord(tenantID, projectID, s.convID, model, ev.Usage, ev.TotalCostUSD, ctxTokens, timing)
	if !ok {
		return
	}
	if err := s.b.usageRecorder(context.WithoutCancel(ctx), rec); err != nil {
		s.b.log.Warn("claude ask: record usage failed", "conversation", s.convID, "error", err)
	}
}
