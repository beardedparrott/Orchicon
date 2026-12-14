// cards_test.go — the pure render half of the interactive cards (Messaging epic, task 5). The
// DB-backed click/settle flows live in cards_db_test.go.
package messaging

import (
	"strings"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/channels"
)

var testSigner = NewButtonSigner([]byte("test-button-key-0123456789abcdef"))

func TestRenderPermissionCardThreeButtons(t *testing.T) {
	ask := &apiv1.PermissionAsk{
		AskId: "perm_1", ConversationId: "conv_1", Tool: "write",
		Summary: "write /tmp/notes.md", Command: "touch /tmp/notes.md",
		DenyEntriesBelow: []string{"/tmp/secret"},
	}
	card, err := renderAskCard(testSigner, "lnk_1", ask, nil, 5)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if card.Kind != "permission" || card.Overflow {
		t.Fatalf("kind/overflow = %q/%v, want permission/false", card.Kind, card.Overflow)
	}
	if !strings.HasPrefix(card.Body, CardPermissionPrefix+"write /tmp/notes.md") {
		t.Fatalf("body = %q", card.Body)
	}
	if !strings.Contains(card.Body, "`touch /tmp/notes.md`") {
		t.Errorf("body must carry the command line: %q", card.Body)
	}
	if !strings.Contains(card.Body, "/tmp/secret") || !strings.Contains(card.Body, "Session grants cannot override") {
		t.Errorf("body must warn about deny entries below: %q", card.Body)
	}
	if len(card.Buttons) != 3 {
		t.Fatalf("buttons = %d, want 3", len(card.Buttons))
	}
	wantLabels := []string{BtnAllowOnce, BtnAllowSession, BtnDeny}
	wantChoices := []apiv1.PermissionChoice{
		apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_ONCE,
		apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_SESSION,
		apiv1.PermissionChoice_PERMISSION_CHOICE_DENY,
	}
	for i, b := range card.Buttons {
		if b.Label != wantLabels[i] {
			t.Errorf("button %d label = %q, want %q", i, b.Label, wantLabels[i])
		}
		p, err := testSigner.Verify(b.Payload)
		if err != nil {
			t.Fatalf("button %d payload: %v", i, err)
		}
		if p.Action != ButtonActionAsk || p.LinkID != "lnk_1" || p.AskID != "perm_1" || p.ConvID != "conv_1" {
			t.Errorf("button %d payload = %+v", i, p)
		}
		if apiv1.PermissionChoice(p.Choice) != wantChoices[i] {
			t.Errorf("button %d choice = %v, want %v", i, p.Choice, wantChoices[i])
		}
		if p.Option != 0 {
			t.Errorf("permission button %d carries option %d, want 0", i, p.Option)
		}
		if err := b.Validate(); err != nil {
			t.Errorf("button %d invalid: %v", i, err)
		}
	}
	if card.Buttons[0].Style != channels.ButtonPrimary || card.Buttons[2].Style != channels.ButtonDanger {
		t.Errorf("styles = %q/%q, want primary/danger", card.Buttons[0].Style, card.Buttons[2].Style)
	}
}

func TestRenderQuestionCardButtonsAndHint(t *testing.T) {
	ask := &apiv1.PermissionAsk{
		AskId: "ask_1", ConversationId: "conv_1",
		Question:   "Which colour do you prefer?",
		Options:    []string{"Red", "Green", "Blue"},
		AllowOther: true,
	}
	card, err := renderAskCard(testSigner, "lnk_1", ask, []string{"", "a warm one", ""}, 5)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if card.Kind != "question" {
		t.Fatalf("kind = %q, want question", card.Kind)
	}
	if !strings.Contains(card.Body, CardQuestionPrefix+"Which colour do you prefer?") {
		t.Errorf("body must carry the question: %q", card.Body)
	}
	if !strings.Contains(card.Body, AllowOtherHint) {
		t.Errorf("body must carry the allow_other hint: %q", card.Body)
	}
	// 3 buttons, one per option, carrying only the 1-based index.
	if len(card.Buttons) != 3 {
		t.Fatalf("buttons = %d, want 3", len(card.Buttons))
	}
	for i, b := range card.Buttons {
		if b.Label != ask.Options[i] {
			t.Errorf("button %d label = %q, want %q", i, b.Label, ask.Options[i])
		}
		p, err := testSigner.Verify(b.Payload)
		if err != nil {
			t.Fatalf("button %d payload: %v", i, err)
		}
		if p.Option != i+1 || p.Choice != 0 || p.AskID != "ask_1" {
			t.Errorf("button %d payload = %+v, want option %d choice 0", i, p, i+1)
		}
	}
}

func TestRenderQuestionOverflowNumberedList(t *testing.T) {
	opts := []string{"Alpha", "Beta", "Gamma", "Delta", "Epsilon"}
	ask := &apiv1.PermissionAsk{AskId: "ask_1", ConversationId: "conv_1",
		Question: "Pick one?", Options: opts}
	card, err := renderAskCard(testSigner, "lnk_1", ask, nil, 3)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !card.Overflow || len(card.Buttons) != 0 {
		t.Fatalf("overflow/buttons = %v/%d, want true/0", card.Overflow, len(card.Buttons))
	}
	for i, label := range opts {
		if !strings.Contains(card.Body, itoa(i+1)+". "+label) {
			t.Errorf("numbered list missing %q in %q", label, card.Body)
		}
	}
	if !strings.Contains(card.Body, ReplyWithNumberHint) {
		t.Errorf("overflow body must carry the reply-with-number hint: %q", card.Body)
	}
}

func TestRenderPermissionOverflowWhenTooFewButtons(t *testing.T) {
	ask := &apiv1.PermissionAsk{AskId: "perm_1", ConversationId: "conv_1", Summary: "edit x"}
	card, err := renderAskCard(testSigner, "lnk_1", ask, nil, 2)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !card.Overflow || len(card.Buttons) != 0 {
		t.Fatalf("overflow/buttons = %v/%d, want true/0", card.Overflow, len(card.Buttons))
	}
	for _, want := range []string{"1. " + BtnAllowOnce, "2. " + BtnAllowSession, "3. " + BtnDeny, ReplyWithNumberHint} {
		if !strings.Contains(card.Body, want) {
			t.Errorf("body missing %q: %q", want, card.Body)
		}
	}
	// Zero buttons (no live connector) degrades the same way.
	card, err = renderAskCard(testSigner, "lnk_1", ask, nil, 0)
	if err != nil || !card.Overflow || len(card.Buttons) != 0 {
		t.Fatalf("maxButtons=0: overflow=%v buttons=%d err=%v, want true/0/nil", card.Overflow, len(card.Buttons), err)
	}
}

func TestOutcomeLines(t *testing.T) {
	cases := []struct {
		choice apiv1.PermissionChoice
		answer string
		want   string
	}{
		{apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_ONCE, "", "✅ Allowed once by @u1"},
		{apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_SESSION, "", "✅ Allowed for this conversation by @u1"},
		{apiv1.PermissionChoice_PERMISSION_CHOICE_DENY, "", "❌ Denied by @u1"},
		{apiv1.PermissionChoice_PERMISSION_CHOICE_UNSPECIFIED, "my words", "Answered: my words"},
	}
	for _, c := range cases {
		if got := outcomeLine(c.choice, c.answer, "@u1"); got != c.want {
			t.Errorf("outcomeLine(%v, %q) = %q, want %q", c.choice, c.answer, got, c.want)
		}
	}
	if SettledExpired != "⌛ This question expired: the turn ended or was superseded" {
		t.Errorf("SettledExpired changed: %q", SettledExpired)
	}
}

func TestWhoClicked(t *testing.T) {
	if got := whoClicked(channels.InboundEvent{PlatformUserID: "U1"}); got != "@U1" {
		t.Errorf("whoClicked without a name = %q, want @U1", got)
	}
	if got := whoClicked(channels.InboundEvent{PlatformUserID: "U1", PlatformUserName: " Alice "}); got != "Alice" {
		t.Errorf("whoClicked with a name = %q, want Alice", got)
	}
}
