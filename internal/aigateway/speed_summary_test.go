package aigateway

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect"
	assets "github.com/beardedparrott/orchicon"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/migrate"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// TestGetSpeedSummaryEndToEnd is AC2's evidence: the new RPC over a real Postgres, with a mix of
// measured and unmeasured rows for one model, showing averages AND sample counts.
//
// ORCHICON_TEST_DSN-gated like every other DB-backed test in this package.
func TestGetSpeedSummaryEndToEnd(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed speed-summary test")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := migrate.Run(ctx, pool, assets.MigrationsFS, assets.MigrationsDir); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	const testTenant = "tnt_speed_test"
	const prefix = "speed-test-"
	const session = "speed-test-sess"
	// Three measured turns for opencode/anthropic/claude-test, each 500 completion tokens and 500
	// prompt tokens with no cache: 2000ms total, 500ms TTFT, 1500ms decode → 333.3 tok/s decode,
	// 1000 tok/s prefill, and a mean completion time of 2000ms.
	const wantDecodeTPS = 500.0 / 1.5 // 333.333...

	seed := func(t *testing.T) {
		t.Helper()
		ttx, err := pool.BeginTenantTx(ctx, testTenant)
		if err != nil {
			t.Fatalf("begin tenant tx: %v", err)
		}
		defer ttx.Rollback(ctx)
		if _, err := ttx.Tx.Exec(ctx,
			`DELETE FROM usage_records WHERE tenant_id = $1 AND id LIKE $2`, testTenant, prefix+"%"); err != nil {
			t.Fatalf("cleanup seed rows: %v", err)
		}
		base := time.Now().UTC().Add(-time.Hour)
		for i := 1; i <= 3; i++ {
			id := prefix + fmt.Sprintf("%02d", i)
			if _, err := ttx.Tx.Exec(ctx,
				`INSERT INTO usage_records (id, tenant_id, session_id, adapter_kind, provider, model,
					 prompt_tokens, cache_write_tokens, completion_tokens, total_tokens, cost_usd,
					 duration_ms, ttft_ms, decode_ms, occurred_at, created_at)
				 VALUES ($1, $2, $3, 'opencode', 'anthropic', 'claude-test',
					 $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
				id, testTenant, session, int64(500), int64(0), int64(500), int64(500), float64(i)*0.01,
				int64(2000), int64(500), int64(1500), base.Add(time.Duration(i)*time.Second), base.Add(time.Duration(i)*time.Second)); err != nil {
				t.Fatalf("seed %s: %v", id, err)
			}
		}
		// One turn on a different adapter with NO timing columns at all (the "partial/unmeasured"
		// state): it must produce a group of its own with zero counts, never a 0 tok/s.
		if _, err := ttx.Tx.Exec(ctx,
			`INSERT INTO usage_records (id, tenant_id, session_id, adapter_kind, provider, model,
				 prompt_tokens, completion_tokens, total_tokens, cost_usd, occurred_at, created_at)
			 VALUES ($1, $2, $3, 'antigravity', 'google', 'gemini-test', $4, $5, $6, $7, $8, $9)`,
			prefix+"09", testTenant, session, int64(10), int64(10), int64(10), float64(0.02), base, base); err != nil {
			t.Fatalf("seed unmeasured row: %v", err)
		}
		if err := ttx.Commit(ctx); err != nil {
			t.Fatalf("commit seed: %v", err)
		}
	}
	seed(t)
	t.Cleanup(func() {
		ttx, err := pool.BeginTenantTx(ctx, testTenant)
		if err != nil {
			return
		}
		defer ttx.Rollback(ctx)
		_, _ = ttx.Tx.Exec(ctx, `DELETE FROM usage_records WHERE tenant_id = $1 AND id LIKE $2`, testTenant, prefix+"%")
		_ = ttx.Commit(ctx)
	})

	svc := NewService(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil, nil, nil, nil, nil)
	call := func(msg *apiv1.GetSpeedSummaryRequest) *apiv1.GetSpeedSummaryResponse {
		t.Helper()
		msg.TenantId = testTenant // ignored (context-injected) — exercised so the hint stays inert
		resp, err := svc.GetSpeedSummary(tenant.WithID(ctx, testTenant), connect.NewRequest(msg))
		if err != nil {
			t.Fatalf("GetSpeedSummary: %v", err)
		}
		return resp.Msg
	}

	t.Run("session_scope_returns_averages_and_counts", func(t *testing.T) {
		got := call(&apiv1.GetSpeedSummaryRequest{
			SessionId: session,
			GroupBy:   apiv1.SpeedGroupBy_SPEED_GROUP_BY_ADAPTER_MODEL,
		})
		byKey := map[string]*apiv1.SpeedSummary{}
		for _, g := range got.Groups {
			byKey[g.AdapterKind+"/"+g.Provider+"/"+g.Model] = g
		}

		m, ok := byKey["opencode/anthropic/claude-test"]
		if !ok {
			t.Fatalf("measured group missing; got %+v", got.Groups)
		}
		if m.Samples != 3 {
			t.Errorf("samples = %d, want 3", m.Samples)
		}
		if m.AvgDurationMs == nil || *m.AvgDurationMs != 2000 {
			t.Errorf("avgDurationMs = %v, want 2000", m.AvgDurationMs)
		}
		if m.AvgDecodeTps == nil || *m.AvgDecodeTps < wantDecodeTPS-1e-6 || *m.AvgDecodeTps > wantDecodeTPS+1e-6 {
			t.Errorf("avgDecodeTps = %v, want ~%.4f", m.AvgDecodeTps, wantDecodeTPS)
		}
		if m.AvgPrefillTps == nil {
			t.Errorf("avgPrefillTps must be measured for opencode (per-request), got unset")
		}
		if m.DurationSamples != 3 || m.DecodeSamples != 3 || m.PrefillSamples != 3 {
			t.Errorf("per-figure counts = %d/%d/%d, want 3/3/3", m.DurationSamples, m.DecodeSamples, m.PrefillSamples)
		}

		u, ok := byKey["antigravity/google/gemini-test"]
		if !ok {
			t.Fatalf("unmeasured group missing; got %+v", got.Groups)
		}
		if u.Samples != 0 || u.AvgDurationMs != nil || u.AvgDecodeTps != nil || u.AvgPrefillTps != nil {
			t.Errorf("unmeasured group must be unset, got samples=%d dur=%v dec=%v pre=%v",
				u.Samples, u.AvgDurationMs, u.AvgDecodeTps, u.AvgPrefillTps)
		}
	})

	t.Run("model_ref_filter_is_split_server_side", func(t *testing.T) {
		got := call(&apiv1.GetSpeedSummaryRequest{
			ModelRef: "opencode/anthropic/claude-test",
			Start:    timestamppb.New(time.Now().UTC().Add(-2 * time.Hour)),
		})
		if len(got.Groups) != 1 {
			t.Fatalf("want 1 group for a single model ref, got %d", len(got.Groups))
		}
		g := got.Groups[0]
		if g.AdapterKind != "opencode" || g.Provider != "anthropic" || g.Model != "claude-test" {
			t.Errorf("group key = %s/%s/%s, want opencode/anthropic/claude-test", g.AdapterKind, g.Provider, g.Model)
		}
		if g.Samples != 3 {
			t.Errorf("samples = %d, want 3 (the adapter kind + provider + model all matched)", g.Samples)
		}
		// The window really is applied: an end in the past matches nothing.
		stale := call(&apiv1.GetSpeedSummaryRequest{
			ModelRef: "opencode/anthropic/claude-test",
			Start:    timestamppb.New(time.Now().UTC().Add(-48 * time.Hour)),
			End:      timestamppb.New(time.Now().UTC().Add(-24 * time.Hour)),
		})
		if len(stale.Groups) != 0 {
			t.Errorf("stale window returned %d groups, want 0", len(stale.Groups))
		}
	})

	t.Run("worker_grouping_folds_workers", func(t *testing.T) {
		got := call(&apiv1.GetSpeedSummaryRequest{
			SessionId: session,
			GroupBy:   apiv1.SpeedGroupBy_SPEED_GROUP_BY_WORKER,
		})
		if len(got.Groups) != 1 {
			t.Fatalf("want 1 worker group (Ask rows have no worker), got %d", len(got.Groups))
		}
		if got.Groups[0].WorkerId != "" {
			t.Errorf("worker id = %q, want empty for Ask rows", got.Groups[0].WorkerId)
		}
	})
}
