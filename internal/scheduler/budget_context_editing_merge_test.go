package scheduler

import (
	"encoding/json"
	"testing"
)

// mergeBudgets layers a worker's budget_overrides over the tenant default at the TOP-LEVEL key. For
// context editing that means the worker's `context_editing` block REPLACES the tenant's whole block. Two
// consequences operators rely on, pinned here so a change to the merge cannot silently break them:
//
//  1. a worker can turn clearing OFF while the tenant default keeps it on for everyone else
//     (keep_tool_calls 0 reads as disabled), which is how a local-model worker avoids breaking its
//     provider's prefix cache;
//  2. a worker can set its own batching knobs without inheriting half of the tenant's block.
func TestWorkerContextEditingBlockReplacesTenantBlock(t *testing.T) {
	tenant := []byte(`{"tool_call_count":300,"context_editing":{"keep_tool_calls":50,"trigger_tokens":90000}}`)
	worker := []byte(`{"context_editing":{"keep_tool_calls":0}}`)

	var m map[string]any
	if err := json.Unmarshal(mergeBudgets(tenant, worker), &m); err != nil {
		t.Fatalf("unmarshal merged: %v", err)
	}
	if v, _ := m["tool_call_count"].(float64); v != 300 {
		t.Errorf("unrelated tenant keys must survive the merge, tool_call_count = %v", m["tool_call_count"])
	}
	ce, ok := m["context_editing"].(map[string]any)
	if !ok {
		t.Fatalf("context_editing missing after merge: %v", m)
	}
	if len(ce) != 1 {
		t.Errorf("the worker's block must REPLACE the tenant's, not blend with it: %v", ce)
	}
	if v, _ := ce["keep_tool_calls"].(float64); v != 0 {
		t.Errorf("worker keep_tool_calls = %v, want 0 (clearing off for this worker)", ce["keep_tool_calls"])
	}
	if _, inherited := ce["trigger_tokens"]; inherited {
		t.Error("tenant trigger_tokens leaked into the worker's replaced block")
	}
}

// TestWorkerContextEditingBeatsTheTenantColumn pins the precedence the session comment always promised:
// a worker that defines its own context_editing block wins over the tenant's typed column, including a
// worker value of 0 (clearing off). Without this the tenant column was layered back over it.
func TestWorkerContextEditingBeatsTheTenantColumn(t *testing.T) {
	tenant := int32(50)
	cases := []struct {
		name   string
		worker string
		want   *int32
	}{
		{"worker switches it off", `{"context_editing":{"keep_tool_calls":0}}`, nil},
		{"worker sets its own", `{"context_editing":{"keep_tool_calls":20,"trigger_tokens":150000}}`, nil},
		{"worker silent on editing keeps the tenant column", `{"tool_call_count":50}`, &tenant},
		{"empty override keeps the tenant column", `{}`, &tenant},
		{"no override keeps the tenant column", ``, &tenant},
		{"unparseable override keeps the tenant column", `not json`, &tenant},
	}
	for _, c := range cases {
		got := resolveContextEditingKeep(&tenant, []byte(c.worker))
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if got := resolveContextEditingKeep(nil, []byte(`{}`)); got != nil {
		t.Errorf("no tenant column and no worker block must stay unset, got %v", *got)
	}
}

func TestResolveContextEditingBatching(t *testing.T) {
	trig, floor := int64(120000), int64(8000)
	excl := []byte(`["memory_search"]`)

	// No worker block: the tenant columns travel.
	for _, worker := range []string{``, `{}`, `{"tool_call_count":50}`, `not json`} {
		gt, gf, ge := resolveContextEditingBatching(&trig, &floor, excl, []byte(worker))
		if gt == nil || *gt != trig || gf == nil || *gf != floor || string(ge) != string(excl) {
			t.Errorf("worker %q: tenant values must pass through, got %v %v %q", worker, gt, gf, ge)
		}
	}
	// A worker that defines its own block replaces the tenant's entirely: nothing from the tenant travels.
	for _, worker := range []string{`{"context_editing":{"keep_tool_calls":0}}`, `{"context_editing":{"keep_tool_calls":20,"trigger_tokens":1}}`} {
		gt, gf, ge := resolveContextEditingBatching(&trig, &floor, excl, []byte(worker))
		if gt != nil || gf != nil || ge != nil {
			t.Errorf("worker %q defines the block, so no tenant value may travel, got %v %v %q", worker, gt, gf, ge)
		}
	}
}
