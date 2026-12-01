package execution

// THE OPS DECK'S LIVE "DOING NOW" FEED.
//
// The Ops Deck renders one LIVE lane per running workflow run, and each lane wants a "doing now" line —
// what the worker is actually doing THIS second. The snapshot (WorkflowService.GetOpsSnapshot) already
// carries `active[].last_activity`, but only as of the last snapshot: at most 5s stale, and only the last
// DURABLE text block, so a worker mid-tool-call shows the previous paragraph.
//
// The obvious fix — one execution stream per lane — is the defect the Heads-Up grid was hung for:
// every such stream opens a socket and a subscriber. This file is the other fix, and it is one stream for
// the WHOLE plane: ExecutionService.StreamOpsPulse attaches to the execution hub's existing wildcard
// subscriber (hubAllExecutions, hub.go:44) and COALESCES the firehose into at most one pulse per
// execution per second. A text chunk that arrives 40 characters at a time never becomes an RPC message;
// 50 of them inside one window become one pulse carrying the latest complete line.
//
// TENANT ISOLATION IS MANDATORY HERE IN A WAY IT IS NOT FOR THE PER-EXECUTION STREAM. The wildcard hub is
// PLANE-wide — it is fed by the one consumer for every tenant's executions (hub.go:120-121) — so a pulse
// subscriber that did not filter would leak every other tenant's work to whoever opened the Ops Deck. The
// filter is the event envelope's own tenant_id, and it FAILS CLOSED on an empty one.
//
// (Reported defect, unchanged by this file: the pre-existing tenant-wide StreamExecutionEvents at
// service.go:340-391 does not filter by tenant at all. The pulse does not share that flaw.)

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
)

const (
	// opsPulseFlushInterval is the coalescing window: at most one pulse per execution per window, and one
	// batched response per window for the whole client.
	opsPulseFlushInterval = time.Second
	// opsPulseMaxTracked bounds the aggregator's memory. A busy plane can have many thousand executions a
	// minute and no client can usefully render more than a screenful, so the LEAST RECENTLY UPDATED states
	// are evicted rather than letting the map grow with the plane.
	opsPulseMaxTracked = 1000
	// opsPulseActivityMax is the activity cap in RUNES (the proto documents ≤160 chars).
	opsPulseActivityMax = 160
	// opsPulseTextBufMax is how many bytes of un-terminated text are kept per execution. Text arrives in
	// ~40-char chunks and only a COMPLETE line is publishable, so a partial line has to be held across
	// chunks — but a worker that never emits a newline must not grow the buffer without bound.
	opsPulseTextBufMax = 2048
	// opsPulseRecentMax is how many complete text lines a pulse carries in recent_text. Three is "a tiny bit
	// more of the stream" (the operator's words) without turning a lane into a transcript.
	opsPulseRecentMax = 3
)

// pulseEnvelope is the subset of the execution event envelope the pulse needs. The relay publishes one
// JSON object per event with these keys (internal/scheduler/reconciler.go publishExecEvent).
type pulseEnvelope struct {
	EventType   string `json:"event_type"`
	TenantID    string `json:"tenant_id"`
	ProjectID   string `json:"project_id"`
	ExecutionID string `json:"execution_id"`
	Status      string `json:"status"`
	Text        string `json:"text"`
	ToolName    string `json:"tool_name"`
	OccurredAt  string `json:"occurred_at"`
}

// Event types the aggregator understands. Anything else still marks the execution dirty (a status change
// is worth a pulse) but does not touch the activity line.
const (
	pulseEventText     = "execution.text"
	pulseEventToolCall = "execution.tool_call"
)

// pulseState is one execution's accumulated window.
type pulseState struct {
	execID    string
	runID     string // workflow run id, resolved ONCE from the DB on first sight ("" for an ad-hoc execution)
	projectID string
	status    string
	buf       string // un-terminated text tail (kept ≤ opsPulseTextBufMax bytes)
	// rbuf is the same for REASONING. It is a separate buffer because reasoning and answer text are two
	// interleaved streams on one channel; joining them would splice a thought into the middle of a sentence.
	rbuf     string
	activity string // latest COMPLETE line, or "▸ <tool>"
	toolName string
	// recent is the last opsPulseRecentMax COMPLETE text lines, oldest first. A tool call never touches it,
	// which is the point: `activity` is overwritten by every tool call, so a tool-heavy worker read "▸ bash"
	// forever and the operator could not see what it was thinking.
	recent []string
	// currentTool is STICKY across windows (toolName is per-window): set by a tool call, cleared by the next
	// complete text line or by a terminal status.
	currentTool string
	at          time.Time
	// lastUpdate is the LRU key: the time this state was last TOUCHED (not the event's own timestamp — a
	// replayed old event must not make its execution look stale and get evicted).
	lastUpdate time.Time
	dirty      bool
	terminal   bool
}

// pulseAggregator turns a tenant's slice of the execution firehose into at most one pulse per execution
// per flush window. It is PURE apart from resolveRun (one DB read per execution per stream life) and the
// injected clock, which is what makes the coalescing, isolation, eviction and terminal rules testable
// without a stream, a broker or a database.
type pulseAggregator struct {
	tenantID  string
	projectID string // "" = the whole tenant
	capacity  int
	states    map[string]*pulseState
	// resolveRun maps an execution id to its workflow run id, once per execution. nil-safe.
	resolveRun func(execID string) string
	now        func() time.Time
}

func newPulseAggregator(tenantID, projectID string, resolveRun func(string) string) *pulseAggregator {
	a := &pulseAggregator{
		tenantID:   tenantID,
		projectID:  projectID,
		capacity:   opsPulseMaxTracked,
		states:     make(map[string]*pulseState),
		resolveRun: resolveRun,
		now:        time.Now,
	}
	if a.capacity <= 0 {
		a.capacity = opsPulseMaxTracked
	}
	return a
}

// tracked is the number of executions currently held (AC4/AC5 assert on it).
func (a *pulseAggregator) tracked() int { return len(a.states) }

// ingest folds one raw event into the aggregator. Unknown/malformed events and events belonging to another
// tenant or project are DROPPED — the isolation check is first because everything after it allocates.
func (a *pulseAggregator) ingest(data []byte) {
	var env pulseEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return
	}
	if env.ExecutionID == "" {
		return
	}
	// TENANT ISOLATION, FAIL CLOSED. An envelope with no tenant_id cannot be attributed to anyone, so it is
	// not shown to anyone.
	if env.TenantID == "" || env.TenantID != a.tenantID {
		return
	}
	if a.projectID != "" && env.ProjectID != a.projectID {
		return
	}

	st := a.stateFor(env.ExecutionID)
	now := a.now()
	st.lastUpdate = now
	st.at = now
	if env.OccurredAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, env.OccurredAt); err == nil {
			st.at = t
		}
	}
	if env.Status != "" {
		st.status = env.Status
	}
	if env.ProjectID != "" {
		st.projectID = env.ProjectID
	}
	st.dirty = true

	switch env.EventType {
	case pulseEventText:
		// The text channel carries TWO payload shapes: plain answer text, and reasoning wrapped as
		// {"kind":"reasoning","text":…,"seq":N} (internal/opencode/adapter.go emitReasoningChunked,
		// internal/orchicon/loop.go ReasoningDelta). Treating the wrapper as text is what put raw
		// `{"kind":"reasoning","text":" in"}{"kind":…` on the operator's lane. Unwrap exactly as the
		// session pane does (SessionChatPane.tsx, TELEMETRY case).
		chunk, reasoning := decodePulseText(env.Text)
		if reasoning {
			// A switch of stream ends the other stream's block.
			st.promoteText()
			a.ingestReasoning(st, chunk)
		} else {
			st.promoteReasoning()
			a.ingestText(st, chunk)
		}
	case pulseEventToolCall:
		// A tool call ENDS the current text block. Promote whatever partial text was pending before the tool
		// line replaces it, so a poem-format worker whose text never ends in a newline still surfaces.
		st.promotePending()
		if env.ToolName != "" {
			st.toolName = env.ToolName
			st.currentTool = env.ToolName
			st.activity = truncRunes("▸ "+env.ToolName, opsPulseActivityMax)
		}
	}

	if isTerminalExecutionStatus(env.Status) {
		st.promotePending()
		st.currentTool = ""
		st.terminal = true
	}
}

// stateFor returns the state for execID, creating it (and evicting the least-recently-updated state when
// the map is at capacity) on first sight.
func (a *pulseAggregator) stateFor(execID string) *pulseState {
	if st, ok := a.states[execID]; ok {
		return st
	}
	if len(a.states) >= a.capacity {
		a.evictOldest()
	}
	st := &pulseState{execID: execID}
	if a.resolveRun != nil {
		st.runID = a.resolveRun(execID)
	}
	a.states[execID] = st
	return st
}

// evictOldest drops the state with the smallest lastUpdate. A linear scan is fine here: it runs only on an
// insert-at-capacity, and 1000 entries is a microsecond.
func (a *pulseAggregator) evictOldest() {
	var oldestID string
	var oldest time.Time
	for id, st := range a.states {
		if oldestID == "" || st.lastUpdate.Before(oldest) {
			oldestID, oldest = id, st.lastUpdate
		}
	}
	if oldestID != "" {
		delete(a.states, oldestID)
	}
}

// ingestText appends a text chunk and promotes the latest COMPLETE line.
func (a *pulseAggregator) ingestText(st *pulseState, chunk string) {
	if chunk == "" {
		return
	}
	st.buf += chunk
	// Only a terminated line is publishable. Take the LAST complete line in the buffer and keep the rest
	// (the new partial line) for the next chunk — "latest complete line" is the whole point.
	if idx := strings.LastIndex(st.buf, "\n"); idx >= 0 {
		head := st.buf[:idx]
		st.buf = st.buf[idx+1:]
		if line := lastNonBlankLine(head); line != "" {
			st.activity = truncRunes(line, opsPulseActivityMax)
		}
		// EVERY complete line in this chunk feeds recent_text, not only the last one: a chunk that closes a
		// three-line paragraph should show the paragraph.
		for _, l := range strings.Split(head, "\n") {
			st.pushRecent(l)
		}
	}
	// Bound the partial tail: keep the LAST bytes (the newest text), rune-safe so a multi-byte character is
	// never split.
	st.buf = boundTail(st.buf)
}

// promotePending surfaces BOTH partial buffers (text, then reasoning) and clears them. Called when a tool
// call or a terminal status proves the current block is over.
func (st *pulseState) promotePending() {
	st.promoteText()
	st.promoteReasoning()
}

// promoteText surfaces the partial answer text as the activity line and a recent line.
func (st *pulseState) promoteText() {
	if line := lastNonBlankLine(st.buf); line != "" {
		st.activity = truncRunes(line, opsPulseActivityMax)
		st.pushRecent(line)
	}
	st.buf = ""
}

// promoteReasoning surfaces the partial reasoning as a recent line. It does NOT set `activity`, whose
// documented meaning is the latest line of answer text.
func (st *pulseState) promoteReasoning() {
	if line := lastNonBlankLine(st.rbuf); line != "" {
		st.pushRecent(line)
	}
	st.rbuf = ""
}

// ingestReasoning appends a reasoning chunk; every COMPLETE line joins recent_text. Same bounding as text.
func (a *pulseAggregator) ingestReasoning(st *pulseState, chunk string) {
	if chunk == "" {
		return
	}
	st.rbuf += chunk
	if idx := strings.LastIndex(st.rbuf, "\n"); idx >= 0 {
		head := st.rbuf[:idx]
		st.rbuf = st.rbuf[idx+1:]
		for _, l := range strings.Split(head, "\n") {
			st.pushRecent(l)
		}
	}
	st.rbuf = boundTail(st.rbuf)
}

// decodePulseText unwraps a reasoning envelope. Anything that is not exactly {"kind":"reasoning","text":…}
// is plain text, returned untouched — the same rule the session pane applies.
func decodePulseText(raw string) (text string, reasoning bool) {
	if !strings.HasPrefix(raw, "{") {
		return raw, false
	}
	var w struct {
		Kind string  `json:"kind"`
		Text *string `json:"text"`
	}
	if err := json.Unmarshal([]byte(raw), &w); err != nil || w.Kind != "reasoning" || w.Text == nil {
		return raw, false
	}
	return *w.Text, true
}

// boundTail keeps the newest opsPulseTextBufMax bytes of a partial line, rune-safe.
func boundTail(buf string) string {
	if len(buf) <= opsPulseTextBufMax {
		return buf
	}
	tail := buf[len(buf)-opsPulseTextBufMax:]
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return tail
}

// pushRecent appends one complete text line to recent_text (blank lines skipped, each line capped like
// activity), keeping only the newest opsPulseRecentMax. A new line of text also means the worker is no
// longer inside the tool it last called, so it clears currentTool.
func (st *pulseState) pushRecent(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	st.recent = append(st.recent, truncRunes(line, opsPulseActivityMax))
	if len(st.recent) > opsPulseRecentMax {
		st.recent = st.recent[len(st.recent)-opsPulseRecentMax:]
	}
	st.currentTool = ""
}

// flush returns a pulse for every execution that CHANGED since the last flush, and forgets the executions
// that finished. Output is sorted by execution id so a test (and a log) reads deterministically.
func (a *pulseAggregator) flush() []*apiv1.OpsPulse {
	if len(a.states) == 0 {
		return nil
	}
	out := make([]*apiv1.OpsPulse, 0, len(a.states))
	for id, st := range a.states {
		if !st.dirty {
			continue
		}
		out = append(out, &apiv1.OpsPulse{
			ExecutionId:   st.execID,
			WorkflowRunId: st.runID,
			ProjectId:     st.projectID,
			Status:        st.status,
			Activity:      st.activity,
			ToolName:      st.toolName,
			TokensDelta:   0, // no producer publishes token counts on execution events (see file header)
			At:            timestamppb.New(st.at),
			Terminal:      st.terminal,
			// A COPY: the slice is mutated in place by later windows, and the pulse may still be queued.
			RecentText:  append([]string(nil), st.recent...),
			CurrentTool: st.currentTool,
		})
		st.dirty = false
		// tool_name is per-WINDOW: the next pulse reports the next window's tool, not a stale one.
		st.toolName = ""
		if st.terminal {
			// The hub retires its own per-execution state at terminal (hub.go:218-222); the pulse does the
			// same, so a finished execution can never be resurrected by a late event.
			delete(a.states, id)
		}
	}
	sortPulses(out)
	return out
}

// runOpsPulse is the RPC's loop, pulled out of the handler so a test can drive it with a manual tick
// channel and a recording send.
//
// It returns nil when ctx is done OR the hub channel is CLOSED — a closed channel means this subscriber was
// dropped for falling behind (hub.go:192-199) or the hub was retired, and the client reconnects. Spinning
// on a closed channel would burn a core for the life of the connection.
func runOpsPulse(
	ctx context.Context,
	ch <-chan execEvent,
	tick <-chan time.Time,
	agg *pulseAggregator,
	send func(*apiv1.StreamOpsPulseResponse) error,
) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			agg.ingest(ev.data)
		case <-tick:
			if ps := agg.flush(); len(ps) > 0 {
				if err := send(&apiv1.StreamOpsPulseResponse{Pulses: ps}); err != nil {
					return err
				}
			}
		}
	}
}

// StreamOpsPulse is the Ops Deck's ONE live feed: a coalesced pulse per live execution per second, for the
// caller's tenant (and optionally one project).
//
// It attaches to the hub's PLANE-WIDE wildcard subscriber, so it costs one in-process channel rather than
// one broker consumer per lane. Everything it forwards is filtered by the event envelope's tenant_id — see
// the file header for why that filter is not optional here.
func (s *Service) StreamOpsPulse(ctx context.Context, req *connect.Request[apiv1.StreamOpsPulseRequest], stream *connect.ServerStream[apiv1.StreamOpsPulseResponse]) error {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return connect.NewError(connect.CodeUnauthenticated, err)
	}
	if s.subscriber == nil {
		return connect.NewError(connect.CodeUnavailable, errors.New("event streaming is unavailable (NATS subscriber not connected)"))
	}

	sub, _ := s.hub.attach(hubAllExecutions, 0)
	defer s.hub.detach(hubAllExecutions, sub)

	// The replay the wildcard hub hands back is deliberately IGNORED: the snapshot is the client's baseline
	// (it already rendered the last 5s of history), and the pulse is a live delta feed. Replaying would make
	// a fresh subscriber replay one client's stale view of every execution on the plane.
	agg := newPulseAggregator(tenantID, req.Msg.GetProjectId(), s.opsPulseRunResolver(ctx, tenantID))
	ticker := time.NewTicker(opsPulseFlushInterval)
	defer ticker.Stop()

	return runOpsPulse(ctx, sub.ch, ticker.C, agg, stream.Send)
}

// opsPulseRunResolver returns the per-execution workflow-run resolver. The event envelope carries tenant
// and project but NOT the workflow run id, so it is looked up ONCE per execution per stream life (the
// aggregator caches it into the state). Any failure — no pool, not a workflow step's execution, a DB
// hiccup — resolves to "" rather than failing the pulse: a run id is a nicety, the activity line is the
// feature.
func (s *Service) opsPulseRunResolver(ctx context.Context, tenantID string) func(string) string {
	return func(execID string) string {
		if s.pool == nil || execID == "" {
			return ""
		}
		if ctx.Err() != nil {
			return ""
		}
		ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
		if err != nil {
			return ""
		}
		defer func() { _ = ttx.Rollback(context.Background()) }()
		row, err := db.GetWorkflowStepRunByExecution(ctx, ttx, tenantID, execID)
		if err != nil {
			return ""
		}
		return row.WorkflowRunID
	}
}

// ---- helpers ----------------------------------------------------------

// lastNonBlankLine is the last non-blank trimmed line of a multi-line block ("" when there is none).
func lastNonBlankLine(block string) string {
	lines := strings.Split(block, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// truncRunes collapses newlines to spaces and clips s to max RUNES (… when clipped), so a pulse activity
// can never be longer than the proto's documented ≤160 chars.
func truncRunes(s string, max int) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

// sortPulses orders a batch by execution id (deterministic output for tests and logs).
func sortPulses(ps []*apiv1.OpsPulse) {
	for i := 1; i < len(ps); i++ {
		for j := i; j > 0 && ps[j].ExecutionId < ps[j-1].ExecutionId; j-- {
			ps[j], ps[j-1] = ps[j-1], ps[j]
		}
	}
}
