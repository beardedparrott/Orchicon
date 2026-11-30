package settings

// service_db_test.go — the WIRING, not just the helper.
//
// The unit test beside this file proves mergeStallSettingsFromCurrent does the right thing; it cannot
// prove UpdateSettings CALLS it, because it never goes through the service. That gap is exactly how the
// original defect shipped, so the call site gets its own test, driving the real Service over a real pool.
//
// It runs against a SYNTHETIC TENANT, not the operator's. tenant_settings has no foreign key to tenants
// and its RLS policy is tenant-scoped, so a row under a probe id is invisible to every other tenant and
// the test cannot touch the operator's own configuration. The row is deleted on cleanup.
//
//	export ORCHICON_TEST_DSN='postgres://orchicon:orchicon@localhost:5433/orchicon?sslmode=disable'
//	go test ./internal/settings/ -run TestUpdateSettingsPartialSave -v

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"testing"

	"connectrpc.com/connect"

	assets "github.com/beardedparrott/orchicon"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/migrate"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

func TestUpdateSettingsPartialSaveKeepsStallWindows(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping the DB-backed settings-merge test")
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

	// A synthetic tenant, so the operator's own settings are never in play.
	const probeTenant = "tnt_settings_merge_probe"
	t.Cleanup(func() {
		cctx := context.Background()
		ttx, err := pool.BeginTenantTx(cctx, probeTenant)
		if err != nil {
			return
		}
		// THE AUDIT ROWS GO TOO.
		_, _ = ttx.Exec(cctx, `DELETE FROM audit_events WHERE tenant_id=$1`, probeTenant)
		_, _ = ttx.Exec(cctx, `DELETE FROM tenant_settings WHERE tenant_id=$1`, probeTenant)
		_ = ttx.Commit(cctx)
	})

	// Seed the window the operator configured.
	ttx, err := pool.BeginTenantTx(ctx, probeTenant)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := db.UpdateTenantSettings(ctx, ttx.Tx, probeTenant, db.TenantSettingsRow{
		StallNoProgressWindowSeconds: i64p(600),
	}); err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("seed settings: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	svc := New(pool, slog.Default(), dsn)
	tctx := tenant.WithID(ctx, probeTenant)

	// THE BACKUP PANEL'S PAYLOAD: it names no stall field at all. Before the merge this blanked every
	// stall window in the row, reverting 600s to the 120s built-in default.
	if _, err := svc.UpdateSettings(tctx, connect.NewRequest(&apiv1.UpdateSettingsRequest{
		Settings: &apiv1.TenantSettings{BackupSchedule: "0 3 * * *"},
	})); err != nil {
		t.Fatalf("partial save: %v", err)
	}

	read, err := pool.BeginTenantTx(ctx, probeTenant)
	if err != nil {
		t.Fatalf("begin read: %v", err)
	}
	defer read.Rollback(ctx)
	got, err := db.GetTenantSettings(ctx, read.Tx, probeTenant)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if got.StallNoProgressWindowSeconds == nil || *got.StallNoProgressWindowSeconds != 600 {
		t.Fatalf("the 600s no-progress window was lost by a save that did not mention it (got %v) — this is the wiring bug: UpdateSettings must call mergeStallSettingsFromCurrent", got.StallNoProgressWindowSeconds)
	}
	if got.BackupSchedule != "0 3 * * *" {
		t.Errorf("the field the client DID name was not written: %q", got.BackupSchedule)
	}

	// AND A FIELD THE CLIENT NAMES IS STILL APPLIED — an explicit 0 means DISABLED and must survive.
	if _, err := svc.UpdateSettings(tctx, connect.NewRequest(&apiv1.UpdateSettingsRequest{
		Settings: &apiv1.TenantSettings{StallNoProgressWindowSeconds: i64p(0)},
	})); err != nil {
		t.Fatalf("explicit-zero save: %v", err)
	}
	read2, err := pool.BeginTenantTx(ctx, probeTenant)
	if err != nil {
		t.Fatalf("begin read2: %v", err)
	}
	defer read2.Rollback(ctx)
	after, err := db.GetTenantSettings(ctx, read2.Tx, probeTenant)
	if err != nil {
		t.Fatalf("read settings again: %v", err)
	}
	if after.StallNoProgressWindowSeconds == nil || *after.StallNoProgressWindowSeconds != 0 {
		t.Fatalf("an explicit 0 (DISABLED) did not take effect (got %v) — the merge must not swallow a value the client sent", after.StallNoProgressWindowSeconds)
	}

	// AND A FULL-FORM CLEAR (clear_fields) RESETS A STORED 0 BACK TO NULL (BUILT-IN DEFAULT).
	if _, err := svc.UpdateSettings(tctx, connect.NewRequest(&apiv1.UpdateSettingsRequest{
		Settings:    &apiv1.TenantSettings{},
		ClearFields: []string{"stall_no_progress_window_seconds"},
	})); err != nil {
		t.Fatalf("clear_fields save: %v", err)
	}
	read3, err := pool.BeginTenantTx(ctx, probeTenant)
	if err != nil {
		t.Fatalf("begin read3: %v", err)
	}
	defer read3.Rollback(ctx)
	cleared, err := db.GetTenantSettings(ctx, read3.Tx, probeTenant)
	if err != nil {
		t.Fatalf("read settings after clear: %v", err)
	}
	if cleared.StallNoProgressWindowSeconds != nil {
		t.Fatalf("clear_fields did not reset stall_no_progress_window_seconds to NULL (got %d)", *cleared.StallNoProgressWindowSeconds)
	}
}

// TestUpdateSettingsRoundTripsContextEditing is the reported bug, end to end, through the real Service:
//
//	"set Keep last N tool results to 20, hit Save, and it shows blank immediately / after a reload."
//
// The two knobs are TYPED columns carried by typed proto fields, like every other setting that round-trips.
// This drives exactly what the GUI sends and reads back through GetSettings — the RPC the page loads from —
// so a broken INSERT, a broken RETURNING list or a broken scan all fail here, not in the operator's browser.
func TestUpdateSettingsRoundTripsContextEditing(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping the DB-backed settings round-trip test")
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

	const probeTenant = "tnt_settings_context_editing_probe"
	t.Cleanup(func() {
		cctx := context.Background()
		ttx, err := pool.BeginTenantTx(cctx, probeTenant)
		if err != nil {
			return
		}
		_, _ = ttx.Exec(cctx, `DELETE FROM audit_events WHERE tenant_id=$1`, probeTenant)
		_, _ = ttx.Exec(cctx, `DELETE FROM tenant_settings WHERE tenant_id=$1`, probeTenant)
		_ = ttx.Commit(cctx)
	})

	svc := New(pool, slog.Default(), dsn)
	tctx := tenant.WithID(ctx, probeTenant)

	save := func(name string, s *apiv1.TenantSettings) {
		t.Helper()
		if _, err := svc.UpdateSettings(tctx, connect.NewRequest(&apiv1.UpdateSettingsRequest{Settings: s})); err != nil {
			t.Fatalf("%s: save: %v", name, err)
		}
	}
	load := func(name string) *apiv1.TenantSettings {
		t.Helper()
		resp, err := svc.GetSettings(tctx, connect.NewRequest(&apiv1.GetSettingsRequest{}))
		if err != nil {
			t.Fatalf("%s: GetSettings: %v", name, err)
		}
		return resp.Msg.Settings
	}
	check := func(name string, got *apiv1.TenantSettings, bytes int64, keep int32) {
		t.Helper()
		if got.MaxToolOutputBytes == nil || *got.MaxToolOutputBytes != bytes {
			t.Errorf("%s: max_tool_output_bytes = %v, want %d", name, got.MaxToolOutputBytes, bytes)
		}
		if got.ContextEditingKeepToolCalls == nil || *got.ContextEditingKeepToolCalls != keep {
			t.Errorf("%s: context_editing_keep_tool_calls = %v, want %d", name, got.ContextEditingKeepToolCalls, keep)
		}
	}
	i64 := func(v int64) *int64 { return &v }
	i32 := func(v int32) *int32 { return &v }

	// 1. First save on a fresh tenant takes the INSERT branch.
	save("insert", &apiv1.TenantSettings{MaxToolOutputBytes: i64(32768), ContextEditingKeepToolCalls: i32(20)})
	check("insert", load("insert"), 32768, 20)

	// 2. A second save takes the ON CONFLICT branch.
	save("update", &apiv1.TenantSettings{MaxToolOutputBytes: i64(65536), ContextEditingKeepToolCalls: i32(5)})
	check("update", load("update"), 65536, 5)

	// 3. A save that omits them (an old client, or another field edited) leaves them unchanged.
	save("omitted", &apiv1.TenantSettings{DefaultWorkerModel: ""})
	check("omitted", load("omitted"), 65536, 5)

	// 4. Zero is an explicit operator value, not "unset".
	save("zero", &apiv1.TenantSettings{MaxToolOutputBytes: i64(0), ContextEditingKeepToolCalls: i32(0)})
	check("zero", load("zero"), 0, 0)

	// 5. Wiping max_tool_output_bytes blank in the full form sends clear_fields and resets it to NULL
	// (built-in 131072 default) while leaving context_editing_keep_tool_calls untouched.
	save("re-set", &apiv1.TenantSettings{MaxToolOutputBytes: i64(256000), ContextEditingKeepToolCalls: i32(20)})
	check("re-set", load("re-set"), 256000, 20)
	if _, err := svc.UpdateSettings(tctx, connect.NewRequest(&apiv1.UpdateSettingsRequest{
		Settings:    &apiv1.TenantSettings{ContextEditingKeepToolCalls: i32(20)},
		ClearFields: []string{"max_tool_output_bytes"},
	})); err != nil {
		t.Fatalf("clear max_tool_output_bytes: %v", err)
	}
	cleared := load("cleared")
	if cleared.MaxToolOutputBytes != nil {
		t.Errorf("after clear_fields=[max_tool_output_bytes]: got %v, want nil (NULL -> 131072 default)", *cleared.MaxToolOutputBytes)
	}
	if cleared.ContextEditingKeepToolCalls == nil || *cleared.ContextEditingKeepToolCalls != 20 {
		t.Errorf("context_editing_keep_tool_calls = %v, want 20 preserved", cleared.ContextEditingKeepToolCalls)
	}
}

// TestFreshTenantReceivesUpdatedColumnDefaults verifies migration
// 20261130000002_update_tenant_settings_defaults.sql: a brand-new tenant_settings row created on
// first GetSettings carries the updated budget/retention/context-editing column defaults while
// keeping stall columns NULL (blank = built-in default).
func TestFreshTenantReceivesUpdatedColumnDefaults(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping fresh-tenant DB defaults test")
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

	const probeTenant = "tnt_probe_fresh_defaults"
	cleanup := func() {
		tx, err := pool.BeginTenantTx(ctx, probeTenant)
		if err != nil {
			return
		}
		_, _ = tx.Exec(ctx, `DELETE FROM tenant_settings WHERE tenant_id = $1`, probeTenant)
		_ = tx.Commit(ctx)
	}
	cleanup()
	t.Cleanup(cleanup)

	svc := New(pool, slog.Default(), dsn)
	resp, err := svc.GetSettings(tenant.WithID(ctx, probeTenant), connect.NewRequest(&apiv1.GetSettingsRequest{}))
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	got := resp.Msg.Settings
	if !got.ExecutionRetentionEnabled {
		t.Errorf("execution_retention_enabled = false, want true")
	}
	if got.ContextEditingKeepToolCalls == nil || *got.ContextEditingKeepToolCalls != 20 {
		t.Errorf("context_editing_keep_tool_calls = %v, want 20", got.ContextEditingKeepToolCalls)
	}
	if got.StallToolHangSeconds != nil || got.StallNoProgressWindowSeconds != nil {
		t.Errorf("stall columns must stay NULL on a fresh tenant so built-in defaults apply")
	}
	var budget struct {
		ToolCallCount *float64 `json:"tool_call_count"`
		WallClockSecs *float64 `json:"wall_clock_seconds"`
		CompactTiers  []bool   `json:"compact_tiers"`
		Warnings      struct {
			Fractions map[string][]float64 `json:"fractions"`
		} `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(got.DefaultBudgetOverrides), &budget); err != nil {
		t.Fatalf("parse default_budget_overrides: %v", err)
	}
	if budget.ToolCallCount == nil || *budget.ToolCallCount != 300 {
		t.Errorf("tool_call_count = %v, want 300", budget.ToolCallCount)
	}
	if budget.WallClockSecs == nil || *budget.WallClockSecs != 7200 {
		t.Errorf("wall_clock_seconds = %v, want 7200", budget.WallClockSecs)
	}
	if len(budget.CompactTiers) != 3 || budget.CompactTiers[0] || budget.CompactTiers[1] || !budget.CompactTiers[2] {
		t.Errorf("compact_tiers = %v, want [false false true]", budget.CompactTiers)
	}
	for _, dim := range []string{"tokens", "cost_usd", "tool_call_count", "wall_clock_seconds"} {
		f := budget.Warnings.Fractions[dim]
		if len(f) != 3 || f[0] != 0.5 || f[1] != 0.75 || f[2] != 0.9 {
			t.Errorf("warnings.fractions.%s = %v, want [0.5 0.75 0.9]", dim, f)
		}
	}
}
