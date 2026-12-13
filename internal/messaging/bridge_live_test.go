// bridge_live_test.go — pure unit tests for the bridge's rendering + throttle (Messaging epic,
// task 3). No DB: AC6 (chunking) and the throttle/tally/short-reason helpers.
package messaging

import (
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
)

// TestLiveEditThrottleLeadingEdge pins decision 8: leading edge, ≥ interval between live edits.
func TestLiveEditThrottleLeadingEdge(t *testing.T) {
	now := time.Unix(0, 0)
	th := &liveEditThrottle{interval: 1500 * time.Millisecond, now: func() time.Time { return now }}

	if !th.allow() {
		t.Fatal("the first event must edit immediately (leading edge)")
	}
	now = now.Add(100 * time.Millisecond)
	if th.allow() {
		t.Fatal("a second edit 100ms after the first must be throttled")
	}
	if d := th.remaining(); d <= 0 || d > 1500*time.Millisecond {
		t.Fatalf("remaining = %v, want in (0, 1500ms]", d)
	}
	now = now.Add(1400 * time.Millisecond) // t = 1500ms
	if !th.allow() {
		t.Fatal("an edit exactly one interval after the last must pass")
	}
	now = now.Add(1499 * time.Millisecond)
	if th.allow() {
		t.Fatal("an edit 1ms into the next interval must be throttled")
	}
	now = now.Add(1 * time.Millisecond)
	if !th.allow() {
		t.Fatal("an edit at the interval boundary must pass")
	}
}

// TestRenderFinalSplits12kWithFence is AC6: a 12,000-character reply with a fenced code block is
// split into chunks no longer than MaxTextLen, with balanced fences.
func TestRenderFinalSplits12kWithFence(t *testing.T) {
	prose := strings.Repeat("prose line for the splitter to break on.\n", 40)             // ~1,800 chars
	code := "```go\n" + strings.Repeat("\tfmt.Println(\"hello world\")\n", 400) + "```\n" // ~12,400 chars
	content := prose + code + strings.Repeat("trailing prose.\n", 40)
	if len(content) < 12000 {
		t.Fatalf("fixture is only %d chars; AC6 needs ≥ 12,000", len(content))
	}
	row := db.MessageRow{
		Role:     "assistant",
		Content:  content,
		Metadata: []byte(`{"model_ref":"m","final":true}`),
	}
	const maxLen = 4000
	chunks := renderFinal(row, channels.IdentityMarkdown, maxLen)
	if len(chunks) < 3 {
		t.Fatalf("got %d chunks, want ≥ 3 for a 12k reply at %d", len(chunks), maxLen)
	}
	joined := ""
	for i, c := range chunks {
		if len(c) > maxLen {
			t.Fatalf("chunk %d is %d bytes, over MaxTextLen %d", i, len(c), maxLen)
		}
		fences := 0
		for _, ln := range strings.Split(c, "\n") {
			if strings.HasPrefix(strings.TrimLeft(ln, " \t"), "```") {
				fences++
			}
		}
		if fences%2 != 0 {
			t.Fatalf("chunk %d has an unbalanced fence count (%d)", i, fences)
		}
		joined += c
		if i < len(chunks)-1 {
			joined += "\n"
		}
	}
	// The splitter may add synthetic fence close/reopen lines; the payload must survive: every
	// prose line and every code line is present in the joined output.
	if !strings.Contains(joined, "fmt.Println(\"hello world\")") {
		t.Fatal("code content lost in chunking")
	}
	if !strings.Contains(joined, "prose line for the splitter") || !strings.Contains(joined, "trailing prose.") {
		t.Fatal("prose content lost in chunking")
	}
}

func TestRenderFinalErrorAndStopped(t *testing.T) {
	row := db.MessageRow{Role: "assistant", Content: "partial", Metadata: []byte(`{"error":"boom\nsecond line"}`)}
	got := renderFinal(row, channels.IdentityMarkdown, 4000)
	if len(got) != 1 || got[0] != FailPrefix+"boom" {
		t.Fatalf("error render = %q, want %q", got, FailPrefix+"boom")
	}
	row2 := db.MessageRow{Role: "assistant", Content: "half a reply", Metadata: []byte(`{"stopped":"Turn stopped by the user."}`)}
	got2 := renderFinal(row2, channels.IdentityMarkdown, 4000)
	if len(got2) != 1 || got2[0] != "half a reply"+stoppedNote {
		t.Fatalf("stopped render = %q", got2)
	}
	row3 := db.MessageRow{Role: "assistant", Content: "   ", Metadata: []byte(`{"final":true}`)}
	if got3 := renderFinal(row3, channels.IdentityMarkdown, 4000); len(got3) != 1 || got3[0] != noticeNoReply {
		t.Fatalf("empty render = %q, want %q", got3, noticeNoReply)
	}
}

func TestShortReason(t *testing.T) {
	if got := shortReason("first line\nsecond line"); got != "first line" {
		t.Fatalf("shortReason = %q", got)
	}
	long := strings.Repeat("x", 250)
	got := shortReason(long)
	if len([]rune(got)) != 201 { // 200 runes + the ellipsis
		t.Fatalf("shortReason length = %d runes, want 201", len([]rune(got)))
	}
}

func TestToolTallySummary(t *testing.T) {
	tally := newToolTally()
	for range 4 {
		tally.add("read")
	}
	for range 2 {
		tally.add("edit")
	}
	if got, want := tally.summary(), "ran 6 tools: read ×4, edit ×2"; got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}
	if got := newToolTally().summary(); got != "" {
		t.Fatalf("empty tally summary = %q, want \"\"", got)
	}
	if got := cleanToolName("mcp__orchicon__read"); got != "read" {
		t.Fatalf("cleanToolName = %q", got)
	}
}
