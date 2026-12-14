package control

// messaging_selftest_test.go — AC6: the self-test renders a ✓/✗ step list from a mocked
// RunSelfTest, including a failure detail.

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"google.golang.org/protobuf/types/known/durationpb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// fullSelfTestResponse is the GUI's full report shape: passes, a skipped step, a failure with detail.
func fullSelfTestResponse() *apiv1.RunSelfTestResponse {
	return &apiv1.RunSelfTestResponse{
		Ok: false,
		Steps: []*apiv1.SelfTestStep{
			{Step: "connect.list", Ok: true, Duration: durationpb.New(12 * time.Millisecond)},
			{Step: "credential.resolve", Ok: true, Duration: durationpb.New(3 * time.Millisecond)},
			{Step: "slack.auth_test", Ok: true},
			{Step: "dm.channel", Skipped: true, Detail: "no DM yet"},
			{Step: "message.post", Ok: false, Detail: "not_in_channel: bot is not a member of the channel"},
		},
	}
}

// AC6: the `m` action (send test message) runs the BASIC self-test through the executor and the
// report dialog renders the ✓/✗ list.
func TestMessagingBasicSelfTestRendersStepList(t *testing.T) {
	conn := slackConn()
	m, rec, _ := newMessagingModel(t, msgStubs{conns: []*apiv1.MessagingConnection{conn}})
	m.rpcMsgSelfTest = func(_ context.Context, r *apiv1.RunSelfTestRequest) (*apiv1.RunSelfTestResponse, error) {
		rec.selfTestReqs = append(rec.selfTestReqs, r)
		return fullSelfTestResponse(), nil
	}
	if !m.SelectSource(messagingSourceName) {
		t.Fatal("no messaging source")
	}
	// The actions are keyed on the SELECTED row: land the fetch so a connection is active.
	landMessaging(t, m)
	if _, ok := m.ActiveItem(); !ok {
		t.Fatal("no connection row selected after the fetch")
	}

	// The `m` action runs the basic self-test; drive it through the real key path, then run the
	// mutation cmd it returns and feed the Result back so the report dialog opens.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	if cmd == nil {
		t.Fatal("the m action dispatched nothing")
	}
	runBatch(t, m, cmd)
	if len(rec.selfTestReqs) != 1 || rec.selfTestReqs[0].GetConnectionId() != "conn1" ||
		rec.selfTestReqs[0].GetIncludeUserSteps() {
		t.Fatalf("RunSelfTest payload = %+v, want basic on conn1", rec.selfTestReqs)
	}
	v := viewStrips(m)
	for _, want := range []string{
		"✓ connect.list", "✓ credential.resolve", "✓ slack.auth_test",
		"– dm.channel (skipped)",
		// The failure detail is TRUNCATED at the viewport edge (the dialog body is a single
		// un-wrapped line), so assert the wrap-safe prefix.
		"✗ message.post — not_in_channel: bot is not a member",
		"Self-test failed",
	} {
		if !strings.Contains(v, want) {
			t.Fatalf("report missing %q in:\n%s", want, v)
		}
	}
	// The duration suffix renders.
	if !strings.Contains(v, "(12ms)") {
		t.Fatalf("step duration missing in:\n%s", v)
	}
}

// AC6: the FULL self-test runs after the masked test-user token, with IncludeUserSteps.
func TestMessagingFullSelfTestAfterUserToken(t *testing.T) {
	conn := slackConn()
	m, rec, _ := newMessagingModel(t, msgStubs{conns: []*apiv1.MessagingConnection{conn}})
	m.rpcMsgSelfTest = func(_ context.Context, r *apiv1.RunSelfTestRequest) (*apiv1.RunSelfTestResponse, error) {
		rec.selfTestReqs = append(rec.selfTestReqs, r)
		return fullSelfTestResponse(), nil
	}

	m.openTestTokenForm("conn1")
	m.activeForm().FocusName("test_user_token")
	typeRunes(t, m, "xoxp-user-token")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if cmd == nil {
		t.Fatal("submit dispatched nothing")
	}
	runBatch(t, m, cmd)

	// The token was stored as the connection's test-user credential, then the full self-test ran.
	var stored bool
	for _, r := range rec.updateReqs {
		if r.GetId() == "conn1" && r.GetCredentialValues()["test_user_token"] == "xoxp-user-token" {
			stored = true
		}
	}
	if !stored {
		t.Fatalf("the test-user token was not stored via UpdateConnection: %v", rec.updateReqs)
	}
	if len(rec.selfTestReqs) != 1 || rec.selfTestReqs[0].GetConnectionId() != "conn1" ||
		!rec.selfTestReqs[0].GetIncludeUserSteps() {
		t.Fatalf("RunSelfTest payload = %+v, want full on conn1", rec.selfTestReqs)
	}
	v := viewStrips(m)
	if !strings.Contains(v, "✗ message.post — not_in_channel") || !strings.Contains(v, "Self-test failed") {
		t.Fatalf("the failure detail is missing in:\n%s", v)
	}
	if strings.Contains(v, "xoxp-user-token") {
		t.Fatal("a frame leaks the test-user token")
	}
}

// A failing user-token prefix is rejected before any RPC (GUI SelfTestStep.tsx:44).
func TestMessagingFullSelfTestRejectsBadTokenPrefix(t *testing.T) {
	conn := slackConn()
	m, rec, _ := newMessagingModel(t, msgStubs{conns: []*apiv1.MessagingConnection{conn}})
	m.openTestTokenForm("conn1")
	m.activeForm().FocusName("test_user_token")
	typeRunes(t, m, "xoxb-not-a-user-token")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if cmd != nil {
		t.Fatal("a non-xoxp- token must not reach the executor")
	}
	if len(rec.updateReqs) != 0 || len(rec.selfTestReqs) != 0 {
		t.Fatal("RPCs ran despite the rejected token")
	}
	if got := m.activeForm().Errors["test_user_token"]; !strings.Contains(got, "user token") {
		t.Fatalf("field error = %q", got)
	}
}

// renderSelfTest renders a nil report as an explicit "(no report)" rather than an empty box.
func TestMessagingSelfTestNilReport(t *testing.T) {
	if got := renderSelfTest(nil); got != "(no report)" {
		t.Fatalf("renderSelfTest(nil) = %q", got)
	}
}
