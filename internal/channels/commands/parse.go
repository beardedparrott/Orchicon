package commands

import (
	"regexp"
	"strings"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// Invocation is one parsed slash command.
type Invocation struct {
	Name string   // lower-case command name, in the spec table
	Args []string // strings.Fields of the raw args text
	Raw  string   // args text, trimmed
}

// slashTextRe matches a plain-text command: an optional slash, a name (letters),
// an optional @botname suffix, and the rest as args.
var slashTextRe = regexp.MustCompile(`^/?([A-Za-z]+)(?:@\S+)?(?:\s+(.*))?$`)

// Parse recognizes a slash command in an inbound event, in BOTH forms:
//   - EventCommand (native commands): Name=lower(ev.Command), Raw=trim(ev.Text)
//   - EventMessage (plain text): the text must START with / and the word must be in the table.
//
// ok is true only when the name is in the spec table. A message not starting
// with '/' is never a command. Unknown slash words are reported by Unknown.
func Parse(ev channels.InboundEvent) (Invocation, bool) {
	switch ev.Kind {
	case channels.EventCommand:
		name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ev.Command), "/"))
		if i := strings.IndexByte(name, '@'); i >= 0 {
			name = name[:i]
		}
		if !IsCommand(name) {
			return Invocation{}, false
		}
		return newInvocation(name, ev.Text), true
	case channels.EventMessage:
		text := strings.TrimSpace(ev.Text)
		if !strings.HasPrefix(text, "/") {
			return Invocation{}, false
		}
		m := slashTextRe.FindStringSubmatch(strings.TrimPrefix(text, "/"))
		if m == nil {
			return Invocation{}, false
		}
		name := strings.ToLower(m[1])
		if !IsCommand(name) {
			return Invocation{}, false
		}
		return newInvocation(name, m[2]), true
	}
	return Invocation{}, false
}

// Unknown reports whether an event looks like a slash command whose name is NOT
// in the table (so the router can reply "Unknown command /word — send /help"
// instead of starting a turn). name excludes the slash; isSlash is true only
// for plain-text messages (native EventCommand with an unknown name is dropped
// by the connector's registration, but is also treated as unknown here).
func Unknown(ev channels.InboundEvent) (name string, isSlash bool) {
	switch ev.Kind {
	case channels.EventCommand:
		n := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ev.Command), "/"))
		if i := strings.IndexByte(n, '@'); i >= 0 {
			n = n[:i]
		}
		if n != "" && !IsCommand(n) {
			return n, true
		}
	case channels.EventMessage:
		text := strings.TrimSpace(ev.Text)
		if strings.HasPrefix(text, "/") {
			m := slashTextRe.FindStringSubmatch(strings.TrimPrefix(text, "/"))
			if m != nil {
				n := strings.ToLower(m[1])
				if !IsCommand(n) {
					return n, true
				}
			}
		}
	}
	return "", false
}

// ParseLine parses a canonical command line (a signed button's Extra): the
// first field is the command name, the rest the args.
func ParseLine(line string) (Invocation, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return Invocation{}, false
	}
	fields := strings.SplitN(line, " ", 2)
	name := strings.ToLower(fields[0])
	if !IsCommand(name) {
		return Invocation{}, false
	}
	var raw string
	if len(fields) > 1 {
		raw = fields[1]
	}
	return newInvocation(name, raw), true
}

func newInvocation(name, raw string) Invocation {
	raw = strings.TrimSpace(raw)
	return Invocation{Name: name, Raw: raw, Args: strings.Fields(raw)}
}
