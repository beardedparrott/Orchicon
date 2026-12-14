// commands_fullsend.go — /fullsend on|off + the confirm button + the expiry sweeper
// (Messaging epic, task 6/11).
//
// Fullsend skips permission prompts in one conversation for a bounded window. Turning it ON is
// gated on the LIVE channel:fullsend entitlement (task 1 constant, task 2 live entitlements) and
// confirmed by a signed button; turning it OFF needs no entitlement. The grant (expiry) lives in
// messaging_fullsend_grants and survives restarts; the sweeper turns fullsend off at expiry,
// audits conversation.fullsend_expired and posts "🔒 Fullsend expired".
package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	connect "connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/middleware"
	"github.com/beardedparrott/orchicon/internal/rbac"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// confirmTTL is how long a posted Confirm button stays actionable.
const confirmTTL = 10 * time.Minute

// cmdFullsend: on | off | (no arg) state.
func (b *Bridge) cmdFullsend(ctx context.Context, c *cmdCtx, inv commands.Invocation) error {
	if b.opts.Control == nil {
		b.reply(ctx, c, cmdNotAvailable)
		return nil
	}
	arg := ""
	if len(inv.Args) > 0 {
		arg = inv.Args[0]
	}
	switch arg {
	case "on":
		return b.fullsendOn(ctx, c)
	case "off":
		return b.fullsendOff(ctx, c)
	case "":
		return b.fullsendState(ctx, c)
	default:
		spec, _ := commands.Lookup(commands.CmdFullsend)
		b.reply(ctx, c, "Usage: "+spec.Usage)
		return nil
	}
}

// fullsendState shows the current state (no entitlement needed to read it).
func (b *Bridge) fullsendState(ctx context.Context, c *cmdCtx) error {
	convID := b.currentOrEmpty(ctx, c)
	conv := b.getConversation(ctx, convID)
	if conv == nil {
		b.reply(ctx, c, "🚀 Fullsend: off (no conversation yet)")
		return nil
	}
	if !conv.GetFullsend() {
		b.reply(ctx, c, "🚀 Fullsend: off")
		return nil
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, c.tenantID)
	if err != nil {
		b.reply(ctx, c, "🚀 Fullsend: on")
		return nil
	}
	defer ttx.Rollback(ctx)
	if g, err := db.GetMessagingFullsendGrant(ctx, ttx.Tx, c.tenantID, convID); err == nil {
		b.reply(ctx, c, fmt.Sprintf("🚀 Fullsend: on until %s", formatExpiry(g.ExpiresAt, c.link.QuietHoursTZ)))
		return nil
	}
	b.reply(ctx, c, "🚀 Fullsend: on")
	return nil
}

// fullsendOn checks the LIVE entitlement, then posts the signed Confirm button.
func (b *Bridge) fullsendOn(ctx context.Context, c *cmdCtx) error {
	ident, ok := auth.FromContext(ctx)
	if !ok || !rbac.Has(ident.Entitlements, rbac.EntitlementChannelFullsend) {
		// Fail closed, and audit nothing (a refusal is not a change).
		b.reply(ctx, c, "You don't have permission to enable fullsend")
		return nil
	}
	convID, err := b.ensureConversation(ctx, c)
	if err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	ttl := time.Duration(c.link.FullsendTTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	expires := b.now().Add(ttl)
	raw, err := b.signer.Sign(ButtonPayload{
		V:      1,
		Action: ButtonActionFullsendConfirm,
		LinkID: c.link.ID,
		ConvID: convID,
		Extra:  strconv.FormatInt(b.now().Unix(), 10),
	})
	if err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	if len(raw) > channels.MaxButtonPayload {
		b.reply(ctx, c, "Could not post the confirm button here.")
		return nil
	}
	text := fmt.Sprintf("⚠ Fullsend skips permission prompts in this conversation for %s. Confirm?", humanDuration(ttl))
	b.reply(ctx, c, text, cmdButton{
		Label:  "Confirm",
		Style:  channels.ButtonDanger,
		Action: ButtonActionFullsendConfirm,
		ConvID: convID,
		Extra:  strconv.FormatInt(b.now().Unix(), 10),
	})
	_ = expires
	return nil
}

// confirmFullsend applies the enable after the signed Confirm click: entitlement re-checked
// live, issue age ≤ 10 min, conversation still the current one. Never leaves fullsend on without
// an expiry: if the grant tx fails after the RPC succeeded, fullsend is turned back off.
func (b *Bridge) confirmFullsend(ctx context.Context, li LinkInfo, ev channels.InboundEvent, p ButtonPayload) error {
	tenantID := tenantFromCtx(ctx)
	c, err := b.cmdContext(ctx, li)
	if err != nil {
		return nil
	}
	reply := func(text string) { b.reply(ctx, c, text) }

	ident, ok := auth.FromContext(ctx)
	if !ok || !rbac.Has(ident.Entitlements, rbac.EntitlementChannelFullsend) {
		reply("You don't have permission to enable fullsend")
		return nil
	}
	// Issue age check: the button carries the unix seconds it was posted.
	issued, perr := strconv.ParseInt(p.Extra, 10, 64)
	age := b.now().Unix() - issued
	if perr != nil || age > int64(confirmTTL.Seconds()) || age < -int64(confirmTTL.Seconds()) {
		reply("That confirm button has expired — run /fullsend on again.")
		return nil
	}
	// The confirmed conversation must still be this thread's current one.
	if p.ConvID == "" || p.ConvID != b.currentOrEmpty(ctx, c) {
		reply("That conversation is no longer active — run /fullsend on again.")
		return nil
	}
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceSetConversationFullsendProcedure); err != nil {
		reply("You don't have permission to enable fullsend")
		return nil
	}
	if _, err := b.opts.Control.SetConversationFullsend(ctx, connect.NewRequest(&apiv1.SetConversationFullsendRequest{
		Id:      p.ConvID,
		Enabled: true,
	})); err != nil {
		reply(FailPrefix + shortReason(err.Error()))
		return nil
	}
	ttl := time.Duration(c.link.FullsendTTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	expires := b.now().Add(ttl)
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		_ = b.rollbackFullsend(ctx, p.ConvID)
		reply(FailPrefix + shortReason(err.Error()))
		return nil
	}
	if _, err := db.UpsertMessagingFullsendGrant(ctx, ttx.Tx, tenantID, db.MessagingFullsendGrantRow{
		ID:             db.NewID(),
		TenantID:       tenantID,
		ConversationID: p.ConvID,
		LinkID:         c.link.ID,
		ExpiresAt:      expires,
	}); err != nil {
		_ = ttx.Rollback(ctx)
		_ = b.rollbackFullsend(ctx, p.ConvID)
		reply(FailPrefix + shortReason(err.Error()))
		return nil
	}
	if err := b.recordFullsendAudit(ctx, ttx.Tx, tenantID, p.ConvID, "conversation.fullsend_enabled", expires); err != nil {
		_ = ttx.Rollback(ctx)
		_ = b.rollbackFullsend(ctx, p.ConvID)
		reply(FailPrefix + shortReason(err.Error()))
		return nil
	}
	if err := ttx.Commit(ctx); err != nil {
		_ = b.rollbackFullsend(ctx, p.ConvID)
		reply(FailPrefix + shortReason(err.Error()))
		return nil
	}
	reply("🚀 Fullsend on until " + formatExpiry(expires, c.link.QuietHoursTZ) + ".")
	return nil
}

// fullsendOff turns fullsend off (no entitlement needed) and drops the grant.
func (b *Bridge) fullsendOff(ctx context.Context, c *cmdCtx) error {
	convID := b.currentOrEmpty(ctx, c)
	if convID == "" {
		b.reply(ctx, c, "🔒 Fullsend off.")
		return nil
	}
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceSetConversationFullsendProcedure); err != nil {
		b.reply(ctx, c, "You don't have permission to change fullsend.")
		return nil
	}
	if _, err := b.opts.Control.SetConversationFullsend(ctx, connect.NewRequest(&apiv1.SetConversationFullsendRequest{
		Id:      convID,
		Enabled: false,
	})); err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, c.tenantID)
	if err != nil {
		b.reply(ctx, c, "🔒 Fullsend off.")
		return nil
	}
	defer ttx.Rollback(ctx)
	if err := db.DeleteMessagingFullsendGrant(ctx, ttx.Tx, c.tenantID, convID); err != nil {
		b.log.Warn("messaging bridge: fullsend grant delete failed", "conversation", convID, "error", err)
	}
	if err := b.recordFullsendAudit(ctx, ttx.Tx, c.tenantID, convID, "conversation.fullsend_disabled", time.Time{}); err != nil {
		b.log.Warn("messaging bridge: fullsend disabled audit failed", "error", err)
	}
	_ = ttx.Commit(ctx)
	b.reply(ctx, c, "🔒 Fullsend off.")
	return nil
}

// rollbackFullsend undoes an enable whose grant row could not be written.
func (b *Bridge) rollbackFullsend(ctx context.Context, convID string) error {
	if b.opts.Control == nil {
		return errors.New("no control")
	}
	_, err := b.opts.Control.SetConversationFullsend(ctx, connect.NewRequest(&apiv1.SetConversationFullsendRequest{
		Id:      convID,
		Enabled: false,
	}))
	return err
}

// recordFullsendAudit writes conversation.fullsend_* with source=messaging in the caller's tx.
func (b *Bridge) recordFullsendAudit(ctx context.Context, tx pgx.Tx, tenantID, convID, action string, expires time.Time) error {
	ident, _ := auth.FromContext(ctx)
	after, _ := json.Marshal(map[string]any{"source": "messaging", "expires_at": expires})
	return audit.Record(ctx, tx, audit.Entry{
		TenantID:        tenantID,
		ActorIdentityID: ident.IdentityID,
		ActorType:       "user",
		AuthMethod:      "messaging",
		Action:          action,
		TargetType:      "conversation",
		TargetID:        convID,
		After:           after,
	})
}

// --- sweeper -------------------------------------------------------------------

// fullsendLoop sweeps expired grants on a fixed interval until ctx is done.
func (b *Bridge) fullsendLoop(ctx context.Context) {
	t := time.NewTicker(b.opts.FullsendSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if b.sweepHook != nil {
				b.sweepHook(ctx)
				continue
			}
			b.SweepFullsendOnce(ctx)
		}
	}
}

// SweepFullsendOnce turns fullsend off for every conversation whose grant expired, posts
// "🔒 Fullsend expired" and audits conversation.fullsend_expired. It returns the number of
// conversations turned off. A failed RPC re-inserts the grant with the SAME expiry so the next
// tick retries — the grant must not vanish while fullsend is still on.
func (b *Bridge) SweepFullsendOnce(ctx context.Context) int {
	now := b.now()
	expired := 0
	for _, tenantID := range b.tenantIDs(ctx) {
		expired += b.sweepTenant(ctx, tenantID, now)
	}
	return expired
}

func (b *Bridge) sweepTenant(ctx context.Context, tenantID string, now time.Time) int {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return 0
	}
	rows, err := db.DeleteExpiredMessagingFullsendGrants(ctx, ttx.Tx, now)
	if err != nil {
		_ = ttx.Rollback(ctx)
		b.log.Warn("messaging bridge: fullsend sweep failed", "tenant", tenantID, "error", err)
		return 0
	}
	if err := ttx.Commit(ctx); err != nil {
		_ = ttx.Rollback(ctx)
		return 0
	}
	n := 0
	for _, g := range rows {
		if b.expireGrant(ctx, tenantID, g) {
			n++
		}
	}
	return n
}

// expireGrant applies one expired grant. Returns true when fullsend was turned off.
func (b *Bridge) expireGrant(ctx context.Context, tenantID string, g db.MessagingFullsendGrantRow) bool {
	if b.opts.Control == nil {
		return false
	}
	ctx2 := tenant.WithID(context.WithoutCancel(ctx), tenantID)
	// A system actor: the sweeper is not a user.
	ctx2 = auth.WithIdentity(ctx2, auth.ResolvedIdentity{TenantID: tenantID, AuthMethod: "system"})
	if _, err := b.opts.Control.SetConversationFullsend(ctx2, connect.NewRequest(&apiv1.SetConversationFullsendRequest{
		Id:      g.ConversationID,
		Enabled: false,
	})); err != nil {
		// Retry next tick: the grant must not vanish while fullsend is still on.
		b.log.Warn("messaging bridge: fullsend expiry RPC failed, keeping grant",
			"conversation", g.ConversationID, "error", err)
		ttx, txErr := b.opts.Pool.BeginTenantTx(ctx, tenantID)
		if txErr == nil {
			if _, err2 := db.UpsertMessagingFullsendGrant(ctx, ttx.Tx, tenantID, g); err2 == nil {
				_ = ttx.Commit(ctx)
			} else {
				_ = ttx.Rollback(ctx)
			}
		}
		return false
	}
	// Audit conversation.fullsend_expired (system actor, source=messaging).
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return true
	}
	after, _ := json.Marshal(map[string]any{"source": "messaging", "conversation_id": g.ConversationID})
	if err := db.CreateAuditEvent(ctx, ttx.Tx, db.AuditEventRow{
		TenantID:   tenantID,
		ActorType:  "system",
		AuthMethod: "system",
		Action:     "conversation.fullsend_expired",
		TargetType: "conversation",
		TargetID:   g.ConversationID,
		After:      after,
	}); err != nil {
		b.log.Warn("messaging bridge: fullsend expired audit failed", "error", err)
	}
	_ = ttx.Commit(ctx)

	// Notify the linked user in the conversation's thread.
	link, err := b.linkForGrant(ctx, tenantID, g.LinkID)
	if err != nil {
		b.log.Debug("messaging bridge: fullsend expired notice skipped (no link)", "link", g.LinkID)
		return true
	}
	threadRef := ""
	if nttx, nerr := b.opts.Pool.BeginTenantTx(ctx, tenantID); nerr == nil {
		if thread, terr := db.GetMessagingThreadByConversation(ctx, nttx.Tx, tenantID, g.ConversationID); terr == nil && thread.PlatformThreadRef != nil {
			threadRef = *thread.PlatformThreadRef
		}
		_ = nttx.Rollback(ctx)
	}
	target := b.target(tenantID, link, "", threadRef)
	if _, nerr := b.enqueueReply(ctx, target, "🔒 Fullsend expired", false); nerr != nil {
		b.log.Warn("messaging bridge: fullsend expired notice enqueue failed", "error", nerr)
	}
	return true
}

// linkForGrant loads the link row for a grant (revoked links are returned too — the notice is
// still honest; delivery is skipped when the connector is gone).
func (b *Bridge) linkForGrant(ctx context.Context, tenantID, linkID string) (db.MessagingLinkRow, error) {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return db.MessagingLinkRow{}, err
	}
	defer ttx.Rollback(ctx)
	return db.GetMessagingLink(ctx, ttx.Tx, tenantID, linkID)
}

// --- small helpers ------------------------------------------------------------

// cmdContext rebuilds a cmdCtx for a button click (same derivation as handleCommand).
func (b *Bridge) cmdContext(ctx context.Context, li LinkInfo) (*cmdCtx, error) {
	tenantID := tenantFromCtx(ctx)
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	link, err := db.GetMessagingLink(ctx, ttx.Tx, tenantID, li.LinkID)
	if err != nil {
		return nil, err
	}
	limits := channels.Limits{MaxTextLen: defaultBridgeMaxTextLen}
	if c, ok := b.opts.Outbound(link.ConnectionID); ok {
		limits = c.Limits()
	}
	return &cmdCtx{
		li:        li,
		tenantID:  tenantID,
		link:      link,
		limits:    limits,
		target:    b.target(tenantID, link, li.ChatRef, ""),
	}, nil
}

// formatExpiry renders an expiry time in the link's zone (QuietHoursTZ when it loads as a
// location, else UTC) as "HH:MM MST".
func formatExpiry(t time.Time, tz string) string {
	loc := time.UTC
	if l, err := time.LoadLocation(tz); err == nil && l != nil {
		loc = l
	}
	return t.In(loc).Format("15:04 MST")
}

// humanDuration renders a TTL for the confirm prompt.
func humanDuration(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return d.String()
	}
}