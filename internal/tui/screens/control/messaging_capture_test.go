package control

// messaging_capture_test.go — AC8: the render capture of the Messaging pane with one connected
// Slack connection. The artifact is committed (messaging_pane_capture.txt) so the reviewer and QA
// see exactly what the operator sees.
//
// The capture is compared, NEVER rewritten, on an ordinary `go test` run: a test that writes into a
// git-tracked file on every run dirties the worktree and makes the gate red for reasons that have
// nothing to do with the change under test. Refresh it deliberately with -update (the pattern the
// project's other goldens use — internal/tui/md/golden_test.go):
//
//	go test ./internal/tui/screens/control -update -run TestMessagingPaneCapture

import (
	"context"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
)

// captureUpdate regenerates messaging_pane_capture.txt. Off by default: see the file header.
var captureUpdate = flag.Bool("update", false, "regenerate internal/tui/screens/control/messaging_pane_capture.txt")

const capturePath = "messaging_pane_capture.txt"

// The capture must be byte-reproducible, so NOTHING in it is allowed to come from the wall clock or
// the host's zone: a fixed instant, rendered in UTC.
var captureEventAt = time.Date(2026, 9, 18, 14, 30, 0, 0, time.UTC)

// TestMessagingPaneCapture renders the pane with one connected Slack connection and asserts the
// frame equals the committed artifact.
func TestMessagingPaneCapture(t *testing.T) {
	// time.Local drives screenkit.FmtTime's local rendering, so pin it (and restore it): without
	// this the artifact differs per host and cannot be a golden.
	prevLocal := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = prevLocal })

	link := &apiv1.MessagingLink{
		Id: "link-ada", ConnectionId: "conn1", PlatformUserId: "U123",
		PlatformDisplayName: "ada", DefaultMode: "brainstorm",
	}
	conn := &apiv1.MessagingConnection{
		Id: "conn1", Kind: "slack", DisplayName: "Slack — Acme", Enabled: true, Status: "connected",
		Credentials: []*apiv1.MessagingCredentialRef{
			{Key: "app_token", SecretId: "sec1"}, {Key: "bot_token", SecretId: "sec2"},
		},
		LastEventAt: timestamppb.New(captureEventAt),
	}
	m, _, _ := newMessagingModel(t, msgStubs{
		conns: []*apiv1.MessagingConnection{conn},
		links: map[string][]*apiv1.MessagingLink{"conn1": {link}},
		status: &apiv1.MessagingConnectionStatus{
			ConnectionId: "conn1", State: "connected", Live: true,
			LastEventAt: timestamppb.New(captureEventAt),
		},
		fullsend: []*apiv1.MessagingFullsendGrant{
			{ConversationId: "D0ALS2C9M2G", LinkId: "link-ada", PlatformDisplayName: "ada"},
		},
	})
	// Land the fetch so the row + detail carry the live shapes, then render the connected pane.
	landMessaging(t, m)
	m.SetSize(140, 40)

	// Land the DETAIL (the pane's detail panel fetches on selection — drive it the way the shell
	// does so the captured frame carries the status fields, not the empty placeholder).
	ctx := context.Background()
	title, fields, _, err := m.messagingDetail(ctx, "conn1")
	if err != nil {
		t.Fatal(err)
	}
	m.SetDetail(func(context.Context, string, string) (string, []kit2.Field, string, error) {
		return title, fields, "", nil
	})
	m.SetDetailID("conn1")
	// Deliver the detail message through the base's own Update (the seam kit2 exports for tests),
	// then render — the pane now shows the status fields.
	m.Base.DeliverMsgForTest(m.Base.DetailFetchForTest())

	frame := m.View()
	if n := len(strings.Split(frame, "\n")); n != 40 {
		t.Fatalf("capture is %d lines, want the 40-line viewport", n)
	}
	stripped := viewStrips(m)
	for _, want := range []string{"Messaging", "Slack — Acme", "slack · connected · 1 linked"} {
		if !strings.Contains(stripped, want) {
			t.Fatalf("capture missing %q", want)
		}
	}
	if !strings.Contains(stripped, "last error") || !strings.Contains(stripped, "fullsend active") {
		t.Fatalf("the detail pane is missing its status fields in:\n%s", stripped)
	}

	if *captureUpdate {
		if err := os.WriteFile(capturePath, []byte(frame), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("capture regenerated: internal/tui/screens/control/%s", capturePath)
		return
	}
	want, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("capture artifact %s is missing — regenerate with `go test ./internal/tui/screens/control -update -run TestMessagingPaneCapture`: %v", capturePath, err)
	}
	if string(want) != frame {
		t.Errorf("the Messaging pane capture changed — review the rendering change, then refresh with:\n" +
			"  go test ./internal/tui/screens/control -update -run TestMessagingPaneCapture")
	}
}
