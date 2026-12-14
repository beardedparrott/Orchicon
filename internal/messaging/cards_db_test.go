// cards_db_test.go — DB-backed interactive-card tests (Messaging epic, task 5): AC2 (question
// card: option button + free-text answer), AC4 (forged / foreign clicks rejected with zero engine
// calls), AC5 (expired settle text), AC6 (same ask on stream + persisted row posts once), AC3
// (promoted answer delivers the new turn's final). Skipped unless ORCHICON_TEST_DSN is set.
package messaging

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
)

// cardLimits is the fixture the plan pins: room for 3+ buttons and a 4000-rune body.
var cardLimits = channels.Limits{MaxTextLen: 4000, CanEdit: true, MaxButtonsPerMsg: 5}

func permissionAsk(askID, summary string) *apiv1.PermissionAsk {
	return &apiv1.PermissionAsk{AskId: askID, Tool: "write", Summary: summary, Command: "touch " + summary}
}

func questionAsk(askID string, options ...string) *apiv1.PermissionAsk {
	return &apiv1.PermissionAsk{AskId: askID, Question: "Which one?", Options: options, AllowOther: true}
}

// cardButton finds the sent card message carrying exactly the given ask card's buttons.
func cardButton(be *bridgeEnv, label string) (channels.Button, bool) {
	for _, m := range be.fake.Sent() {
		for _, b := range m.Buttons {
			if b.Label == label {
				return b, true
			}
		}
	}
	return channels.Button{}, false
}

func clicksOf(be *bridgeEnv) (n int) {
	for _, e := range be.fake.Sent() {
		if len(e.Buttons) > 0 {
			n++
		}
	}
	return n
}

func click(be *bridgeEnv, user string, payload []byte) {
	if err := be.bridge.Deliver(be.actingAs(), channels.InboundEvent{
		Kind: channels.EventButton, ConnectionID: be.connID,
		PlatformUserID: user, ChatRef: "D1", ChatKind: channels.ChatDM,
		MessageID:     "click-" + fmt.Sprintf("%p", payload) + fmt.Sprint(time.Now().UnixNano()),
		ButtonPayload: payload,
	}); err != nil {
		panic(err)
	}
}

func cardRow(be *bridgeEnv, askID string) db.MessagingCardRow {
	t := context.Background()
	ttx, err := be.env.pool.BeginTenantTx(t, be.env.tenantID)
	if err != nil {
		panic(err)
	}
	defer ttx.Rollback(t)
	row, err := db.GetMessagingCardByAsk(t, ttx.Tx, be.env.tenantID, be.linkID, askID)
	if err != nil {
		panic(err)
	}
	return row
}

func cardRowCount(be *bridgeEnv, askID string) int {
	t := context.Background()
	ttx, err := be.env.pool.BeginTenantTx(t, be.env.tenantID)
	if err != nil {
		panic(err)
	}
	defer ttx.Rollback(t)
	q := `SELECT count(*) FROM messaging_cards WHERE tenant_id = $1 AND link_id = $2 AND ask_id = $3`
	var n int
	if err := ttx.QueryRow(t, q, be.env.tenantID, be.linkID, askID).Scan(&n); err != nil {
		panic(err)
	}
	return n
}

// lastCardReply returns the engine's most recent ReplyPermissionAsk request.
func lastCardReply(e *scriptEngine) *apiv1.ReplyPermissionAskRequest {
	e.muReply.Lock()
	defer e.muReply.Unlock()
	if len(e.replies) == 0 {
		return nil
	}
	return e.replies[len(e.replies)-1]
}

// settleEdit finds the edit that settled a card: text carrying the outcome line, no buttons.
func settleEdit(be *bridgeEnv, outcome string) (string, bool) {
	for _, ed := range be.fake.Edits() {
		if strings.Contains(ed.Msg.Text, outcome) && len(ed.Msg.Buttons) == 0 {
			return ed.Msg.Text, true
		}
	}
	return "", false
}

// sentOrEdited reports whether a message with exactly this text was Sent or Edits'd. The final
// reply lands as an edit of the turn's placeholder whenever the platform can edit.
func sentOrEdited(be *bridgeEnv, text string) bool {
	for _, m := range be.fake.Sent() {
		if m.Text == text {
			return true
		}
	}
	for _, ed := range be.fake.Edits() {
		if ed.Msg.Text == text {
			return true
		}
	}
	return false
}

// TestCardQuestionButtonAndFreeText is AC2: a question card with 3 options + allow_other renders
// 3 buttons + the hint; clicking option 2 sends that label as the answer; a free-text reply
// sends the text; both settle the card and neither starts a second turn.
func TestCardQuestionButtonAndFreeText(t *testing.T) {
	t.Run("option button", func(t *testing.T) {
		be := newBridgeEnv(t, cardLimits)
		hold := make(chan struct{})
		t.Cleanup(func() { close(hold) })
		be.engine.mu.Lock()
		be.engine.askEvents = []*apiv1.ChatStreamResponse{{Event: &apiv1.ChatStreamResponse_PermissionAsk{
			PermissionAsk: questionAsk("ask_q1", "Red", "Green", "Blue"),
		}}}
		be.engine.holdOpen = hold
		be.engine.mu.Unlock()

		be.deliver("m-q1", "hi")

		waitFor(t, "question card with 3 buttons", 15*time.Second, func() bool { return clicksOf(be) == 1 })
		// The card body carries the question + the allow_other hint.
		var cardMsg channels.OutMsg
		for _, m := range be.fake.Sent() {
			if len(m.Buttons) == 3 {
				cardMsg = m
			}
		}
		if len(cardMsg.Buttons) != 3 {
			t.Fatalf("card buttons = %+v, want 3", cardMsg.Buttons)
		}
		if !strings.Contains(cardMsg.Text, "Which one?") || !strings.Contains(cardMsg.Text, AllowOtherHint) {
			t.Errorf("card body missing question or allow_other hint: %q", cardMsg.Text)
		}
		labels := map[string]bool{}
		for _, b := range cardMsg.Buttons {
			labels[b.Label] = true
		}
		for _, want := range []string{"Red", "Green", "Blue"} {
			if !labels[want] {
				t.Errorf("card is missing the %q button", want)
			}
		}
		waitFor(t, "card row", 5*time.Second, func() bool { return cardRowCount(be, "ask_q1") == 1 })

		// Click option 2 ("Green"): the engine must receive exactly one reply carrying the label.
		btn, ok := cardButton(be, "Green")
		if !ok {
			t.Fatal("no Green button on the card")
		}
		click(be, "U1", btn.Payload)
		waitFor(t, "the engine reply", 15*time.Second, func() bool { return be.engine.replyCount() == 1 })
		req := lastCardReply(be.engine)
		if req == nil || req.Answer != "Green" {
			t.Fatalf("reply request = %+v, want Answer=Green", req)
		}
		if req.Choice != apiv1.PermissionChoice_PERMISSION_CHOICE_UNSPECIFIED {
			t.Errorf("question button carried choice %v, want UNSPECIFIED", req.Choice)
		}
		if req.ConversationId == "" || req.AskId != "ask_q1" {
			t.Errorf("reply request ids = %q/%q", req.ConversationId, req.AskId)
		}
		// The card settled: an edit shows "Answered: Green" with no buttons; no second turn.
		waitFor(t, "settled card edit", 15*time.Second, func() bool {
			_, ok := settleEdit(be, fmt.Sprintf(SettledAnsweredFmt, "Green"))
			return ok
		})
		starts := be.engine.startCount()
		if starts != 1 {
			t.Errorf("turn starts = %d, want 1 (the button answer must not start a turn)", starts)
		}
		row := cardRow(be, "ask_q1")
		if row.State != "settled" || row.Outcome != fmt.Sprintf(SettledAnsweredFmt, "Green") {
			t.Errorf("card row = state %q outcome %q", row.State, row.Outcome)
		}
	})

	t.Run("free text", func(t *testing.T) {
		be := newBridgeEnv(t, cardLimits)
		hold := make(chan struct{})
		t.Cleanup(func() { close(hold) })
		be.engine.mu.Lock()
		be.engine.askEvents = []*apiv1.ChatStreamResponse{{Event: &apiv1.ChatStreamResponse_PermissionAsk{
			PermissionAsk: questionAsk("ask_q2", "Red", "Green", "Blue"),
		}}}
		be.engine.holdOpen = hold
		be.engine.mu.Unlock()

		be.deliver("m-q2", "hi")
		waitFor(t, "card row", 15*time.Second, func() bool { return cardRowCount(be, "ask_q2") == 1 })
		startsBefore := be.engine.startCount()

		// A plain DM message while the question card is open answers it.
		be.deliver("m-q2-answer", "my own words")
		waitFor(t, "the engine reply", 15*time.Second, func() bool { return be.engine.replyCount() == 1 })
		req := lastCardReply(be.engine)
		if req == nil || req.Answer != "my own words" {
			t.Fatalf("reply request = %+v, want Answer=my own words", req)
		}
		if req.Choice != apiv1.PermissionChoice_PERMISSION_CHOICE_UNSPECIFIED {
			t.Errorf("free-text answer carried choice %v, want UNSPECIFIED", req.Choice)
		}
		waitFor(t, "settled card edit", 15*time.Second, func() bool {
			_, ok := settleEdit(be, fmt.Sprintf(SettledAnsweredFmt, "my own words"))
			return ok
		})
		if be.engine.startCount() != startsBefore {
			t.Errorf("turn starts changed to %d, want %d (the free text must not start a turn)",
				be.engine.startCount(), startsBefore)
		}
		row := cardRow(be, "ask_q2")
		if row.State != "settled" {
			t.Errorf("card state = %q, want settled", row.State)
		}
	})
}

// TestCardRejectsForgedOrForeignClick is AC4: a bad signature, a click from a different platform
// user, and a payload signed for another link are all rejected WITHOUT any engine call.
func TestCardRejectsForgedOrForeignClick(t *testing.T) {
	be := newBridgeEnv(t, cardLimits)
	be.engine.mu.Lock()
	be.engine.deltas = 0 // no live text → no live edits to confuse the edit assertions
	be.engine.askEvents = []*apiv1.ChatStreamResponse{{Event: &apiv1.ChatStreamResponse_PermissionAsk{
		PermissionAsk: permissionAsk("perm_x1", "/tmp/x1"),
	}}}
	be.engine.holdOpen = make(chan struct{})
	t.Cleanup(func() { close(be.engine.holdOpen) })
	be.engine.mu.Unlock()

	be.deliver("m-x1", "hi")
	waitFor(t, "permission card", 15*time.Second, func() bool { return clicksOf(be) == 1 })
	waitFor(t, "card row", 5*time.Second, func() bool { return cardRowCount(be, "perm_x1") == 1 })
	btn, ok := cardButton(be, BtnAllowOnce)
	if !ok {
		t.Fatal("no Allow once button on the card")
	}

	// (a) A payload with one byte flipped.
	forged := append([]byte(nil), btn.Payload...)
	for i := range forged {
		if forged[i] == '.' && i+1 < len(forged) {
			forged[i+1] ^= 0x01
			break
		}
	}
	click(be, "U1", forged)

	// (b) A valid payload delivered as a DIFFERENT platform user.
	click(be, "U2", btn.Payload)

	// (c) A valid payload signed for another link id.
	foreign := NewButtonSigner([]byte("a-entirely-different-key-0123456789"))
	foreignPayload, err := foreign.Sign(ButtonPayload{
		Action: ButtonActionAsk, LinkID: "lnk_someone_else", ConvID: "conv-ignored",
		AskID: "perm_x1", Choice: int32(apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_SESSION),
	})
	if err != nil {
		t.Fatal(err)
	}
	click(be, "U1", foreignPayload)

	// Give any (wrongly) accepted click a chance to reach the engine, then assert zero calls.
	time.Sleep(300 * time.Millisecond)
	if n := be.engine.replyCount(); n != 0 {
		t.Fatalf("engine ReplyPermissionAsk calls = %d, want 0", n)
	}
	if row := cardRow(be, "perm_x1"); row.State != "open" {
		t.Errorf("card state = %q, want open (no click may claim it)", row.State)
	}
	for _, ed := range be.fake.Edits() {
		if strings.Contains(ed.Msg.Text, "✅") || strings.Contains(ed.Msg.Text, "❌") {
			t.Errorf("a rejected click produced a settle edit: %q", ed.Msg.Text)
		}
	}
}

// TestCardExpiredSettlesWithExpiredText is AC5: an Expired reply settles the card with the
// expired text and no buttons.
func TestCardExpiredSettlesWithExpiredText(t *testing.T) {
	be := newBridgeEnv(t, cardLimits)
	be.engine.mu.Lock()
	be.engine.replyResp = &apiv1.ReplyPermissionAskResponse{Applied: false, Expired: true}
	be.engine.askEvents = []*apiv1.ChatStreamResponse{{Event: &apiv1.ChatStreamResponse_PermissionAsk{
		PermissionAsk: permissionAsk("perm_x2", "/tmp/x2"),
	}}}
	be.engine.holdOpen = make(chan struct{})
	t.Cleanup(func() { close(be.engine.holdOpen) })
	be.engine.mu.Unlock()

	be.deliver("m-x2", "hi")
	waitFor(t, "permission card", 15*time.Second, func() bool { return clicksOf(be) == 1 })
	btn, ok := cardButton(be, BtnDeny)
	if !ok {
		t.Fatal("no Deny button on the card")
	}
	click(be, "U1", btn.Payload)

	waitFor(t, "expired settle edit", 15*time.Second, func() bool {
		_, ok := settleEdit(be, SettledExpired)
		return ok
	})
	if n := be.engine.replyCount(); n != 1 {
		t.Fatalf("engine calls = %d, want 1", n)
	}
	row := cardRow(be, "perm_x2")
	if row.State != "expired" || row.Outcome != SettledExpired {
		t.Errorf("card row = state %q outcome %q, want expired/%q", row.State, row.Outcome, SettledExpired)
	}
}

// TestCardSameAskOnStreamAndPersistedPostsOnce is AC6: the same ask id seen on the turn stream,
// the pending-ask sweep AND the persisted row produces exactly ONE card.
func TestCardSameAskOnStreamAndPersistedPostsOnce(t *testing.T) {
	be := newBridgeEnv(t, cardLimits)
	ask := questionAsk("ask_dup", "A", "B")
	be.engine.mu.Lock()
	be.engine.askEvents = []*apiv1.ChatStreamResponse{{Event: &apiv1.ChatStreamResponse_PermissionAsk{
		PermissionAsk: ask,
	}}}
	// The sweep AND the persisted row both report the same ask id.
	be.engine.pending = []*apiv1.PermissionAsk{ask}
	be.engine.persistedAsks = []*apiv1.PermissionAsk{ask}
	be.engine.mu.Unlock()

	be.deliver("m-dup", "hi")

	// The turn ends (final "the reply" delivered — as an edit of the placeholder, since the
	// fixture can edit), so every source has had its chance.
	waitFor(t, "final reply delivered", 15*time.Second, func() bool {
		return sentOrEdited(be, "the reply")
	})
	time.Sleep(500 * time.Millisecond) // let any extra source try to post
	if n := clicksOf(be); n != 1 {
		t.Errorf("sent messages carrying buttons = %d, want exactly 1", n)
	}
	if n := cardRowCount(be, "ask_dup"); n != 1 {
		t.Errorf("messaging_cards rows for ask_dup = %d, want exactly 1", n)
	}
}

// TestCardPromotedAnswerDeliversNewTurnFinal is AC3: after the turn ended, answering a promoted
// card starts a new turn (AssistantMessageId) and the new turn's final reply reaches the DM.
func TestCardPromotedAnswerDeliversNewTurnFinal(t *testing.T) {
	be := newBridgeEnv(t, cardLimits)
	ask := questionAsk("ask_promo", "Yes", "No")
	be.engine.mu.Lock()
	be.engine.replyResp = &apiv1.ReplyPermissionAskResponse{Applied: true, AssistantMessageId: "promote"}
	// The turn ends normally; the promoted question rides the persisted row.
	be.engine.persistedAsks = []*apiv1.PermissionAsk{ask}
	be.engine.mu.Unlock()

	be.deliver("m-promo", "hi")

	// The turn's final is delivered and the card posted from the persisted row.
	waitFor(t, "promoted card", 15*time.Second, func() bool { return cardRowCount(be, "ask_promo") == 1 })
	waitFor(t, "first final delivered", 15*time.Second, func() bool {
		return sentOrEdited(be, "the reply")
	})
	btn, ok := cardButton(be, "Yes")
	if !ok {
		t.Fatal("no Yes button on the promoted card")
	}
	click(be, "U1", btn.Payload)

	// The card settled and the NEW turn's final ("the follow-up reply") reached the DM —
	// as an edit of the placeholder attachPromotedTurn queued, or as a fresh send.
	waitFor(t, "settled promoted card", 15*time.Second, func() bool {
		_, ok := settleEdit(be, fmt.Sprintf(SettledAnsweredFmt, "Yes"))
		return ok
	})
	waitFor(t, "follow-up reply delivered", 15*time.Second, func() bool {
		return sentOrEdited(be, "the follow-up reply")
	})
	req := lastCardReply(be.engine)
	if req == nil || req.Answer != "Yes" || req.AskId != "ask_promo" {
		t.Fatalf("reply request = %+v, want Answer=Yes AskId=ask_promo", req)
	}
}
