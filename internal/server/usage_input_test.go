package server

// usage_input_test.go — the server usage-attribution pin (Part 2A).
//
// WHY THIS TEST EXISTS. The usageRecorderFn closure wired into the adapter/claude/agy bridges
// constructed its aigateway.UsageInput WITHOUT the record's SessionID, so every non-native Ask
// turn persisted with session_id = "" and GetUsage({SessionId: convID}) — the query both the GUI
// and the TUI composer stat strips use — never saw those turns. The mapping now lives in the pure
// usageInputFromRecord so the field contract is pinned without a live plane, and a DB-backed test
// proves a row recorded through that mapping is retrievable by its conversation id.
import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/aigateway"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

func TestUsageInputFromRecordForwardsAskAttribution(t *testing.T) {
	in := scheduler.UsageRecord{
		TenantID: "tnt_x", ProjectID: "p", WorkerID: "w",
		Provider: "google", Model: "gemini-4-neon-high",
		PromptTokens: 100, CompletionTokens: 50,
		AdapterKind: "antigravity", SessionID: "conv_123", Billing: db.BillingPlanQuota,
		ContextTokens: 412_000,
	}
	got := usageInputFromRecord(in)
	if got.ContextTokens != 412_000 {
		t.Fatalf("ContextTokens = %d, want 412000 — dropping it here sends clients back to deriving context occupancy from cumulative spend", got.ContextTokens)
	}
	if got.SessionID != "conv_123" {
		t.Fatalf("SessionID = %q, want conv_123 — without it the Ask turn is orphaned from GetUsage(session_id)", got.SessionID)
	}
	if got.AdapterKind != "antigravity" {
		t.Fatalf("AdapterKind = %q, want antigravity — the sample must attribute the adapter that drove the call", got.AdapterKind)
	}
	if got.Billing != db.BillingPlanQuota {
		t.Fatalf("Billing = %q, want %q — a plan-quota turn must keep its regime through the server seam", got.Billing, db.BillingPlanQuota)
	}
	if got.PromptTokens != 100 || got.CompletionTokens != 50 {
		t.Fatalf("token buckets = %+v, want 100/50 carried through", got)
	}
}

func TestUsageInputFromRecordDefaultsBlankAdapterKind(t *testing.T) {
	got := usageInputFromRecord(scheduler.UsageRecord{TenantID: "tnt_x"})
	if got.AdapterKind != "opencode" {
		t.Fatalf("AdapterKind = %q, want opencode — the historic worker shape self-describes blank", got.AdapterKind)
	}
	if got.SessionID != "" {
		t.Fatalf("SessionID = %q, want empty — a worker execution stays execution-scoped", got.SessionID)
	}
}

// TestAskUsageRowIsRetrievableBySessionID is the DB-backed half: a non-native Ask turn mapped
// through usageInputFromRecord and recorded by the production recorder is returned by the exact
// session-scoped query the composer stat strips use. Guarded by ORCHICON_TEST_DSN like the other
// DB-backed server tests.
func TestAskUsageRowIsRetrievableBySessionID(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed usage-attribution test")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	t.Cleanup(pool.Close)

	tenant := "tnt_usage_sess"
	convID := "conv_" + db.NewID()
	t.Cleanup(func() {
		ttx, err := pool.BeginTenantTx(ctx, tenant)
		if err != nil {
			return
		}
		defer ttx.Rollback(ctx)
		_, _ = ttx.Exec(ctx, `DELETE FROM usage_records WHERE tenant_id=$1 AND session_id=$2`, tenant, convID)
		_ = ttx.Commit(ctx)
	})

	rec := aigateway.NewUsageRecorder(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	// A catalog resolver IS wired — it prices metered rows — so the assertion
	// costUSD == 0 below proves the plan-quota exemption fired, not merely that
	// no resolver existed to price the row.
	rec.SetPricingResolver(func(ctx context.Context, provider, model string) (*apiv1.ModelCost, bool) {
		return &apiv1.ModelCost{Input: 3, Output: 15, CacheRead: 0.3, CacheWrite: 0.5}, true
	})

	// An Antigravity Ask turn exactly as the askMapper emits it: adapter kind + conversation id,
	// plan-quota billing, real token counts, zero adapter cost.
	mapped := usageInputFromRecord(scheduler.UsageRecord{
		TenantID: tenant, Provider: "google", Model: "gemini-4-neon-high",
		PromptTokens: 1200, CompletionTokens: 300,
		AdapterKind: "antigravity", SessionID: convID, Billing: db.BillingPlanQuota,
		ContextTokens: 412_000,
	})
	row, err := rec.Record(ctx, mapped)
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	if row.SessionID != convID {
		t.Fatalf("recorded session_id = %q, want %q", row.SessionID, convID)
	}

	// The client's OWN query: session-scoped, the way ask-metrics.ts and models.go ask.
	ttx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin read tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListUsageRecords(ctx, ttx.Tx, db.ListUsageRecordsFilter{TenantID: tenant, SessionID: convID, PageSize: 10})
	if err != nil {
		t.Fatalf("ListUsageRecords(session): %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("session query returned %d rows, want 1 — the Ask turn is invisible to the composer stat strip", len(rows))
	}
	got := rows[0]
	if got.AdapterKind != "antigravity" {
		t.Fatalf("row adapter_kind = %q, want antigravity", got.AdapterKind)
	}
	if got.Billing != db.BillingPlanQuota {
		t.Fatalf("row billing = %q, want plan_quota", got.Billing)
	}
	if got.TotalTokens != 1500 {
		t.Fatalf("row total_tokens = %d, want 1500", got.TotalTokens)
	}
	if got.ContextTokens != 412_000 {
		t.Fatalf("row context_tokens = %d, want 412000 — the adapter-reported gauge must survive the write and the session read", got.ContextTokens)
	}
	if got.CostUSD != 0 {
		t.Fatalf("row cost_usd = %v, want 0 — a plan-quota turn must never catalog-price", got.CostUSD)
	}
}
