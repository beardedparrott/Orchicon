package slack

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	slackapi "github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// This file is the PURE inbound mapping: Slack envelope payloads → channels.InboundEvent. It is
// deliberately free of sockets and the Sink so it can be table-tested (inbound_test.go). The
// IM-only rule (plan D4) lives HERE — at the source — so a non-DM event never reaches the Sink.

// eventsAPIToEvent maps an `events_api` envelope's inner event JSON to an InboundEvent.
// ok=false means "ack it and drop" — a non-IM message, a bot echo, an edit, or any other
// channel_type/subtype we do not act on. Only IM messages with files-or-text reach the sink.
func eventsAPIToEvent(raw json.RawMessage) (*channels.InboundEvent, bool) {
	ev, err := slackevents.ParseEvent(raw, slackevents.OptionNoVerifyToken())
	if err != nil {
		return nil, false
	}
	msg, ok := ev.InnerEvent.Data.(*slackevents.MessageEvent)
	if !ok {
		// app_mention, reaction_*, etc. — nothing the DM bridge acts on.
		return nil, false
	}
	out := messageToEvent(msg)
	if out == nil {
		return nil, false
	}
	return out, true
}

// messageToEvent applies the IM-only rule (D4) and maps a message event to an InboundEvent;
// nil means drop.
func messageToEvent(msg *slackevents.MessageEvent) *channels.InboundEvent {
	// IM-only at the source (D4).
	if msg.ChannelType != slackevents.ChannelTypeIM {
		return nil
	}
	// Bot echo: our own messages carry bot_id and must not loop back.
	if msg.BotID != "" {
		return nil
	}
	// Only plain messages and file shares. message_changed/edited/deleted/... are dropped.
	switch msg.SubType {
	case "", "file_share":
	default:
		return nil
	}

	out := &channels.InboundEvent{
		PlatformUserID: msg.User,
		ChatRef:        msg.Channel,
		ChatKind:       channels.ChatDM,
		MessageID:      msg.TimeStamp,
		Text:           msg.Text,
		ReceivedAt:     msgTs(msg.TimeStamp),
	}
	if msg.ThreadTimeStamp != "" && msg.ThreadTimeStamp != msg.TimeStamp {
		out.ThreadRef = msg.ThreadTimeStamp
	}
	files := filesFrom(msg.Message.Files)
	if len(files) > 0 {
		out.Kind = channels.EventFile
		out.Files = files
	} else {
		out.Kind = channels.EventMessage
	}
	return out
}

// eventsAPIToParsed maps an ALREADY-PARSED events_api envelope (the form socketmode delivers)
// to an InboundEvent; nil means "ack and drop" — a non-IM message, a bot echo, an edit, or any
// other channel_type/subtype (the IM-only rule, D4).
func eventsAPIToParsed(eaev *slackevents.EventsAPIEvent) *channels.InboundEvent {
	if eaev == nil {
		return nil
	}
	msg, ok := eaev.InnerEvent.Data.(*slackevents.MessageEvent)
	if !ok {
		return nil
	}
	return messageToEvent(msg)
}

// slashToEvent maps a `slash_commands` envelope to an InboundEvent plus the immediate ack
// payload. ok=false means "ack and drop" (a command fired outside a DM). The ack is an
// ephemeral placeholder; the real router reply arrives later through the Sink (D3).
func slashToEvent(sc slackapi.SlashCommand) (*channels.InboundEvent, map[string]any, bool) {
	// DM-only: a slash command fired in a channel/group is dropped.
	if !strings.HasPrefix(sc.ChannelID, "D") {
		return nil, nil, false
	}
	name := strings.TrimPrefix(sc.Command, "/")
	ev := &channels.InboundEvent{
		Kind:             channels.EventCommand,
		PlatformUserID:   sc.UserID,
		PlatformUserName: sc.UserName,
		ChatRef:          sc.ChannelID,
		ChatKind:         channels.ChatDM,
		MessageID:        "cmd:" + sc.TriggerID,
		Text:             "/" + name + " " + sc.Text,
		Command:          name,
	}
	ack := map[string]any{
		"response_type": "ephemeral",
		"text":          "⏳ /" + name + " …",
	}
	return ev, ack, true
}

// interactionToEvent maps an `interactive` envelope (block_actions) to an InboundEvent.
// Buttons and static/external selects both surface as EventButton with the chosen value as the
// opaque payload. ok=false means "ack and drop" (a non-DM interaction, or no actionable value).
func interactionToEvent(ic slackapi.InteractionCallback) (*channels.InboundEvent, bool) {
	// DM-only.
	if !strings.HasPrefix(ic.Channel.ID, "D") {
		return nil, false
	}
	if len(ic.ActionCallback.BlockActions) == 0 {
		return nil, false
	}
	act := ic.ActionCallback.BlockActions[0]
	payload := actionPayload(act)
	if payload == "" {
		return nil, false
	}
	// ThreadRef must match what messageToEvent produces for the SAME message, or a button click
	// lands in a phantom thread and creates a SEPARATE conversation: messageToEvent sets
	// ThreadRef only when ThreadTimeStamp is present AND differs from the root ts, so a root
	// (DM) message carries "". A click on a root message must therefore carry "" too — falling
	// back to MessageTs (the clicked message's ts) strands every root click, including the
	// self-test's simulated clicks, in their own thread.
	thread := ic.Message.ThreadTimestamp
	if thread == ic.MessageTs {
		thread = ""
	}
	return &channels.InboundEvent{
		Kind:           channels.EventButton,
		PlatformUserID: ic.User.ID,
		ChatRef:        ic.Channel.ID,
		ChatKind:       channels.ChatDM,
		MessageID:      "act:" + act.ActionTs,
		ThreadRef:      thread,
		ButtonPayload:  []byte(payload),
	}, true
}

// actionPayload extracts the opaque value a click carries. Buttons use Value; selects use the
// first selected option's value.
func actionPayload(act *slackapi.BlockAction) string {
	if act == nil {
		return ""
	}
	if act.Value != "" {
		return act.Value
	}
	if act.SelectedOption.Value != "" {
		return act.SelectedOption.Value
	}
	if len(act.SelectedOptions) > 0 && act.SelectedOptions[0].Value != "" {
		return act.SelectedOptions[0].Value
	}
	return ""
}

// filesFrom converts Slack file objects to channels.FileRef.
func filesFrom(files []slackapi.File) []channels.FileRef {
	if len(files) == 0 {
		return nil
	}
	out := make([]channels.FileRef, 0, len(files))
	for _, f := range files {
		out = append(out, channels.FileRef{
			ID:   f.ID,
			Name: f.Name,
			MIME: f.Mimetype,
			Size: int64(f.Size),
		})
	}
	return out
}

// msgTs parses a Slack timestamp ("1700000000.000100" — seconds.microseconds) into a
// time.Time; zero on failure.
func msgTs(ts string) time.Time {
	sec, err := strconv.ParseFloat(ts, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(int64(sec), int64((sec-float64(int64(sec)))*1e6))
}
