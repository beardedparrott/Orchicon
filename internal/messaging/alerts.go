// alerts.go — the proactive-alert seams of the bridge (Messaging epic, task 7/11). The notifier
// package (internal/channels/notifier) imports messaging, never the reverse: it sends alert
// messages through EnqueueAlert, answers alert button clicks by implementing AlertActionHandler,
// and starts seeded conversations for "Ask a follow-up" / "Diagnose" through
// StartSeededConversation — which reuses the SAME turn tail (startTurn) as a typed DM message.
package messaging

import (
	"context"
	"errors"

	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/middleware"
)

// Sentinel errors of StartSeededConversation (the alert-action handler renders them).
var (
	errNoActingContext = errors.New("messaging: no acting-as context")
	errLinkRevoked     = errors.New("messaging: link revoked")
)

// AlertActionHandler answers a ButtonActionAlert click. *notifier.Notifier satisfies it (the
// notifier's compile-time assertion lives in its own package — messaging never imports notifier).
type AlertActionHandler interface {
	HandleAlertButton(ctx context.Context, li LinkInfo, ev channels.InboundEvent, p ButtonPayload) error
}

// EnqueueAlert queues one proactive-alert message (kind="alert") to the link's DM with optional
// signed buttons. sourceID is the idempotency key: "alert:<eventID>" for a single alert,
// "alert-digest:<key>" for a digest — the unique (link, source_message_id, seq) index makes a
// double flush a no-op. It returns whether THIS call inserted a row.
func (b *Bridge) EnqueueAlert(ctx context.Context, link db.MessagingLinkRow, sourceID, text string, buttons []channels.Button) (bool, error) {
	target := b.target(link.TenantID, link, link.PlatformDMRef, "")
	payload := deliveryPayload{
		ConnectionID: target.ConnectionID,
		ChatRef:      target.ChatRef,
		Text:         text,
		Buttons:      buttons,
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, target.TenantID)
	if err != nil {
		return false, err
	}
	defer ttx.Rollback(ctx)
	_, inserted, err := b.insertDeliveryTx(ctx, ttx, target, "alert", payload, sourceID, 0)
	if err != nil {
		return false, err
	}
	if !inserted {
		return false, nil
	}
	if err := ttx.Commit(ctx); err != nil {
		return false, err
	}
	b.noteTenant(target.TenantID)
	b.kick()
	return true, nil
}

// ReplyText sends a plain reply to the link's DM (an alert button's confirmation or error).
func (b *Bridge) ReplyText(ctx context.Context, li LinkInfo, text string) error {
	link := db.MessagingLinkRow{ID: li.LinkID, ConnectionID: li.ConnectionID, PlatformDMRef: li.ChatRef}
	target := b.target(tenantFromCtx(ctx), link, li.ChatRef, "")
	if _, err := b.enqueueReply(ctx, target, text, false); err != nil {
		return err
	}
	b.noteTenant(target.TenantID)
	return nil
}

// StartSeededConversation creates a NEW conversation bound to the link's DM root (same semantics
// as /new, task 6), seeds it with firstText and starts the turn — the "Ask a follow-up" and
// "Diagnose" alert buttons. The context must carry the acting-as identity (ActingAs): the same
// ChatStream entitlement check as Deliver runs before anything else. Returns the conversation id.
func (b *Bridge) StartSeededConversation(ctx context.Context, li LinkInfo, firstText string) (string, error) {
	tenantID := tenantFromCtx(ctx)
	if tenantID == "" {
		return "", errNoActingContext
	}
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceChatStreamProcedure); err != nil {
		return "", err
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return "", err
	}
	defer ttx.Rollback(ctx)
	link, err := db.GetMessagingLink(ctx, ttx.Tx, tenantID, li.LinkID)
	if err != nil {
		return "", err
	}
	if err := ttx.Commit(ctx); err != nil {
		return "", err
	}
	if link.RevokedAt != nil {
		return "", errLinkRevoked
	}
	convID, err := b.NewConversation(ctx, link, "", firstText)
	if err != nil {
		return "", err
	}
	// The SAME turn tail a typed DM message uses (placeholder + watcher + notices).
	limits := channels.Limits{MaxTextLen: defaultBridgeMaxTextLen}
	if c, ok := b.opts.Outbound(link.ConnectionID); ok {
		limits = c.Limits()
	}
	if err := b.startTurn(ctx, li, tenantID, link, li.ChatRef, "", convID, firstText, nil, limits); err != nil {
		return convID, err
	}
	return convID, nil
}
