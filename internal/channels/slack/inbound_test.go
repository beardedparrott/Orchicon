package slack

import (
	"encoding/json"
	"testing"

	slackapi "github.com/slack-go/slack"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// TestInboundMapping is the plan §7 table test for the pure inbound mapping (D4/D5): IM text
// and thread replies map; channel/group/mpim, bot echoes and message_changed are dropped at the
// source; slash commands map only from DMs; block_actions buttons and selects become EventButton.
func TestInboundMapping(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		wantOK  bool
		check   func(t *testing.T, ev *channels.InboundEvent)
	}{
		{
			name: "im text",
			payload: `{"type":"message","channel_type":"im","channel":"D1","user":"U1",` +
				`"text":"hello","ts":"1700000000.000100"}`,
			wantOK: true,
			check: func(t *testing.T, ev *channels.InboundEvent) {
				if ev.Kind != channels.EventMessage || ev.Text != "hello" || ev.ChatKind != channels.ChatDM ||
					ev.MessageID != "1700000000.000100" || ev.ChatRef != "D1" || ev.PlatformUserID != "U1" {
					t.Errorf("event = %+v", ev)
				}
				if ev.ThreadRef != "" {
					t.Errorf("unexpected ThreadRef %q", ev.ThreadRef)
				}
			},
		},
		{
			name: "im thread reply",
			payload: `{"type":"message","channel_type":"im","channel":"D1","user":"U1",` +
				`"text":"reply","ts":"1700000002.000100","thread_ts":"1700000000.000100"}`,
			wantOK: true,
			check: func(t *testing.T, ev *channels.InboundEvent) {
				if ev.ThreadRef != "1700000000.000100" {
					t.Errorf("ThreadRef = %q, want the parent ts", ev.ThreadRef)
				}
			},
		},
		{
			name: "im file share",
			payload: `{"type":"message","channel_type":"im","channel":"D1","user":"U1",` +
				`"text":"","ts":"1700000003.000100","subtype":"file_share",` +
				`"message":{"type":"message","ts":"1700000003.000100","files":[{"id":"F1","name":"x.png","mimetype":"image/png","size":12}]}}`,
			wantOK: true,
			check: func(t *testing.T, ev *channels.InboundEvent) {
				if ev.Kind != channels.EventFile || len(ev.Files) != 1 ||
					ev.Files[0].ID != "F1" || ev.Files[0].Name != "x.png" || ev.Files[0].MIME != "image/png" || ev.Files[0].Size != 12 {
					t.Errorf("event = %+v", ev)
				}
			},
		},
		{name: "channel dropped", payload: `{"type":"message","channel_type":"channel","channel":"C1","user":"U1","text":"hi","ts":"1"}`, wantOK: false},
		{name: "group dropped", payload: `{"type":"message","channel_type":"group","channel":"G1","user":"U1","text":"hi","ts":"1"}`, wantOK: false},
		{name: "mpim dropped", payload: `{"type":"message","channel_type":"mpim","channel":"M1","user":"U1","text":"hi","ts":"1"}`, wantOK: false},
		{name: "bot echo dropped", payload: `{"type":"message","channel_type":"im","channel":"D1","bot_id":"B1","text":"hi","ts":"1"}`, wantOK: false},
		{name: "message_changed dropped", payload: `{"type":"message","channel_type":"im","channel":"D1","user":"U1","text":"hi","ts":"1","subtype":"message_changed"}`, wantOK: false},
		{name: "non-message event dropped", payload: `{"type":"reaction_added","user":"U1"}`, wantOK: false},
		{name: "garbage dropped", payload: `not json`, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Socket Mode delivers events_api envelopes whose payload is an event_callback:
			// {"type":"event_callback","event":{...inner...}}.
			ev, ok := eventsAPIToEvent(json.RawMessage(`{"type":"event_callback","event":` + tt.payload + `}`))
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v (ev=%+v)", ok, tt.wantOK, ev)
			}
			if ok && tt.check != nil {
				tt.check(t, ev)
			}
		})
	}
}

func TestSlashToEvent(t *testing.T) {
	sc := slackapi.SlashCommand{
		ChannelID: "D42", UserID: "U1", UserName: "alice",
		Command: "/status", Text: "now", TriggerID: "T1",
	}
	ev, ack, ok := slashToEvent(sc)
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if ev.Kind != channels.EventCommand || ev.Command != "status" || ev.ChatKind != channels.ChatDM ||
		ev.MessageID != "cmd:T1" || ev.Text != "/status now" {
		t.Errorf("event = %+v", ev)
	}
	if ack["response_type"] != "ephemeral" {
		t.Errorf("ack = %v, want ephemeral response_type", ack)
	}

	// A command in a channel is dropped.
	sc.ChannelID = "C7"
	if _, _, ok := slashToEvent(sc); ok {
		t.Error("slash command in a channel was accepted, want drop")
	}
}

func TestInteractionToEvent(t *testing.T) {
	mkChannel := func(id string) slackapi.Channel {
		return slackapi.Channel{GroupConversation: slackapi.GroupConversation{
			Conversation: slackapi.Conversation{ID: id},
		}}
	}
	button := slackapi.InteractionCallback{
		Channel:   mkChannel("D1"),
		User:      slackapi.User{ID: "U1"},
		MessageTs: "1700000000.000100",
		ActionCallback: slackapi.ActionCallbacks{
			BlockActions: []*slackapi.BlockAction{{
				Type: "button", ActionID: "big", ActionTs: "1700000001.000100", Value: "click-payload",
			}},
		},
	}
	ev, ok := interactionToEvent(button)
	if !ok || ev.Kind != channels.EventButton || string(ev.ButtonPayload) != "click-payload" ||
		ev.MessageID != "act:1700000001.000100" || ev.ChatRef != "D1" {
		t.Fatalf("button event = %+v (ok=%v)", ev, ok)
	}

	selectAct := slackapi.InteractionCallback{
		Channel: mkChannel("D1"),
		User:    slackapi.User{ID: "U1"},
		ActionCallback: slackapi.ActionCallbacks{
			BlockActions: []*slackapi.BlockAction{{
				Type: "static_select", ActionID: "sel", ActionTs: "2.1",
				SelectedOption: slackapi.OptionBlockObject{Value: "opt-1"},
			}},
		},
	}
	ev, ok = interactionToEvent(selectAct)
	if !ok || string(ev.ButtonPayload) != "opt-1" {
		t.Fatalf("select event = %+v (ok=%v)", ev, ok)
	}

	// Non-DM interactions are dropped.
	button.Channel.ID = "C1"
	if _, ok := interactionToEvent(button); ok {
		t.Error("interaction in a channel was accepted, want drop")
	}
}
