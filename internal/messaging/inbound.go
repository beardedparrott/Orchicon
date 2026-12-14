// inbound.go — the inbound pipeline's FIRST stage (Messaging epic, task 2): the pairing gatekeeper
// and the /link handler. EVERY event a connector receives passes through SinkFor before any other
// handler: unknown platform users get one private-bot reply per 24h and nothing else (no
// conversation, no turn); linked users' events are forwarded acting as the pairing user with
// entitlements resolved LIVE from their current role bindings. The handler FAILS CLOSED: any error
// means the event is not forwarded.
package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// EntitlementResolver is the live-entitlement lookup the acting-as context needs.
// *auth.Resolver satisfies it.
type EntitlementResolver interface {
	ResolveIdentity(ctx context.Context, tenantID, identityID string) (ents []string, isAdmin bool, err error)
}

// Outbound resolves a connection to its live connector, for replies.
type Outbound func(connectionID string) (channels.Connector, bool)

// Inbound is the gatekeeper sink factory. Its Deliver order IS the security contract; see §Deliver.
type Inbound struct {
	pool *db.Pool
	ents EntitlementResolver
	out  Outbound
	log  *slog.Logger
	// failures caps link attempts: 5 per platform user per 15 minutes.
	failures *channels.FailureWindow
	// gate allows the unknown-sender reply once per user per 24h.
	gate *channels.OncePer
	now  func() time.Time
}

// isSixDigits reports whether code is exactly six digits — the only shape a pairing code has.
func isSixDigits(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := 0; i < 6; i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// NewInbound constructs the gatekeeper. ents may be nil only in tests that never forward.
func NewInbound(pool *db.Pool, ents EntitlementResolver, out Outbound, log *slog.Logger) *Inbound {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	in := &Inbound{
		pool: pool,
		ents: ents,
		out:  out,
		log:  log,
		failures: &channels.FailureWindow{
			Max:    5,
			Window: 15 * time.Minute,
		},
		gate: &channels.OncePer{Period: 24 * time.Hour},
	}
	return in
}

// SetClock injects the clock used by the limiters and the expiry comparisons (tests).
func (in *Inbound) SetClock(now func() time.Time) {
	in.now = now
	in.failures.Now = now
	in.gate.Now = now
}

func (in *Inbound) clock() func() time.Time {
	if in.now != nil {
		return in.now
	}
	return time.Now
}

// SinkFor returns the gatekeeper sink for one connection. `next` receives ONLY events from linked
// users, with the acting-as ctx. This is what ManagerOptions.SinkFor returns — the gatekeeper is
// the first stage of the inbound pipeline, never an opt-in helper.
func (in *Inbound) SinkFor(cfg channels.ConnectionConfig, next channels.Sink) channels.Sink {
	return channels.SinkFunc(func(ctx context.Context, ev channels.InboundEvent) error {
		return in.deliver(ctx, cfg, ev, next)
	})
}

// deliver is the whole security contract, in order:
//  1. no platform user id ⇒ drop (fail closed);
//  2. a link attempt is fully consumed here — success or failure, it NEVER falls through;
//  3. unknown sender (no active link, revoked included) ⇒ one private-bot reply per 24h, nothing else;
//  4. anything else ⇒ forward acting as the pairing user with LIVE entitlements.
func (in *Inbound) deliver(ctx context.Context, cfg channels.ConnectionConfig, ev channels.InboundEvent, next channels.Sink) error {
	if ev.PlatformUserID == "" {
		in.log.Debug("messaging: dropping inbound event with no platform user",
			"connection", ev.ConnectionID)
		return nil
	}
	key := ev.ConnectionID + "\x00" + ev.PlatformUserID

	if code, isLink := channels.ParseLinkCommand(ev); isLink {
		in.handleLink(ctx, cfg, ev, key, code)
		return nil
	}

	ttx, err := in.pool.BeginTenantTx(ctx, cfg.TenantID)
	if err != nil {
		in.log.Warn("messaging: gatekeeper tx failed", "connection", cfg.ID, "error", err)
		return nil // fail closed
	}
	link, err := db.GetActiveMessagingLinkByPlatformUser(ctx, ttx.Tx, cfg.TenantID, cfg.ID, ev.PlatformUserID)
	if err != nil {
		_ = ttx.Rollback(ctx)
		if errors.Is(err, db.ErrNotFound) {
			in.gatekeep(ctx, ev, key)
			return nil
		}
		in.log.Warn("messaging: gatekeeper link lookup failed",
			"connection", cfg.ID, "error", err)
		return nil // fail closed
	}
	if err := ttx.Commit(ctx); err != nil {
		_ = ttx.Rollback(ctx)
		in.log.Warn("messaging: gatekeeper tx commit failed", "connection", cfg.ID, "error", err)
		return nil // fail closed
	}

	actx, ident, err := in.actingAs(ctx, cfg.TenantID, link)
	if err != nil {
		// The pairing identity is gone or unresolved — treated as unknown.
		in.log.Warn("messaging: acting-as resolution failed, gating",
			"connection", cfg.ID, "error", err)
		in.gatekeep(ctx, ev, key)
		return nil
	}
	_ = ident
	return next.Deliver(actx, ev)
}

// gatekeep gives an unknown sender exactly ONE private-bot reply per 24h — no DB writes, no
// conversation, no downstream handler.
func (in *Inbound) gatekeep(ctx context.Context, ev channels.InboundEvent, key string) {
	if in.gate.Allow(key) {
		in.reply(ctx, ev, channels.ReplyPrivateBot)
	}
}

// actingAs builds the request context a linked user's event must carry: the link's tenant plus the
// pairing user's identity and entitlements, resolved LIVE from their current role bindings on
// EVERY event (the role snapshot on the link is display-only). The ctx shape is EXACTLY the
// middleware's: auth.WithIdentity + tenant.WithID.
func (in *Inbound) actingAs(ctx context.Context, tenantID string, link db.MessagingLinkRow) (context.Context, db.IdentityRow, error) {
	return ActingAs(ctx, in.pool, in.ents, tenantID, link)
}

// ActingAs is the exported form of actingAs (Messaging epic, task 7/11): the notifier builds the
// same acting-as context to check a linked user's entitlements and to run action RPCs for them.
func ActingAs(ctx context.Context, pool *db.Pool, ents EntitlementResolver, tenantID string, link db.MessagingLinkRow) (context.Context, db.IdentityRow, error) {
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, db.IdentityRow{}, err
	}
	defer ttx.Rollback(ctx)
	ident, err := db.GetIdentity(ctx, ttx.Tx, tenantID, link.OrchiconUserID)
	if err != nil {
		return nil, db.IdentityRow{}, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, db.IdentityRow{}, err
	}
	resolved, isAdmin, err := ents.ResolveIdentity(ctx, tenantID, link.OrchiconUserID)
	if err != nil {
		return nil, db.IdentityRow{}, err
	}
	// db.ListIdentityEntitlements flags isAdmin for a role named "admin" WITHOUT adding "*", so
	// append it: rbac.Has and ResolvedIdentity.HasEntitlement must agree.
	if isAdmin && !containsStar(resolved) {
		resolved = append(append([]string{}, resolved...), "*")
	}
	actx := auth.WithIdentity(ctx, auth.ResolvedIdentity{
		IdentityID:   link.OrchiconUserID,
		TenantID:     tenantID,
		Subject:      ident.Subject,
		Entitlements: resolved,
		IsAdmin:      isAdmin,
		AuthMethod:   "messaging",
	})
	actx = tenant.WithID(actx, tenantID)
	actx = WithLink(actx, LinkInfo{
		LinkID:         link.ID,
		ConnectionID:   link.ConnectionID,
		PlatformUserID: link.PlatformUserID,
		ChatRef:        link.PlatformDMRef,
	})
	return actx, ident, nil
}

func containsStar(ents []string) bool {
	for _, e := range ents {
		if e == "*" || e == "*:*" {
			return true
		}
	}
	return false
}

// handleLink consumes a /link attempt. Success links the platform user to the code's creator;
// failure replies with the ONE generic text. Inside the failure window the attempt is met with
// SILENCE: no reply, no audit, no DB work, and never a link — even with a valid code.
func (in *Inbound) handleLink(ctx context.Context, cfg channels.ConnectionConfig, ev channels.InboundEvent, key, code string) {
	if in.failures.Blocked(key) {
		in.log.Debug("messaging: link attempt silenced by rate limit",
			"connection", cfg.ID, "platform_user", ev.PlatformUserID)
		return
	}
	ttx, err := in.pool.BeginTenantTx(ctx, cfg.TenantID)
	if err != nil {
		in.log.Warn("messaging: pairing tx failed", "connection", cfg.ID, "error", err)
		return // fail closed
	}
	rows, err := db.ListActiveMessagingPairingCodesForUpdate(ctx, ttx.Tx, cfg.TenantID, cfg.ID)
	if err != nil {
		_ = ttx.Rollback(ctx)
		in.log.Warn("messaging: pairing code list failed", "connection", cfg.ID, "error", err)
		return
	}
	var match *db.MessagingPairingCodeRow
	if isSixDigits(code) {
		for i := range rows {
			if pairingCodeMatches(rows[i], code) {
				match = &rows[i]
				break
			}
		}
	}
	if match == nil {
		_ = ttx.Rollback(ctx)
		in.recordPairFailure(ctx, cfg.TenantID, cfg.ID, key)
		in.reply(ctx, ev, channels.ReplyPairInvalid)
		return
	}
	// The code's creator must still exist; a deleted user is treated as no match.
	ident, err := db.GetIdentity(ctx, ttx.Tx, cfg.TenantID, match.OrchiconUserID)
	if err != nil {
		_ = ttx.Rollback(ctx)
		if !errors.Is(err, db.ErrNotFound) {
			in.log.Warn("messaging: pairing identity lookup failed", "connection", cfg.ID, "error", err)
		}
		in.recordPairFailure(ctx, cfg.TenantID, cfg.ID, key)
		in.reply(ctx, ev, channels.ReplyPairInvalid)
		return
	}
	// Role snapshot for display + audit. The entitlements actually used for authorization are
	// resolved live per event (actingAs); this is only the snapshot.
	ents, _, err := in.ents.ResolveIdentity(ctx, cfg.TenantID, match.OrchiconUserID)
	if err != nil {
		_ = ttx.Rollback(ctx)
		in.log.Warn("messaging: pairing role snapshot failed", "connection", cfg.ID, "error", err)
		in.recordPairFailure(ctx, cfg.TenantID, cfg.ID, key)
		in.reply(ctx, ev, channels.ReplyPairInvalid)
		return
	}
	name := ev.PlatformUserName
	if name == "" {
		name = ev.PlatformUserID
	}
	link, _, err := db.UpsertMessagingLinkFromPairing(ctx, ttx.Tx, cfg.TenantID, db.MessagingLinkRow{
		ID:                  db.NewID(),
		ConnectionID:        cfg.ID,
		PlatformUserID:      ev.PlatformUserID,
		PlatformDMRef:       ev.ChatRef,
		PlatformDisplayName: name,
		OrchiconUserID:      match.OrchiconUserID,
		RoleSnapshot:        ents,
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		in.log.Warn("messaging: pairing link upsert failed", "connection", cfg.ID, "error", err)
		in.recordPairFailure(ctx, cfg.TenantID, cfg.ID, key)
		in.reply(ctx, ev, channels.ReplyPairInvalid)
		return
	}
	if err := db.ConsumeMessagingPairingCode(ctx, ttx.Tx, cfg.TenantID, match.ID, link.ID); err != nil {
		_ = ttx.Rollback(ctx)
		if !errors.Is(err, db.ErrNotFound) {
			in.log.Warn("messaging: pairing code consume failed", "connection", cfg.ID, "error", err)
		}
		in.recordPairFailure(ctx, cfg.TenantID, cfg.ID, key)
		in.reply(ctx, ev, channels.ReplyPairInvalid)
		return
	}
	// Audit messaging.link.paired with actor = the code's creator, source = messaging.
	actx := auth.WithIdentity(ctx, auth.ResolvedIdentity{
		IdentityID: ident.ID,
		TenantID:   cfg.TenantID,
		Subject:    ident.Subject,
		AuthMethod: "messaging",
	})
	after, _ := json.Marshal(struct {
		linkSnapshot
		Source string `json:"source"`
	}{linkSnapshot: snapshotLink(link), Source: "messaging"})
	e := auth.ActorFromContext(actx)
	e.Action = "messaging.link.paired"
	e.TargetType = "messaging_link"
	e.TargetID = link.ID
	e.After = after
	if err := audit.Record(ctx, ttx.Tx, e); err != nil {
		_ = ttx.Rollback(ctx)
		in.log.Warn("messaging: pairing audit failed", "connection", cfg.ID, "error", err)
		return
	}
	if err := ttx.Commit(ctx); err != nil {
		_ = ttx.Rollback(ctx)
		in.log.Warn("messaging: pairing tx commit failed", "connection", cfg.ID, "error", err)
		return
	}
	in.failures.Reset(key)
	in.reply(ctx, ev, channels.LinkedReply(displayName(ident)))
}

// recordPairFailure audits the attempt in its OWN short tx (the main tx was rolled back) with a
// system actor, and never records the attempted code.
func (in *Inbound) recordPairFailure(ctx context.Context, tenantID, connectionID, key string) {
	n := in.failures.Fail(key)
	platformUserID := strings.TrimPrefix(key, connectionID+"\x00")
	after, _ := json.Marshal(map[string]any{
		"source":           "messaging",
		"platform_user_id": platformUserID,
		"attempt":          n,
	})
	ttx, err := in.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		in.log.Warn("messaging: pair-failed audit tx failed", "connection", connectionID, "error", err)
		return
	}
	defer ttx.Rollback(ctx)
	if err := audit.Record(ctx, ttx.Tx, audit.Entry{
		TenantID:   tenantID,
		ActorType:  "system",
		AuthMethod: "system",
		Action:     "messaging.link.pair_failed",
		TargetType: "messaging_connection",
		TargetID:   connectionID,
		After:      after,
	}); err != nil {
		in.log.Warn("messaging: pair-failed audit failed", "connection", connectionID, "error", err)
		return
	}
	if err := ttx.Commit(ctx); err != nil {
		in.log.Warn("messaging: pair-failed audit commit failed", "connection", connectionID, "error", err)
	}
}

// reply sends one outbound message to the event's chat; failures are logged, never fatal.
func (in *Inbound) reply(ctx context.Context, ev channels.InboundEvent, text string) {
	if in.out == nil {
		return
	}
	c, ok := in.out(ev.ConnectionID)
	if !ok {
		in.log.Warn("messaging: no live connector for reply",
			"connection", ev.ConnectionID, "text", text)
		return
	}
	if _, err := c.Send(ctx, channels.OutMsg{ChatRef: ev.ChatRef, ThreadRef: ev.ThreadRef, Text: text}); err != nil {
		in.log.Warn("messaging: reply send failed",
			"connection", ev.ConnectionID, "error", err)
	}
}

// displayName prefers the identity's display name, then username, then subject, then id.
func displayName(r db.IdentityRow) string {
	switch {
	case r.DisplayName != "":
		return r.DisplayName
	case r.Username != "":
		return r.Username
	case r.Subject != "":
		return r.Subject
	default:
		return r.ID
	}
}
