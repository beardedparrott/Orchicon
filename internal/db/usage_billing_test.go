package db_test

// usage_billing_test.go — the usage_records.billing column the plan-quota marker rides on (G2).
//
// A plan-quota turn and a genuinely free/unpriced turn both record cost_usd 0. The column is the only
// thing that tells them apart, so it has to survive the write, the read and the two aggregates the cost
// explorer renders. Gated on ORCHICON_TEST_DSN like every other DB-backed suite in this package: the
// column is a real Postgres type and a CHECK constraint, which no unit fake can vouch for.

import (
	"context"
	"os"
	"testing"
	"time"

	assets "github.com/beardedparrott/orchicon"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/migrate"
)

func TestUsageBillingColumnRoundTripsAndRollsUp(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed usage billing test")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	// SCHEMA BOOTSTRAP, and it is not optional here. Every DB-backed suite in this package either
	// applies the migrations itself (internal/db/credentials_test.go:32) or assumes a plane already
	// migrated the database it points at. A DISPOSABLE database — the sanctioned way to run these
	// (README §Testing: a separate database nothing serves) — has no tables at all, so without this
	// the test failed with `relation "tenants" does not exist` instead of proving the column.
	if err := migrate.Run(ctx, pool, assets.MigrationsFS, assets.MigrationsDir); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	const tnt = "tnt_usage_billing_test"
	if err := db.SeedDevTenant(ctx, pool, tnt); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	// RESET BEFORE SEEDING. This test owns a FIXED tenant id and asserts exact counts for it, but
	// nothing removed its usage_records between runs — so a second run against the same database saw
	// the previous rows plus these 3 and failed with "listed 9 rows with 6 plan-quota, want 3 and
	// 2" (reproduces identically at base 9d842066d on a reused database). Tests must be re-runnable
	// against a reused database; wipe this tenant's rows first.
	if _, err := pool.Pool.Exec(ctx, `DELETE FROM usage_records WHERE tenant_id = $1`, tnt); err != nil {
		t.Fatalf("reset usage_records: %v", err)
	}

	now := time.Now().UTC()
	// Two plan-quota turns and one metered turn of the same model — the shape a single Antigravity work
	// item produces when the operator switches auth method mid-flight.
	wantPlanQuota := 2
	wantTotal := 3
	ttx, err := pool.BeginTenantTx(ctx, tnt)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	for _, billing := range []string{db.BillingPlanQuota, db.BillingPlanQuota, ""} {
		row, err := db.CreateUsageRecord(ctx, ttx.Tx, db.UsageRecordRow{
			TenantID: tnt, Provider: "google", Model: "gemini-4-carbon-high",
			PromptTokens: 100, CompletionTokens: 10, TotalTokens: 110,
			CostUSD: 0, Billing: billing, OccurredAt: now, CreatedAt: now,
		})
		if err != nil {
			t.Fatalf("insert usage record: %v", err)
		}
		if row.Billing != billing {
			t.Errorf("CreateUsageRecord returned Billing = %q, want %q", row.Billing, billing)
		}
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	rtx, err := pool.BeginTenantTx(ctx, tnt)
	if err != nil {
		t.Fatalf("begin read tx: %v", err)
	}
	defer rtx.Rollback(ctx)

	rows, err := db.ListUsageRecords(ctx, rtx.Tx, db.ListUsageRecordsFilter{TenantID: tnt})
	if err != nil {
		t.Fatalf("ListUsageRecords: %v", err)
	}
	gotPlanQuota := 0
	for _, r := range rows {
		if r.Billing == db.BillingPlanQuota {
			gotPlanQuota++
		}
	}
	if len(rows) != wantTotal || gotPlanQuota != wantPlanQuota {
		t.Fatalf("listed %d rows with %d plan-quota, want %d and %d", len(rows), gotPlanQuota, wantTotal, wantPlanQuota)
	}

	// The window total is what the cost explorer's header renders.
	total, err := db.GetCostTotal(ctx, rtx.Tx, tnt, "", "", "", time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("GetCostTotal: %v", err)
	}
	if total.PlanQuotaRecords != int32(wantPlanQuota) {
		t.Errorf("GetCostTotal PlanQuotaRecords = %d, want %d", total.PlanQuotaRecords, wantPlanQuota)
	}
	if total.RecordCount != int32(wantTotal) {
		t.Errorf("GetCostTotal RecordCount = %d, want %d", total.RecordCount, wantTotal)
	}
	if total.CostUSD != 0 {
		t.Errorf("GetCostTotal CostUSD = %v, want 0", total.CostUSD)
	}

	// And the per-model rollup row, which is what decides "Included in plan" vs "$x".
	rollup, err := db.GetCostRollup(ctx, rtx.Tx, tnt, db.RollupModel, "", "", "", time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("GetCostRollup: %v", err)
	}
	if len(rollup) != 1 {
		t.Fatalf("GetCostRollup returned %d groups, want 1: %+v", len(rollup), rollup)
	}
	if rollup[0].PlanQuotaRecords != int32(wantPlanQuota) || rollup[0].RecordCount != int32(wantTotal) {
		t.Errorf("rollup group = %d/%d plan-quota of %d records, want %d of %d",
			rollup[0].PlanQuotaRecords, rollup[0].RecordCount, wantTotal, wantPlanQuota, wantTotal)
	}
}

// TestUsageBillingCheckConstraintRejectsUnknownRegimes pins the closed vocabulary. The UI has a rule for
// 'plan_quota' and for ” and none for anything else, so a typo must fail at the database rather than
// land a row a client renders as a bare "$0.0000".
func TestUsageBillingCheckConstraintRejectsUnknownRegimes(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed usage billing test")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	// SCHEMA BOOTSTRAP, and it is not optional here. Every DB-backed suite in this package either
	// applies the migrations itself (internal/db/credentials_test.go:32) or assumes a plane already
	// migrated the database it points at. A DISPOSABLE database — the sanctioned way to run these
	// (README §Testing: a separate database nothing serves) — has no tables at all, so without this
	// the test failed with `relation "tenants" does not exist` instead of proving the column.
	if err := migrate.Run(ctx, pool, assets.MigrationsFS, assets.MigrationsDir); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	const tnt = "tnt_usage_billing_check_test"
	if err := db.SeedDevTenant(ctx, pool, tnt); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	ttx, err := pool.BeginTenantTx(ctx, tnt)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	now := time.Now().UTC()
	if _, err := db.CreateUsageRecord(ctx, ttx.Tx, db.UsageRecordRow{
		TenantID: tnt, Provider: "google", Model: "x", TotalTokens: 1,
		Billing: "plan-quota-typo", OccurredAt: now, CreatedAt: now,
	}); err == nil {
		t.Fatal("the database accepted billing='plan-quota-typo'; the CHECK constraint must reject any " +
			"regime outside the closed vocabulary ('', 'plan_quota')")
	}
}

// TestUsageContextTokensColumnRoundTrips: usage_records.context_tokens (the adapter-reported
// context-window occupancy) survives the write and the read, and defaults to 0 ("not reported") for a row
// that never sets it — which is what every pre-migration row and every per-request adapter holds.
func TestUsageContextTokensColumnRoundTrips(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed usage context-tokens test")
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

	const tnt = "tnt_usage_ctx_test"
	if err := db.SeedDevTenant(ctx, pool, tnt); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	// Same reset as the billing test above: a fixed tenant plus exact row counts means a reused
	// database otherwise fails on the second run.
	if _, err := pool.Pool.Exec(ctx, `DELETE FROM usage_records WHERE tenant_id = $1`, tnt); err != nil {
		t.Fatalf("reset usage_records: %v", err)
	}
	now := time.Now().UTC()
	const sess = "conv_ctx_tokens_probe"
	ttx, err := pool.BeginTenantTx(ctx, tnt)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	// Newest first on read: the reported row is inserted LAST so it is returned FIRST.
	for _, ctxTokens := range []int64{0, 412_000} {
		if _, err := db.CreateUsageRecord(ctx, ttx.Tx, db.UsageRecordRow{
			TenantID: tnt, SessionID: sess, Provider: "google", Model: "gemini-4-neon-high",
			PromptTokens: 100, CacheReadTokens: 5_900_000, CompletionTokens: 10,
			ContextTokens: ctxTokens, OccurredAt: now.Add(time.Duration(ctxTokens) * time.Microsecond), CreatedAt: now,
		}); err != nil {
			t.Fatalf("insert usage record: %v", err)
		}
	}
	rows, err := db.ListUsageRecords(ctx, ttx.Tx, db.ListUsageRecordsFilter{TenantID: tnt, SessionID: sess})
	if err != nil {
		t.Fatalf("ListUsageRecords: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	if rows[0].ContextTokens != 412_000 || rows[1].ContextTokens != 0 {
		t.Fatalf("context_tokens newest-first = [%d, %d], want [412000, 0]", rows[0].ContextTokens, rows[1].ContextTokens)
	}
}
