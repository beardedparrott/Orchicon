package aigateway

import (
	"context"
	"log/slog"
	"time"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
)

// UsageRecorder records LLM usage: Postgres (source of truth) + OTel metrics (VictoriaMetrics half
// of the dual-write).
type PricingResolver func(ctx context.Context, provider, model string) (*apiv1.ModelCost, bool)

type UsageRecorder struct {
	pool    *db.Pool
	log     *slog.Logger
	metrics *usageMetrics
	pricing PricingResolver
}

// NewUsageRecorder constructs a UsageRecorder.
func NewUsageRecorder(pool *db.Pool, log *slog.Logger) *UsageRecorder {
	return &UsageRecorder{pool: pool, log: log, metrics: newUsageMetrics(log)}
}

// SetPricingResolver injects the catalog pricing resolver.
func (u *UsageRecorder) SetPricingResolver(fn PricingResolver) { u.pricing = fn }

// UsageInput is the usage sample from an adapter telemetry event (docs/04 §6.1 step_finish carries
// tokens + cost).
type UsageInput struct {
	TenantID    string
	ProjectID   string
	TaskID      string
	ExecutionID string
	WorkerID    string
	// AdapterKind tags the OTel/adapter parity attribute and is persisted to usage_records so
	// Ask/worker usage is attributable to the adapter that drove the model call.
	AdapterKind string
	// SessionID carries the Ask Orchicon conversation id for Ask session attribution (there is no
	// execution/task/project for a chat turn).
	SessionID        string
	Provider         string
	Model            string
	PromptTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	CompletionTokens int64
	ReasoningTokens  int64
	CostUSD          float64
	CorrelationID    string
	TraceID          string
	WorkflowRunID    string
	// Billing is the usage regime (db.BillingPlanQuota, or "" for metered). A plan-quota sample is
	// NEVER repriced from the catalog: its cost is zero because the subscription already paid for it,
	// and substituting a catalog price would invent a charge the operator did not incur.
	Billing string
	// ContextTokens is the adapter-reported context-window occupancy for this sample (0 = not
	// reported). Persisted verbatim; see db.UsageRecordRow.ContextTokens.
	ContextTokens int64
	// DurationMs, TTFTMs and DecodeMs are the SPEED of this sample, in milliseconds (request start→last
	// token, request start→first token, and the decode window with tool-execution gaps excluded).
	//
	// POINTER, AND nil IS THE ANSWER: nil means the adapter could not observe that window (declared per
	// kind in internal/adapter/timing.go), which is a different claim from 0 ms. Nobody sets these by
	// hand — the single mapper UsageInputFromRecord derives them from a scheduler.UsageRecord's
	// speed.Marks — so an adapter cannot accidentally report a duration in its own unit or window.
	DurationMs *int64
	TTFTMs     *int64
	DecodeMs   *int64
}

// Record performs the dual-write: inserts a usage_records row in Postgres (in its own transaction —
// usage is recorded outside the execution's state transaction to avoid coupling telemetry.
func (u *UsageRecorder) Record(ctx context.Context, in UsageInput) (db.UsageRecordRow, error) {
	row := db.UsageRecordRow{
		TenantID:         in.TenantID,
		ProjectID:        in.ProjectID,
		TaskID:           in.TaskID,
		ExecutionID:      in.ExecutionID,
		WorkerID:         in.WorkerID,
		AdapterKind:      in.AdapterKind,
		SessionID:        in.SessionID,
		Provider:         in.Provider,
		Model:            in.Model,
		PromptTokens:     in.PromptTokens,
		CacheReadTokens:  in.CacheReadTokens,
		CacheWriteTokens: in.CacheWriteTokens,
		CompletionTokens: in.CompletionTokens,
		ReasoningTokens:  in.ReasoningTokens,
		TotalTokens:      in.PromptTokens + in.CacheReadTokens + in.CacheWriteTokens + in.CompletionTokens,
		CostUSD:          in.CostUSD,
		CorrelationID:    in.CorrelationID,
		TraceID:          in.TraceID,
		OccurredAt:       time.Now().UTC(),
		CreatedAt:        time.Now().UTC(),
		WorkflowRunID:    in.WorkflowRunID,
		Billing:          in.Billing,
		ContextTokens:    in.ContextTokens,
		// Speed: pointers are copied as-is, so an unmeasured window stays SQL NULL on its way into the
		// table instead of becoming a zero that reads as "instant".
		DurationMs: in.DurationMs,
		TTFTMs:     in.TTFTMs,
		DecodeMs:   in.DecodeMs,
	}

	// Cost authority: if a pricing resolver is wired, the catalog price is authoritative — even when it
	// is $0 (a genuinely free model).
	//
	// A PLAN-QUOTA SAMPLE IS EXEMPT. Its zero is a statement about how the turn was paid for, not a
	// missing price: pricing it from the catalog would fabricate a charge against an operator whose
	// subscription already covered the call, and would make the cost explorer's "included in plan"
	// marker disagree with its own total.
	var resolvedCost *apiv1.ModelCost
	if in.Billing == db.BillingPlanQuota {
		row.CostUSD = 0
		in.CostUSD = 0
		u.log.Debug("usage cost skipped for a plan-quota turn", "provider", in.Provider, "model", in.Model)
	} else if u.pricing != nil {
		cost, ok := u.pricing(context.WithoutCancel(ctx), in.Provider, in.Model)
		if ok && cost != nil {
			if p, ok := usageCostFromCatalog(in, cost); ok {
				resolvedCost = cost
				in.CostUSD = p
				row.CostUSD = p
				u.log.Debug("usage cost from catalog", "source", "catalog", "provider", in.Provider, "model", in.Model, "costUSD", p)
			}
		} else {
			u.log.Debug("usage cost from adapter", "source", "adapter", "provider", in.Provider, "model", in.Model, "costUSD", in.CostUSD)
		}
	}

	// Postgres write (source of truth). Own transaction — usage is
	// independent of the execution's state mutations (docs/08 §1).
	if u.pool != nil && in.TenantID != "" {
		ttx, err := u.pool.BeginTenantTx(ctx, in.TenantID)
		if err != nil {
			u.log.Warn("usage record: begin tx failed", "error", err)
		} else {
			persisted, err := db.CreateUsageRecord(ctx, ttx.Tx, row)
			// Commit the transaction so the row sticks.
			if err != nil {
				_ = ttx.Rollback(ctx)
				u.log.Warn("usage record: insert failed (telemetry-only)", "error", err)
			} else {
				if err := ttx.Commit(ctx); err != nil {
					u.log.Warn("usage record: commit failed", "error", err)
				}
				row = persisted
			}
		}
	}

	// OTel metrics (VictoriaMetrics half of the dual-write).
	u.metrics.emit(ctx, &row, resolvedCost)

	return row, nil
}
