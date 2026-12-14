// notifier_test.go — AC2: a fake work-item-succeeded event on the in-memory bus delivers ONE
// alert to the linked user's DM with Ask a follow-up + Open buttons, and pressing Ask a
// follow-up starts a conversation whose first user message mentions the work item id.
package notifier

import (
	"context"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/messaging"
)

// fakeWorkItems serves the one work item the follow-up button fetches.
type fakeWorkItems struct{ wi *apiv1.WorkItem }

func (f fakeWorkItems) GetWorkItem(_ context.Context, _ *connect.Request[apiv1.GetWorkItemRequest]) (*connect.Response[apiv1.GetWorkItemResponse], error) {
	return connect.NewResponse(&apiv1.GetWorkItemResponse{WorkItem: f.wi}), nil
}
func (f fakeWorkItems) ListWorkItems(context.Context, *connect.Request[apiv1.ListWorkItemsRequest]) (*connect.Response[apiv1.ListWorkItemsResponse], error) {
	return connect.NewResponse(&apiv1.ListWorkItemsResponse{}), nil
}
func (f fakeWorkItems) PromoteIdea(context.Context, *connect.Request[apiv1.PromoteIdeaRequest]) (*connect.Response[apiv1.PromoteIdeaResponse], error) {
	return connect.NewResponse(&apiv1.PromoteIdeaResponse{}), nil
}

func TestWorkItemSucceededDeliversAlertWithButtons(t *testing.T) {
	sub := newMemSub()
	sender := newFakeSender()
	store := newMemStore()
	turns := &fakeTurns{}
	clk := &fakeClock{t: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)}
	link := testLink("{}", "", "", "")
	store.addLink(link)

	n := New(Options{
		Sub: sub, Store: store, Sender: sender, Signer: testSigner,
		Enricher: fakeEnricher{fn: func(ev *Event) {
			ev.ProjectID = "p1"
			ev.WorkItemID = "wi_1"
			ev.Title = "Ship the widget"
			ev.Status = "completed"
			ev.Duration = 3 * time.Minute
		}},
		Authz:          newFakeAuthz(),
		ConsoleBaseURL: "https://console.example",
		Now:            clk.Now,
		FlushInterval:  time.Hour, // the test drives flushing itself
		Actions: ActionDeps{
			Turns:     turns,
			WorkItems: fakeWorkItems{wi: &apiv1.WorkItem{Id: "wi_1", Title: "Ship the widget", AcceptanceReview: "Done and green."}},
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = n.Run(ctx) }()

	sub.publish(t, "workflow", "workflow.run_completed", "evt_1", map[string]any{
		"event_type": "workflow.run_completed", "tenant_id": "tnt_1",
		"workflow_run_id": "run_1", "workflow_id": "wf_1", "run_status": "completed",
	})

	msgs := waitSent(t, sender, 1)
	time.Sleep(50 * time.Millisecond) // nothing else may arrive
	if got := len(sender.sent()); got != 1 {
		t.Fatalf("sent %d messages, want exactly 1", got)
	}
	m := msgs[0]
	if m.LinkID != link.ID {
		t.Errorf("message went to link %q, want %q", m.LinkID, link.ID)
	}
	if m.SourceID != "alert:evt_1" {
		t.Errorf("source = %q, want alert:evt_1", m.SourceID)
	}
	if !strings.Contains(m.Text, "Ship the widget") || !strings.Contains(m.Text, "/work-items/wi_1") {
		t.Errorf("text must carry the title and the deep link: %q", m.Text)
	}
	if len(m.Buttons) != 2 || m.Buttons[0].Label != "Ask a follow-up" || m.Buttons[1].Label != "Open" {
		t.Fatalf("buttons = %v, want [Ask a follow-up, Open]", m.Buttons)
	}

	// The first button's payload verifies and routes to a seeded conversation mentioning the id.
	payload, err := testSigner.Verify(m.Buttons[0].Payload)
	if err != nil {
		t.Fatalf("verify follow-up button: %v", err)
	}
	if payload.Action != messaging.ButtonActionAlert || payload.LinkID != link.ID || payload.Extra != "followup:wi_1" {
		t.Fatalf("payload = %+v", payload)
	}
	li := messaging.LinkInfo{LinkID: link.ID, ConnectionID: link.ConnectionID, PlatformUserID: link.PlatformUserID, ChatRef: link.PlatformDMRef}
	if err := n.HandleAlertButton(context.Background(), li, channels.InboundEvent{}, payload); err != nil {
		t.Fatalf("HandleAlertButton: %v", err)
	}
	seeds := turns.seedTexts()
	if len(seeds) != 1 || !strings.Contains(seeds[0], "wi_1") || !strings.Contains(seeds[0], "Ship the widget") {
		t.Fatalf("seeded texts = %v, want exactly one mentioning wi_1 and the title", seeds)
	}
}
