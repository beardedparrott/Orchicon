package slack

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "regenerate testdata/mrkdwn.golden")

// TestMrkdwnGolden is the AC6 golden test: the full input document converted to mrkdwn must
// match testdata/mrkdwn.golden byte for byte. Hand-reviewed against Slack's mrkdwn rules.
func TestMrkdwnGolden(t *testing.T) {
	in := filepath.Join("testdata", "mrkdwn.input.md")
	gold := filepath.Join("testdata", "mrkdwn.golden")
	src, err := os.ReadFile(in)
	if err != nil {
		t.Fatalf("read input: %v", err)
	}
	got := ToMrkdwn(string(src))
	if *updateGolden {
		if err := os.WriteFile(gold, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		t.Logf("golden updated: %s", gold)
		return
	}
	want, err := os.ReadFile(gold)
	if err != nil {
		t.Fatalf("read golden (run `go test ./internal/channels/slack -run Golden -update`): %v", err)
	}
	if got != string(want) {
		t.Errorf("mrkdwn output mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	// Spot assertions that must hold regardless of golden drift.
	for _, must := range []string{
		"*bold*", "_italic text_", "`code`", "<https://slack.com|Slack docs>",
		"• first item", "```", "&amp;", "&lt;tag&gt;",
	} {
		if !strings.Contains(got, must) {
			t.Errorf("converted output missing %q", must)
		}
	}
}
