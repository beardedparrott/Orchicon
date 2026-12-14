// Package commands holds the plane-free pieces of the messaging slash-command router
// (Messaging epic, task 6): the command table, the parser for native-command and
// plain-text forms, the /help text, fuzzy matching and paging. DB-backed handling
// lives in internal/messaging/commands*.go — this package imports only
// internal/channels + stdlib, the same rule as internal/channels itself.
package commands

import (
	"sort"
	"strings"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// Command name constants.
const (
	CmdHelp     = "help"
	CmdStatus   = "status"
	CmdProject  = "project"
	CmdMode     = "mode"
	CmdModel    = "model"
	CmdFullsend = "fullsend"
	CmdItems    = "items"
	CmdRuns     = "runs"
	CmdNew      = "new"
	CmdResume   = "resume"
	CmdStop     = "stop"
	CmdLink     = "link"
)

// specs is THE command table. Order = /help order. Task 8's Slack manifest must
// equal this set (TestCommandSetTotality is the single source).
var specs = []channels.CommandSpec{
	{Name: CmdHelp, Usage: "/help", Description: "List commands"},
	{Name: CmdStatus, Usage: "/status", Description: "Show project, mode, model and fullsend"},
	{Name: CmdProject, Usage: "/project [name|id]", Description: "Show or set the conversation's project"},
	{Name: CmdMode, Usage: "/mode [brainstorm|iteration|quick]", Description: "Show or set the conversation mode"},
	{Name: CmdModel, Usage: "/model [adapter/provider/model|reset|list [adapter[/provider] [filter]]|browse]", Description: "Show, set or browse models"},
	{Name: CmdFullsend, Usage: "/fullsend on|off", Description: "Skip permission prompts for a while"},
	{Name: CmdItems, Usage: "/items [status]", Description: "Recent work items in this project"},
	{Name: CmdRuns, Usage: "/runs", Description: "Recent workflow runs"},
	{Name: CmdNew, Usage: "/new", Description: "Start a new conversation"},
	{Name: CmdResume, Usage: "/resume", Description: "Resume a recent conversation"},
	{Name: CmdStop, Usage: "/stop", Description: "Stop the running turn"},
	channels.LinkCommand, // handled by the gatekeeper (inbound.go); listed for /help + registration
}

// CommandSpecs returns a copy of the command table.
func CommandSpecs() []channels.CommandSpec {
	out := make([]channels.CommandSpec, len(specs))
	copy(out, specs)
	return out
}

// Lookup finds a command spec by (lower-case) name.
func Lookup(name string) (channels.CommandSpec, bool) {
	for _, s := range specs {
		if s.Name == name {
			return s, true
		}
	}
	return channels.CommandSpec{}, false
}

// IsCommand reports whether name is in the table.
func IsCommand(name string) bool {
	_, ok := Lookup(name)
	return ok
}

// HelpText renders the /help reply: every command with its usage, in table order.
func HelpText() string {
	var b strings.Builder
	b.WriteString("*Commands*\n")
	for _, s := range specs {
		b.WriteString("`" + s.Usage + "` — " + s.Description + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// CommandNames returns the spec names in table order.
func CommandNames() []string {
	out := make([]string, len(specs))
	for i, s := range specs {
		out[i] = s.Name
	}
	return out
}

// SortStrings is a tiny helper exported so tests in other packages can compare
// sets deterministically.
func SortStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}
