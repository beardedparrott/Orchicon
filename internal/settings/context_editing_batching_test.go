package settings

import (
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
)

// The context-editing batching knobs follow the same rules as every nullable tenant setting: an omitted
// field is carried forward, a field named in clear_fields reaches the row as NULL, and exclude_tools keeps
// "unset" distinct from "an empty list" end to end.

func ceI64(v int64) *int64 { return &v }

func TestExcludeToolsKeepsUnsetDistinctFromEmpty(t *testing.T) {
	// unset <-> nil both ways
	if got := excludeToolsToProto(nil); got != nil {
		t.Errorf("a NULL column must read as unset (nil), got %v", got)
	}
	if got := excludeToolsFromProto(nil); got != nil {
		t.Errorf("an unset field must store NULL, got %q", got)
	}
	// an explicit empty list must survive as "[]", not collapse to NULL
	if got := excludeToolsFromProto(&apiv1.ToolNameList{}); string(got) != "[]" {
		t.Errorf("an empty list must store [], got %q", got)
	}
	back := excludeToolsToProto([]byte("[]"))
	if back == nil || len(back.Names) != 0 {
		t.Errorf("[] must read back as a present, empty list, got %v", back)
	}
	// a real list round-trips in order
	raw := excludeToolsFromProto(&apiv1.ToolNameList{Names: []string{"memory_search", "read_file"}})
	names := excludeToolsToProto(raw)
	if names == nil || len(names.Names) != 2 || names.Names[0] != "memory_search" || names.Names[1] != "read_file" {
		t.Errorf("list did not round-trip: raw=%q back=%v", raw, names)
	}
	// garbage in the column reads as unset instead of failing the whole settings page
	if got := excludeToolsToProto([]byte("not json")); got != nil {
		t.Errorf("an unparseable column must read as unset, got %v", got)
	}
}

func TestBatchingFieldsSurviveTheRowConversion(t *testing.T) {
	in := &apiv1.TenantSettings{
		ContextEditingTriggerTokens:      ceI64(120000),
		ContextEditingClearAtLeastTokens: ceI64(8000),
		ContextEditingExcludeTools:       &apiv1.ToolNameList{Names: []string{"memory_search"}},
	}
	row := settingsProtoToRow(in)
	if row.ContextEditingTriggerTokens == nil || *row.ContextEditingTriggerTokens != 120000 {
		t.Errorf("trigger_tokens lost in proto->row: %v", row.ContextEditingTriggerTokens)
	}
	if row.ContextEditingClearAtLeastTokens == nil || *row.ContextEditingClearAtLeastTokens != 8000 {
		t.Errorf("clear_at_least_tokens lost in proto->row: %v", row.ContextEditingClearAtLeastTokens)
	}
	out := settingsRowToProto(&row)
	if out.GetContextEditingTriggerTokens() != 120000 || out.GetContextEditingClearAtLeastTokens() != 8000 {
		t.Errorf("numeric knobs lost in row->proto: %v %v", out.ContextEditingTriggerTokens, out.ContextEditingClearAtLeastTokens)
	}
	if got := out.GetContextEditingExcludeTools().GetNames(); len(got) != 1 || got[0] != "memory_search" {
		t.Errorf("exclude_tools lost in row->proto: %v", got)
	}
	// And the unset state stays unset all the way round.
	unset := settingsRowToProto(&db.TenantSettingsRow{})
	if unset.ContextEditingTriggerTokens != nil || unset.ContextEditingClearAtLeastTokens != nil || unset.ContextEditingExcludeTools != nil {
		t.Errorf("an unset row must produce unset fields: %+v", unset)
	}
}

func TestBatchingFieldsAreCarriedForwardUnlessCleared(t *testing.T) {
	cur := db.TenantSettingsRow{
		ContextEditingTriggerTokens:      ceI64(120000),
		ContextEditingClearAtLeastTokens: ceI64(8000),
		ContextEditingExcludeTools:       []byte(`["memory_search"]`),
	}

	// A save that does not mention them (e.g. the Backups tab) must not wipe them.
	for _, want := range []*apiv1.TenantSettings{nil, {}} {
		in := db.TenantSettingsRow{}
		mergeStallSettingsFromCurrent(&in, want, cur)
		if in.ContextEditingTriggerTokens == nil || *in.ContextEditingTriggerTokens != 120000 ||
			in.ContextEditingClearAtLeastTokens == nil || *in.ContextEditingClearAtLeastTokens != 8000 ||
			string(in.ContextEditingExcludeTools) != `["memory_search"]` {
			t.Errorf("want=%v: an omitted knob must be carried forward, got %+v", want, in)
		}
	}

	// A knob the client explicitly cleared must reach the row as NULL.
	in := db.TenantSettingsRow{}
	mergeStallSettingsFromCurrent(&in, &apiv1.TenantSettings{}, cur,
		"context_editing_trigger_tokens", "context_editing_exclude_tools")
	if in.ContextEditingTriggerTokens != nil {
		t.Errorf("cleared trigger_tokens must be NULL, got %v", *in.ContextEditingTriggerTokens)
	}
	if in.ContextEditingExcludeTools != nil {
		t.Errorf("cleared exclude_tools must be NULL, got %q", in.ContextEditingExcludeTools)
	}
	if in.ContextEditingClearAtLeastTokens == nil || *in.ContextEditingClearAtLeastTokens != 8000 {
		t.Errorf("a field that was NOT cleared must still be carried forward: %v", in.ContextEditingClearAtLeastTokens)
	}

	// A value the client SENT wins over the stored one (including through settingsProtoToRow).
	sent := &apiv1.TenantSettings{ContextEditingTriggerTokens: ceI64(50000)}
	row := settingsProtoToRow(sent)
	mergeStallSettingsFromCurrent(&row, sent, cur)
	if row.ContextEditingTriggerTokens == nil || *row.ContextEditingTriggerTokens != 50000 {
		t.Errorf("a sent value must win, got %v", row.ContextEditingTriggerTokens)
	}
}

func TestBatchingTokenCountsRejectNegatives(t *testing.T) {
	neg := ceI64(-1)
	if err := validateStallSettings(&apiv1.TenantSettings{ContextEditingTriggerTokens: neg}); err == nil {
		t.Error("a negative trigger_tokens must be rejected")
	}
	if err := validateStallSettings(&apiv1.TenantSettings{ContextEditingClearAtLeastTokens: neg}); err == nil {
		t.Error("a negative clear_at_least_tokens must be rejected")
	}
	if err := validateStallSettings(&apiv1.TenantSettings{
		ContextEditingTriggerTokens: ceI64(0), ContextEditingClearAtLeastTokens: ceI64(5000),
	}); err != nil {
		t.Errorf("zero (unset) and positive values are valid: %v", err)
	}
}
