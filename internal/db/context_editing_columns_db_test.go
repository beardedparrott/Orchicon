package db_test

// context_editing_columns_db_test.go — the three context-editing batching columns must survive a write and
// a read-back, in the right slots, in all three states (unset / explicit empty / set).
//
// The same hazard TestTenantSettingsRoundTrip documents applies: tenant_settings is read by one long SELECT
// scanned positionally and written by one long INSERT whose columns, placeholders, SET clause and Go
// arguments must all agree, and every field is a scalar, so a mistake compiles and fails only against a
// real database. So: distinct values in the new columns AND their neighbours, then compare.

import (
	"context"
	"os"
	"testing"

	assets "github.com/beardedparrott/orchicon"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/migrate"
)

func TestContextEditingBatchingColumnsRoundTrip(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set; skipping context-editing columns round-trip test")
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

	tenant := "tnt_ctxedit_" + db.NewID()
	i32 := func(v int32) *int32 { return &v }
	i64 := func(v int64) *int64 { return &v }

	want := db.TenantSettingsRow{
		TenantID:                tenant,
		DefaultWorkerModel:      "adapter/prov/model-a",
		DefaultAskOrchiconModel: "adapter/prov/model-b",

		// The new columns: DISTINCT values, so a swap with a neighbour cannot match by coincidence.
		ContextEditingTriggerTokens:      i64(123456),
		ContextEditingClearAtLeastTokens: i64(7890),
		ContextEditingExcludeTools:       []byte(`["memory_search","read_file"]`),

		// The neighbours they were placed beside, and the likeliest victims of a positional mistake.
		ContextEditingKeepToolCalls: i32(33),
		MaxToolOutputBytes:          i64(4096),
		StallAskNoToolWindowSeconds: i64(311),
		StallAskToolWedgeSeconds:    i64(97),
	}

	tx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer tx.Rollback(ctx)

	if _, err := db.UpdateTenantSettings(ctx, tx.Tx, tenant, want); err != nil {
		t.Fatalf("update tenant settings: %v", err)
	}
	got, err := db.GetTenantSettings(ctx, tx.Tx, tenant)
	if err != nil {
		t.Fatalf("get tenant settings: %v", err)
	}

	check64 := func(name string, g, w *int64) {
		t.Helper()
		if g == nil {
			t.Errorf("%s came back NULL, want %d", name, *w)
		} else if *g != *w {
			t.Errorf("%s = %d, want %d (a column-order bug reads a NEIGHBOUR here)", name, *g, *w)
		}
	}
	check64("context_editing_trigger_tokens", got.ContextEditingTriggerTokens, want.ContextEditingTriggerTokens)
	check64("context_editing_clear_at_least_tokens", got.ContextEditingClearAtLeastTokens, want.ContextEditingClearAtLeastTokens)
	check64("max_tool_output_bytes", got.MaxToolOutputBytes, want.MaxToolOutputBytes)
	check64("stall_ask_no_tool_window_seconds", got.StallAskNoToolWindowSeconds, want.StallAskNoToolWindowSeconds)
	check64("stall_ask_tool_wedge_seconds", got.StallAskToolWedgeSeconds, want.StallAskToolWedgeSeconds)
	if got.ContextEditingKeepToolCalls == nil || *got.ContextEditingKeepToolCalls != 33 {
		t.Errorf("context_editing_keep_tool_calls = %v, want 33", got.ContextEditingKeepToolCalls)
	}
	if string(got.ContextEditingExcludeTools) != `["memory_search", "read_file"]` &&
		string(got.ContextEditingExcludeTools) != `["memory_search","read_file"]` {
		t.Errorf("context_editing_exclude_tools = %q, want the stored array back", got.ContextEditingExcludeTools)
	}

	// --- three states of exclude_tools ---
	// An explicit empty array means "exclude nothing" and must NOT come back as NULL (which means "use the
	// default memory tools"); the two behave differently.
	want.ContextEditingExcludeTools = []byte(`[]`)
	if _, err := db.UpdateTenantSettings(ctx, tx.Tx, tenant, want); err != nil {
		t.Fatalf("update with exclude_tools=[]: %v", err)
	}
	got, err = db.GetTenantSettings(ctx, tx.Tx, tenant)
	if err != nil {
		t.Fatalf("get after exclude_tools=[]: %v", err)
	}
	if got.ContextEditingExcludeTools == nil {
		t.Fatal("exclude_tools came back NULL after being set to [] — 'exclude nothing' became 'use the default'")
	}
	if string(got.ContextEditingExcludeTools) != `[]` {
		t.Errorf("exclude_tools = %q, want []", got.ContextEditingExcludeTools)
	}

	// Unset (nil) is stored as NULL, and the numeric knobs likewise.
	want.ContextEditingExcludeTools = nil
	want.ContextEditingTriggerTokens = nil
	want.ContextEditingClearAtLeastTokens = nil
	if _, err := db.UpdateTenantSettings(ctx, tx.Tx, tenant, want); err != nil {
		t.Fatalf("update with the knobs unset: %v", err)
	}
	got, err = db.GetTenantSettings(ctx, tx.Tx, tenant)
	if err != nil {
		t.Fatalf("get after unsetting: %v", err)
	}
	if got.ContextEditingExcludeTools != nil {
		t.Errorf("unset exclude_tools must read back NULL, got %q", got.ContextEditingExcludeTools)
	}
	if got.ContextEditingTriggerTokens != nil || got.ContextEditingClearAtLeastTokens != nil {
		t.Errorf("unset numeric knobs must read back NULL, got trigger=%v clear_at_least=%v",
			got.ContextEditingTriggerTokens, got.ContextEditingClearAtLeastTokens)
	}
	// Unsetting must not disturb the neighbours.
	if got.ContextEditingKeepToolCalls == nil || *got.ContextEditingKeepToolCalls != 33 {
		t.Errorf("keep_tool_calls changed when only the batching knobs were unset: %v", got.ContextEditingKeepToolCalls)
	}
}
