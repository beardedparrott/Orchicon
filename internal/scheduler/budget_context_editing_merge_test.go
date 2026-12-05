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
