// alerts_test.go — the ButtonActionAlert routing half of the proactive-alert seams (task 7/11).
// The DB-backed flows (EnqueueAlert durability, StartSeededConversation turns) need a pool and are
// exercised by the notifier package's unit tests on fakes plus the DSN-gated db tests; here the
// pure routing contract is pinned: a signed alert button with the matching link+user reaches the
// handler; a nil handler or a foreign clicker never does (and never panics).
package messaging

import (
	"context"
	"testing"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

type stubAlertHandler struct{ got ButtonPayload }

func (s *stubAlertHandler) HandleAlertButton(_ context.Context, _ LinkInfo, _ channels.InboundEvent, p ButtonPayload) error {
	s.got = p
	return nil
}

// testAlertCtx is a minimal acting context: tenant + link. No pool is attached, so a rejection
// path (recordCardRejection) returns early on the empty-tenant guard when the tenant is unset.
func testAlertCtx(t *testing.T, withLink bool) context.Context {
	t.Helper()
	ctx := tenant.WithID(context.Background(), "tnt_alerts")
	if withLink {
		ctx = WithLink(ctx, LinkInfo{LinkID: "lnk_1", ConnectionID: "conn_1", PlatformUserID: "U1", ChatRef: "DM1"})
	}
	return ctx
}

func TestHandleButtonRoutesAlert(t *testing.T) {
	// The bridge signs/verifies with ITS key: build it with the test signer's key so the payload
	// signed below verifies. (An ephemeral per-process key would reject every click.)
	b := NewBridge(BridgeOptions{ButtonKey: testSigner.key})
	stub := &stubAlertHandler{}
	b.SetAlertActions(stub)

	payload, err := testSigner.Sign(ButtonPayload{Action: ButtonActionAlert, LinkID: "lnk_1", Extra: "followup:wi_1"})
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	ev := channels.InboundEvent{
		Kind: channels.EventButton, ConnectionID: "conn_1",
		PlatformUserID: "U1", ChatRef: "DM1", ButtonPayload: payload,
	}
	if err := b.handleButton(testAlertCtx(t, true), LinkInfo{LinkID: "lnk_1", ConnectionID: "conn_1", PlatformUserID: "U1", ChatRef: "DM1"}, ev); err != nil {
		t.Fatalf("handleButton: %v", err)
	}
	if stub.got.Action != ButtonActionAlert || stub.got.Extra != "followup:wi_1" || stub.got.LinkID != "lnk_1" {
		t.Fatalf("handler got %+v, want the alert payload", stub.got)
	}

	// A foreign clicker (different platform user) must NOT reach the handler.
	stub.got = ButtonPayload{}
	ev2 := ev
	ev2.PlatformUserID = "U-OTHER"
	if err := b.handleButton(testAlertCtx(t, true), LinkInfo{LinkID: "lnk_1", ConnectionID: "conn_1", PlatformUserID: "U1", ChatRef: "DM1"}, ev2); err != nil {
		t.Fatalf("handleButton foreign: %v", err)
	}
	if stub.got.Action != "" {
		t.Fatal("foreign clicker reached the alert handler")
	}

	// A nil handler never panics: the click is a silent drop.
	b2 := NewBridge(BridgeOptions{})
	if err := b2.handleButton(testAlertCtx(t, true), LinkInfo{LinkID: "lnk_1", ConnectionID: "conn_1", PlatformUserID: "U1", ChatRef: "DM1"}, ev); err != nil {
		t.Fatalf("nil-handler handleButton: %v", err)
	}

	// A forged payload is rejected by the signature check before any action dispatch.
	ev3 := ev
	ev3.ButtonPayload = []byte("v1.Zm9yZ2Vk.aQ")
	if err := b.handleButton(testAlertCtx(t, true), LinkInfo{LinkID: "lnk_1", ConnectionID: "conn_1", PlatformUserID: "U1", ChatRef: "DM1"}, ev3); err != nil {
		t.Fatalf("forged handleButton: %v", err)
	}
}
