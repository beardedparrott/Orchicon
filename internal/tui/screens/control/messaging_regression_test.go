package control

// messaging_regression_test.go — regressions for the defects the PR review rejected this iteration's
// work over. Each test fails on the pre-fix code, so a repeat of any of them is caught by the gate
// rather than by a reviewer's reading of the diff.

import (
	"context"
	"strings"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// DEFECT 1: wizard step 5's "send test message" must RETURN the mutation cmd. It used to call
// runSelfTestMsg and discard the result, so RunSelfTest never ran and the ✓/✗ report never opened.
func TestMessagingStepFiveSendTestDispatchesSelfTest(t *testing.T) {
	m, rec, _ := newMessagingModel(t, msgStubs{conns: []*apiv1.MessagingConnection{slackConn()}})
	m.openTestDialog("conn1")
	if m.Open == nil || !strings.Contains(m.Open.Title, "5/5 Test") {
		title := "<none>"
		if m.Open != nil {
			title = m.Open.Title
		}
		t.Fatalf("step-5 dialog not open (title %q)", title)
	}
	cmd := chooseDialog(t, m, "send test message")
	if cmd == nil {
		t.Fatal("step 5's \"send test message\" dropped runSelfTestMsg's tea.Cmd — the self-test never runs")
	}
	runResult(t, m, cmd)
	if len(rec.selfTestReqs) != 1 || rec.selfTestReqs[0].GetConnectionId() != "conn1" ||
		rec.selfTestReqs[0].GetIncludeUserSteps() {
		t.Fatalf("RunSelfTest payload = %+v, want one basic call on conn1", rec.selfTestReqs)
	}
	if v := viewStrips(m); !strings.Contains(v, "Self-test passed") {
		t.Fatalf("the report dialog is missing in:\n%s", v)
	}
}

// DEFECT 2: a connection CREATED by the wizard must be cached in m.msgConns, or the pairing step's
// maybeEnableConnection (which looks the conn up there) silently enables nothing.
func TestMessagingNewConnectionIsEnabledAfterPairing(t *testing.T) {
	m, rec, _ := newMessagingModel(t, msgStubs{}) // no connections ⇒ the wizard creates one
	m.openTokensForm("")
	m.activeForm().FocusName("app_token")
	typeRunes(t, m, "xapp-app-token-1")
	m.activeForm().FocusName("bot_token")
	typeRunes(t, m, "xoxb-bot-token-1")
	runResult(t, m, submitForm(t, m))

	if len(rec.createReqs) != 1 {
		t.Fatalf("CreateConnection calls = %d, want 1", len(rec.createReqs))
	}
	if _, ok := m.msgConns["conn-new"]; !ok {
		t.Fatal("the connection returned by CreateConnection was not cached in m.msgConns")
	}

	// "next" on the tokens-saved panel starts pairing on the NEW conn.
	cmd := chooseDialog(t, m, "next")
	if cmd == nil {
		t.Fatal("the tokens-saved panel's \"next\" did not start pairing")
	}
	runResult(t, m, cmd)
	if len(rec.pairCalls) != 1 || rec.pairCalls[0] != "conn-new" {
		t.Fatalf("CreatePairingCode calls = %v, want [conn-new] — the wizard lost the new conn id", rec.pairCalls)
	}

	// The link lands; the linked branch enables the connection through the executor.
	m.rpcMsgPairingStatus = func(context.Context, string) (*apiv1.GetPairingStatusResponse, error) {
		return &apiv1.GetPairingStatusResponse{State: "linked", PlatformDisplayName: "ada", LinkId: "link-9"}, nil
	}
	tick := deliver(t, m, msgPairTickMsg{codeID: "code-1"})
	if tick == nil {
		t.Fatal("the pairing tick dispatched nothing")
	}
	follow := deliver(t, m, tick())
	runBatch(t, m, follow)

	var enabled *bool
	for _, r := range rec.updateReqs {
		if r.GetId() == "conn-new" && r.Enabled != nil {
			enabled = r.Enabled
		}
	}
	if enabled == nil {
		t.Fatalf("the freshly linked connection was never enabled: %+v", rec.updateReqs)
	}
	if !*enabled {
		t.Fatal("maybeEnableConnection must enable the connection it just linked")
	}
}

// DEFECT 3: setConnEnabledLocally rewrote the row Meta by slicing a fixed " · unknown" off the
// previous word, which corrupted every row whose status was not "unknown".
func TestMessagingEnableToggleKeepsRowMeta(t *testing.T) {
	m, _, _ := newMessagingModel(t, msgStubs{conns: []*apiv1.MessagingConnection{slackConn()}})
	landMessaging(t, m)
	m.setConnEnabledLocally("conn1", false)
	item, ok := m.ActiveItem()
	if !ok {
		t.Fatal("the connection row disappeared")
	}
	// slackConn has both token refs but no links, so the row carries the "setup incomplete" suffix.
	if want := "slack · disabled · 0 linked · setup incomplete"; item.Meta != want {
		t.Fatalf("Meta after disable = %q, want %q", item.Meta, want)
	}
	m.setConnEnabledLocally("conn1", true)
	item, _ = m.ActiveItem()
	if want := "slack · connected · 0 linked · setup incomplete"; item.Meta != want {
		t.Fatalf("Meta after enable = %q, want %q", item.Meta, want)
	}
}
