package commands_test

import (
	"context"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
)

// wantSet is THE command table from the work item. Task 8's Slack manifest
// test compares against CommandSpecs(), which this test pins to wantSet.
var wantSet = []string{
	"help", "status", "project", "mode", "model", "fullsend",
	"items", "runs", "new", "resume", "stop", "link",
}

// TestCommandSetTotality (AC1): every command in the table parses from BOTH the
// native-command and plain-text forms, and /help output, the RegisterCommands
// payload and the exported CommandSpecs() are the same set.
func TestCommandSetTotality(t *testing.T) {
	specs := commands.CommandSpecs()

	// (a) the exported spec set equals the work-item table exactly.
	gotNames := commands.CommandNames()
	if len(gotNames) != len(wantSet) {
		t.Fatalf("CommandSpecs() has %d entries (%v), want %d (%v)", len(gotNames), gotNames, len(wantSet), wantSet)
	}
	gotSorted := append([]string(nil), gotNames...)
	wantSorted := append([]string(nil), wantSet...)
	sort.Strings(gotSorted)
	sort.Strings(wantSorted)
	for i := range gotSorted {
		if gotSorted[i] != wantSorted[i] {
			t.Fatalf("CommandSpecs() set = %v, want %v", gotSorted, wantSorted)
		}
	}

	// (b) both parse forms for every command.
	for _, s := range specs {
		t.Run(s.Name, func(t *testing.T) {
			// native command form
			inv, ok := commands.Parse(channels.InboundEvent{
				Kind:    channels.EventCommand,
				Command: s.Name,
				Text:    "x y",
			})
			if !ok || inv.Name != s.Name || strings.Join(inv.Args, " ") != "x y" {
				t.Fatalf("native parse of %q: inv=%+v ok=%v", s.Name, inv, ok)
			}
			// plain-text form, with args
			inv, ok = commands.Parse(channels.InboundEvent{
				Kind: channels.EventMessage,
				Text: "/" + s.Name + " x y",
			})
			if !ok || inv.Name != s.Name || strings.Join(inv.Args, " ") != "x y" {
				t.Fatalf("plain-text parse of %q: inv=%+v ok=%v", s.Name, inv, ok)
			}
			// plain-text form, upper case, no args
			inv, ok = commands.Parse(channels.InboundEvent{
				Kind: channels.EventMessage,
				Text: "/" + strings.ToUpper(s.Name),
			})
			if !ok || inv.Name != s.Name {
				t.Fatalf("upper-case parse of %q: inv=%+v ok=%v", s.Name, inv, ok)
			}
		})
	}

	// (c) a non-slash message is never a command.
	if _, ok := commands.Parse(channels.InboundEvent{Kind: channels.EventMessage, Text: "see /usr/bin/go"}); ok {
		t.Fatal("non-slash-leading message must not parse as a command")
	}
	if _, ok := commands.Parse(channels.InboundEvent{Kind: channels.EventMessage, Text: "/frobnicate"}); ok {
		t.Fatal("unknown slash word must not parse as a command")
	}
	if name, isSlash := commands.Unknown(channels.InboundEvent{Kind: channels.EventMessage, Text: "/frobnicate x"}); !isSlash || name != "frobnicate" {
		t.Fatalf("Unknown(/frobnicate x) = %q,%v", name, isSlash)
	}
	if _, isSlash := commands.Unknown(channels.InboundEvent{Kind: channels.EventMessage, Text: "hello"}); isSlash {
		t.Fatal("plain message must not be an unknown command")
	}

	// (d) HelpText contains every Usage and nothing that is not a spec.
	help := commands.HelpText()
	for _, s := range specs {
		if !strings.Contains(help, "`"+s.Usage+"`") {
			t.Errorf("HelpText missing usage %q", s.Usage)
		}
		if !strings.Contains(help, s.Description) {
			t.Errorf("HelpText missing description %q", s.Description)
		}
	}
	for _, line := range strings.Split(help, "\n") {
		if !strings.HasPrefix(line, "`/") {
			continue
		}
		end := strings.Index(line[1:], "`")
		if end < 0 {
			continue
		}
		usage := line[1 : 1+end]
		found := false
		for _, s := range specs {
			if s.Usage == usage {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("HelpText has non-spec usage %q", usage)
		}
	}

	// (e) descriptions stay within platform limits (Slack/Discord ≤ 100 chars).
	for _, s := range specs {
		if len(s.Description) > 100 {
			t.Errorf("spec %q description is %d chars (>100)", s.Name, len(s.Description))
		}
	}

	// (f) the RegisterCommands payload equals CommandSpecs().
	rec := &recordingConnector{registered: make(chan struct{})}
	reg := channels.NewRegistry()
	reg.Register("cmdbot", func(channels.ConnectionConfig, *slog.Logger) (channels.Connector, error) {
		return rec, nil
	})
	m := channels.NewManager(reg, channels.ManagerOptions{Commands: commands.CommandSpecs(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	ctx := context.Background()
	m.Sync(ctx, channels.ConnectionConfig{ID: "conn_cmds_test", TenantID: "tnt_test", Kind: "cmdbot"}, true)
	select {
	case <-rec.registered:
	case <-time.After(3 * time.Second):
		t.Fatal("RegisterCommands never called")
	}
	m.StopAll()
	regCmds := rec.cmds
	if len(regCmds) != len(specs) {
		t.Fatalf("RegisterCommands got %d specs, want %d", len(regCmds), len(specs))
	}
	for i := range specs {
		if regCmds[i] != specs[i] {
			t.Fatalf("RegisterCommands[%d] = %+v, want %+v", i, regCmds[i], specs[i])
		}
	}
}

// recordingConnector captures the RegisterCommands payload.
type recordingConnector struct {
	cmds       []channels.CommandSpec
	registered chan struct{}
	once       sync.Once
}

func (c *recordingConnector) Kind() string { return "cmdbot" }
func (c *recordingConnector) Start(ctx context.Context, _ channels.Sink) error {
	<-ctx.Done()
	return nil
}
func (c *recordingConnector) Send(context.Context, channels.OutMsg) (channels.PlatformMsgRef, error) {
	return channels.PlatformMsgRef{}, nil
}
func (c *recordingConnector) Edit(context.Context, channels.PlatformMsgRef, channels.OutMsg) error {
	return nil
}
func (c *recordingConnector) UploadFile(context.Context, string, string, string, io.Reader) error {
	return nil
}
func (c *recordingConnector) DownloadFile(context.Context, channels.FileRef) (io.ReadCloser, string, error) {
	return nil, "", nil
}
func (c *recordingConnector) RegisterCommands(_ context.Context, cmds []channels.CommandSpec) error {
	c.cmds = cmds
	c.once.Do(func() { close(c.registered) })
	return nil
}
func (c *recordingConnector) Limits() channels.Limits { return channels.Limits{} }

// TestParseLine round-trips a signed button's Extra.
func TestParseLine(t *testing.T) {
	inv, ok := commands.ParseLine("model use opencode/opencode-go/deep-x")
	if !ok || inv.Name != "model" || inv.Raw != "use opencode/opencode-go/deep-x" {
		t.Fatalf("ParseLine = %+v ok=%v", inv, ok)
	}
	if _, ok := commands.ParseLine("nope x"); ok {
		t.Fatal("unknown command line must not parse")
	}
	if _, ok := commands.ParseLine(""); ok {
		t.Fatal("empty line must not parse")
	}
}

// TestModeArgValues pins the plane-free literals.
func TestModeArgValues(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"brainstorm", "brainstorm"},
		{"iteration", "iteration"},
		{"quick", "quick_work"},
		{"quick_work", "quick_work"},
		{"quickwork", "quick_work"},
	} {
		got, ok := commands.ModeArg(tc.in)
		if !ok || got != tc.want {
			t.Errorf("ModeArg(%q) = %q,%v want %q", tc.in, got, ok, tc.want)
		}
	}
	if _, ok := commands.ModeArg("chaos"); ok {
		t.Error("ModeArg(chaos) must not be ok")
	}
}

// TestMatch covers the fuzzy-match decision table.
func TestMatch(t *testing.T) {
	cs := []commands.Candidate{
		{ID: "p1", Name: "Bridge Alpha", Aliases: []string{"bridge-alpha"}},
		{ID: "p2", Name: "Gamma Ray"},
		{ID: "p3", Name: "Delta Force"},
	}
	if best, _ := commands.Match("p2", cs); best == nil || best.ID != "p2" {
		t.Fatal("exact id match failed")
	}
	if best, _ := commands.Match("bridge alpha", cs); best == nil || best.ID != "p1" {
		t.Fatal("exact name match failed")
	}
	if best, _ := commands.Match("BRIDGE-ALPHA", cs); best == nil || best.ID != "p1" {
		t.Fatal("alias match failed")
	}
	if best, _ := commands.Match("alph", cs); best == nil || best.ID != "p1" {
		t.Fatal("unique prefix match failed")
	}
	if best, _ := commands.Match("ray", cs); best == nil || best.ID != "p2" {
		t.Fatal("unique substring match failed")
	}
	// Ambiguous substring → suggestions, no best.
	best, sugg := commands.Match("a", cs)
	if best != nil || len(sugg) == 0 {
		t.Fatalf("ambiguous query: best=%v sugg=%v", best, sugg)
	}
	// Close typo → did-you-mean suggestions.
	best, sugg = commands.Match("brifge alpha", cs)
	if best != nil {
		t.Fatalf("typo must not match: %v", best)
	}
	if d := commands.DidYouMean(sugg); !strings.HasPrefix(d, "Did you mean: ") || !strings.Contains(d, "Bridge Alpha") {
		t.Fatalf("DidYouMean = %q", d)
	}
	// Far-away query → nothing.
	if best, sugg = commands.Match("zzzzzzz", cs); best != nil || len(sugg) != 0 {
		t.Fatalf("far query: best=%v sugg=%v", best, sugg)
	}
}

// TestPage checks clamping and slicing.
func TestPage(t *testing.T) {
	items := make([]int, 40)
	for i := range items {
		items[i] = i
	}
	slice, page, pages := commands.Page(items, 1, 15)
	if len(slice) != 15 || page != 1 || pages != 3 {
		t.Fatalf("page 1: len=%d page=%d pages=%d", len(slice), page, pages)
	}
	slice, page, pages = commands.Page(items, 3, 15)
	if len(slice) != 10 || page != 3 || pages != 3 {
		t.Fatalf("page 3: len=%d page=%d pages=%d", len(slice), page, pages)
	}
	if _, page, _ = commands.Page(items, 99, 15); page != 3 {
		t.Fatalf("clamp high: page=%d", page)
	}
	if _, page, _ = commands.Page(items, 0, 15); page != 1 {
		t.Fatalf("clamp low: page=%d", page)
	}
	if slice, page, pages = commands.Page([]int(nil), 1, 15); slice != nil || page != 1 || pages != 0 {
		t.Fatalf("empty: %v %d %d", slice, page, pages)
	}
}
