package control

// messaging_capture_test.go — AC8: the render capture of the Messaging pane with one connected
// Slack connection. The artifact is written into the package directory (committed) so the reviewer
// and QA see exactly what the operator sees.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"context"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
)

// TestMessagingPaneCapture renders the pane with one connected Slack connection and saves the
// frame as the run's evidence artifact.
func TestMessagingPaneCapture(t *testing.T) {
	link := &apiv1.MessagingLink{
		Id: "link-ada", ConnectionId: "conn1", PlatformUserId: "U123",
		PlatformDisplayName: "ada", DefaultMode: "brainstorm",
	}
	conn := &apiv1.MessagingConnection{
		Id: "conn1", Kind: "slack", DisplayName: "Slack — Acme", Enabled: true, Status: "connected",
		Credentials: []*apiv1.MessagingCredentialRef{
			{Key: "app_token", SecretId: "sec1"}, {Key: "bot_token", SecretId: "sec2"},
		},
		LastEventAt: timestamppb.New(time.Now().Add(-2 * time.Minute)),
	}
	m, _, _ := newMessagingModel(t, msgStubs{
		conns: []*apiv1.MessagingConnection{conn},
		links: map[string][]*apiv1.MessagingLink{"conn1": {link}},
		status: &apiv1.MessagingConnectionStatus{
			ConnectionId: "conn1", State: "connected", Live: true,
			LastEventAt: timestamppb.New(time.Now().Add(-2 * time.Minute)),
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

	out, err := os.Create(filepath.Join("messaging_pane_capture.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if _, err := out.WriteString(frame); err != nil {
		t.Fatal(err)
	}
	t.Logf("capture written: internal/tui/screens/control/messaging_pane_capture.txt")
}
