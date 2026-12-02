package execution

// THE OPS DECK PULSE MUST COALESCE, ISOLATE BY TENANT AND STAY BOUNDED.
//
// These tests drive the aggregator and the RPC loop directly — no broker, no stream surface, no DB. That
// is the point of splitting the pure aggregator out of the handler: the interesting rules (one pulse per
// execution per window, latest COMPLETE line, tenant isolation, LRU eviction, terminal drop) are all
// decisions about DATA, and a stream surface would only obscure them.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// pulseEvent builds an outbox-shaped execution event envelope, as the relay publishes it.
func pulseEvent(tenant, project, exec, eventType, status string, extra map[string]any) []byte {
	m := map[string]any{
		"event_type":   eventType,
		"tenant_id":    tenant,
		"project_id":   project,
		"execution_id": exec,
		"status":       status,
		"occurred_at":  time.Now().UTC().Format(time.RFC3339Nano),
	}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return b
}

// pulseTextEvent is the common case: an execution.text chunk.
func pulseTextEvent(tenant, project, exec, chunk string) []byte {
	return pulseEvent(tenant, project, exec, pulseEventText, "running", map[string]any{"text": chunk})
}

// AC2 — COALESCING: 50 text chunks for one execution inside one window produce exactly ONE pulse, carrying
// the latest COMPLETE line, capped at 160 runes.
func TestOpsPulseCoalescesChunksIntoOnePulse(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)

	// 50 fragments of ~40 chars. The LAST fragment ends the line "closing the loop on the pulse feed", so a
	// correct aggregator reports that line — and never the first 49 intermediate states.
	var sb strings.Builder
	sb.WriteString("## Working\n")
	for i := 0; i < 49; i++ {
		agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", strings.Repeat("x", 39)+"\n"))
	}
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "closing the loop on the pulse feed\n"))

	ps := agg.flush()
	if len(ps) != 1 {
		t.Fatalf("one window must yield exactly ONE pulse for the execution, got %d", len(ps))
	}
	if got, want := ps[0].GetActivity(), "closing the loop on the pulse feed"; got != want {
		t.Fatalf("activity = %q, want the latest COMPLETE line %q", got, want)
	}
	if ps[0].GetExecutionId() != "exec_a" {
		t.Fatalf("execution id = %q", ps[0].GetExecutionId())
	}
	if n := utf8.RuneCountInString(ps[0].GetActivity()); n > opsPulseActivityMax {
		t.Fatalf("activity is %d runes, must be ≤%d", n, opsPulseActivityMax)
	}

	// A SECOND flush with nothing new sends nothing: a client must not be woken up by an unchanged plane.
	if again := agg.flush(); len(again) != 0 {
		t.Fatalf("flush with no new events sent %d pulses, want none", len(again))
	}
}

// AC2 (long line) — a complete line longer than the cap is truncated, in runes, with an ellipsis.
func TestOpsPulseActivityTruncatedTo160Runes(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	long := strings.Repeat("é", 400) // 400 runes, 800 bytes: the cap is RUNES, not bytes
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_long", long+"\n"))
	ps := agg.flush()
	if len(ps) != 1 {
		t.Fatalf("want 1 pulse, got %d", len(ps))
	}
	got := ps[0].GetActivity()
	if n := utf8.RuneCountInString(got); n != opsPulseActivityMax {
		t.Fatalf("truncated activity is %d runes, want exactly %d", n, opsPulseActivityMax)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated activity must end in an ellipsis, got %q", got[len(got)-8:])
	}
}

// AC2 — the RPC LOOP coalesces too: 50 events and ONE tick produces exactly one send carrying one pulse.
func TestOpsPulseLoopSendsOneBatchPerTick(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	ch := make(chan execEvent, 128)
	for i := 0; i < 50; i++ {
		ch <- execEvent{execID: "exec_a", data: pulseTextEvent("tnt_a", "prj_1", "exec_a", fmt.Sprintf("chunk %d\n", i))}
	}
	ticks := make(chan time.Time, 1)

	var sends int32
	var got []*apiv1.StreamOpsPulseResponse
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		done <- runOpsPulse(ctx, ch, ticks, agg, func(r *apiv1.StreamOpsPulseResponse) error {
			atomic.AddInt32(&sends, 1)
			got = append(got, r)
			return nil
		})
	}()

	// Let the loop drain the 50 events, then fire ONE tick.
	time.Sleep(150 * time.Millisecond)
	ticks <- time.Now()
	time.Sleep(100 * time.Millisecond)
	cancel()
	<-done

	if n := atomic.LoadInt32(&sends); n != 1 {
		t.Fatalf("one tick must produce exactly one send, got %d", n)
	}
	if len(got) != 1 || len(got[0].GetPulses()) != 1 {
		t.Fatalf("one batch carrying one pulse, got %d batches", len(got))
	}
	if want := "chunk 49"; got[0].GetPulses()[0].GetActivity() != want {
		t.Fatalf("activity = %q, want %q", got[0].GetPulses()[0].GetActivity(), want)
	}
}

// AC2 — a tick with nothing changed sends NOTHING (no per-tick heartbeat of empty batches).
func TestOpsPulseNoSendWhenNothingChanged(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	ticks := make(chan time.Time, 1)
	var sends int32
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runOpsPulse(ctx, make(chan execEvent), ticks, agg, func(*apiv1.StreamOpsPulseResponse) error {
			atomic.AddInt32(&sends, 1)
			return nil
		})
	}()
	ticks <- time.Now()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if n := atomic.LoadInt32(&sends); n != 0 {
		t.Fatalf("an unchanged plane must send nothing, got %d sends", n)
	}
}

// AC2 — a tool call becomes "▸ <tool>", and pending un-terminated text is promoted first.
func TestOpsPulseToolCallActivity(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	// Deltas are fragmented and the text block never gets its trailing newline before the tool call starts.
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "reading the hub to see how "))
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "wildcard subscribers work"))
	agg.ingest(pulseEvent("tnt_a", "prj_1", "exec_a", pulseEventToolCall, "running", map[string]any{"tool_name": "bash"}))

	ps := agg.flush()
	if len(ps) != 1 {
		t.Fatalf("want 1 pulse, got %d", len(ps))
	}
	if got, want := ps[0].GetActivity(), "▸ bash"; got != want {
		t.Fatalf("activity = %q, want %q", got, want)
	}
	if got, want := ps[0].GetToolName(), "bash"; got != want {
		t.Fatalf("tool_name = %q, want %q", got, want)
	}

	// The PENDING text was promoted, not lost: a later text event with no newline still leaves the promoted
	// line intact rather than reverting to nothing.
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "next paragraph starts"))
	if ps := agg.flush(); len(ps) != 1 || ps[0].GetActivity() != "▸ bash" {
		t.Fatalf("an unterminated chunk must not replace the last complete activity; got %q", ps[0].GetActivity())
	}
}

// AC2 — the promoted-pending path itself: text without a newline, then terminal, surfaces that text.
func TestOpsPulsePromotesPendingTextOnToolsAndTerminal(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_tool", "about to run the gate"))
	agg.ingest(pulseEvent("tnt_a", "prj_1", "exec_tool", pulseEventToolCall, "running", map[string]any{"tool_name": "bash"}))
	ps := agg.flush()
	if len(ps) != 1 || ps[0].GetActivity() != "▸ bash" {
		t.Fatalf("tool call must win the window it arrives in, got %q", ps[0].GetActivity())
	}

	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_term", "finishing up with no newline"))
	ps = agg.flush()
	if len(ps) != 1 || ps[0].GetActivity() != "" {
		t.Fatalf("an unterminated line is not yet publishable, got %q", ps[0].GetActivity())
	}
	agg.ingest(pulseEvent("tnt_a", "prj_1", "exec_term", "execution.succeeded", "succeeded", nil))
	ps = agg.flush()
	if len(ps) != 1 || ps[0].GetActivity() != "finishing up with no newline" {
		t.Fatalf("terminal must promote the pending line, got %q", ps[0].GetActivity())
	}
}

// AC3 — TENANT ISOLATION, fail closed. Another tenant's events never reach a pulse stream, and an envelope
// with no tenant_id is shown to nobody. With project_id set, other projects are excluded too.
func TestOpsPulseTenantIsolation(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	agg.ingest(pulseTextEvent("tnt_b", "prj_1", "exec_b", "tenant B secret work\n"))
	agg.ingest(pulseTextEvent("", "prj_1", "exec_noname", "unattributable work\n"))
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "tenant A work\n"))

	ps := agg.flush()
	if len(ps) != 1 {
		t.Fatalf("only the caller's tenant may appear: got %d pulses", len(ps))
	}
	if ps[0].GetExecutionId() != "exec_a" {
		t.Fatalf("leaked another tenant's execution %q", ps[0].GetExecutionId())
	}
	if ps[0].GetProjectId() != "prj_1" {
		t.Fatalf("pulse project = %q, want prj_1", ps[0].GetProjectId())
	}

	// A tenant-scoped aggregator sees nothing from a foreign tenant at all.
	other := newPulseAggregator("tnt_b", "", nil)
	other.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "tenant A work\n"))
	if ps := other.flush(); len(ps) != 0 {
		t.Fatalf("tenant B's stream saw %d pulses from tenant A, want 0", len(ps))
	}

	// PROJECT FILTER.
	proj := newPulseAggregator("tnt_a", "prj_1", nil)
	proj.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_in", "in project\n"))
	proj.ingest(pulseTextEvent("tnt_a", "prj_2", "exec_out", "other project\n"))
	ps = proj.flush()
	if len(ps) != 1 || ps[0].GetExecutionId() != "exec_in" {
		t.Fatalf("project filter must exclude other projects, got %d pulses", len(ps))
	}
}

// AC4 — TERMINAL: a terminal event yields a pulse with terminal=true, and the execution stops being
// tracked afterwards (it can never be resurrected by a late event).
func TestOpsPulseTerminalDropsState(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "done with the work\n"))
	agg.ingest(pulseEvent("tnt_a", "prj_1", "exec_a", "execution.succeeded", "succeeded", nil))

	ps := agg.flush()
	if len(ps) != 1 {
		t.Fatalf("want 1 terminal pulse, got %d", len(ps))
	}
	if !ps[0].GetTerminal() {
		t.Fatal("terminal pulse must be flagged terminal")
	}
	if got := ps[0].GetStatus(); got != "succeeded" {
		t.Fatalf("status = %q, want succeeded", got)
	}
	if n := agg.tracked(); n != 0 {
		t.Fatalf("a finished execution must be dropped, still tracking %d", n)
	}
	// A late event for the same execution starts a FRESH state, which is what a retried/ad-hoc reuse gets.
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "brand new\n"))
	if n := agg.tracked(); n != 1 {
		t.Fatalf("a later event must start fresh state, tracked = %d", n)
	}
	if ps := agg.flush(); len(ps) != 1 || ps[0].GetTerminal() {
		t.Fatal("the fresh state must not still be flagged terminal")
	}
}

// AC5 — BOUNDED: tracking more than the cap evicts the LEAST RECENTLY UPDATED execution.
func TestOpsPulseEvictsLeastRecentlyUpdated(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	agg.capacity = 3

	clock := time.Now()
	agg.now = func() time.Time { return clock }

	bump := func(execID string) {
		clock = clock.Add(time.Millisecond)
		agg.ingest(pulseTextEvent("tnt_a", "prj_1", execID, execID+" working\n"))
	}
	bump("e1")
	bump("e2")
	bump("e3")
	// Re-touch e1 so it is the MOST recent, leaving e2 the oldest.
	bump("e1")

	clock = clock.Add(time.Millisecond)
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "e4", "e4 working\n"))

	if n := agg.tracked(); n != 3 {
		t.Fatalf("tracked = %d, want the cap of 3", n)
	}
	if _, ok := agg.states["e2"]; ok {
		t.Fatal("e2 was least recently updated and must be evicted")
	}
	for _, id := range []string{"e1", "e3", "e4"} {
		if _, ok := agg.states[id]; !ok {
			t.Fatalf("%s must survive eviction", id)
		}
	}
}

// AC5 — a DROPPED hub subscriber (closed channel) ENDS the RPC rather than spinning on the closed channel.
func TestOpsPulseDroppedSubscriberEndsRPC(t *testing.T) {
	h := newExecutionHub(quietLog())

	// Enough events to overflow the subscriber's buffer: publish() closes and drops a wildcard subscriber
	// that cannot keep up (hub.go:192-199).
	sub, _ := h.attach(hubAllExecutions, 0)
	for i := 0; i < hubReplayMax+8; i++ {
		h.publish(execEvent{
			execID:   "exec_a",
			sequence: int64(i + 1),
			data:     pulseTextEvent("tnt_a", "prj_1", "exec_a", fmt.Sprintf("chunk %d\n", i)),
		})
	}

	agg := newPulseAggregator("tnt_a", "", nil)
	neverTicks := make(chan time.Time) // never fires: only the channel close can end the loop
	var sends int32
	done := make(chan error, 1)
	go func() {
		done <- runOpsPulse(context.Background(), sub.ch, neverTicks, agg, func(*apiv1.StreamOpsPulseResponse) error {
			atomic.AddInt32(&sends, 1)
			return nil
		})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("a dropped subscriber must end the stream cleanly, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runOpsPulse did not return after the hub closed the subscriber channel (it is spinning)")
	}
}

// AC5 (context) — a cancelled request also ends the loop.
func TestOpsPulseContextCancelEndsRPC(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runOpsPulse(ctx, make(chan execEvent), make(chan time.Time), agg, func(*apiv1.StreamOpsPulseResponse) error {
			return nil
		})
	}()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cancel must end cleanly, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("runOpsPulse did not return after ctx cancel")
	}
}

// Batching — a flush reports every changed execution ONCE, in execution-id order.
func TestOpsPulseBatchesChangedExecutions(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_c", "c working\n"))
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "a working\n"))
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_b", "b working\n"))

	ps := agg.flush()
	if len(ps) != 3 {
		t.Fatalf("want 3 pulses in the batch, got %d", len(ps))
	}
	for i, want := range []string{"exec_a", "exec_b", "exec_c"} {
		if got := ps[i].GetExecutionId(); got != want {
			t.Fatalf("pulse %d = %q, want %q (deterministic order)", i, got, want)
		}
	}
}

// The run resolver is consulted ONCE per execution per stream life — not once per event.
func TestOpsPulseResolvesRunIDOncePerExecution(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	resolve := func(execID string) string {
		mu.Lock()
		defer mu.Unlock()
		calls[execID]++
		return "run-" + execID
	}
	agg := newPulseAggregator("tnt_a", "", resolve)
	for i := 0; i < 20; i++ {
		agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", fmt.Sprintf("chunk %d\n", i)))
	}
	ps := agg.flush()
	if len(ps) != 1 || ps[0].GetWorkflowRunId() != "run-exec_a" {
		t.Fatalf("workflow run id = %q, want run-exec_a", ps[0].GetWorkflowRunId())
	}
	if calls["exec_a"] != 1 {
		t.Fatalf("resolver called %d times for one execution, want exactly 1", calls["exec_a"])
	}
}

// A malformed or empty-id event is ignored rather than creating a phantom execution.
func TestOpsPulseIgnoresMalformedEvents(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	agg.ingest([]byte("{not json"))
	agg.ingest(nil)
	agg.ingest(pulseEvent("tnt_a", "prj_1", "", pulseEventText, "running", map[string]any{"text": "no id\n"}))
	if n := agg.tracked(); n != 0 {
		t.Fatalf("malformed events created %d tracked executions, want 0", n)
	}
	if ps := agg.flush(); len(ps) != 0 {
		t.Fatalf("malformed events produced %d pulses", len(ps))
	}
}

// recent_text survives tool calls, keeps the newest three complete lines, and current_tool is sticky across
// quiet windows until the next complete text line — the operator's "doing now: ▸ bash" with no context.
func TestOpsPulseRecentTextAndStickyTool(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "one\ntwo\n"))
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "three\nfour\n"))
	agg.ingest(pulseEvent("tnt_a", "prj_1", "exec_a", pulseEventToolCall, "running", map[string]any{"tool_name": "bash"}))

	ps := agg.flush()
	if len(ps) != 1 {
		t.Fatalf("want 1 pulse, got %d", len(ps))
	}
	if got, want := strings.Join(ps[0].GetRecentText(), "|"), "two|three|four"; got != want {
		t.Fatalf("recent_text = %q, want %q (newest 3, oldest first, untouched by the tool call)", got, want)
	}
	if got := ps[0].GetActivity(); got != "▸ bash" {
		t.Fatalf("activity keeps its documented meaning, got %q", got)
	}
	if got := ps[0].GetCurrentTool(); got != "bash" {
		t.Fatalf("current_tool = %q, want bash", got)
	}

	// A status-only event in the next window: tool_name is per-window and empties, current_tool persists.
	agg.ingest(pulseEvent("tnt_a", "prj_1", "exec_a", "execution.health", "running", nil))
	ps = agg.flush()
	if len(ps) != 1 || ps[0].GetToolName() != "" || ps[0].GetCurrentTool() != "bash" {
		t.Fatalf("want tool_name empty and current_tool sticky, got %q / %q", ps[0].GetToolName(), ps[0].GetCurrentTool())
	}

	// The next complete text line means the tool is over.
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "tests pass\n"))
	ps = agg.flush()
	if got := ps[0].GetCurrentTool(); got != "" {
		t.Fatalf("a new text line must clear current_tool, got %q", got)
	}
	if got, want := strings.Join(ps[0].GetRecentText(), "|"), "three|four|tests pass"; got != want {
		t.Fatalf("recent_text = %q, want %q", got, want)
	}

	// Terminal promotes pending text into recent_text and clears the tool.
	agg.ingest(pulseEvent("tnt_a", "prj_1", "exec_a", pulseEventToolCall, "running", map[string]any{"tool_name": "edit"}))
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_a", "done, no newline"))
	agg.ingest(pulseEvent("tnt_a", "prj_1", "exec_a", "execution.succeeded", "succeeded", nil))
	ps = agg.flush()
	if got := ps[0].GetCurrentTool(); got != "" {
		t.Fatalf("terminal must clear current_tool, got %q", got)
	}
	if rt := ps[0].GetRecentText(); rt[len(rt)-1] != "done, no newline" {
		t.Fatalf("terminal must promote the pending line into recent_text, got %v", rt)
	}
}

// Reasoning arrives on the text channel WRAPPED as {"kind":"reasoning","text":…,"seq":N}. The lane must show
// the unwrapped words, never the JSON — the operator's report was a lane reading
// `{"kind":"reasoning","text":" a pull request\""}{"kind":"reasoning","text":" in"}…`.
func TestOpsPulseUnwrapsReasoningEnvelopes(t *testing.T) {
	agg := newPulseAggregator("tnt_a", "", nil)
	for i, frag := range []string{"Now", " let me write a proper", " script", " that verifies the hand-off"} {
		w, _ := json.Marshal(map[string]any{"kind": "reasoning", "text": frag, "seq": i})
		agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_r", string(w)))
	}
	// A tool call ends the reasoning block.
	agg.ingest(pulseEvent("tnt_a", "prj_1", "exec_r", pulseEventToolCall, "running", map[string]any{"tool_name": "bash"}))
	ps := agg.flush()
	if len(ps) != 1 {
		t.Fatalf("want 1 pulse, got %d", len(ps))
	}
	rt := ps[0].GetRecentText()
	if len(rt) != 1 || rt[0] != "Now let me write a proper script that verifies the hand-off" {
		t.Fatalf("recent_text = %q, want the unwrapped reasoning sentence", rt)
	}
	for _, l := range rt {
		if strings.Contains(l, `"kind"`) || strings.Contains(l, "{") {
			t.Fatalf("raw envelope leaked into recent_text: %q", l)
		}
	}

	// Reasoning and answer text interleave on one channel; switching streams ends the other's block, so a
	// thought is never spliced into a sentence.
	w, _ := json.Marshal(map[string]any{"kind": "reasoning", "text": "checking the gate"})
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_r", string(w)))
	agg.ingest(pulseTextEvent("tnt_a", "prj_1", "exec_r", "All tests pass.\n"))
	ps = agg.flush()
	if got, want := strings.Join(ps[0].GetRecentText(), "|"), "Now let me write a proper script that verifies the hand-off|checking the gate|All tests pass."; got != want {
		t.Fatalf("recent_text = %q, want %q", got, want)
	}
	if got := ps[0].GetActivity(); got != "All tests pass." {
		t.Fatalf("activity is answer text only, got %q", got)
	}

	// Plain text that merely starts with "{" (a JSON answer, a code block) is NOT swallowed.
	if got, r := decodePulseText(`{"a":1}`); r || got != `{"a":1}` {
		t.Fatalf("non-reasoning JSON must pass through as text, got %q reasoning=%v", got, r)
	}
}
