package orchicon

import (
	"fmt"
	"strings"
	"testing"
)

// These pin the OPTIONAL batching of context editing: trigger_tokens, clear_at_least_tokens, exclude_tools.
// The per-round rule (no trigger) is pinned by contextediting_test.go and must not change.

// ceHistoryBytes is a rough size of what the history would cost to send, in bytes: tool output plus the
// arguments of the call that produced it. Stubs are small, so clearing visibly shrinks it.
func ceHistoryBytes(h []Message) int {
	n := 0
	for _, m := range h {
		for _, c := range m.Content {
			if c.ToolResult != nil {
				n += len(c.ToolResult.Content)
			}
			if c.ToolUse != nil {
				n += len(c.ToolUse.ArgsJSON)
			}
		}
	}
	return n
}

func ceNamedPairs(n int, name string, size int, idPrefix string) []Message {
	var h []Message
	for i := 0; i < n; i++ {
		h = append(h, ceToolPair(fmt.Sprintf("%s-%d", idPrefix, i), name, `{"command":"x"}`, strings.Repeat("x", size), false)...)
	}
	return h
}

func TestTriggerDefersClearingUntilThePromptIsLarge(t *testing.T) {
	pol := contextEditPolicy{KeepToolCalls: 5, TriggerTokens: 10000}
	h := ceHistoryOf(30)
	st := &contextEditState{occupancy: 9999}

	cleared, _, why := applyContextEditing(h, pol, st)
	if cleared != 0 || why != "below_trigger" {
		t.Fatalf("below the trigger nothing may be cleared: cleared=%d reason=%q", cleared, why)
	}
	for _, c := range ceResultContents(h) {
		if strings.HasPrefix(c, clearedStubPrefix) {
			t.Fatal("history was modified below the trigger; that breaks the prefix cache for nothing")
		}
	}

	st.occupancy = 10000
	cleared, _, why = applyContextEditing(h, pol, st)
	if cleared != 25 || why != "" {
		t.Fatalf("at the trigger the whole stale batch goes at once: cleared=%d (want 25) reason=%q", cleared, why)
	}
}

func TestUnknownOccupancyNeverClearsWhenATriggerIsSet(t *testing.T) {
	pol := contextEditPolicy{KeepToolCalls: 5, TriggerTokens: 10000}
	h := ceHistoryOf(30)
	cleared, _, why := applyContextEditing(h, pol, &contextEditState{})
	if cleared != 0 || why != "occupancy_unknown" {
		t.Fatalf("a provider that has not reported usage yet must not trigger clearing: cleared=%d reason=%q", cleared, why)
	}
}

func TestNoTriggerKeepsTheOriginalPerRoundRule(t *testing.T) {
	pol := contextEditPolicy{KeepToolCalls: 5}
	h := ceHistoryOf(8)
	cleared, _, _ := applyContextEditing(h, pol, &contextEditState{})
	if cleared != 3 {
		t.Fatalf("with no trigger the original rule applies (8 calls, keep 5 => 3 cleared), got %d", cleared)
	}
	// One more round: exactly one more result ages out.
	h = append(h, ceToolPair("late", "bash", `{"command":"y"}`, strings.Repeat("y", 1000), false)...)
	if cleared, _, _ = applyContextEditing(h, pol, &contextEditState{}); cleared != 1 {
		t.Fatalf("each later round stubs the one result that aged out, got %d", cleared)
	}
}

func TestClearAtLeastSkipsASmallClear(t *testing.T) {
	// 10 results of 1000 bytes (~250 tokens each), keep 5 => 5 stale results ~1250 tokens.
	h := ceHistoryOf(10)
	small := contextEditPolicy{KeepToolCalls: 5, ClearAtLeastTokens: 2000}
	cleared, _, why := applyContextEditing(h, small, &contextEditState{})
	if cleared != 0 || why != "below_clear_at_least" {
		t.Fatalf("a clear that frees less than the floor must be skipped: cleared=%d reason=%q", cleared, why)
	}
	enough := contextEditPolicy{KeepToolCalls: 5, ClearAtLeastTokens: 1000}
	if cleared, _, _ = applyContextEditing(h, enough, &contextEditState{}); cleared != 5 {
		t.Fatalf("a clear that clears the floor should run: cleared=%d (want 5)", cleared)
	}
}

func TestExcludedToolsAreNeverStubbed(t *testing.T) {
	h := ceNamedPairs(10, "memory_search", 1000, "mem")
	h = append(h, ceNamedPairs(10, "bash", 1000, "sh")...)
	pol := contextEditPolicy{KeepToolCalls: 5, ExcludeTools: []string{"memory_search"}}
	cleared, _, _ := applyContextEditing(h, pol, &contextEditState{})
	// 20 results, newest 5 are bash. Stale = 10 memory + 5 bash; only the 5 bash may be stubbed.
	if cleared != 5 {
		t.Fatalf("only non-excluded stale results may be stubbed: cleared=%d (want 5)", cleared)
	}
	for i, c := range ceResultContents(h)[:10] {
		if strings.HasPrefix(c, clearedStubPrefix) {
			t.Errorf("memory_search result %d was stubbed; recalled knowledge must survive", i)
		}
	}
}

func TestPolicyParsesBatchingKnobs(t *testing.T) {
	got := contextEditPolicyFromSettings([]byte(
		`{"context_editing":{"keep_tool_calls":20,"trigger_tokens":120000,"clear_at_least_tokens":8000}}`))
	if got.KeepToolCalls != 20 || got.TriggerTokens != 120000 || got.ClearAtLeastTokens != 8000 {
		t.Fatalf("knobs not parsed: %+v", got)
	}
	// Absent exclude_tools => the memory tools.
	want := map[string]bool{"memory_search": true, "memory_read": true, "memory_list": true}
	if len(got.ExcludeTools) != len(want) {
		t.Fatalf("default exclude_tools = %v, want the memory tools", got.ExcludeTools)
	}
	for _, n := range got.ExcludeTools {
		if !want[n] {
			t.Errorf("unexpected default exclude %q", n)
		}
	}
	// Present-but-empty means exclude nothing; a custom list replaces the default.
	none := contextEditPolicyFromSettings([]byte(`{"context_editing":{"keep_tool_calls":5,"exclude_tools":[]}}`))
	if len(none.ExcludeTools) != 0 {
		t.Errorf("exclude_tools [] must exclude nothing, got %v", none.ExcludeTools)
	}
	custom := contextEditPolicyFromSettings([]byte(`{"context_editing":{"keep_tool_calls":5,"exclude_tools":["read"]}}`))
	if len(custom.ExcludeTools) != 1 || custom.ExcludeTools[0] != "read" {
		t.Errorf("custom exclude_tools not honoured: %v", custom.ExcludeTools)
	}
	// Negative / zero knobs are ignored (batching stays off).
	zero := contextEditPolicyFromSettings([]byte(`{"context_editing":{"keep_tool_calls":5,"trigger_tokens":0,"clear_at_least_tokens":-3}}`))
	if zero.TriggerTokens != 0 || zero.ClearAtLeastTokens != 0 {
		t.Errorf("zero/negative knobs must read as off: %+v", zero)
	}
}

func TestDryRunDoesNotModifyHistory(t *testing.T) {
	h := ceHistoryOf(12)
	before := ceHistoryBytes(h)
	cleared, bytes := clearToolResults(h, 5, nil, false)
	if cleared != 7 || bytes <= 0 {
		t.Fatalf("dry run should report what it would do: cleared=%d bytes=%d", cleared, bytes)
	}
	if after := ceHistoryBytes(h); after != before {
		t.Fatalf("dry run modified the history: %d -> %d bytes", before, after)
	}
}

// ceSimulate runs a session of `rounds` tool rounds the way the loop does: the request is sent (its size is
// what the provider reports as occupancy), the tool result is appended, then clearing runs.
func ceSimulate(pol contextEditPolicy, rounds int, headTokens int64) (clearRounds int, maxOccupancy int64) {
	var h []Message
	st := &contextEditState{}
	for i := 0; i < rounds; i++ {
		st.occupancy = headTokens + int64(ceHistoryBytes(h)/approxBytesPerToken)
		if st.occupancy > maxOccupancy {
			maxOccupancy = st.occupancy
		}
		h = append(h, ceToolPair(fmt.Sprintf("c%d", i), "bash", `{"command":"go test"}`, strings.Repeat("x", 1000), false)...)
		if cleared, _, _ := applyContextEditing(h, pol, st); cleared > 0 {
			clearRounds++
		}
	}
	return clearRounds, maxOccupancy
}

// TestBatchingKeepsThePrefixStable is the point of the feature. Every round that clears rewrites an OLD
// message, which invalidates a provider's cached prefix from that message on. Per-round clearing does that
// on every round once the window is full; batching does it a handful of times.
func TestBatchingKeepsThePrefixStable(t *testing.T) {
	const rounds, head = 120, 2000
	perRound, _ := ceSimulate(contextEditPolicy{KeepToolCalls: 5}, rounds, head)
	if perRound != rounds-5 {
		t.Fatalf("per-round clearing should rewrite the prefix every round after the window fills: %d (want %d)", perRound, rounds-5)
	}
	trigger := int64(8000)
	batched, maxOcc := ceSimulate(contextEditPolicy{KeepToolCalls: 5, TriggerTokens: trigger}, rounds, head)
	if batched*8 > perRound {
		t.Errorf("batching should cut prefix rewrites by far more than 8x: batched=%d per-round=%d", batched, perRound)
	}
	if batched == 0 {
		t.Error("batching must still clear once the trigger is crossed")
	}
	// The trigger is where clearing STARTS, not a hard ceiling: stubs accumulate, so the post-clear floor
	// rises and the next batch waits for the re-arm margin (trigger/4) of regrowth. Compaction is the backstop.
	if limit := trigger + trigger/4 + 500; maxOcc > limit {
		t.Errorf("the prompt must stay within the trigger plus the re-arm margin: max occupancy %d, limit %d", maxOcc, limit)
	}
}

// TestRearmStopsAKeepWindowLargerThanTheTriggerFromClearingEveryRound: with keep=30 the window alone is
// ~7500 tokens + head, above the trigger, so without re-arming every round would clear one result again.
func TestRearmStopsAKeepWindowLargerThanTheTriggerFromClearingEveryRound(t *testing.T) {
	const rounds, head = 200, 2000
	pol := contextEditPolicy{KeepToolCalls: 30, TriggerTokens: 8000}
	batched, _ := ceSimulate(pol, rounds, head)
	perRound, _ := ceSimulate(contextEditPolicy{KeepToolCalls: 30}, rounds, head)
	if batched > 40 || batched*3 > perRound {
		t.Fatalf("re-arming should keep clears rare even when keep > trigger: batched=%d per-round=%d", batched, perRound)
	}
}

// TestWorkerOverrideDocumentsDriveThePolicy pins the end of the chain: the document the reconciler hands a
// session (tenant default merged with the worker's override, see scheduler.mergeBudgets, where the worker's
// context_editing block replaces the tenant's) must produce the policy the operator asked for.
func TestWorkerOverrideDocumentsDriveThePolicy(t *testing.T) {
	// A worker that switches clearing off, whatever the tenant default says.
	off := contextEditPolicyFromSettings([]byte(`{"tool_call_count":300,"context_editing":{"keep_tool_calls":0}}`))
	if off.KeepToolCalls != 0 {
		t.Errorf("worker override keep_tool_calls=0 must disable clearing, got keep=%d", off.KeepToolCalls)
	}
	if cleared, _, why := applyContextEditing(ceHistoryOf(40), off, &contextEditState{}); cleared != 0 || why != "disabled" {
		t.Errorf("a disabled policy must not touch the history: cleared=%d reason=%q", cleared, why)
	}

	// A local-model worker that batches and protects recalled memory.
	local := contextEditPolicyFromSettings([]byte(
		`{"context_editing":{"keep_tool_calls":20,"trigger_tokens":150000,"clear_at_least_tokens":10000,"exclude_tools":["memory_search","memory_read"]}}`))
	if local.KeepToolCalls != 20 || local.TriggerTokens != 150000 || local.ClearAtLeastTokens != 10000 {
		t.Fatalf("batching override not honoured: %+v", local)
	}
	// 4000-byte results: the 20 stale ones free ~20k tokens, above the 10k clear_at_least floor.
	h := ceNamedPairs(40, "bash", 4000, "b")
	st := &contextEditState{occupancy: 149999}
	if cleared, _, why := applyContextEditing(h, local, st); cleared != 0 || why != "below_trigger" {
		t.Errorf("below the trigger nothing may change: cleared=%d reason=%q", cleared, why)
	}
	st.occupancy = 150000
	if cleared, _, _ := applyContextEditing(h, local, st); cleared != 20 {
		t.Errorf("at the trigger the stale batch (40-20) clears at once, got %d", cleared)
	}
}

func TestOverlayTenantContextEditing(t *testing.T) {
	i32 := func(v int32) *int32 { return &v }
	i64 := func(v int64) *int64 { return &v }
	doc := contextEditPolicyFromSettings([]byte(`{"context_editing":{"keep_tool_calls":10,"trigger_tokens":50000}}`))

	// Tenant typed values override the document's, field by field.
	got := overlayTenantContextEditing(doc, i32(50), i64(120000), i64(8000), []byte(`["memory_search","read_file"]`))
	if got.KeepToolCalls != 50 || got.TriggerTokens != 120000 || got.ClearAtLeastTokens != 8000 {
		t.Errorf("tenant values must overlay the document: %+v", got)
	}
	if len(got.ExcludeTools) != 2 || got.ExcludeTools[1] != "read_file" {
		t.Errorf("exclude_tools not overlaid: %v", got.ExcludeTools)
	}

	// Nothing from the tenant (what the reconciler passes when the worker defines its own block): the
	// document stands, including its default exclude list.
	kept := overlayTenantContextEditing(doc, nil, nil, nil, nil)
	if kept.KeepToolCalls != 10 || kept.TriggerTokens != 50000 {
		t.Errorf("nil tenant values must leave the document alone: %+v", kept)
	}
	if len(kept.ExcludeTools) != len(defaultContextEditExcludeTools) {
		t.Errorf("unset exclude_tools must keep the default memory tools: %v", kept.ExcludeTools)
	}

	// Zero does not override (0 = unset for the numeric knobs).
	zero := overlayTenantContextEditing(doc, i32(0), i64(0), i64(0), nil)
	if zero.KeepToolCalls != 10 || zero.TriggerTokens != 50000 {
		t.Errorf("zero tenant values must not override: %+v", zero)
	}

	// An explicit empty array means exclude nothing, which is different from unset.
	none := overlayTenantContextEditing(doc, nil, nil, nil, []byte(`[]`))
	if len(none.ExcludeTools) != 0 {
		t.Errorf("exclude_tools [] must exclude nothing, got %v", none.ExcludeTools)
	}
	// Garbage in the column must not clobber a good policy.
	bad := overlayTenantContextEditing(doc, nil, nil, nil, []byte(`not json`))
	if len(bad.ExcludeTools) != len(defaultContextEditExcludeTools) {
		t.Errorf("an unparseable exclude_tools must be ignored, got %v", bad.ExcludeTools)
	}
}
