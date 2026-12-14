package control

// messaging_secret_test.go — AC3: token input is masked, and after save no rendered frame contains
// the token text.

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

const (
	secretAppToken = "xapp-SECRET-AAA"
	secretBotToken = "xoxb-SECRET-BBB"
)

// typeInto focuses a form field and types the value through the shell's rune path.
func typeMsgField(t *testing.T, m *Model, field, value string) {
	t.Helper()
	if !m.activeForm().FocusName(field) {
		t.Fatalf("no %q field", field)
	}
	typeRunes(t, m, value)
}

// assertNoToken fails when any of the frames still carries a token value.
func assertNoToken(t *testing.T, m *Model, where string) {
	t.Helper()
	v := viewStrips(m)
	for _, secret := range []string{secretAppToken, secretBotToken} {
		if strings.Contains(v, secret) {
			t.Fatalf("%s: a rendered frame contains the token text %q", where, secret)
		}
	}
}

func TestMessagingTokenMaskedAndNeverRendered(t *testing.T) {
	m, _, _ := newMessagingModel(t, msgStubs{})
	m.openTokensForm("")

	// Type both tokens; EVERY frame while editing must not contain them (KSecret renders a mask).
	typeMsgField(t, m, "app_token", secretAppToken)
	assertNoToken(t, m, "after typing the app token")
	typeMsgField(t, m, "bot_token", secretBotToken)
	assertNoToken(t, m, "after typing the bot token")

	// The mask itself IS rendered: the hidden marker shows the field holds something.
	if v := viewStrips(m); !strings.Contains(v, "(hidden)") {
		t.Fatalf("the secret field does not render its mask in:\n%s", v)
	}

	// Submit + drain: validate → create → the tokens-saved dialog.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if cmd == nil {
		t.Fatal("submit dispatched nothing")
	}
	runBatch(t, m, cmd)

	// EVERY frame after save (pane, detail, dialog) must not contain the token text, and the
	// saved panel must show the masked confirmation.
	assertNoToken(t, m, "after save")
	v := viewStrips(m)
	if !strings.Contains(v, "•••• saved") {
		t.Fatalf("the saved panel does not show the masked confirmation in:\n%s", v)
	}

	// The DETAIL pane must never carry a token value either — only the stored KEYS.
	if _, fields, _, err := m.messagingDetail(t.Context(), "conn-new"); err == nil {
		for _, f := range fields {
			if strings.Contains(f.Value, secretAppToken) || strings.Contains(f.Value, secretBotToken) {
				t.Fatalf("detail field %q leaks a token value: %q", f.Key, f.Value)
			}
		}
	}
}

// The same guarantee for the full self-test's test-user token.
func TestMessagingTestUserTokenNeverRendered(t *testing.T) {
	const secretUserToken = "xoxp-SECRET-USER"
	conn := slackConn()
	m, _, _ := newMessagingModel(t, msgStubs{conns: []*apiv1.MessagingConnection{conn}})
	m.openTestTokenForm("conn1")
	if !m.activeForm().FocusName("test_user_token") {
		t.Fatal("no test_user_token field")
	}
	typeRunes(t, m, secretUserToken)
	if v := viewStrips(m); strings.Contains(v, secretUserToken) || !strings.Contains(v, "(hidden)") {
		t.Fatalf("the test-user token frame must mask the value in:\n%s", v)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if cmd == nil {
		t.Fatal("submit dispatched nothing")
	}
	runBatch(t, m, cmd)
	if v := viewStrips(m); strings.Contains(v, secretUserToken) {
		t.Fatalf("a frame after the full self-test contains the token text in:\n%s", v)
	}
}
