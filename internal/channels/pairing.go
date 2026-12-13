// pairing.go — the plane-free pieces of the pairing flow (Messaging epic, task 2): the /link
// command spec, its parsing from inbound events, the reply texts, and the command set every
// connector registers. DB-backed handling lives in internal/messaging/inbound.go — this package
// stays plane-free.
package channels

import (
	"regexp"
	"strings"
)

// LinkCommand pairs a platform user with an Orchicon account via a one-time code.
var LinkCommand = CommandSpec{
	Name:        "link",
	Description: "Link this chat to your Orchicon account",
	Usage:       "/link <code>",
}

// BaseCommands is the command set every connector registers (Manager.run). Task 6 (/help etc.)
// appends to this list.
func BaseCommands() []CommandSpec {
	return []CommandSpec{LinkCommand}
}

// The reply texts. ReplyPairInvalid is deliberately ONE text for every failure — wrong, expired,
// consumed, invalidated or malformed — so the reply never distinguishes them.
const (
	ReplyPairInvalid = "That code is invalid or expired."
	ReplyPrivateBot  = "This bot is private. Ask the owner for a pairing code, then send /link <code>"
)

// LinkedReply is the success reply; user is the Orchicon user the link now acts as.
func LinkedReply(user string) string {
	return "Linked to Orchicon as " + user + ". Try /help"
}

// linkTextRe matches plain-DM "link <code>" for platforms without native commands, with or without
// a leading slash. Group 1 is the code (possibly empty).
var linkTextRe = regexp.MustCompile(`(?i)^/?link(?:\s+(\S*))?$`)

// ParseLinkCommand reports whether the event IS a link attempt, and the code it carries.
// ok=true means "this IS a link attempt" even when the code is empty or malformed — that is a
// failure the handler must count and answer generically, never let fall through to other
// handlers. Button and file events are never link attempts.
func ParseLinkCommand(ev InboundEvent) (code string, ok bool) {
	switch ev.Kind {
	case EventCommand:
		if !strings.EqualFold(strings.TrimSpace(ev.Command), "link") {
			return "", false
		}
		return strings.TrimSpace(ev.Text), true
	case EventMessage:
		m := linkTextRe.FindStringSubmatch(strings.TrimSpace(ev.Text))
		if m == nil {
			return "", false
		}
		return m[1], true
	default:
		return "", false
	}
}
