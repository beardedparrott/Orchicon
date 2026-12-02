package orchicon

// It fires ONLY on (a) approaching the model's TRUE context window (resolved via live hints only —
// see contextwindow.go).

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/beardedparrott/orchicon/internal/opencode"
)

// Default compaction policy knobs (env-tunable).
const (
	// defaultWindowPressureFrac is the fraction of the model's true
	// context window at which window compaction arms.
	defaultWindowPressureFrac = 0.8
	// defaultRecentTurns is how many trailing messages stay verbatim.
	defaultRecentTurns = 6
	// defaultCompactionBands divides the window into bands for the
	// at-most-once-per-band latch.
	defaultCompactionBands = 4
)

// CompactPolicy is the session's compaction configuration. Populated from
// tenant/worker settings (merged BudgetJSON keys) with built-in defaults.
type CompactPolicy struct {
	// Enabled is the master switch (context_compaction.enabled).
	Enabled bool
	// PressureFrac is the window-pressure trigger threshold.
	PressureFrac float64
	// RecentTurns keeps this many trailing messages verbatim.
	RecentTurns int
	// CompactMaxTurns is the turn-count context-hygiene gate (compact_max_turns, opencode parity): when
	// the turn count reaches this many turns since the last compaction.
	CompactMaxTurns int
}

// DefaultCompactPolicy returns the built-in policy (used when the merged
// settings JSON carries no context_compaction keys).
func DefaultCompactPolicy() CompactPolicy {
	return CompactPolicy{
		Enabled:         true,
		PressureFrac:    defaultWindowPressureFrac,
		RecentTurns:     defaultRecentTurns,
		CompactMaxTurns: opencode.DefaultCompactMaxTurns(),
	}
}

// compactState latches compaction progress on the session.
type compactState struct {
	mu sync.Mutex

	lastCompactStep int  // step of the last compaction (0 = never)
	compactions     int  // per-execution compaction count
	armed           bool // window trigger armed (only when a live hint resolved)
	hint            ContextWindowHint
	budget          *opencode.BudgetLadder
	spend           *opencode.BudgetSpend
	lastBand        int // last fired window-pressure band
	// firedWarn is the one-shot latch per (dimension, tier) — opencode's firedWarn parity. A single
	// string latch thrashed: with two dimensions above a tier at once each overwrote the other and the
	// warning re-fired every turn. Lazily initialised in evaluateBudgetLadder so zero-value
	// compactState{} literals stay valid.
	firedWarn map[string]bool
}

// MemoryPolicy is the session's memory settings (D3/D4).
type MemoryPolicy struct {
	Enabled       bool
	DigestEntries int
}

// DefaultMemoryPolicy returns the built-in memory policy.
func DefaultMemoryPolicy() MemoryPolicy {
	return MemoryPolicy{Enabled: true, DigestEntries: 5}
}

// policyFromSettings parses the compaction/memory policy from the merged budget JSON's
// context_compaction / memory keys (D4: these ride the existing BudgetLadder transport.
func policyFromSettings(budgetJSON []byte) (CompactPolicy, MemoryPolicy) {
	cp := DefaultCompactPolicy()
	mp := DefaultMemoryPolicy()
	if len(budgetJSON) == 0 {
		return cp, mp
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(budgetJSON, &raw); err != nil {
		return cp, mp
	}
	if ccRaw, ok := raw["context_compaction"]; ok {
		var cc struct {
			Enabled      *bool    `json:"enabled"`
			PressureFrac *float64 `json:"pressure_frac"`
			RecentTurns  *int     `json:"recent_turns"`
		}
		if err := json.Unmarshal(ccRaw, &cc); err == nil {
			if cc.Enabled != nil {
				cp.Enabled = *cc.Enabled
			}
			if cc.PressureFrac != nil && *cc.PressureFrac > 0 && *cc.PressureFrac <= 1 {
				cp.PressureFrac = *cc.PressureFrac
			}
			if cc.RecentTurns != nil && *cc.RecentTurns > 0 {
				cp.RecentTurns = *cc.RecentTurns
			}
		}
	}
	if mRaw, ok := raw["memory"]; ok {
		var m struct {
			Enabled       *bool `json:"enabled"`
			DigestEntries *int  `json:"digest_entries"`
		}
		if err := json.Unmarshal(mRaw, &m); err == nil {
			if m.Enabled != nil {
				mp.Enabled = *m.Enabled
			}
			if m.DigestEntries != nil && *m.DigestEntries > 0 {
				mp.DigestEntries = *m.DigestEntries
			}
		}
	}
	// compact_max_turns is a TOP-LEVEL merged-budget key (opencode parity: the same key opencode's
	// parseBudgetSpec reads), not nested under context_compaction.
	if cmRaw, ok := raw["compact_max_turns"]; ok {
		var maxTurns *float64
		if err := json.Unmarshal(cmRaw, &maxTurns); err == nil && maxTurns != nil {
			if *maxTurns <= 0 {
				cp.CompactMaxTurns = 0 // explicit 0 disables the gate
			} else {
				cp.CompactMaxTurns = int(*maxTurns)
			}
		}
	}
	return cp, mp
}

// budgetDims is every dimension of the shared budget ladder (opencode's dimFromName parity). The
// native engine evaluates ALL of them: warnings are advisory and independent of the compaction
// policy, so omitting one silently disabled its 50/75/90% warnings and its abort.
var budgetDims = []string{"tokens", "cost_usd", "tool_call_count", "wall_clock_seconds"}

// evaluateBudgetLadder runs the budget ladder over all four dimensions, INDEPENDENT of the
// compaction policy. It returns abort="budget_abort:<dim>" on the first terminal tier; otherwise it
// queues each newly crossed warn/escalate/final tier's configured BudgetLadder.Message text once per
// (dimension, tier) and returns the first tier eligible to compact.
//
// The message text is never written here: it is read from the ladder (one source of truth shared with
// opencode) and queued as an injected user turn with source "budget_warning".
// Caller holds s.cs.mu.
func (s *Session) evaluateBudgetLadder() (abort, compactKey string) {
	elapsed := time.Since(s.startedAt)
	for _, dim := range budgetDims {
		frac := s.cs.spend.Fraction(s.cs.budget, dim, elapsed, s.toolUses)
		if frac < 0 {
			continue // no effective limit on this dimension
		}
		lvl := s.cs.budget.LevelName(dim, frac)
		if lvl == "abort" {
			// Abort is terminal and independent of the compaction policy: once crossed the session ends,
			// and no earlier dimension's compaction may mask it.
			return "budget_abort:" + dim, ""
		}
		switch lvl {
		case "warn", "escalate", "final":
		default:
			continue
		}
		key := dim + ":" + lvl
		if s.cs.firedWarn == nil {
			s.cs.firedWarn = map[string]bool{}
		}
		if s.cs.firedWarn[key] {
			continue // already fired on this (dimension, tier)
		}
		s.cs.firedWarn[key] = true
		if msg := s.cs.budget.Message(dim, frac); msg != "" {
			s.log.Warn("budget warning queued", "execution", s.id, "dimension", dim, "tier", lvl, "fraction", frac)
			s.queueInjectedWithSource(msg, injectSourceBudgetWarning)
		}
		if compactKey == "" && s.cs.budget.CompactsDim(dim) && s.cs.budget.CompactsAt(lvl) {
			compactKey = key
		}
	}
	return "", compactKey
}

// maybeCompact evaluates the budget ladder and then the three compaction triggers at a quiet
// boundary (after a completed turn) and fires compactPolicy when a trigger is armed.
//
// Phase 1 — the budget ladder — always runs whenever the session carries a budget, and the spend
// accumulator counts EVERY turn. It is deliberately decoupled from the compaction policy: disabling
// context_compaction, reaching ORCHICON_COMPACT_MAX, or a turn with no resolvable context window
// must not suppress budget warnings or the terminal budget_abort (opencode parity).
//
// Phase 2 — compaction — keeps its guards unchanged.
func (s *Session) maybeCompact(ctx context.Context, step int, usage Usage) string {
	s.cs.mu.Lock()
	defer s.cs.mu.Unlock()
	if s.cs.budget == nil {
		return ""
	}

	// Live usage only: fold this turn's REAL provider-reported usage into the shared accumulator (never
	// an estimate). Every turn counts — including step 1 and every turn past the compaction cap — or the
	// tokens/cost dimensions would under-report and their abort could never fire.
	s.cs.spend.AddFromUsage(usage.InputTokens, usage.OutputTokens, usage.ReasoningTokens, usage.CacheReadTokens, usage.CostUSD)

	// Phase 1: the budget ladder across all four dimensions. Never gated by the compaction policy.
	abort, budgetKey := s.evaluateBudgetLadder()
	if abort != "" {
		return abort
	}

	// Phase 2: compaction. The guards below gate COMPACTION ONLY.
	if !s.cp.Enabled {
		return ""
	}
	if step < 2 {
		return "" // min-turn floor: never compact at session start
	}
	maxC := s.cs.budget.CompactionMax()
	if maxC == 0 || s.cs.compactions >= maxC {
		return "" // per-execution cap reached
	}

	// Trigger (a): true context-window pressure (armed only when a live hint resolved — no hint means
	// the window trigger is inert).
	hint := s.resolveContextWindow(ctx)
	if hint.Ok && hint.Tokens > 0 {
		s.cs.armed = true
		s.cs.hint = hint
		occupancy := usage.InputTokens + usage.CacheReadTokens
		if occupancy <= 0 {
			return ""
		}
		frac := float64(occupancy) / float64(hint.Tokens)
		if frac >= s.cp.PressureFrac {
			band := int(frac * defaultCompactionBands)
			if band > s.cs.lastBand {
				s.cs.lastBand = band
				if s.doCompact(step, "window_pressure") {
					return "compacted:window_pressure"
				}
			}
		}
	}

	// Trigger (b): the budget gate. Phase 1 already latched every newly crossed tier and reported the
	// FIRST tier (across all dimensions) whose dimension+tier is eligible to compact — so an earlier
	// dimension's compaction can no longer mask a later dimension's warning or abort.
	if budgetKey != "" {
		if s.doCompact(step, "budget:"+budgetKey) {
			return "compacted:budget:" + budgetKey
		}
		return "" // an attempted budget compaction ends this evaluation, as before
	}

	// Trigger (c): the turn-count context-hygiene gate (compact_max_turns.
	if s.cp.CompactMaxTurns > 0 {
		turnsSinceLastCompact := step
		if s.cs.lastCompactStep > 0 {
			turnsSinceLastCompact = step - s.cs.lastCompactStep
		}
		if turnsSinceLastCompact >= s.cp.CompactMaxTurns && s.doCompact(step, "turn_count") {
			return "compacted:turn_count"
		}
	}
	return ""
}

// doCompact applies the middle-only compaction policy to history.
// Caller holds s.cs.mu.
func (s *Session) doCompact(step int, reason string) bool {
	if s.cs.lastCompactStep == step {
		return false // same-turn repeat
	}
	if s.cs.lastCompactStep > 0 && step-s.cs.lastCompactStep < s.cs.budget.CompactionTurnFloor() {
		return false // min-turn floor between compactions
	}
	// Plan-then-offload-then-commit (QA bug B): planning computes the eviction WITHOUT mutating
	// s.history; the offload (the originals store) runs BEFORE the replacement history is committed.
	evicted, replacement := s.planMiddleEviction()
	if len(evicted) == 0 || replacement == nil {
		return false // nothing to evict — never compact for show
	}
	if err := s.offloadToolResults(evicted); err != nil {
		s.log.Warn("compaction: offload failed — skipping eviction", "execution", s.id, "error", err)
		return false
	}
	before := len(s.history)
	s.history = replacement
	s.cs.lastCompactStep = step
	s.cs.compactions++
	s.cs.armed = false // re-arm only after forward progress (next step)
	// A COLLAPSE IS ANNOUNCED.
	ev := map[string]any{
		"step": step, "reason": reason,
		"messages_before": before, "messages_after": len(replacement),
		"tool_rounds_evicted": len(evicted),
		"fresh_tokens":        int64(s.cs.spend.FreshTokens()),
		"cost_usd":            s.cs.spend.CostUSD(),
	}
	s.log.Info("native session: context compacted", "execution", s.id,
		"reason", reason, "messages_before", before, "messages_after", len(replacement),
		"tool_rounds_evicted", len(evicted), "compactions", s.cs.compactions)
	if s.transcript != nil { // best-effort: a session without a durable transcript still compacts
		if err := s.transcript.Append(TransCompaction, ev); err != nil {
			s.log.Warn("compaction: transcript append failed", "execution", s.id, "error", err)
		}
	}
	return true
}

// evictedToolResult is one offloaded original.
type evictedToolResult struct {
	Seq        int    `json:"seq"`
	Turn       int    `json:"turn"`
	ToolCallID string `json:"tool_call_id"`
	Tool       string `json:"tool"`
	Args       string `json:"args"`
	Output     string `json:"output"`
	EvictedAt  string `json:"evicted_at"`
}

// planMiddleEviction computes the middle-only tool-round eviction WITHOUT mutating s.history (QA
// bug B): it returns the evicted originals for offload and the replacement history to commit AFTER.
func (s *Session) planMiddleEviction() ([]evictedToolResult, []Message) {
	keep := s.cp.RecentTurns
	if keep < 1 {
		keep = 1
	}
	n := len(s.history)
	if n <= keep+1 {
		return nil, nil
	}
	// Pinned head: the first user message (the goal).
	head := -1
	for i, m := range s.history {
		if m.Role == RoleUser {
			head = i
			break
		}
	}
	if head < 0 {
		head = 0
	}
	tailStart := n - keep
	if tailStart <= head+1 {
		tailStart = head + 2
	}
	if tailStart >= n || tailStart-head <= 1 {
		return nil, nil
	}

	// resultMsgIndex maps each tool_call_id to the history index of its RoleTool result message.
	resultMsgIndex := map[string]int{}
	for i, m := range s.history {
		if m.Role != RoleTool {
			continue
		}
		for _, c := range m.Content {
			if c.ToolResult != nil {
				resultMsgIndex[c.ToolResult.ToolCallID] = i
			}
		}
	}

	// toolUseInTail marks a tool_call_id whose tool_use message sits in the pinned tail — its result
	// message (which precedes it) must never be evicted, or the tail's tool_use would be orphaned.
	toolUseInTail := map[string]bool{}
	for i := tailStart; i < n; i++ {
		for _, c := range s.history[i].Content {
			if c.ToolUse != nil {
				toolUseInTail[c.ToolUse.ToolCallID] = true
			}
		}
	}

	// dropMsg[i] = true when history[i] is removed entirely.
	dropMsg := make([]bool, n)
	// Evictable middle tool results: offload each original and drop the result message.
	var evicted []evictedToolResult
	seq := 0
	for i := head + 1; i < tailStart; i++ {
		m := s.history[i]
		if m.Role != RoleTool {
			continue
		}
		skip := false
		for _, c := range m.Content {
			if c.ToolResult != nil && toolUseInTail[c.ToolResult.ToolCallID] {
				skip = true // tail tool_use depends on this result — keep it
			}
		}
		if skip {
			continue
		}
		dropMsg[i] = true
		for _, c := range m.Content {
			if c.ToolResult == nil {
				continue
			}
			seq++
			name, args := "", ""
			if j := toolCallByID(s.history, c.ToolResult.ToolCallID); j != nil {
				name, args = j.Name, j.ArgsJSON
			}
			evicted = append(evicted, evictedToolResult{
				Seq:        seq,
				Turn:       i,
				ToolCallID: c.ToolResult.ToolCallID,
				Tool:       name,
				Args:       args,
				Output:     c.ToolResult.Content,
				EvictedAt:  time.Now().UTC().Format(time.RFC3339),
			})
		}
	}
	if len(evicted) == 0 {
		return nil, nil
	}

	// Plan the paired assistant tool_use removal: a middle assistant message's tool_use whose result
	// message was dropped above is removed with it.
	trimmed := map[int]Message{}
	for i := head + 1; i < tailStart; i++ {
		m := s.history[i]
		if m.Role != RoleAssistant || dropMsg[i] {
			continue
		}
		kept := make([]Content, 0, len(m.Content))
		droppedAny := false
		for _, c := range m.Content {
			if c.ToolUse != nil && dropMsg[resultMsgIndex[c.ToolUse.ToolCallID]] {
				droppedAny = true
				continue // evicted with its result
			}
			kept = append(kept, c)
		}
		if droppedAny && len(kept) == 0 {
			dropMsg[i] = true // pure tool_use message, fully evicted
		} else if droppedAny {
			// The message's reasoning rides ONE content block (the first — see appendAssistantToolUse), so
			// evicting that block would take the reasoning with it and leave a SURVIVING assistant message.
			if carried := contentReasoning(m.Content); carried != nil && contentReasoning(kept) == nil {
				kept[0].Reasoning = carried
			}
			// Text and/or surviving calls stay verbatim — but only as a COPY staged for the replacement;
			// s.history is not touched until the offload commits (QA bug B).
			m.Content = kept
			trimmed[i] = m
		}
	}

	// Build the replacement: surviving messages (head + kept middle, with the digest marker MERGED INTO
	// the pinned head user message) + recent tail verbatim.
	markerText := s.offloadDigestMarker(evicted)
	out := make([]Message, 0, n)
	for i := 0; i < tailStart; i++ {
		if dropMsg[i] {
			continue
		}
		m := s.history[i]
		if tm, ok := trimmed[i]; ok {
			m = tm
		}
		if i == head && markerText != "" {
			m = appendMarkerToHead(m, markerText)
		}
		out = append(out, m)
	}
	for i := tailStart; i < n; i++ {
		out = append(out, s.history[i])
	}
	return evicted, out
}

// contentReasoning returns the message's reasoning, wherever on its content it sits (the loop attaches it to
// the first block, which is not necessarily the block that survives an eviction).
func contentReasoning(content []Content) *string {
	for i := range content {
		if r := content[i].Reasoning; r != nil && *r != "" {
			return r
		}
	}
	return nil
}

// appendMarkerToHead merges the compaction digest-marker text into the pinned head user message
// (its first text block) instead of injecting a standalone user message.
func appendMarkerToHead(m Message, markerText string) Message {
	// Copy the content slice so the merged text never writes through to s.history's shared backing
	// array — planning must stay pure until the offload commits (QA bug B.
	content := make([]Content, len(m.Content))
	copy(content, m.Content)
	for i := range content {
		if content[i].Text != nil {
			merged := *content[i].Text + "\n\n" + markerText
			content[i].Text = &merged
			m.Content = content
			return m
		}
	}
	m.Content = append(content, Content{Text: &markerText})
	return m
}

// offloadDigestMarker renders the injected marker line for the evicted tool results: one line per
// tool with its name + the offload path, so the model can re-read a specific original on demand.
func (s *Session) offloadDigestMarker(evicted []evictedToolResult) string {
	var sb strings.Builder
	sb.WriteString("Compacted old tool results (originals offloaded; re-read the file at the given path + seq if needed):\n")
	for _, e := range evicted {
		fmt.Fprintf(&sb, "- tool %s seq %d → %s\n", e.Tool, e.Seq, s.offloadPath())
	}
	return strings.TrimRight(sb.String(), "\n")
}

// toolCallByID finds the assistant tool_use for a tool_call_id in history.
func toolCallByID(hist []Message, id string) *ContentToolUse {
	for _, m := range hist {
		for _, c := range m.Content {
			if c.ToolUse != nil && c.ToolUse.ToolCallID == id {
				return c.ToolUse
			}
		}
	}
	return nil
}

// offloadPath returns the session's offload file path.
func (s *Session) offloadPath() string {
	return filepath.Join(s.projectDir, ".orchicon", "offload", s.id+".jsonl")
}

// offloadToolResults appends the evicted originals to the offload file (one JSON object per line)
// before history mutation.
func (s *Session) offloadToolResults(evicted []evictedToolResult) error {
	dir := filepath.Dir(s.offloadPath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(s.offloadPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	for _, e := range evicted {
		b, err := json.Marshal(e)
		if err != nil {
			continue
		}
		if _, err := w.Write(append(b, '\n')); err != nil {
			return err
		}
	}
	return w.Flush()
}
