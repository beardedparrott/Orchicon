package db_test

import (
	"context"
	"os"
	"testing"
	"time"

	assets "github.com/beardedparrott/orchicon"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/migrate"
)

// TestUsageRecordTimingRoundTrip is AC2's evidence: a measured row and an unmeasured (NULL) row both
// survive a write→read round trip through the real INSERT column list and the real scan order.
//
// The thing under test is narrower than it looks. Three nullable columns were added to a table whose
// column list and scan order are written by hand in two places, and pgx will happily accept a `*int64`
// that stays nil. So the failure this catches is not "the value is wrong" but "the value came back as 0
// instead of NULL" — which would turn "the adapter could not observe a first token" into "the model
// answered instantly" in every consumer downstream.
//
// Guarded by ORCHICON_TEST_DSN like the other DB-backed tests in this package:
//
//	export ORCHICON_TEST_DSN='postgres://orchicon:orchicon@localhost:5432/orchicon?sslmode=disable'
//	go test ./internal/db/ -run UsageRecordTiming -v
func TestUsageRecordTimingRoundTrip(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping DB-backed usage-timing test")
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

	const tenant = "tnt_usage_timing"
	ttx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)

	measured := db.UsageRecordRow{
		ID:               "usage-timing-measured",
		TenantID:         tenant,
		AdapterKind:      "orchicon",
		Provider:         "anthropic",
		Model:            "claude-test",
		PromptTokens:     1200,
		CompletionTokens: 500,
		OccurredAt:       time.Now().UTC().Add(-time.Minute),
		DurationMs:       int64Ptr(2400),
		TTFTMs:           int64Ptr(400),
		DecodeMs:         int64Ptr(2000),
	}
	unmeasured := db.UsageRecordRow{
		ID:          "usage-timing-unmeasured",
		TenantID:    tenant,
		AdapterKind: "antigravity",
		Provider:    "google",
		Model:       "gemini-test",
		// Deliberately no timing fields: all three stay nil, which is what an adapter that declares
		// itself unable to observe a window produces (see internal/adapter/timing.go).
		PromptTokens:     10,
		CompletionTokens: 20,
		OccurredAt:       time.Now().UTC(),
	}

	for _, row := range []db.UsageRecordRow{measured, unmeasured} {
		if _, err := db.CreateUsageRecord(ctx, ttx.Tx, row); err != nil {
			t.Fatalf("CreateUsageRecord(%s): %v", row.ID, err)
		}
	}

	got, err := db.ListUsageRecords(ctx, ttx.Tx, db.ListUsageRecordsFilter{
		TenantID: tenant,
		PageSize: 50,
	})
	if err != nil {
		t.Fatalf("ListUsageRecords: %v", err)
	}
	byID := map[string]db.UsageRecordRow{}
	for _, r := range got {
		byID[r.ID] = r
	}

	m, ok := byID["usage-timing-measured"]
	if !ok {
		t.Fatalf("measured row did not come back; got %d rows", len(got))
	}
	assertTiming(t, "measured", m, int64Ptr(2400), int64Ptr(400), int64Ptr(2000))

	u, ok := byID["usage-timing-unmeasured"]
	if !ok {
		t.Fatalf("unmeasured row did not come back; got %d rows", len(got))
	}
	// The whole point: nil, not 0. A 0 here would be a fabricated measurement.
	assertTiming(t, "unmeasured", u, nil, nil, nil)

	// And the columns are genuinely NULL in the table, not merely scanned into nil pointers. This runs
	// in the SAME transaction: the inserts above are rolled back when the test ends, so a fresh
	// transaction would see nothing at all and the assertion would silently prove nothing.
	assertTimingColumnsAreNull(t, ctx, ttx, tenant, "usage-timing-unmeasured")
}

// assertTiming compares the three speed columns of a scanned row.
func assertTiming(t *testing.T, name string, r db.UsageRecordRow, wantDur, wantTTFT, wantDecode *int64) {
	t.Helper()
	assertIntPtrField(t, name+" DurationMs", r.DurationMs, wantDur)
	assertIntPtrField(t, name+" TTFTMs", r.TTFTMs, wantTTFT)
	assertIntPtrField(t, name+" DecodeMs", r.DecodeMs, wantDecode)
}

func assertIntPtrField(t *testing.T, name string, got, want *int64) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Errorf("%s = %d, want NULL (not measured)", name, *got)
		}
		return
	}
	if got == nil {
		t.Errorf("%s = NULL, want %d", name, *want)
		return
	}
	if *got != *want {
		t.Errorf("%s = %d, want %d", name, *got, *want)
	}
}

// assertTimingColumnsAreNull reads the raw columns back with a query of its own, so the assertion is
// about the TABLE rather than about the scanner: if the INSERT had written 0 for a nil pointer, the
// scan would faithfully return a non-nil 0 and the test above would still pass for the wrong reason.
func assertTimingColumnsAreNull(t *testing.T, ctx context.Context, ttx *db.TenantTx, tenant, id string) {
	t.Helper()
	var dur, ttft, decode *int64
	q := `SELECT duration_ms, ttft_ms, decode_ms FROM usage_records WHERE tenant_id = $1 AND id = $2`
	if err := ttx.QueryRow(ctx, q, tenant, id).Scan(&dur, &ttft, &decode); err != nil {
		t.Fatalf("raw read of timing columns: %v", err)
	}
	if dur != nil || ttft != nil || decode != nil {
		t.Errorf("raw columns for %s = (%v, %v, %v), want all NULL", id, dur, ttft, decode)
	}
}

func int64Ptr(v int64) *int64 { return &v }
