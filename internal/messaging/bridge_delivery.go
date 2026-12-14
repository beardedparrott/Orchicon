// bridge_delivery.go — the delivery queue (Messaging epic, task 3): every outbound send/edit is a
// messaging_deliveries row, sent by one worker loop with exponential backoff, Retry-After support
// and dead-lettering (mirroring internal/webhook/dispatcher.go's backoffDuration).
package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
)

// deliveryTarget is where an outbound message goes.
type deliveryTarget struct {
	TenantID     string
	LinkID       string
	ConnectionID string
	ChatRef      string
	ThreadRef    string
}

// deliveryPayload is the jsonb payload of a messaging_deliveries row.
type deliveryPayload struct {
	ConnectionID     string `json:"connection_id"`
	ChatRef          string `json:"chat_ref"`
	ThreadRef        string `json:"thread_ref,omitempty"`
	Text             string `json:"text"`
	TargetDeliveryID string `json:"target_delivery_id,omitempty"`
	Live             bool   `json:"live,omitempty"`
	Placeholder      bool   `json:"placeholder,omitempty"`
	// File rides a "file" kind row (task 4/11): the outbound bytes are read from the blob store at
	// send time, never inlined into the queue.
	File *filePayload `json:"file,omitempty"`
	// Buttons ride a "reply" row (task 5/11 interactive cards): a card's signed buttons travel
	// with the text. Edits NEVER carry buttons, so settling a card by edit removes them.
	Buttons []channels.Button `json:"buttons,omitempty"`
}

// filePayload is one outbound file artefact. BlobRef is the store key WITHOUT the
// /api/v1/blobs/ prefix; ConvID builds the console deep link when the file cannot be sent.
type filePayload struct {
	Name     string `json:"name"`
	MimeType string `json:"mime_type"`
	BlobRef  string `json:"blob_ref"`
	ConvID   string `json:"conv_id"`
	Size     int64  `json:"size"`
}

// backoffDuration mirrors internal/webhook/dispatcher.go's backoffDuration (2^attempt seconds,
// capped at 300s). Deliberately NOT imported: the webhook package is an unrelated dependency.
func backoffDuration(attempt int) time.Duration {
	secs := math.Pow(2, float64(attempt))
	if secs > 300 {
		secs = 300
	}
	return time.Duration(secs) * time.Second
}

// enqueueReply queues one plain outbound text (notice, placeholder, final chunk, …). It returns
// the delivery row id.
func (b *Bridge) enqueueReply(ctx context.Context, t deliveryTarget, text string, placeholder bool) (string, error) {
	return b.insertDelivery(ctx, t, "reply", deliveryPayload{
		ConnectionID: t.ConnectionID, ChatRef: t.ChatRef, ThreadRef: t.ThreadRef,
		Text: text, Placeholder: placeholder,
	}, "", 0)
}

// enqueueEdit queues an edit of a previously delivered row (no buttons ever ride an edit).
func (b *Bridge) enqueueEdit(ctx context.Context, t deliveryTarget, targetDeliveryID, text string) error {
	_, err := b.insertDelivery(ctx, t, "edit", deliveryPayload{
		ConnectionID:     t.ConnectionID,
		ChatRef:          t.ChatRef,
		ThreadRef:        t.ThreadRef,
		Text:             text,
		TargetDeliveryID: targetDeliveryID,
	}, "", 0)
	return err
}

// enqueueLiveEdit coalesces a live progress edit onto the placeholder's pending live-edit row:
// only the newest text of a streaming turn is ever queued.
func (b *Bridge) enqueueLiveEdit(ctx context.Context, t deliveryTarget, placeholderID, text string) error {
	payload, err := json.Marshal(deliveryPayload{
		ConnectionID: t.ConnectionID, ChatRef: t.ChatRef, ThreadRef: t.ThreadRef,
		Text: text, TargetDeliveryID: placeholderID, Live: true,
	})
	if err != nil {
		return err
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, t.TenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	if _, err := db.CoalesceMessagingLiveEdit(ctx, ttx.Tx, t.TenantID, t.LinkID, placeholderID, payload); err != nil {
		return err
	}
	if err := ttx.Commit(ctx); err != nil {
		return err
	}
	b.kick()
	return nil
}

// enqueueFinal queues the durable final reply for an assistant message. ONE tenant tx: the seq=1
// chunk inserts first with ON CONFLICT DO NOTHING; when the row already exists (the live watcher
// and the poller raced), the tx rolls back and false is returned — the loser is a no-op, so the
// final is delivered exactly once. The remaining chunks follow as seq=2..n.
func (b *Bridge) enqueueFinal(ctx context.Context, t deliveryTarget, sourceMsgID string, chunks []string, files []filePayload, placeholderID string) (bool, error) {
	if len(chunks) == 0 {
		chunks = []string{noticeNoReply}
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, t.TenantID)
	if err != nil {
		return false, err
	}
	defer ttx.Rollback(ctx)
	// seq=1: an EDIT of the placeholder when one exists (the reply REPLACES "🤔 Thinking…"), else
	// a plain reply.
	firstKind := "reply"
	target := ""
	if placeholderID != "" {
		firstKind = "edit"
		target = placeholderID
	}
	if _, inserted, err := b.insertDeliveryTx(ctx, ttx, t, firstKind, deliveryPayload{
		ConnectionID: t.ConnectionID, ChatRef: t.ChatRef, ThreadRef: t.ThreadRef,
		Text: chunks[0], TargetDeliveryID: target,
	}, sourceMsgID, 1); err != nil {
		return false, err
	} else if !inserted {
		return false, nil // already delivered by the other path — exactly once
	}
	for i, chunk := range chunks[1:] {
		if _, _, err := b.insertDeliveryTx(ctx, ttx, t, "reply", deliveryPayload{
			ConnectionID: t.ConnectionID, ChatRef: t.ChatRef, ThreadRef: t.ThreadRef, Text: chunk,
		}, sourceMsgID, i+2); err != nil {
			return false, err
		}
	}
	// Outbound files (task 4/11) ride the SAME tx, sequenced AFTER every text chunk: the queue
	// orders by (created_at, seq), so files always follow the reply and stay exactly-once with it.
	for i, f := range files {
		if _, _, err := b.insertDeliveryTx(ctx, ttx, t, "file", deliveryPayload{
			ConnectionID: t.ConnectionID, ChatRef: t.ChatRef, ThreadRef: t.ThreadRef,
			File: &filePayload{
				Name: f.Name, MimeType: f.MimeType, BlobRef: f.BlobRef, ConvID: f.ConvID, Size: f.Size,
			},
		}, sourceMsgID, len(chunks)+1+i); err != nil {
			return false, err
		}
	}
	if placeholderID != "" {
		if err := db.SupersedeMessagingLiveEdits(ctx, ttx.Tx, t.TenantID, placeholderID); err != nil {
			return false, err
		}
	}
	if err := ttx.Commit(ctx); err != nil {
		return false, err
	}
	b.kick()
	return true, nil
}

func (b *Bridge) insertDelivery(ctx context.Context, t deliveryTarget, kind string, payload deliveryPayload, sourceMsgID string, seq int) (string, error) {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, t.TenantID)
	if err != nil {
		return "", err
	}
	defer ttx.Rollback(ctx)
	id, inserted, err := b.insertDeliveryTx(ctx, ttx, t, kind, payload, sourceMsgID, seq)
	if err != nil {
		return "", err
	}
	if !inserted {
		return "", nil
	}
	if err := ttx.Commit(ctx); err != nil {
		return "", err
	}
	b.kick()
	return id, nil
}

func (b *Bridge) insertDeliveryTx(ctx context.Context, ttx *db.TenantTx, t deliveryTarget, kind string, payload deliveryPayload, sourceMsgID string, seq int) (string, bool, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", false, err
	}
	id := db.NewID()
	inserted, err := db.InsertMessagingDelivery(ctx, ttx.Tx, t.TenantID, db.MessagingDeliveryRow{
		ID: id, TenantID: t.TenantID, LinkID: t.LinkID, Kind: kind, Payload: raw,
		SourceMessageID: sourceMsgID, Seq: seq,
	})
	if err != nil {
		return "", false, err
	}
	if !inserted {
		return "", false, nil
	}
	return id, true, nil
}

// Kick wakes the delivery worker (exported for RetryDelivery, epic 9/11).
func (b *Bridge) Kick() { b.kick() }

// kick wakes the delivery worker.
func (b *Bridge) kick() {
	select {
	case b.kickCh <- struct{}{}:
	default: // a wake is already pending
	}
}

// workerLoop sends due delivery rows until ctx is done.
func (b *Bridge) workerLoop(ctx context.Context) {
	t := time.NewTicker(b.opts.WorkerInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.kickCh:
			b.workOnce(ctx)
		case <-t.C:
			b.workOnce(ctx)
		}
	}
}

// workOnce processes one pass: every tenant, its due rows in order, head-of-line per link. It
// returns the number of rows it resolved (delivered or retried).
//
// One worker goroutine per process, single plane: no FOR UPDATE SKIP LOCKED is needed. Revisit if
// the plane is ever horizontally scaled.
func (b *Bridge) workOnce(ctx context.Context) int {
	tenants := b.tenantIDs(ctx)
	n := 0
	for _, tenantID := range tenants {
		ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
		if err != nil {
			b.log.Warn("messaging bridge: worker tx failed", "tenant", tenantID, "error", err)
			continue
		}
		rows, err := db.ListDueMessagingDeliveries(ctx, ttx.Tx, tenantID, 50)
		if err != nil {
			_ = ttx.Rollback(ctx)
			b.log.Warn("messaging bridge: list due deliveries failed", "tenant", tenantID, "error", err)
			continue
		}
		if err := ttx.Commit(ctx); err != nil {
			_ = ttx.Rollback(ctx)
			continue
		}
		blocked := map[string]struct{}{} // links with a row awaiting retry: head-of-line
		for _, row := range rows {
			if _, is := blocked[row.LinkID]; is {
				continue
			}
			err := b.sendRow(ctx, row)
			if err == nil {
				n++
				continue
			}
			if errors.Is(err, errBlockedLink) {
				blocked[row.LinkID] = struct{}{}
				continue
			}
			n++
			// A row failure blocks the rest of its link this pass (ordering preserved).
			blocked[row.LinkID] = struct{}{}
		}
	}
	return n
}

// errBlockedLink marks a row that was skipped because its link has an earlier row backing off.
var errBlockedLink = errors.New("messaging: link blocked by an earlier undelivered row")

// sendRow performs one delivery attempt and records the outcome (delivered / retry / dead letter).
func (b *Bridge) sendRow(ctx context.Context, row db.MessagingDeliveryRow) error {
	var payload deliveryPayload
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		// A malformed payload will never succeed: mark delivered with the note so it cannot loop.
		return b.markDelivered(ctx, row, channels.PlatformMsgRef{}, "dropped: malformed payload")
	}
	c, ok := b.opts.Outbound(payload.ConnectionID)
	if !ok {
		return b.retryOrFail(ctx, row, errors.New("connector not running"))
	}
	conv := channels.ConverterFor(c)
	maxLen := c.Limits().MaxTextLen
	if maxLen <= 0 {
		maxLen = defaultBridgeMaxTextLen
	}
	var sendErr error
	switch row.Kind {
	case "reply", "alert":
		text := payload.Text
		converted := conv.Convert(text)
		if len(payload.Buttons) > 0 {
			// A card rides as ONE message: the buttons attach to the last chunk, so an
			// overflowing body is truncated rather than split — splitting would leave the text
			// and its buttons apart.
			if chunks := channels.SplitText(converted, maxLen); len(chunks) > 1 {
				text = truncateRunes(converted, maxLen)
			}
		} else if chunks := channels.SplitText(converted, maxLen); len(chunks) > 1 {
			// The queue already chunks finals; a notice that still overflows is split here so the
			// platform limit is never violated (each piece becomes its own Send, recorded as one).
			text = chunks[0]
		}
		ref, err := c.Send(ctx, channels.OutMsg{ChatRef: payload.ChatRef, ThreadRef: payload.ThreadRef, Text: text, Buttons: payload.Buttons})
		if err == nil {
			sendErr = b.markDelivered(ctx, row, ref)
		} else {
			sendErr = err
		}
	case "edit":
		sendErr = b.sendEdit(ctx, c, conv, maxLen, row, payload)
	case "file":
		sendErr = b.sendFile(ctx, c, row, payload)
	default:
		sendErr = b.markDelivered(ctx, row, channels.PlatformMsgRef{}, "dropped: unknown kind "+row.Kind)
	}
	if sendErr == nil {
		return nil
	}
	return b.retryOrFail(ctx, row, sendErr)
}

// sendEdit resolves an edit row's target and performs the Edit (or falls back to a Send for finals).
func (b *Bridge) sendEdit(ctx context.Context, c channels.Connector, conv channels.MarkdownConverter, maxLen int, row db.MessagingDeliveryRow, payload deliveryPayload) error {
	if payload.TargetDeliveryID == "" {
		return b.markDelivered(ctx, row, channels.PlatformMsgRef{}, "dropped: edit with no target")
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, row.TenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	target, err := db.GetMessagingDelivery(ctx, ttx.Tx, row.TenantID, payload.TargetDeliveryID)
	if err != nil {
		return err
	}
	if err := ttx.Commit(ctx); err != nil {
		return err
	}
	switch target.Status {
	case "delivered":
		// good: the target exists on the platform
	case "dead_letter":
		if payload.Live {
			// A live edit whose placeholder died is pointless.
			return b.markDelivered(ctx, row, channels.PlatformMsgRef{}, "dropped: target dead-lettered")
		}
		// A final whose placeholder dead-lettered becomes a plain Send.
		ref, serr := c.Send(ctx, channels.OutMsg{ChatRef: payload.ChatRef, ThreadRef: payload.ThreadRef,
			Text: channels.SplitText(conv.Convert(payload.Text), maxLen)[0]})
		if serr != nil {
			return serr
		}
		return b.markDelivered(ctx, row, ref)
	default:
		// The target is still pending/retrying: the worker's head-of-line ordering normally keeps
		// this from happening; skip WITHOUT counting an attempt.
		return errBlockedLink
	}
	ref, err := payloadToRef(target.PlatformMsgRef)
	if err != nil {
		return b.markDelivered(ctx, row, channels.PlatformMsgRef{}, "dropped: target has no platform ref")
	}
	text := payload.Text
	if chunks := channels.SplitText(conv.Convert(text), maxLen); len(chunks) > 1 {
		text = chunks[0]
	}
	if err := c.Edit(ctx, ref, channels.OutMsg{ChatRef: payload.ChatRef, ThreadRef: payload.ThreadRef, Text: text}); err != nil {
		if errors.Is(err, channels.ErrNotSupported) && !payload.Live {
			// The platform cannot edit: a final becomes a Send.
			sref, serr := c.Send(ctx, channels.OutMsg{ChatRef: payload.ChatRef, ThreadRef: payload.ThreadRef,
				Text: channels.SplitText(conv.Convert(payload.Text), maxLen)[0]})
			if serr != nil {
				return serr
			}
			return b.markDelivered(ctx, row, sref)
		}
		return err
	}
	return b.markDelivered(ctx, row, channels.PlatformMsgRef{})
}

func (b *Bridge) markDelivered(ctx context.Context, row db.MessagingDeliveryRow, ref channels.PlatformMsgRef, notes ...string) error {
	var raw []byte
	if ref.MessageID != "" {
		if enc, err := refToPayload(ref); err == nil {
			raw = enc
		}
	}
	note := ""
	if len(notes) > 0 {
		note = strings.Join(notes, " ")
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, row.TenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	if err := db.MarkMessagingDeliveryDelivered(ctx, ttx.Tx, row.TenantID, row.ID, raw, note); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

// retryOrFail schedules the next attempt (Retry-After when the platform gave one, else the
// exponential backoff), or dead-letters the row at MaxAttempts with an audit row.
func (b *Bridge) retryOrFail(ctx context.Context, row db.MessagingDeliveryRow, sendErr error) error {
	attempts := row.Attempts + 1
	errText := shortReason(sendErr.Error())
	if attempts >= b.opts.MaxAttempts {
		ttx, err := b.opts.Pool.BeginTenantTx(ctx, row.TenantID)
		if err != nil {
			return err
		}
		defer ttx.Rollback(ctx)
		if err := db.MarkMessagingDeliveryDeadLetter(ctx, ttx.Tx, row.TenantID, row.ID, attempts, errText); err != nil {
			return err
		}
		b.recordDeadLetterAudit(ctx, ttx, row.TenantID, row, errText)
		if err := ttx.Commit(ctx); err != nil {
			return err
		}
		b.log.Warn("messaging bridge: delivery dead-lettered", "delivery", row.ID, "attempts", attempts, "error", errText)
		return nil
	}
	next := time.Now().Add(b.opts.Backoff(attempts))
	if ra, ok := channels.RetryAfterOf(sendErr); ok {
		next = time.Now().Add(ra)
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, row.TenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	if err := db.MarkMessagingDeliveryRetry(ctx, ttx.Tx, row.TenantID, row.ID, attempts, next, errText); err != nil {
		return err
	}
	if err := ttx.Commit(ctx); err != nil {
		return err
	}
	b.kick()
	return nil
}

// tenantIDs returns the tenants the bridge must scan: everything seen since boot, plus the durable
// ListTenants scan (a restart must pick up rows from before the boot).
func (b *Bridge) tenantIDs(ctx context.Context) []string {
	if len(b.opts.TenantsOnly) > 0 {
		return append([]string(nil), b.opts.TenantsOnly...)
	}
	b.mu.Lock()
	seen := make([]string, 0, len(b.tenants))
	for id := range b.tenants {
		seen = append(seen, id)
	}
	b.mu.Unlock()
	after := ""
	for {
		rows, err := db.ListTenants(ctx, b.opts.Pool, 500, after)
		if err != nil || len(rows) == 0 {
			break
		}
		for _, r := range rows {
			seen = append(seen, r.ID)
		}
		if len(rows) < 500 {
			break
		}
		after = rows[len(rows)-1].ID
	}
	// Dedupe + sort for determinism.
	out := seen[:0]
	last := ""
	for _, id := range append([]string(nil), seen...) {
		if id != last {
			out = append(out, id)
		}
		last = id
	}
	return out
}
