// bridge_live.go — live progress (best effort): the watcher that mirrors a running turn into the
// DM placeholder, the edit throttle, and the final-reply rendering (Messaging epic, task 3).
//
// NOTHING here is durable. A dropped stream event never breaks anything: the durable final comes
// from the persisted message row (bridge.go finalize / bridge_poller.go).
package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
)

// liveEditThrottle allows at most one live edit per interval per conversation, LEADING EDGE: the
// first streamed text edits immediately, then at most one per interval. The watcher arms a trailing
// flush for throttled events and cancels it when the turn finalizes.
//
// A throttle is shared by every watch attached to one conversation, so its clock state is guarded
// by mu: the fields are read and written from whichever goroutine is draining that turn.
type liveEditThrottle struct {
	mu       sync.Mutex
	interval time.Duration
	now      func() time.Time
	last     time.Time
	hasLast  bool
}

func newLiveEditThrottle(interval time.Duration) *liveEditThrottle {
	return &liveEditThrottle{interval: interval, now: time.Now}
}

// allow reports whether a live edit may go out now, recording it when it does. The first call
// always passes (leading edge).
func (t *liveEditThrottle) allow() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if !t.hasLast {
		t.last = now
		t.hasLast = true
		return true
	}
	if now.Sub(t.last) >= t.interval {
		t.last = now
		return true
	}
	return false
}

// touch records that an edit went out now (the trailing flush), so the next allow() is a full
// interval away.
func (t *liveEditThrottle) touch() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last = t.now()
	t.hasLast = true
}

// remaining returns how long until the next edit is allowed (0 when one is allowed now).
func (t *liveEditThrottle) remaining() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.hasLast {
		return 0
	}
	if d := t.interval - t.now().Sub(t.last); d > 0 {
		return d
	}
	return 0
}

// toolTally counts tool calls by name for the one-line live summary
// ("ran 6 tools: read ×4, edit ×2").
type toolTally struct {
	order []string
	n     map[string]int
}

func newToolTally() *toolTally { return &toolTally{n: map[string]int{}} }

func (t *toolTally) add(name string) {
	if name == "" {
		return
	}
	if _, ok := t.n[name]; !ok {
		t.order = append(t.order, name)
	}
	t.n[name]++
}

func (t *toolTally) count() int {
	total := 0
	for _, c := range t.n {
		total += c
	}
	return total
}

// summary renders "ran N tools: name ×count, …" (count descending, then name ascending).
func (t *toolTally) summary() string {
	total := t.count()
	if total == 0 {
		return ""
	}
	names := append([]string(nil), t.order...)
	sort.Slice(names, func(i, j int) bool {
		if t.n[names[i]] != t.n[names[j]] {
			return t.n[names[i]] > t.n[names[j]]
		}
		return names[i] < names[j]
	})
	parts := make([]string, 0, len(names))
	for _, n := range names {
		parts = append(parts, n+" ×"+itoa(t.n[n]))
	}
	return "ran " + itoa(total) + " tools: " + strings.Join(parts, ", ")
}

// mcpPrefix is stripped from tool names so the summary shows the tool, not its MCP wrapper.
const mcpPrefix = "mcp__orchicon__"

func cleanToolName(name string) string { return strings.TrimPrefix(name, mcpPrefix) }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// renderFinal turns a persisted assistant row into the DM's outbound chunks: the connector's
// Markdown converter FIRST, then SplitText at maxLen (fence-balanced; see text.go).
func renderFinal(msg db.MessageRow, conv channels.MarkdownConverter, maxLen int) []string {
	var meta map[string]any
	if len(msg.Metadata) > 0 {
		_ = json.Unmarshal(msg.Metadata, &meta)
	}
	strMeta := func(key string) string {
		if v, ok := meta[key]; ok {
			if s, ok := v.(string); ok {
				return s
			}
		}
		return ""
	}
	if errText := strMeta("error"); errText != "" {
		return []string{FailPrefix + shortReason(errText)}
	}
	content := msg.Content
	if stopped := strMeta("stopped"); stopped != "" {
		content += stoppedNote
	}
	if strings.TrimSpace(content) == "" {
		return []string{noticeNoReply}
	}
	if maxLen <= 0 {
		maxLen = defaultBridgeMaxTextLen
	}
	if conv == nil {
		conv = channels.IdentityMarkdown
	}
	out := conv.Convert(content)
	chunks := channels.SplitText(out, maxLen)
	if len(chunks) == 0 {
		return []string{noticeNoReply}
	}
	return chunks
}

// truncateRunes cuts s to at most n runes (rune-safe; the live edit must fit the platform limit).
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		count++
		_ = sz
	}
	return s
}

// watch drains a turn's event channel: it accumulates the streamed text, pushes throttled live
// edits into the placeholder, and on channel close (which happens ONLY after the final reply is
// persisted) finalizes the durable delivery. A dropped event never breaks anything.
func (b *Bridge) watch(ctx context.Context, target deliveryTarget, convID, assistantID string, limits channels.Limits, events <-chan *apiv1.ChatStreamResponse) {
	defer func() {
		b.clearWatching(convID, assistantID)
		b.finalize(ctx, target, convID, assistantID)
	}()
	if events == nil {
		return
	}
	th := b.throttleFor(convID)
	tally := newToolTally()
	var text strings.Builder

	live := limits.CanEdit
	placeholderID := ""
	if live {
		b.mu.Lock()
		placeholderID = b.placeholders[convID]
		b.mu.Unlock()
	}
	if !live || placeholderID == "" {
		// No placeholder (CanEdit=false, or the enqueue failed): drain so the turn finishes, no
		// edits. The turn stream still carries the ask events (task 5/11 cards) and the sweep
		// catches one the non-blocking channel dropped.
		ticker := time.NewTicker(b.opts.PollInterval)
		defer ticker.Stop()
		for {
			select {
			case resp, ok := <-events:
				if !ok {
					return
				}
				b.onAskEvent(ctx, target, convID, resp)
			case <-ticker.C:
				b.sweepPendingAsks(ctx, target, convID)
			}
		}
	}

	liveText := func() string {
		out := truncateRunes(text.String(), limits.MaxTextLen-120)
		if s := tally.summary(); s != "" {
			out += "\n\n_" + s + "_"
		}
		return out
	}
	push := func() {
		// Never push after the final replaced the placeholder (the map entry is gone).
		if b.placeholderFor(convID) != placeholderID {
			return
		}
		if err := b.enqueueLiveEdit(ctx, target, placeholderID, liveText()); err != nil {
			b.log.Debug("messaging bridge: live edit enqueue failed (dropped)", "conversation", convID, "error", err)
		}
	}

	// The trailing flush is driven from THIS goroutine as a select case, never as a time.AfterFunc
	// callback. An AfterFunc callback runs on the timer's own goroutine, so it wrote `trailing`,
	// `th` and the shared `text` builder concurrently with the drain loop below — a real data race
	// (`go test -race` flagged it in TestBridgeLiveEditsThrottled). Driving it here keeps every
	// piece of streaming state on one goroutine, and it also removes the "stop the stale timer on
	// close" problem entirely: when the channel closes the loop exits and the deferred finalize
	// runs with no timer ever in flight.
	var trailingTimer *time.Timer
	var trailingC <-chan time.Time // nil channel blocks forever in select = "no flush armed"
	stopTrailing := func() {
		if trailingTimer != nil {
			trailingTimer.Stop()
			trailingTimer = nil
		}
		trailingC = nil
	}

	draining := true
	sweep := time.NewTicker(b.opts.PollInterval)
	defer sweep.Stop()
	for draining {
		select {
		case resp, ok := <-events:
			if !ok {
				draining = false // the turn's dispatch channel closed; the deferred finalize delivers
				break
			}
			switch e := resp.GetEvent().(type) {
			case *apiv1.ChatStreamResponse_TextChunk:
				text.WriteString(e.TextChunk.GetContent())
			case *apiv1.ChatStreamResponse_ToolCallStart:
				tally.add(cleanToolName(e.ToolCallStart.GetFunctionName()))
			case *apiv1.ChatStreamResponse_PermissionAsk, *apiv1.ChatStreamResponse_PermissionAskResolved:
				// Task 5/11: an ask event posts/settles its card (a permission ask BLOCKS the
				// turn — the card must go out from inside the drain loop, never after it).
				b.onAskEvent(ctx, target, convID, resp)
			default:
				// Reasoning, heartbeats, errors: ignored for live progress.
			}
			if th.allow() {
				push()
				stopTrailing()
			} else if trailingC == nil {
				// A throttled event arms ONE trailing flush for when the throttle opens.
				if d := th.remaining(); d > 0 {
					trailingTimer = time.NewTimer(d)
					trailingC = trailingTimer.C
				}
			}
		case <-trailingC:
			// The throttle opened: flush the newest streamed text, then re-arm on the next event.
			th.touch()
			push()
			stopTrailing()
		case <-sweep.C:
			// The safety net: an ask the non-blocking channel dropped still gets its card.
			b.sweepPendingAsks(ctx, target, convID)
		}
	}
}

// onAskEvent handles the two ask events of a turn stream: a PermissionAsk posts its card, a
// PermissionAskResolved settles it (answered in the console, granted by fullsend, expired).
func (b *Bridge) onAskEvent(ctx context.Context, target deliveryTarget, convID string, resp *apiv1.ChatStreamResponse) {
	switch e := resp.GetEvent().(type) {
	case *apiv1.ChatStreamResponse_PermissionAsk:
		if _, err := b.postAskCard(ctx, target, convID, e.PermissionAsk, nil); err != nil {
			b.log.Debug("messaging bridge: stream card post failed", "ask", e.PermissionAsk.GetAskId(), "error", err)
		}
	case *apiv1.ChatStreamResponse_PermissionAskResolved:
		b.settleFromResolved(ctx, target, convID, e.PermissionAskResolved)
	}
}

// finalize delivers the durable final reply when the persisted row is available and marked final.
// When the row is missing or still a partial (the subscription was dropped before persist, or the
// finalize raced), it leaves the delivery to the poller — the placeholder stays in the map.
func (b *Bridge) finalize(ctx context.Context, target deliveryTarget, convID, assistantID string) {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, target.TenantID)
	if err != nil {
		b.log.Warn("messaging bridge: finalize tx failed", "conversation", convID, "error", err)
		return
	}
	defer ttx.Rollback(ctx)
	msg, err := db.GetMessage(ctx, ttx.Tx, target.TenantID, convID, assistantID)
	if err != nil {
		if !errors.Is(err, db.ErrNotFound) {
			b.log.Warn("messaging bridge: finalize message load failed", "conversation", convID, "error", err)
		}
		return // leave it to the poller
	}
	var meta map[string]any
	_ = json.Unmarshal(msg.Metadata, &meta)
	if isFinal, _ := meta["final"].(bool); !isFinal {
		return // still a partial — the poller (or a retry of finalize) picks it up
	}
	chunks := renderFinal(msg, b.converter(ctx, target), targetMaxLen(ctx, b, target))
	inserted, err := b.enqueueFinal(ctx, target, assistantID, chunks, finalFiles(msg, convID), b.placeholderFor(convID))
	if err != nil {
		b.log.Warn("messaging bridge: final enqueue failed", "conversation", convID, "error", err)
		return
	}
	if inserted {
		b.clearPlaceholder(convID)
	}
	// Task 5/11: promoted (MCP-served) questions live on the persisted row — card them now
	// (idempotent against the sweep and the stream via the (link, ask) unique index). It runs
	// AFTER the tx above ends: its own DB work must not run inside this tx, and finalize has no
	// long-lived borrow of the caller's ctx beyond this call.
	b.postPersistedAsks(ctx, target, convID, assistantID)
}

func (b *Bridge) throttleFor(convID string) *liveEditThrottle {
	b.mu.Lock()
	defer b.mu.Unlock()
	th, ok := b.throttles[convID]
	if !ok {
		th = newLiveEditThrottle(b.opts.EditInterval)
		b.throttles[convID] = th
	}
	return th
}

func (b *Bridge) placeholderFor(convID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.placeholders[convID]
}

func (b *Bridge) clearPlaceholder(convID string) {
	b.mu.Lock()
	delete(b.placeholders, convID)
	b.mu.Unlock()
}

func (b *Bridge) clearWatching(convID, assistantID string) {
	b.mu.Lock()
	if cur, ok := b.watching[convID]; ok && cur == assistantID {
		delete(b.watching, convID)
	}
	b.mu.Unlock()
}

// watchingFor reports the assistant message id a live watcher is attached to (the poller skips it).
func (b *Bridge) watchingFor(convID string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id, ok := b.watching[convID]
	return id, ok
}

// converterForTarget returns the connector's Markdown converter for the target's connection, or
// IdentityMarkdown when no live connector is known.
func (b *Bridge) converter(ctx context.Context, target deliveryTarget) channels.MarkdownConverter {
	c, ok := b.opts.Outbound(target.ConnectionID)
	if !ok {
		return channels.IdentityMarkdown
	}
	return channels.ConverterFor(c)
}

// targetMaxLen returns the connection's MaxTextLen (the bridge's default when none is live).
func targetMaxLen(ctx context.Context, b *Bridge, target deliveryTarget) int {
	if c, ok := b.opts.Outbound(target.ConnectionID); ok {
		if n := c.Limits().MaxTextLen; n > 0 {
			return n
		}
	}
	return defaultBridgeMaxTextLen
}
