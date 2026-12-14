// channel_bridge_cards_db_test.go — the end-to-end interactive-card test through the REAL Ask
// turn engine (Messaging epic, task 5): AC1 — a turn raises a permission ask, the DM shows a
// 3-button card, clicking "Allow for this conversation" calls ReplyPermissionAsk with
// ALLOW_SESSION (s.grants then holds the ask's key), and the card settles by an edit with no
// buttons. Skipped unless ORCHICON_TEST_DSN is set.
package askorchicon

import (
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/messaging"
)

func TestBridgePermissionCardAllowSessionGrants(t *testing.T) {
	t.Setenv("ORCHICON_ASK_TIMEOUT", "10s")
	f := newBridgeFixture(t)

	f.deliver(t, "m1", "write the file")
	waitForSend(t, f.client, 1)

	// The turn's session raises the permission ask (the fixture's turn runs on "ses_1").
	for _, evt := range mcpAskBusEventsFor("ses_1") {
		f.client.sub.feed(evt)
	}
	convID := f.threadFor(t, "").ConversationID
	waitForAsk(t, f.svc, convID, "perm_1")

	// The DM shows the permission card with exactly three buttons.
	var card []channels.Button
	deadline := time.After(15 * time.Second)
	for card == nil {
		for _, m := range f.fake.Sent() {
			if len(m.Buttons) == 3 {
				card = m.Buttons
			}
		}
		if card != nil {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("no 3-button permission card reached the DM; sends=%q", f.sentTexts())
		case <-time.After(10 * time.Millisecond):
		}
	}
	labels := map[string]bool{}
	for _, b := range card {
		labels[b.Label] = true
	}
	for _, want := range []string{messaging.BtnAllowOnce, messaging.BtnAllowSession, messaging.BtnDeny} {
		if !labels[want] {
			t.Errorf("card is missing the %q button (have %v)", want, labels)
		}
	}

	// Capture the grant key BEFORE the click (the pending ask is gone afterwards).
	ask, ok := f.svc.pending.get(convID, "perm_1")
	if !ok {
		t.Fatal("the pending ask vanished before the click")
	}
	key := ask.Key

	var payload []byte
	for _, b := range card {
		if b.Label == messaging.BtnAllowSession {
			payload = b.Payload
		}
	}
	if payload == nil {
		t.Fatal("no Allow for this conversation button on the card")
	}
	if err := f.bridge.Deliver(f.actingAs(), channels.InboundEvent{
		Kind: channels.EventButton, ConnectionID: f.connID,
		PlatformUserID: "U_BRIDGE", ChatRef: "D_BRIDGE", ChatKind: channels.ChatDM,
		MessageID: "click-perm-1", ButtonPayload: payload,
	}); err != nil {
		t.Fatalf("button click: %v", err)
	}

	// The click called ReplyPermissionAsk with ALLOW_SESSION: the grant store holds the key.
	if n := f.svc.grants.Len(convID); n != 1 {
		t.Fatalf("grants.Len = %d, want 1", n)
	}
	if !f.svc.grants.Has(convID, key) {
		t.Fatalf("grants do not hold the ask's key %q", key)
	}

	// End the turn; the card settles by an edit showing the outcome and carrying no buttons.
	f.client.sub.feed(busText("ses_1", "done"))
	f.client.sub.feed(busIdle("ses_1"))

	deadline = time.After(15 * time.Second)
	settled := false
	for !settled {
		for _, ed := range f.fake.Edits() {
			if len(ed.Msg.Buttons) == 0 &&
				strings.Contains(ed.Msg.Text, "✅ Allowed for this conversation by") {
				settled = true
			}
		}
		if settled {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("the card was never settled by an edit; sends=%q", f.sentTexts())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
