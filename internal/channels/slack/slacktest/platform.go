package slacktest

import (
	"encoding/json"
	"testing"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
	"github.com/beardedparrott/orchicon/internal/channels/slack"
)

// Platform drives the REAL slack.Connector against the fake server — it implements the shared
// channeltest.Platform interface so RunConnectorContract can run against the real connector.
type Platform struct {
	S    *Server
	Conn *slack.Connector
}

var _ channeltest.Platform = (*Platform)(nil)

// Factory builds a fresh fake + connector pair for the contract suite (AC1).
func Factory(t *testing.T) (channels.Connector, channeltest.Platform) {
	t.Helper()
	s := New(t)
	conn, err := slack.New(channels.ConnectionConfig{
		ID:   "slack-contract",
		Kind: channels.KindSlack,
		Credentials: map[string]string{
			"app_token": AppToken,
			"bot_token": BotToken,
		},
	}, slack.Options{APIURL: s.URL})
	if err != nil {
		t.Fatalf("slack.New: %v", err)
	}
	return conn, &Platform{S: s, Conn: conn}
}

// Inject implements channeltest.Platform by mapping the event to the envelope its chat kind
// would produce on real Slack.
func (p *Platform) Inject(ev channels.InboundEvent) {
	switch ev.ChatKind {
	case channels.ChatDM:
		user := ev.PlatformUserID
		if user == "" {
			user = "U1"
		}
		p.S.InjectIM(user, ev.ChatRef, ev.Text, ev.MessageID)
	case channels.ChatGroup:
		p.S.InjectChannelMessage("group", ev.ChatRef, ev.Text, ev.MessageID)
	case channels.ChatChannel:
		p.S.InjectChannelMessage("channel", ev.ChatRef, ev.Text, ev.MessageID)
	}
}

// ForceDisconnect implements channeltest.Platform.
func (p *Platform) ForceDisconnect() {
	p.S.SendDisconnect("refresh_requested")
}

// Sent decodes the fake's bot-token chat.postMessage calls back into OutMsgs.
func (p *Platform) Sent() []channels.OutMsg {
	var out []channels.OutMsg
	for _, c := range p.S.Calls() {
		if c.Method != "chat.postMessage" {
			continue
		}
		if c.Token != "bot" {
			continue
		}
		out = append(out, decodePost(c))
	}
	return out
}

// decodePost extracts channel/text/buttons from a recorded chat.postMessage call.
func decodePost(c Call) channels.OutMsg {
	out := channels.OutMsg{ChatRef: c.Form.Get("channel"), ThreadRef: c.Form.Get("thread_ts"), Text: c.Form.Get("text")}
	blocksRaw := c.Form.Get("blocks")
	if blocksRaw == "" && c.JSON != nil {
		if b, err := json.Marshal(c.JSON["blocks"]); err == nil {
			blocksRaw = string(b)
		}
	}
	if blocksRaw == "" {
		return out
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(blocksRaw), &blocks); err != nil {
		return out
	}
	for _, b := range blocks {
		var typ string
		_ = json.Unmarshal(b["type"], &typ)
		switch typ {
		case "section":
			var text string
			if b["text"] != nil {
				var to map[string]any
				if err := json.Unmarshal(b["text"], &to); err == nil {
					text, _ = to["text"].(string)
				}
			}
			// The form `text` is the authoritative fallback (Send now always sends it); section
			// text is only used when a post carries blocks but no text fallback.
			if out.Text == "" {
				out.Text = text
			}
		case "actions":
			raw, ok := b["elements"]
			if !ok {
				continue
			}
			var elems []map[string]json.RawMessage
			if err := json.Unmarshal(raw, &elems); err != nil {
				continue
			}
			for _, e := range elems {
				var actionID, value, label string
				_ = json.Unmarshal(e["action_id"], &actionID)
				_ = json.Unmarshal(e["value"], &value)
				if e["text"] != nil {
					var to map[string]any
					if err := json.Unmarshal(e["text"], &to); err == nil {
						label, _ = to["text"].(string)
					}
				}
				style := channels.ButtonDefault
				if s, ok := e["style"]; ok {
					var sv string
					_ = json.Unmarshal(s, &sv)
					switch sv {
					case "primary":
						style = channels.ButtonPrimary
					case "danger":
						style = channels.ButtonDanger
					}
				}
				out.Buttons = append(out.Buttons, channels.Button{
					ID: actionID, Label: label, Style: style, Payload: []byte(value),
				})
			}
		}
	}
	return out
}

// Edits implements channeltest.Platform from the recorded chat.update calls.
func (p *Platform) Edits() []channeltest.Edited {
	var out []channeltest.Edited
	for _, c := range p.S.Calls() {
		if c.Method != "chat.update" {
			continue
		}
		text := c.Form.Get("text")
		if text == "" {
			// Blocks-only update: recover the section text.
			if blocksRaw := c.Form.Get("blocks"); blocksRaw != "" {
				var blocks []map[string]json.RawMessage
				if err := json.Unmarshal([]byte(blocksRaw), &blocks); err == nil {
					for _, b := range blocks {
						var typ string
						_ = json.Unmarshal(b["type"], &typ)
						if typ != "section" || b["text"] == nil {
							continue
						}
						var to map[string]any
						if err := json.Unmarshal(b["text"], &to); err == nil {
							if t, ok := to["text"].(string); ok {
								text = t
								break
							}
						}
					}
				}
			}
		}
		out = append(out, channeltest.Edited{
			Ref: channels.PlatformMsgRef{ChatRef: c.Form.Get("channel"), MessageID: c.Form.Get("ts")},
			Msg: channels.OutMsg{ChatRef: c.Form.Get("channel"), Text: text},
		})
	}
	return out
}

// Uploads implements channeltest.Platform.
func (p *Platform) Uploads() []channeltest.Uploaded {
	var out []channeltest.Uploaded
	for _, u := range p.S.Uploads() {
		out = append(out, channeltest.Uploaded{ChatRef: u.ChatRef, Name: u.Name, MIME: u.MIME, Data: u.Data})
	}
	return out
}

// PutFile implements channeltest.Platform.
func (p *Platform) PutFile(name, mime string, data []byte) channels.FileRef {
	id := p.S.PutFile(name, mime, data)
	return channels.FileRef{ID: id, Name: name, MIME: mime, Size: int64(len(data))}
}

// Commands implements channeltest.Platform: the connector records what RegisterCommands saw.
func (p *Platform) Commands() []channels.CommandSpec {
	return p.Conn.Commands()
}

// ClickButton implements channeltest.Platform by injecting a block_actions envelope.
func (p *Platform) ClickButton(chatRef string, b channels.Button) {
	p.S.InjectBlockAction(TestUserID, chatRef, b.ID, string(b.Payload), "1700000000.000001")
}
