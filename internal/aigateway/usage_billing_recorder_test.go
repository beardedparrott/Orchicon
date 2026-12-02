// usage_billing_recorder_test.go — the AC3 recorder-side clause: a plan-quota sample
// must keep CostUSD == 0 even when a catalog pricing resolver is wired, because its zero
// is a statement about how the turn was paid for (the subscription covered it), not a
// missing price. Substituting a catalog price would fabricate a dollar charge the
// operator never incurred.
package aigateway

import (
	"context"
	"io"
	"log/slog"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
)

func TestPlanQuotaSamplesKeepZeroCostDespiteCatalog(t *testing.T) {
	catalog := func(ctx context.Context, provider, model string) (*apiv1.ModelCost, bool) {
		return &apiv1.ModelCost{Input: 3, Output: 15, CacheRead: 0.3, CacheWrite: 0.5}, true
	}
	rec := NewUsageRecorder(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec.SetPricingResolver(catalog)
	in := UsageInput{
		TenantID: "tnt_x", Provider: "google", Model: "gemini-4-neon-high",
		PromptTokens: 1200, CompletionTokens: 300,
		AdapterKind: "antigravity", SessionID: "conv_1", Billing: db.BillingPlanQuota,
	}
	row, err := rec.Record(context.Background(), in)
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	if row.CostUSD != 0 {
		t.Fatalf("plan-quota row cost_usd = %v, want 0 — the catalog must never reprice a plan-quota turn", row.CostUSD)
	}
	if row.Billing != db.BillingPlanQuota {
		t.Fatalf("plan-quota row billing = %q, want %q", row.Billing, db.BillingPlanQuota)
	}

	// The metered twin: the SAME sample without the plan-quota regime IS priced by the same
	// resolver — proving the zero above is the exemption firing, not a resolver that never does.
	same := in
	same.Billing = ""
	meteredRow, err := rec.Record(context.Background(), same)
	if err != nil {
		t.Fatalf("Record(metered): %v", err)
	}
	const wantMetered = (1200*3 + 300*15) / 1e6
	if meteredRow.CostUSD != wantMetered {
		t.Fatalf("metered twin cost_usd = %v, want %v (catalog must price non-plan-quota rows)", meteredRow.CostUSD, wantMetered)
	}
}
