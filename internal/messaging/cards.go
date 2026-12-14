// cards.go — interactive cards (Messaging epic, task 5): a permission ask or a clarifying
// question rendered into the DM as ONE message with signed buttons.
//
// WHAT A CARD IS: a messaging_deliveries "reply" row whose payload carries Buttons, plus a
// messaging_cards row keyed by (link_id, ask_id) — the unique index is the dedupe that makes the
// three card sources (the turn stream's PermissionAsk event, a ListPendingAsks sweep, and the
// persisted row's promoted asks) safe to race. Settling is an "edit" delivery targeting the card's
// own delivery id; edits never carry buttons, so the settled card loses them by construction.
//
// CLICK AUTHORIZATION (all checks BEFORE any engine call): (a) signature valid, (b) action
// "ask", (c) payload link id == the acting link AND the clicking platform user == the link's
// user, (d) the card row exists for this conversation, (e) middleware.Authorize for
// ReplyPermissionAsk, (f) atomic claim open → answering. Any failure logs and returns nil: no
// engine call, no reply text that leaks state.
//
// CLIENTS: deliberately NO web/TUI/desktop change. The console card already settles from the same
// ReplyPermissionAsk path (live: the resolution event; promoted: recordPromotedAnswer). The DM
// is another surface over the same RPC, not a new capability.
package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/middleware"
)

// The exact card texts. Tests pin these constants; changing them changes what operators see.
const (
	CardPermissionPrefix   = "🔐 Permission needed: " // + ask.Summary
	CardQuestionPrefix     = "❓ "                    // + ask.Question
	BtnAllowOnce           = "Allow once"
	BtnAllowSession        = "Allow for this conversation"
	BtnDeny                = "Deny"
	AllowOtherHint         = "…or reply to this message with your own answer"
	ReplyWithNumberHint    = "Reply with the number of your choice."
	SettledAllowOnceFmt    = "✅ Allowed once by %s"
	SettledAllowSessionFmt = "✅ Allowed for this conversation by %s"
	SettledDenyFmt         = "❌ Denied by %s"
	SettledAnsweredFmt     = "Answered: %s"
	SettledExpired         = "⌛ This question expired: the turn ended or was superseded"
)

// askCard is the rendered card: text body plus signed buttons (empty when the option count
// overflows the platform's button cap — then the body's numbered list carries the choices).
type askCard struct {
	Kind       string // "permission" | "question"
	Body       string
	Options    []string // question option labels, index = 1-based payload option - 1
	AllowOther bool
	Overflow   bool
	Buttons    []channels.Button
}

// renderAskCard builds the card for one ask. Pure: the signer signs, the body is assembled, the
// buttons carry only indices/choices (the label is looked up from the card row at answer time,
// never trusted from the payload). maxButtons ≤ 0 (no live connector) degrades to the numbered
// list, same as an overflowing option count.
func renderAskCard(signer *ButtonSigner, linkID string, ask *apiv1.PermissionAsk, descs []string, maxButtons int) (askCard, error) {
	if ask == nil {
		return askCard{}, errors.New("messaging: renderAskCard with a nil ask")
	}
	if strings.TrimSpace(ask.GetQuestion()) != "" {
		return renderQuestionCard(signer, linkID, ask, descs, maxButtons)
	}
	return renderPermissionCard(signer, linkID, ask, maxButtons)
}

// renderPermissionCard: Allow once (primary) / Allow for this conversation / Deny (danger), or
// the numbered list when the platform cannot carry 3 buttons.
func renderPermissionCard(signer *ButtonSigner, linkID string, ask *apiv1.PermissionAsk, maxButtons int) (askCard, error) {
	body := CardPermissionPrefix + ask.GetSummary()
	if cmd := strings.TrimSpace(ask.GetCommand()); cmd != "" && !strings.Contains(body, cmd) {
		body += "\n`" + cmd + "`"
	}
	if deny := ask.GetDenyEntriesBelow(); len(deny) > 0 {
		body += "\n_Session grants cannot override: " + strings.Join(deny, ", ") + "_"
	}
	card := askCard{Kind: "permission", Body: body}
	choices := []struct {
		label  string
		style  channels.ButtonStyle
		choice apiv1.PermissionChoice
	}{
		{BtnAllowOnce, channels.ButtonPrimary, apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_ONCE},
		{BtnAllowSession, channels.ButtonDefault, apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_SESSION},
		{BtnDeny, channels.ButtonDanger, apiv1.PermissionChoice_PERMISSION_CHOICE_DENY},
	}
	if maxButtons < len(choices) {
		// No room for the buttons: the numbered list + "reply with the number" is the answer path.
		card.Overflow = true
		card.Body += "\n\n1. " + BtnAllowOnce + "\n2. " + BtnAllowSession + "\n3. " + BtnDeny
		card.Body += "\n\n_" + ReplyWithNumberHint + "_"
		return card, nil
	}
	for i, ch := range choices {
		payload, err := signer.Sign(ButtonPayload{
			Action: ButtonActionAsk, LinkID: linkID, ConvID: ask.GetConversationId(),
			AskID: ask.GetAskId(), Choice: int32(ch.choice),
		})
		if err != nil {
			return askCard{}, err
		}
		card.Buttons = append(card.Buttons, channels.Button{
			ID:      "ask:" + ask.GetAskId() + ":" + strconv.Itoa(i+1),
			Label:   ch.label,
			Style:   ch.style,
			Payload: payload,
		})
	}
	return card, nil
}

// renderQuestionCard: one button per option (labels only — the wire field carries no
// descriptions and channels.Button has no secondary text), the numbered list when the options
// overflow the cap or any option has a description, and the free-text hint when allow_other.
func renderQuestionCard(signer *ButtonSigner, linkID string, ask *apiv1.PermissionAsk, descs []string, maxButtons int) (askCard, error) {
	opts := ask.GetOptions()
	labels := make([]string, 0, len(opts))
	for _, o := range opts {
		labels = append(labels, o)
	}
	hasDescs := false
	for i := range descs {
		if i < len(descs) && strings.TrimSpace(descs[i]) != "" {
			hasDescs = true
			break
		}
	}
	body := CardQuestionPrefix + ask.GetQuestion()
	card := askCard{Kind: "question", Body: body, Options: labels, AllowOther: ask.GetAllowOther()}
	overflow := len(opts) > maxButtons || (hasDescs && maxButtons < len(opts))
	if overflow {
		card.Overflow = true
		card.Body += "\n\n" + numberedOptions(labels, descs)
		card.Body += "\n\n_" + ReplyWithNumberHint + "_"
	} else if hasDescs {
		// Buttons carry labels only; the descriptions ride in the text so nothing is lost.
		card.Body += "\n\n" + numberedOptions(labels, descs)
	}
	if ask.GetAllowOther() {
		card.Body += "\n\n_" + AllowOtherHint + "_"
	}
	if overflow {
		// The numbered list in the body is the answer path; no buttons.
		return card, nil
	}
	for i, label := range labels {
		payload, err := signer.Sign(ButtonPayload{
			Action: ButtonActionAsk, LinkID: linkID, ConvID: ask.GetConversationId(),
			AskID: ask.GetAskId(), Option: i + 1,
		})
		if err != nil {
			return askCard{}, err
		}
		card.Buttons = append(card.Buttons, channels.Button{
			ID:      "ask:" + ask.GetAskId() + ":" + strconv.Itoa(i+1),
			Label:   label,
			Style:   channels.ButtonDefault,
			Payload: payload,
		})
	}
	return card, nil
}

// numberedOptions renders "N. label — description" lines.
func numberedOptions(labels, descs []string) string {
	var sb strings.Builder
	for i, label := range labels {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(strconv.Itoa(i+1) + ". " + label)
		if i < len(descs) && strings.TrimSpace(descs[i]) != "" {
			sb.WriteString(" — " + descs[i])
		}
	}
	return sb.String()
}

// outcomeLine renders the settled card's last line for a decision.
func outcomeLine(choice apiv1.PermissionChoice, answer, who string) string {
	switch choice {
	case apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_ONCE:
		return fmt.Sprintf(SettledAllowOnceFmt, who)
	case apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_SESSION:
		return fmt.Sprintf(SettledAllowSessionFmt, who)
	case apiv1.PermissionChoice_PERMISSION_CHOICE_DENY:
		return fmt.Sprintf(SettledDenyFmt, who)
	default:
		return fmt.Sprintf(SettledAnsweredFmt, answer)
	}
}

// whoClicked is the settled card's "%s": the platform display name, else @platform-user-id.
func whoClicked(ev channels.InboundEvent) string {
	if n := strings.TrimSpace(ev.PlatformUserName); n != "" {
		return n
	}
	return "@" + ev.PlatformUserID
}

// postAskCard posts (at most once per DM per ask) the card for one ask. The (link_id, ask_id)
// unique index is the dedupe: when the card row already exists the delivery is rolled back and
// false is returned, so the stream, the sweep and the persisted row can all race safely.
func (b *Bridge) postAskCard(ctx context.Context, t deliveryTarget, convID string, ask *apiv1.PermissionAsk, descs []string) (bool, error) {
	if ask == nil || strings.TrimSpace(ask.GetAskId()) == "" {
		return false, nil
	}
	conv := ask.GetConversationId()
	if conv == "" {
		conv = convID
	}
	maxButtons := 0
	if c, ok := b.opts.Outbound(t.ConnectionID); ok {
		maxButtons = c.Limits().MaxButtonsPerMsg
	}
	card, err := renderAskCard(b.signer, t.LinkID, ask, descs, maxButtons)
	if err != nil {
		return false, err
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, t.TenantID)
	if err != nil {
		return false, err
	}
	defer ttx.Rollback(ctx)
	deliveryID, inserted, err := b.insertDeliveryTx(ctx, ttx, t, "reply", deliveryPayload{
		ConnectionID: t.ConnectionID, ChatRef: t.ChatRef, ThreadRef: t.ThreadRef,
		Text: card.Body, Buttons: card.Buttons,
	}, "", 0)
	if err != nil {
		return false, err
	}
	if !inserted {
		return false, nil
	}
	posted, err := db.InsertMessagingCard(ctx, ttx.Tx, t.TenantID, db.MessagingCardRow{
		ID: db.NewID(), TenantID: t.TenantID, LinkID: t.LinkID, ConversationID: conv,
		AskID: ask.GetAskId(), Kind: card.Kind, Body: card.Body, Options: card.Options,
		AllowOther: card.AllowOther, Overflow: card.Overflow, DeliveryID: deliveryID,
	})
	if err != nil {
		return false, err
	}
	if !posted {
		// Another source already carded this ask: the delivery row must not exist either.
		return false, nil
	}
	if err := ttx.Commit(ctx); err != nil {
		return false, err
	}
	b.kick()
	return true, nil
}

// sweepPendingAsks posts cards for the conversation's still-open asks — the safety net for an
// ask the turn stream's non-blocking channel dropped. Errors are logged, never fatal: a sweep is
// best-effort by construction (the next tick retries).
func (b *Bridge) sweepPendingAsks(ctx context.Context, t deliveryTarget, convID string) {
	if b.opts.Engine == nil {
		return
	}
	resp, err := b.opts.Engine.ListPendingAsks(ctx, connect.NewRequest(&apiv1.ListPendingAsksRequest{ConversationId: convID}))
	if err != nil {
		b.log.Debug("messaging bridge: pending-ask sweep failed", "conversation", convID, "error", err)
		return
	}
	for _, ask := range resp.Msg.GetAsks() {
		if _, err := b.postAskCard(ctx, t, convID, ask, nil); err != nil {
			b.log.Debug("messaging bridge: sweep card post failed", "ask", ask.GetAskId(), "error", err)
		}
	}
}

// postPersistedAsks posts cards for the promoted (MCP-served) questions on one persisted
// assistant row — the card source that survives a turn that ended before the DM saw the ask.
func (b *Bridge) postPersistedAsks(ctx context.Context, t deliveryTarget, convID, msgID string) {
	if b.opts.Engine == nil || msgID == "" {
		return
	}
	asks, descs, err := b.opts.Engine.OpenAsksForMessage(ctx, convID, msgID)
	if err != nil {
		b.log.Debug("messaging bridge: persisted-ask lookup failed", "conversation", convID, "message", msgID, "error", err)
		return
	}
	for i, ask := range asks {
		var d []string
		if i < len(descs) {
			d = descs[i]
		}
		if _, err := b.postAskCard(ctx, t, convID, ask, d); err != nil {
			b.log.Debug("messaging bridge: persisted card post failed", "ask", ask.GetAskId(), "error", err)
		}
	}
}

// handleButton answers a card button click. Every authorization check runs BEFORE any engine
// call (AC4); any failure is a silent log — a forged or foreign click must not leak state.
func (b *Bridge) handleButton(ctx context.Context, li LinkInfo, ev channels.InboundEvent) error {
	payload, err := b.signer.Verify(ev.ButtonPayload)
	if err != nil {
		b.recordCardRejection(ctx, tenantFromCtx(ctx), li.LinkID, "", "bad_signature")
		return nil
	}
	if payload.Action == ButtonActionCommand || payload.Action == ButtonActionFullsendConfirm {
		// Task 6/11: a command button re-dispatches through the same handler as typed text
		// (one code path, one authorization). Verified + link/user-checked below.
		return b.handleCommandButton(ctx, li, ev, payload)
	}
	if payload.Action == ButtonActionAlert {
		// Task 7/11: an alert button routes to the notifier's handler. Same link/user binding
		// check as the ask-card path (the payload's LinkID is MAC-bound, so a foreign-key click
		// never reaches here); the handler re-authorizes before every RPC.
		b.mu.Lock()
		h := b.alertActions
		b.mu.Unlock()
		if h == nil || payload.LinkID != li.LinkID || ev.PlatformUserID != li.PlatformUserID {
			b.recordCardRejection(ctx, tenantFromCtx(ctx), li.LinkID, "", "unknown_card")
			return nil
		}
		return h.HandleAlertButton(ctx, li, ev, payload)
	}
	if payload.Action != ButtonActionAsk || strings.TrimSpace(payload.AskID) == "" {
		b.recordCardRejection(ctx, tenantFromCtx(ctx), li.LinkID, payload.AskID, "unknown_card")
		return nil
	}
	if payload.LinkID != li.LinkID {
		b.recordCardRejection(ctx, tenantFromCtx(ctx), li.LinkID, payload.AskID, "unknown_card")
		return nil
	}
	if payload.LinkID != "" && ev.PlatformUserID != li.PlatformUserID {
		b.recordCardRejection(ctx, tenantFromCtx(ctx), li.LinkID, payload.AskID, "wrong_user")
		return nil
	}
	tenantID := tenantFromCtx(ctx)
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil
	}
	card, gerr := db.GetMessagingCardByAsk(ctx, ttx.Tx, tenantID, li.LinkID, payload.AskID)
	_ = ttx.Rollback(ctx)
	if gerr != nil || (payload.ConvID != "" && card.ConversationID != payload.ConvID) {
		b.recordCardRejection(ctx, tenantID, li.LinkID, payload.AskID, "unknown_card")
		return nil
	}
	// The same entitlement check an RPC from this user would go through.
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceReplyPermissionAskProcedure); err != nil {
		b.recordCardRejection(ctx, tenantID, li.LinkID, payload.AskID, "unknown_card")
		return nil
	}
	// Claim open → answering BEFORE the engine call: a double-click's second call loses the
	// claim and never re-calls the engine.
	ttx, err = b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil
	}
	claimed, err := db.TransitionMessagingCard(ctx, ttx.Tx, tenantID, card.ID, []string{"open"}, "answering", "")
	if err != nil {
		_ = ttx.Rollback(ctx)
		return nil
	}
	if !claimed {
		_ = ttx.Rollback(ctx)
		b.recordCardRejection(ctx, tenantID, li.LinkID, payload.AskID, "not_open")
		return nil
	}
	if err := ttx.Commit(ctx); err != nil {
		_ = ttx.Rollback(ctx)
		return nil
	}
	t := b.target(tenantID, db.MessagingLinkRow{ID: li.LinkID, ConnectionID: li.ConnectionID, PlatformDMRef: li.ChatRef}, ev.ChatRef, "")
	req := &apiv1.ReplyPermissionAskRequest{ConversationId: card.ConversationID, AskId: card.AskID}
	switch {
	case card.Kind == "question" && payload.Option > 0:
		if payload.Option-1 < len(card.Options) {
			req.Answer = card.Options[payload.Option-1]
		}
	case card.Kind == "question":
		// A question button must carry an option index; anything else is not a valid answer.
		b.revertClaim(ctx, tenantID, card.ID)
		return nil
	default:
		req.Choice = apiv1.PermissionChoice(payload.Choice)
	}
	if strings.HasPrefix(card.AskID, "selftest-") {
		// Synthetic self-test card (plan §5d): settle WITHOUT an engine call — no real ask exists
		// behind it, and the engine would only report it unknown, reverting the claim.
		line := outcomeLine(req.Choice, req.Answer, whoClicked(ev))
		b.settleCardEdit(ctx, t, card, "settled", line)
		b.recordCardAnswered(ctx, tenantID, card, line)
		return nil
	}
	resp, rerr := b.opts.Engine.ReplyPermissionAsk(ctx, connect.NewRequest(req))
	b.settleAfterReply(ctx, t, card, whoClicked(ev), req.Choice, req.Answer, resp, rerr)
	return nil
}

// revertClaim puts a claimed card back to open after an engine error, so the operator can retry.
func (b *Bridge) revertClaim(ctx context.Context, tenantID, cardID string) {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return
	}
	defer ttx.Rollback(ctx)
	if _, err := db.TransitionMessagingCard(ctx, ttx.Tx, tenantID, cardID, []string{"answering"}, "open", ""); err != nil {
		b.log.Warn("messaging bridge: card claim revert failed", "card", cardID, "error", err)
		return
	}
	_ = ttx.Commit(ctx)
}

// answerByText answers an OPEN card with free text instead of starting a turn: a threaded reply
// on the card's own platform message, or the next DM message while a question card is open. A
// bare number on an overflow card maps to that option/choice. Returns whether the text was
// consumed as an answer.
func (b *Bridge) answerByText(ctx context.Context, li LinkInfo, ev channels.InboundEvent, link db.MessagingLinkRow, convID, threadRef string) bool {
	tenantID := tenantFromCtx(ctx)
	text := strings.TrimSpace(ev.Text)
	if text == "" {
		return false
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return false
	}
	var card db.MessagingCardRow
	// (a) A threaded reply on a card's own message answers THAT card.
	if threadRef != "" {
		if c, ferr := db.FindOpenMessagingCardByPlatformMsg(ctx, ttx.Tx, tenantID, li.LinkID, threadRef); ferr == nil {
			card = c
		}
	}
	// (b) Otherwise an OPEN question card in the active conversation (newest wins). A permission
	// card is answered by text only via the overflow-number rule.
	if card.ID == "" {
		if c, ferr := db.FindOpenMessagingQuestionCard(ctx, ttx.Tx, tenantID, li.LinkID, convID); ferr == nil {
			card = c
		}
	}
	_ = ttx.Rollback(ctx)
	if card.ID == "" {
		return false
	}
	// Overflow-number rule: "N" (1..len) on an overflow card answers with option/choice N.
	if card.Overflow {
		if n, nerr := strconv.Atoi(text); nerr == nil {
			if card.Kind == "question" && n >= 1 && n <= len(card.Options) {
				return b.answerCard(ctx, li, ev, card, apiv1.PermissionChoice_PERMISSION_CHOICE_UNSPECIFIED, card.Options[n-1])
			}
			if card.Kind == "permission" && n >= 1 && n <= 3 {
				choice := []apiv1.PermissionChoice{
					apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_ONCE,
					apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_SESSION,
					apiv1.PermissionChoice_PERMISSION_CHOICE_DENY,
				}[n-1]
				return b.answerCard(ctx, li, ev, card, choice, "")
			}
		}
	}
	if card.Kind != "question" {
		return false // a non-overflow permission card is answered by buttons only
	}
	return b.answerCard(ctx, li, ev, card, apiv1.PermissionChoice_PERMISSION_CHOICE_UNSPECIFIED, text)
}

// answerCard claims the card, calls ReplyPermissionAsk with the text (or choice) and settles it.
func (b *Bridge) answerCard(ctx context.Context, li LinkInfo, ev channels.InboundEvent, card db.MessagingCardRow, choice apiv1.PermissionChoice, answer string) bool {
	tenantID := tenantFromCtx(ctx)
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceReplyPermissionAskProcedure); err != nil {
		b.recordCardRejection(ctx, tenantID, card.LinkID, card.AskID, "not_open")
		return false
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return false
	}
	claimed, err := db.TransitionMessagingCard(ctx, ttx.Tx, tenantID, card.ID, []string{"open"}, "answering", "")
	if err != nil || !claimed {
		_ = ttx.Rollback(ctx)
		return false
	}
	if err := ttx.Commit(ctx); err != nil {
		_ = ttx.Rollback(ctx)
		return false
	}
	t := b.target(tenantID, db.MessagingLinkRow{ID: li.LinkID, ConnectionID: li.ConnectionID, PlatformDMRef: li.ChatRef}, ev.ChatRef, "")
	resp, rerr := b.opts.Engine.ReplyPermissionAsk(ctx, connect.NewRequest(&apiv1.ReplyPermissionAskRequest{
		ConversationId: card.ConversationID, AskId: card.AskID, Choice: choice, Answer: answer,
	}))
	b.settleAfterReply(ctx, t, card, whoClicked(ev), choice, answer, resp, rerr)
	return true
}

// settleAfterReply applies the engine's answer to the card: error → revert the claim; Expired →
// the expired settled text; Applied → the outcome line, settled, audited; an AssistantMessageId
// (promoted continuation) attaches the placeholder so the poller delivers the new turn's final.
func (b *Bridge) settleAfterReply(ctx context.Context, t deliveryTarget, card db.MessagingCardRow, who string, choice apiv1.PermissionChoice, answer string, resp *connect.Response[apiv1.ReplyPermissionAskResponse], err error) {
	tenantID := t.TenantID
	if err != nil {
		// The engine call failed: put the card back so the operator can retry.
		b.revertClaim(ctx, tenantID, card.ID)
		b.log.Warn("messaging bridge: card reply failed", "ask", card.AskID, "error", err)
		return
	}
	if resp.Msg.GetExpired() {
		b.settleCardEdit(ctx, t, card, "expired", SettledExpired)
		return
	}
	if !resp.Msg.GetApplied() {
		// Not applied and not expired: the ask was already answered elsewhere. Revert; the
		// resolution event (or the console) will settle it.
		b.revertClaim(ctx, tenantID, card.ID)
		return
	}
	line := outcomeLine(choice, answer, who)
	if !b.settleCardEdit(ctx, t, card, "settled", line) {
		return
	}
	b.recordCardAnswered(ctx, tenantID, card, line)
	if resp.Msg.GetAssistantMessageId() != "" {
		b.attachPromotedTurn(ctx, t, card.ConversationID)
	}
}

// settleCardEdit transitions the card to its terminal state and queues the edit that shows the
// outcome and drops the buttons. Returns false when the card was not in `answering` (someone
// else settled it first).
func (b *Bridge) settleCardEdit(ctx context.Context, t deliveryTarget, card db.MessagingCardRow, to, outcome string) bool {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, t.TenantID)
	if err != nil {
		return false
	}
	defer ttx.Rollback(ctx)
	moved, err := db.TransitionMessagingCard(ctx, ttx.Tx, t.TenantID, card.ID, []string{"answering"}, to, outcome)
	if err != nil || !moved {
		return false
	}
	if _, _, err = b.insertDeliveryTx(ctx, ttx, t, "edit", deliveryPayload{
		ConnectionID: t.ConnectionID, ChatRef: t.ChatRef, ThreadRef: t.ThreadRef,
		Text: card.Body + "\n\n" + outcome, TargetDeliveryID: card.DeliveryID,
	}, "", 0); err != nil {
		return false
	}
	if err := ttx.Commit(ctx); err != nil {
		return false
	}
	b.kick()
	return true
}

// settleFromResolved settles a carded ask from the stream's resolution event — answered in the
// console, granted by fullsend, or expired. Conditional on state='open', so a card the bridge
// itself claimed is never edited twice.
func (b *Bridge) settleFromResolved(ctx context.Context, t deliveryTarget, convID string, r *apiv1.PermissionAskResolved) {
	if r == nil || strings.TrimSpace(r.GetAskId()) == "" {
		return
	}
	tenantID := t.TenantID
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return
	}
	card, gerr := db.GetMessagingCardByAsk(ctx, ttx.Tx, tenantID, t.LinkID, r.GetAskId())
	_ = ttx.Rollback(ctx)
	if gerr != nil {
		return // never carded: nothing to settle
	}
	const console = "the console"
	var outcome string
	switch r.GetOutcome() {
	case "allow_once":
		outcome = fmt.Sprintf(SettledAllowOnceFmt, console)
	case "allow_session":
		outcome = fmt.Sprintf(SettledAllowSessionFmt, console)
	case "deny":
		outcome = fmt.Sprintf(SettledDenyFmt, console)
	case "answered":
		outcome = fmt.Sprintf(SettledAnsweredFmt, r.GetAnswer())
	case "expired":
		outcome = SettledExpired
	default:
		return
	}
	ttx, err = b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return
	}
	defer ttx.Rollback(ctx)
	moved, err := db.TransitionMessagingCard(ctx, ttx.Tx, tenantID, card.ID, []string{"open"}, "settled", outcome)
	if err != nil || !moved {
		return // already claimed/answered by the bridge
	}
	if _, _, err := b.insertDeliveryTx(ctx, ttx, t, "edit", deliveryPayload{
		ConnectionID: t.ConnectionID, ChatRef: t.ChatRef, ThreadRef: t.ThreadRef,
		Text: card.Body + "\n\n" + outcome, TargetDeliveryID: card.DeliveryID,
	}, "", 0); err != nil {
		return
	}
	if err := ttx.Commit(ctx); err != nil {
		return
	}
	b.kick()
}

// attachPromotedTurn gives the new turn (started by answering a promoted ask) a placeholder so
// the poller delivers its final as an edit in the DM. No live text edits: ReplyPermissionAsk
// returns no event channel for that turn.
func (b *Bridge) attachPromotedTurn(ctx context.Context, t deliveryTarget, convID string) {
	c, ok := b.opts.Outbound(t.ConnectionID)
	if !ok || !c.Limits().CanEdit {
		return
	}
	if phID, err := b.enqueueReply(ctx, t, NoticeThinking, true); err == nil && phID != "" {
		b.setPlaceholder(convID, phID)
	}
}

// recordCardAnswered audits messaging.card.answered (actor = the linked identity).
func (b *Bridge) recordCardAnswered(ctx context.Context, tenantID string, card db.MessagingCardRow, outcome string) {
	if _, ok := auth.FromContext(ctx); !ok {
		return
	}
	after, _ := json.Marshal(map[string]any{
		"ask_id": card.AskID, "link_id": card.LinkID, "outcome": outcome,
	})
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return
	}
	defer ttx.Rollback(ctx)
	if err := audit.Record(ctx, ttx.Tx, audit.Entry{
		TenantID:   tenantID,
		ActorType:  "user",
		AuthMethod: "messaging",
		Action:     "messaging.card.answered",
		TargetType: "conversation",
		TargetID:   card.ConversationID,
		After:      after,
	}); err != nil {
		b.log.Warn("messaging bridge: card answered audit failed", "ask", card.AskID, "error", err)
		return
	}
	_ = ttx.Commit(ctx)
}

// recordCardRejection audits messaging.card.rejected (system actor): a forged payload, a foreign
// clicker, an unknown card, or a card that was not open.
func (b *Bridge) recordCardRejection(ctx context.Context, tenantID, linkID, askID, reason string) {
	// A bridge without a pool (pure-routing unit tests) drops the audit rather than panics.
	if tenantID == "" || b.opts.Pool == nil {
		return
	}
	after, _ := json.Marshal(map[string]any{
		"ask_id": askID, "link_id": linkID, "reason": reason,
	})
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return
	}
	defer ttx.Rollback(ctx)
	if err := audit.Record(ctx, ttx.Tx, audit.Entry{
		TenantID:   tenantID,
		ActorType:  "system",
		AuthMethod: "system",
		Action:     "messaging.card.rejected",
		TargetType: "conversation",
		TargetID:   askID,
		After:      after,
	}); err != nil {
		b.log.Debug("messaging bridge: card rejected audit failed", "reason", reason, "error", err)
		return
	}
	_ = ttx.Commit(ctx)
}
