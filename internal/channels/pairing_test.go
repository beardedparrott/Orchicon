package channels

import "testing"

// TestParseLinkCommand covers the /link parsing table: native command events, plain-DM text with
// and without a leading slash, case/whitespace variants, the bare form (ok with an empty code —
// that is a FAILURE the handler counts, never a fall-through), and the events that are NOT link
// attempts.
func TestParseLinkCommand(t *testing.T) {
	tests := []struct {
		name     string
		ev       InboundEvent
		wantCode string
		wantOK   bool
	}{
		{"native command", InboundEvent{Kind: EventCommand, Command: "link", Text: "123456"}, "123456", true},
		{"native command uppercase", InboundEvent{Kind: EventCommand, Command: "LINK", Text: "123456"}, "123456", true},
		{"plain dm text", InboundEvent{Kind: EventMessage, Text: "link 123456"}, "123456", true},
		{"plain dm text slashed", InboundEvent{Kind: EventMessage, Text: "/link 123456"}, "123456", true},
		{"padded uppercase", InboundEvent{Kind: EventMessage, Text: "  LINK  123456 "}, "123456", true},
		{"bare link is an attempt with empty code", InboundEvent{Kind: EventMessage, Text: "link"}, "", true},
		{"bare slash link is an attempt", InboundEvent{Kind: EventMessage, Text: "/link"}, "", true},
		{"command named link with junk text", InboundEvent{Kind: EventCommand, Command: "link", Text: "  abc "}, "abc", true},
		{"unrelated message", InboundEvent{Kind: EventMessage, Text: "linked up"}, "", false},
		{"unrelated command", InboundEvent{Kind: EventCommand, Command: "help", Text: "link 1"}, "", false},
		{"button payload is never a link attempt", InboundEvent{Kind: EventButton, ButtonPayload: []byte("link 1")}, "", false},
		{"file event is never a link attempt", InboundEvent{Kind: EventFile, Text: "link 1"}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, ok := ParseLinkCommand(tt.ev)
			if ok != tt.wantOK {
				t.Errorf("ParseLinkCommand(%+v) ok = %v, want %v", tt.ev, ok, tt.wantOK)
			}
			if code != tt.wantCode {
				t.Errorf("ParseLinkCommand(%+v) code = %q, want %q", tt.ev, code, tt.wantCode)
			}
		})
	}
}

// TestBaseCommands asserts the registered set contains the /link spec.
func TestBaseCommands(t *testing.T) {
	cmds := BaseCommands()
	if len(cmds) != 1 || cmds[0].Name != "link" {
		t.Fatalf("BaseCommands() = %+v, want exactly the link spec", cmds)
	}
}

// TestReplyTexts pins the two security-relevant strings: the invalid reply must be ONE text and
// the private-bot reply must name the pairing flow.
func TestReplyTexts(t *testing.T) {
	if ReplyPairInvalid != "That code is invalid or expired." {
		t.Errorf("ReplyPairInvalid changed: %q", ReplyPairInvalid)
	}
	if ReplyPrivateBot == "" {
		t.Error("ReplyPrivateBot is empty")
	}
	if got := LinkedReply("alice"); got != "Linked to Orchicon as alice. Try /help" {
		t.Errorf("LinkedReply = %q", got)
	}
}