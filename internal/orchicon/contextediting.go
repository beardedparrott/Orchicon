package orchicon

// contextediting.go — keep the last N tool calls, summarize the rest.
//
// THE MODEL IS DELIBERATELY TRIVIAL, and that is the point. An earlier version of this file gated clearing
// on a fraction of the model's context window, with separate keep-recent / minimum-bytes / pressure-band
// knobs. Three things were wrong with that:
//
//  1. A FRACTION-OF-WINDOW TRIGGER IS A LIMIT CONTROL, NOT A COST CONTROL. Cost is driven by the ABSOLUTE
//     number of tokens re-sent every turn. A 200k context costs the same on a 1M window as on a 256k one,
//     so "clear at 50% of the window" never fires on a large-window model even while it is re-sending
//     100k tokens a turn. The knob did not mean what a cost knob has to mean.
//  2. OCCUPANCY WAS MEASURED AS BYTES/4 OF THE TRANSCRIPT. Most of what a warm session re-sends is CACHED
//     tokens, and the byte estimate is blind to that split (and off by whatever the real text-to-token
//     ratio is for code and tool output). Compaction next door measures occupancy correctly, as
//     InputTokens + CacheReadTokens; two mechanisms measuring the same thing different ways is a bug.
//  3. FOUR KNOBS, NO PREDICTABLE ANSWER. "When will it clear?" could not be answered from the settings,
//     which makes it impossible to reason about or to verify.
//
// THE RULE NOW: `keep_tool_calls` (default 20). Only the most recent N tool results stay verbatim; every
// older one is replaced with a short stub that keeps its IDENTITY — which tool ran, on what, and a note
// that the output was removed. The agent therefore still knows a call happened and what it was, so its
// plan and its reasoning stay intact, while the bulk of the bytes stop being re-sent.
//
// It is checked after every tool round, so the steady state is "the last N calls, plus whatever model
// text and tool calls have not resolved yet". No pressure gate, no bands, no minimum reclaim.
//
// OPTIONAL BATCHING (trigger_tokens, clear_at_least_tokens). The per-round rule above is the default and is
// unchanged. It has one cost the rule's author could not see from a token count: on a provider with an
// automatic prefix cache (DeepSeek, OpenAI-style, a local engine such as gufo) rewriting an OLD message
// invalidates every cached token AFTER it, so a sliding window that stubs one more result each round
// re-sends the whole window uncached each round. Measured on a local run with keep=50: reuse 97% -> 20% and
// first-token latency 2 s -> 45 s the round the window filled. The remedy is the one Anthropic documents for
// its own tool-result clearing: clear RARELY and in one batch, so the rewritten prefix is cached again and
// reused until the next batch.
//
//   - trigger_tokens: an ABSOLUTE token count (not a fraction of the window, so it answers objection 1 above).
//     Nothing is cleared while the prompt is smaller. The prompt size is measured the way compaction
//     measures it, input + cache-read tokens of the last request. 0 = no trigger (every round).
//   - clear_at_least_tokens: skip a clear that would free fewer tokens than this, because breaking the cache
//     for a small saving costs more than it returns. 0 = no floor.
//   - exclude_tools: tools whose results are never stubbed. Absent = the memory tools (their results are the
//     agent's recalled knowledge, not scratch output). [] = exclude nothing.
//
// After a batch, the next one waits for the prompt to regrow by max(clear_at_least, trigger/4) over its
// estimated post-clear size. Without that, a keep window that is itself larger than the trigger would put the
// policy back to clearing every round. The trigger is therefore where clearing STARTS, not a hard ceiling:
// stubs accumulate, so the prompt can sit up to that margin above it. Compaction remains the backstop.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// contextEditPolicy is the whole policy: how many tool results stay verbatim.
//
// ZERO OR ABSENT DISABLES CLEARING, which keeps an unconfigured deployment's behaviour unchanged.
type contextEditPolicy struct {
	// KeepToolCalls is how many of the most recent tool results are never touched. 0 disables.
	KeepToolCalls int
	// TriggerTokens defers clearing until the prompt reaches this many tokens (0 = clear every round).
	TriggerTokens int64
	// ClearAtLeastTokens skips a clear that would free fewer approximate tokens than this (0 = no floor).
	ClearAtLeastTokens int64
	// ExcludeTools are tool names whose results are never stubbed.
	ExcludeTools []string
}

// approxBytesPerToken converts reclaimed BYTES into an approximate token count for the two gates. It is
// deliberately coarse: it only decides whether a clear is worth breaking the cache, never what is cleared.
const approxBytesPerToken = 4

// defaultContextEditExcludeTools are never stubbed unless exclude_tools says otherwise: their results are
// what the agent RECALLED from durable memory, not scratch output it has already moved on from.
var defaultContextEditExcludeTools = []string{"memory_search", "memory_read", "memory_list"}

func (p contextEditPolicy) excludeSet() map[string]bool {
	if len(p.ExcludeTools) == 0 {
		return nil
	}
	m := make(map[string]bool, len(p.ExcludeTools))
	for _, n := range p.ExcludeTools {
		m[strings.TrimSpace(n)] = true
	}
	return m
}

// DefaultContextEditPolicy is the built-in policy. 20 is chosen to comfortably cover "the last several
// rounds of work" — a typical round is 1-4 tool calls — so the agent keeps everything it is actively
// reasoning about and loses only what it has already moved on from.
func DefaultContextEditPolicy() contextEditPolicy {
	return contextEditPolicy{KeepToolCalls: 20, ExcludeTools: append([]string(nil), defaultContextEditExcludeTools...)}
}

// contextEditState latches what clearing has done for this session (telemetry + transcript).
type contextEditState struct {
	cleared        int
	reclaimedBytes int
	// occupancy is the prompt size of the LAST request in tokens (input + cache-read), recorded by the loop
	// where usage arrives. 0 = not reported yet.
	occupancy int64
	// rearmAt is the prompt size the next batch waits for after a batch (see the header). 0 = unarmed.
	rearmAt int64
}

// contextEditPolicyFromSettings parses the `context_editing` block out of the merged budget JSON, beside
// `context_compaction` — both are context hygiene, so they live together in one document.
//
//	"context_editing": {"keep_tool_calls": 20}     // 0 or absent = disabled
func contextEditPolicyFromSettings(budgetJSON []byte) contextEditPolicy {
	pol := DefaultContextEditPolicy()
	pol.KeepToolCalls = 0 // DEFAULTS OFF: enabling this changes what every worker sees.
	if len(budgetJSON) == 0 {
		return pol
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(budgetJSON, &raw); err != nil {
		return pol
	}
	ceRaw, ok := raw["context_editing"]
	if !ok {
		return pol
	}
	var ce struct {
		KeepToolCalls      *int      `json:"keep_tool_calls"`
		TriggerTokens      *int64    `json:"trigger_tokens"`
		ClearAtLeastTokens *int64    `json:"clear_at_least_tokens"`
		ExcludeTools       *[]string `json:"exclude_tools"`
	}
	if err := json.Unmarshal(ceRaw, &ce); err != nil {
		return pol
	}
	if ce.KeepToolCalls != nil && *ce.KeepToolCalls > 0 {
		pol.KeepToolCalls = *ce.KeepToolCalls
	}
	if ce.TriggerTokens != nil && *ce.TriggerTokens > 0 {
		pol.TriggerTokens = *ce.TriggerTokens
	}
	if ce.ClearAtLeastTokens != nil && *ce.ClearAtLeastTokens > 0 {
		pol.ClearAtLeastTokens = *ce.ClearAtLeastTokens
	}
	if ce.ExcludeTools != nil { // present (even []) overrides the default; absent keeps it
		pol.ExcludeTools = append([]string(nil), (*ce.ExcludeTools)...)
	}
	return pol
}

// ContextEditingSettingsDoc is the operator-facing description of the block, kept beside the parser so
// the two cannot drift.
const ContextEditingSettingsDoc = "`context_editing` (nested in the merged budget JSON, beside " +
	"`context_compaction`): keep_tool_calls (default unset = off). Only the most recent N tool results stay " +
	"verbatim; older ones are replaced with a stub naming the tool and its arguments. Optional batching: " +
	"trigger_tokens (clear only once the prompt reaches this many tokens, then in one batch), " +
	"clear_at_least_tokens (skip a clear that frees less than this), exclude_tools (never stub these tools; " +
	"default the memory tools, [] = none). Batching keeps provider prefix caches warm between clears."

// clearedStubPrefix marks a result this file already cleared, so a later pass never double-clears and a
// test can assert the state exactly.
const clearedStubPrefix = "[orchicon: cleared"

// toolResultStub is what an old tool result becomes: who it was, and what it did.
//
// IT KEEPS THE IDENTITY ON PURPOSE. A stub that said only "removed" would leave the agent unable to tell
// which call it was looking at, and it would re-run the work to recover its own reasoning. Naming the tool
// and its arguments means the transcript still reads as a record of what happened — the agent knows the
// call happened, what it asked for, and that the output was dropped to save room — so it can decide
// whether re-running is actually necessary instead of being forced to.
func toolResultStub(toolName, argsJSON string) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		name = "tool"
	}
	summary := summarizeToolArgs(argsJSON)
	if summary == "" {
		return fmt.Sprintf("%s %s] output removed to save context — the call ran, its output is in the durable transcript.", clearedStubPrefix, name)
	}
	return fmt.Sprintf("%s %s %s] output removed to save context — the call ran, its output is in the durable transcript.", clearedStubPrefix, name, summary)
}

// summarizeToolArgs renders a SHORT identity for a tool call: the one argument that says what it operated
// on (a path, a command), truncated. A whole arg blob would defeat the purpose of the stub.
func summarizeToolArgs(argsJSON string) string {
	if strings.TrimSpace(argsJSON) == "" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &m); err != nil {
		// Not an object (or not JSON at all): keep a short slice of it as the identity rather than dropping
		// it, so the stub still says what the call was given.
		if raw := truncateArg(argsJSON); raw != "" {
			return "(" + raw + ")"
		}
		return ""
	}
	// The most informative single argument, in preference order.
	for _, key := range []string{"filePath", "path", "command", "pattern", "query", "url", "id"} {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return fmt.Sprintf("(%s)", truncateArg(v))
		}
	}
	return ""
}

// truncateArg keeps an argument identity short enough to be cheap.
func truncateArg(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	const max = 120
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// keepRecentToolResults is the pure core: walk the history's tool results OLDEST-FIRST, leave the newest
// keep verbatim, replace every older one with a stub. Returns how many were cleared and the bytes those
// payloads occupied.
//
// The TOOL IDENTITY is read from the matching assistant tool_use in the same history (by call id), because
// a tool result carries only the id and its output — the name and arguments live on the request.
func keepRecentToolResults(history []Message, keep int) (cleared int, reclaimedBytes int) {
	return clearToolResults(history, keep, nil, true)
}

// clearToolResults is keepRecentToolResults with a tool exclusion list and a dry-run switch. The keep window
// counts EVERY tool result (excluded ones included); excluded tools are simply skipped when stubbing. With
// apply=false nothing is modified and the return values say what an apply would have done.
func clearToolResults(history []Message, keep int, exclude map[string]bool, apply bool) (cleared int, reclaimedBytes int) {
	if keep <= 0 {
		return 0, 0
	}
	// Index the tool_use side by call id so a result can be labelled with what it actually called.
	type callMeta struct{ name, args string }
	meta := map[string]callMeta{}
	for _, m := range history {
		for _, c := range m.Content {
			if c.ToolUse != nil {
				meta[c.ToolUse.ToolCallID] = callMeta{name: c.ToolUse.Name, args: c.ToolUse.ArgsJSON}
			}
		}
	}

	// Collect every tool-result location, oldest first.
	type ref struct{ msg, content int }
	var results []ref
	for mi := range history {
		for ci := range history[mi].Content {
			if history[mi].Content[ci].ToolResult != nil {
				results = append(results, ref{mi, ci})
			}
		}
	}
	if len(results) <= keep {
		return 0, 0
	}

	// Everything older than the newest `keep`.
	for _, r := range results[:len(results)-keep] {
		tr := history[r.msg].Content[r.content].ToolResult
		if tr == nil {
			continue
		}
		if strings.HasPrefix(tr.Content, clearedStubPrefix) {
			continue // idempotent
		}
		// An ERROR is never stubbed: it is the reason the worker changed approach, and an agent that cannot
		// see which call failed is one that repeats the failure.
		if tr.IsError {
			continue
		}
		m := meta[tr.ToolCallID]
		if exclude[m.name] {
			continue // never stubbed: recalled knowledge, not scratch output
		}
		reclaimedBytes += len(tr.Content)
		cleared++
		if !apply {
			continue
		}
		tr.Content = toolResultStub(m.name, m.args)
		history[r.msg].Content[r.content].ToolResult = tr
	}
	return cleared, reclaimedBytes
}

// overlayTenantContextEditing layers the tenant's typed manifest values over a policy parsed from the budget
// document. A nil/zero value leaves the document's value alone; the reconciler passes nil for all of them
// when the worker defines its own context_editing block, so a worker-level value is never overwritten here.
// exclude is a JSON array of tool names: nil = unset, `[]` = exclude nothing.
func overlayTenantContextEditing(pol contextEditPolicy, keep *int32, trigger, clearAtLeast *int64, exclude []byte) contextEditPolicy {
	if keep != nil && *keep > 0 {
		pol.KeepToolCalls = int(*keep)
	}
	if trigger != nil && *trigger > 0 {
		pol.TriggerTokens = *trigger
	}
	if clearAtLeast != nil && *clearAtLeast > 0 {
		pol.ClearAtLeastTokens = *clearAtLeast
	}
	if exclude != nil {
		var names []string
		if err := json.Unmarshal(exclude, &names); err == nil {
			pol.ExcludeTools = names // [] => exclude nothing
		}
	}
	return pol
}

// applyContextEditing is the whole per-round decision, pure so a test can drive it without a Session: it
// decides whether this round may rewrite old results and, if so, does it. reason names why nothing happened.
func applyContextEditing(history []Message, pol contextEditPolicy, st *contextEditState) (cleared, reclaimedBytes int, reason string) {
	if pol.KeepToolCalls <= 0 {
		return 0, 0, "disabled"
	}
	if pol.TriggerTokens > 0 {
		switch {
		case st.occupancy <= 0:
			return 0, 0, "occupancy_unknown"
		case st.occupancy < pol.TriggerTokens:
			return 0, 0, "below_trigger"
		case st.rearmAt > 0 && st.occupancy < st.rearmAt:
			return 0, 0, "rearming"
		}
	}
	exclude := pol.excludeSet()
	if pol.ClearAtLeastTokens > 0 {
		_, would := clearToolResults(history, pol.KeepToolCalls, exclude, false)
		if int64(would)/approxBytesPerToken < pol.ClearAtLeastTokens {
			return 0, 0, "below_clear_at_least"
		}
	}
	cleared, reclaimedBytes = clearToolResults(history, pol.KeepToolCalls, exclude, true)
	if cleared == 0 {
		return 0, 0, "nothing_to_clear"
	}
	st.cleared += cleared
	st.reclaimedBytes += reclaimedBytes
	if pol.TriggerTokens > 0 {
		// Wait for the prompt to regrow before the next batch, or a keep window larger than the trigger would
		// clear every round again.
		regrow := pol.TriggerTokens / 4
		if pol.ClearAtLeastTokens > regrow {
			regrow = pol.ClearAtLeastTokens
		}
		after := st.occupancy - int64(reclaimedBytes)/approxBytesPerToken
		if after < 0 {
			after = 0
		}
		st.rearmAt = after + regrow
	}
	return cleared, reclaimedBytes, ""
}

// clearConsumedToolResults applies the policy after each tool round. With no trigger configured this is the
// original rule: keep the last N tool results and stub the rest.
func (s *Session) clearConsumedToolResults(ctx context.Context) {
	cleared, reclaimed, _ := applyContextEditing(s.history, s.cep, &s.ces)
	if cleared == 0 {
		return
	}
	s.log.Info("context editing: stubbed old tool results",
		"execution", s.id, "cleared", cleared, "reclaimed_bytes", reclaimed,
		"keep", s.cep.KeepToolCalls, "trigger_tokens", s.cep.TriggerTokens,
		"occupancy", s.ces.occupancy, "total_cleared", s.ces.cleared)
	// Durable record, so a reader (and the recovery seed) can tell deliberate stubbing from lost data.
	_ = s.transcript.Append(TransContextEdit, map[string]any{
		"cleared": cleared, "reclaimed_bytes": reclaimed, "keep": s.cep.KeepToolCalls,
		"trigger_tokens": s.cep.TriggerTokens, "occupancy": s.ces.occupancy,
	})
}
