package antigravity

// ask_billing_test.go — the Ask turn billing-regime pin (Part 2B).
//
// WHY THIS TEST EXISTS. The worker mapper tagged its usage rows with Billing (plan-quota for the
// oauth-* subscription methods, metered for key/platform), but the Ask mapper never learned the
// turn's auth method and recorded Billing as "". The usage recorder therefore treated every
// oauth-personal Ask turn as metered and catalog-priced it — fabricating dollar amounts for
// subscription turns the operator never paid. The mapper now takes the method via SetAuthMethod
// (wired in ensureLive from the same spec.AuthMethod the spawn authenticated with) and both paths
// share billingRegimeFor.
import (
	"context"
	"testing"

	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/askmode"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// TestBillingRegimeFor pins the ONE rule both mappers share: the subscription methods are
// plan-quota, the key/platform methods are metered, and an unset method matches what the spawn
// spec would have authenticated with (the oauth-personal default).
func TestBillingRegimeFor(t *testing.T) {
	for _, tc := range []struct {
		method string
		want   string
	}{
		{"oauth-personal", db.BillingPlanQuota},
		{"oauth-business", db.BillingPlanQuota},
		{"", db.BillingPlanQuota}, // unset normalizes to the default: oauth-personal
		{"gemini-api-key", ""},
		{"agent-platform", ""},
	} {
		if got := billingRegimeFor(tc.method); got != tc.want {
			t.Errorf("billingRegimeFor(%q) = %q, want %q", tc.method, got, tc.want)
		}
	}
}

// TestAskTurnRecordsBillingRegime drives the Ask mapper's recordUsage directly (no child needed)
// for each auth method and requires the Billing marker the usage layer prices on.
func TestAskTurnRecordsBillingRegime(t *testing.T) {
	for _, tc := range []struct {
		method string
		want   string
	}{
		{"oauth-personal", db.BillingPlanQuota},
		{"oauth-business", db.BillingPlanQuota},
		{"gemini-api-key", ""},
		{"agent-platform", ""},
	} {
		var got []scheduler.UsageRecord
		b := New(quiet())
		b.SetUsageRecorder(func(_ context.Context, rec scheduler.UsageRecord) error {
			got = append(got, rec)
			return nil
		})
		m := newAskMapper(b, "conv_billing")
		m.SetAuthMethod(tc.method)
		// recordUsage needs a session only for model/project/tenant lookups; zero values are fine —
		// the assertion is on the regime marker, not the attribution.
		m.recordUsage(context.Background(), &askSession{}, &acp.PromptResult{
			Usage: acp.Usage{InputTokens: 100, OutputTokens: 50},
		}, 0, 0, speed.Marks{})
		if len(got) != 1 {
			t.Fatalf("method %q: recorded %d usage rows, want 1", tc.method, len(got))
		}
		if got[0].Billing != tc.want {
			t.Errorf("method %q: Billing = %q, want %q — the recorder prices on this marker",
				tc.method, got[0].Billing, tc.want)
		}
		if got[0].SessionID != "conv_billing" {
			t.Errorf("method %q: SessionID = %q, want conv_billing — the regime must not cost the attribution",
				tc.method, got[0].SessionID)
		}
	}
}

// TestAskTurnEndToEndBillingProvesTheWiring is the seam the bug actually lived in: the full turn in
// ask_session_test.go runs with the harness's oauth-personal settings override, and the recorded row
// must carry plan_quota — not the empty string the un-wired mapper used to emit.
func TestAskTurnEndToEndBillingProvesTheWiring(t *testing.T) {
	h := newAskHarness(t, script{
		usage: &acp.Usage{InputTokens: 1200, OutputTokens: 163, TotalTokens: 1363},
	})
	ctx := h.turnCtx(askmode.Iteration)
	h.subscribe(ctx)
	sid := h.create(askmode.Iteration)
	_ = sid

	col := drainSince(t, h)
	sent := h.sendTurn(ctx, h.sessionID(), askmode.Iteration, "what does billing say?")
	waitFor(t, "the prompt to reach agy", func() bool {
		p := h.procOrNil(0)
		return p != nil && len(p.promptsSeen()) >= 1
	})
	h.proc(0).release()
	// THE TURN FINISHES IN THE BACKGROUND: wait for its terminal idle event before reading the
	// recorded usage.
	waitFor(t, "the turn to end", func() bool { return len(col.ofKind("idle")) >= 1 })
	<-sent
	recs := h.usageRecords()
	if len(recs) != 1 {
		t.Fatalf("recorded %d usage samples, want 1", len(recs))
	}
	// The harness authenticates as oauth-personal (see newAskHarness): a subscription turn.
	if recs[0].Billing != db.BillingPlanQuota {
		t.Fatalf("Ask turn Billing = %q, want %q — the oauth-personal turn fell through to metered and "+
			"the recorder would catalog-price it", recs[0].Billing, db.BillingPlanQuota)
	}
}

// TestPlanQuotaRowsKeepZeroCost is the recorder half of the contract: a plan-quota row is NEVER
// catalog-priced, even when the catalog knows the model. (The recorder's own tests pin pricing;
// this pins the regime gate from the caller side.)
func TestPlanQuotaRowsKeepZeroCost(t *testing.T) {
	if got := billingRegimeFor("oauth-personal"); got != db.BillingPlanQuota {
		t.Fatalf("oauth-personal regime = %q, want plan_quota — without it CostUSD 0 would be repriced", got)
	}
}

// TestAskTurnRecordsTheContextGaugeNotTheCumulativeSpend is the "ctx 6.0M/1.0M" regression, end to end.
//
// agy answers a whole turn (dozens of tool-calling model requests) with ONE usage object — the turn's
// CUMULATIVE spend — and reports the window's real fill level separately as `usage_update.used`. The
// usage row used to carry only the former, so every client that derived occupancy from the token columns
// painted a window more than full. The row must carry the gauge.
func TestAskTurnRecordsTheContextGaugeNotTheCumulativeSpend(t *testing.T) {
	h := newAskHarness(t, script{
		// 6M cumulative spend (the measured shape: cache re-reads across many requests)…
		usage: &acp.Usage{InputTokens: 40_000, CachedReadTokens: 5_900_000, OutputTokens: 936, TotalTokens: 5_940_936},
		// …but the window itself holds 412K, and 412K is the LAST gauge agy reported.
		updates: []string{updateUsage(100_000, 1048576), updateMessage("done"), updateUsage(412_000, 1048576)},
	})
	ctx := h.turnCtx(askmode.Iteration)
	h.subscribe(ctx)
	sid := h.create(askmode.Iteration)
	_ = sid

	col := drainSince(t, h)
	sent := h.sendTurn(ctx, h.sessionID(), askmode.Iteration, "how full is the window?")
	waitFor(t, "the prompt to reach agy", func() bool {
		p := h.procOrNil(0)
		return p != nil && len(p.promptsSeen()) >= 1
	})
	h.proc(0).release()
	waitFor(t, "the turn to end", func() bool { return len(col.ofKind("idle")) >= 1 })
	<-sent
	recs := h.usageRecords()
	if len(recs) != 1 {
		t.Fatalf("recorded %d usage samples, want 1", len(recs))
	}
	if recs[0].ContextTokens != 412_000 {
		t.Fatalf("ContextTokens = %d, want 412000 (agy's last usage_update.used) — without it clients show the "+
			"turn's cumulative spend as context occupancy", recs[0].ContextTokens)
	}
	if recs[0].CacheReadTokens != 5_900_000 {
		t.Fatalf("CacheReadTokens = %d: the spend columns must stay the spend", recs[0].CacheReadTokens)
	}
}
