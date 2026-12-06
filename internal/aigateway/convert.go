package aigateway

import (
	"encoding/json"
	"errors"
	"time"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// defaultProviders returns the LLM providers known to the gateway for v0.1 (docs/01 §2, docs/04
// §6).
func defaultProviders() []*apiv1.AIProvider {
	return []*apiv1.AIProvider{
		{
			Id:      "anthropic",
			Name:    "Anthropic",
			Enabled: true,
			Models:  []string{"claude-sonnet-4", "claude-opus-4", "claude-haiku-4"},
		},
		{
			Id:      "openai",
			Name:    "OpenAI",
			Enabled: true,
			Models:  []string{"gpt-4.1", "o3", "gpt-4o-mini"},
		},
		{
			Id:      "local",
			Name:    "Local / Free",
			Enabled: true,
			Models:  []string{"opencode-go/deepseek-v4-flash", "opencode/deepseek-v4-flash-free", "local/llama"},
		},
	}
}

// tsToTime converts an optional protobuf timestamp to a time.Time.
func tsToTime(ts *timestamppb.Timestamp) time.Time {
	if ts == nil {
		return time.Time{}
	}
	return ts.AsTime()
}

// optTimestamp converts a time.Time to a protobuf timestamp, returning nil for the zero time so an
// absent "finished_at" stays absent on the wire rather than serialising as year 1 (the total.
func optTimestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func usageRowToProto(r *db.UsageRecordRow) *apiv1.UsageRecord {
	return &apiv1.UsageRecord{
		Id:               r.ID,
		TenantId:         r.TenantID,
		ProjectId:        r.ProjectID,
		TaskId:           r.TaskID,
		ExecutionId:      r.ExecutionID,
		WorkerId:         r.WorkerID,
		Provider:         r.Provider,
		Model:            r.Model,
		SessionId:        r.SessionID,
		PromptTokens:     r.PromptTokens,
		CompletionTokens: r.CompletionTokens,
		CacheReadTokens:  r.CacheReadTokens,
		CacheWriteTokens: r.CacheWriteTokens,
		ReasoningTokens:  r.ReasoningTokens,
		TotalTokens:      r.TotalTokens,
		CostUsd:          r.CostUSD,
		CorrelationId:    r.CorrelationID,
		OccurredAt:       timestamppb.New(r.OccurredAt),
		WorkerName:       r.WorkerName,
		TaskTitle:        r.TaskTitle,
		Billing:          r.Billing,
		ContextTokens:    r.ContextTokens,
		// SPEED. The pointers are copied verbatim: a row whose ttft_ms is SQL NULL leaves the proto field
		// UNSET, which is how a client tells "this adapter cannot measure time to first token" from
		// "the first token arrived immediately". Coercing here would lose that distinction permanently.
		DurationMs: r.DurationMs,
		TtftMs:     r.TTFTMs,
		DecodeMs:   r.DecodeMs,
	}
}

func costRowToProto(r *db.CostSummaryRow, groupBy, parentKey string, start, end time.Time) *apiv1.CostSummary {
	return &apiv1.CostSummary{
		GroupBy:          groupBy,
		GroupKey:         r.GroupKey,
		ParentKey:        parentKey,
		DisplayName:      r.DisplayName,
		TotalTokens:      r.TotalTokens,
		PromptTokens:     r.PromptTokens,
		CompletionTokens: r.CompletionTokens,
		CacheReadTokens:  r.CacheReadTokens,
		CacheWriteTokens: r.CacheWriteTokens,
		ReasoningTokens:  r.ReasoningTokens,
		CostUsd:          r.CostUSD,
		ExecutionCount:   r.ExecutionCount,
		RecordCount:      r.RecordCount,
		PlanQuotaRecords: int64(r.PlanQuotaRecords),
		WindowStart:      timestamppb.New(start),
		WindowEnd:        timestamppb.New(end),
		FinishedAt:       optTimestamp(r.FinishedAt),
	}
}

// parseUsageEvent decodes a NATS usage event payload (the outbox envelope payload for an
// "usage.recorded" event) into the wire UsageEvent proto.
func parseUsageEvent(data []byte) (*apiv1.UsageEvent, error) {
	if len(data) == 0 {
		return nil, errors.New("empty usage event payload")
	}
	var raw struct {
		ID               string  `json:"id"`
		TenantID         string  `json:"tenant_id"`
		ProjectID        string  `json:"project_id"`
		TaskID           string  `json:"task_id"`
		ExecutionID      string  `json:"execution_id"`
		WorkerID         string  `json:"worker_id"`
		Provider         string  `json:"provider"`
		Model            string  `json:"model"`
		PromptTokens     int64   `json:"prompt_tokens"`
		CompletionTokens int64   `json:"completion_tokens"`
		CacheReadTokens  int64   `json:"cache_read_tokens"`
		CacheWriteTokens int64   `json:"cache_write_tokens"`
		ReasoningTokens  int64   `json:"reasoning_tokens"`
		TotalTokens      int64   `json:"total_tokens"`
		CostUSD          float64 `json:"cost_usd"`
		CorrelationID    string  `json:"correlation_id"`
		OccurredAt       string  `json:"occurred_at"`
		// SPEED, in milliseconds, as pointers: an event whose ttft_ms key is ABSENT (because the adapter
		// could not observe a first token) decodes to nil and leaves the proto field unset. Decoding it
		// into an int64 would turn "not measured" into 0 and the consumer could not tell the difference.
		DurationMs *int64 `json:"duration_ms"`
		TTFTMs     *int64 `json:"ttft_ms"`
		DecodeMs   *int64 `json:"decode_ms"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	evt := &apiv1.UsageEvent{
		Id:               raw.ID,
		TenantId:         raw.TenantID,
		ProjectId:        raw.ProjectID,
		TaskId:           raw.TaskID,
		ExecutionId:      raw.ExecutionID,
		WorkerId:         raw.WorkerID,
		Provider:         raw.Provider,
		Model:            raw.Model,
		PromptTokens:     raw.PromptTokens,
		CompletionTokens: raw.CompletionTokens,
		CacheReadTokens:  raw.CacheReadTokens,
		CacheWriteTokens: raw.CacheWriteTokens,
		ReasoningTokens:  raw.ReasoningTokens,
		TotalTokens:      raw.TotalTokens,
		CostUsd:          raw.CostUSD,
		CorrelationId:    raw.CorrelationID,
		DurationMs:       raw.DurationMs,
		TtftMs:           raw.TTFTMs,
		DecodeMs:         raw.DecodeMs,
	}
	if raw.OccurredAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw.OccurredAt); err == nil {
			evt.OccurredAt = timestamppb.New(t)
		}
	}
	return evt, nil
}

// usageEventEnvelope is the payload shape published to the orchicon.events.usage.> subject via the
// outbox (docs/08 §5.2).
type usageEventEnvelope struct {
	ID               string  `json:"id"`
	TenantID         string  `json:"tenant_id"`
	ProjectID        string  `json:"project_id"`
	TaskID           string  `json:"task_id"`
	ExecutionID      string  `json:"execution_id"`
	WorkerID         string  `json:"worker_id"`
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	ReasoningTokens  int64   `json:"reasoning_tokens"`
	TotalTokens      int64   `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	CorrelationID    string  `json:"correlation_id"`
	OccurredAt       string  `json:"occurred_at"`
	// SPEED, in milliseconds. `omitempty` on a *int64 drops the key when it is nil, so an unmeasured
	// window is ABSENT from the event rather than present as 0 — the same distinction the proto carries.
	DurationMs *int64 `json:"duration_ms,omitempty"`
	TTFTMs     *int64 `json:"ttft_ms,omitempty"`
	DecodeMs   *int64 `json:"decode_ms,omitempty"`
}

func usageEventPayload(r *db.UsageRecordRow) []byte {
	e := usageEventEnvelope{
		ID:               r.ID,
		TenantID:         r.TenantID,
		ProjectID:        r.ProjectID,
		TaskID:           r.TaskID,
		ExecutionID:      r.ExecutionID,
		WorkerID:         r.WorkerID,
		Provider:         r.Provider,
		Model:            r.Model,
		PromptTokens:     r.PromptTokens,
		CompletionTokens: r.CompletionTokens,
		CacheReadTokens:  r.CacheReadTokens,
		CacheWriteTokens: r.CacheWriteTokens,
		ReasoningTokens:  r.ReasoningTokens,
		TotalTokens:      r.TotalTokens,
		CostUSD:          r.CostUSD,
		CorrelationID:    r.CorrelationID,
		OccurredAt:       r.OccurredAt.UTC().Format(time.RFC3339Nano),
		DurationMs:       r.DurationMs,
		TTFTMs:           r.TTFTMs,
		DecodeMs:         r.DecodeMs,
	}
	b, _ := json.Marshal(e)
	return b
}
