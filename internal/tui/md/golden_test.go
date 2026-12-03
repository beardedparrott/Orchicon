package md

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// goldUpdate rewrites testdata/ask_transcript.golden. Run ONCE at the pre-change HEAD to mint the
// golden, then never again — any md.go/table.go rendering change after the syntax layer lands must
// FAIL this test, not move the golden.
var goldUpdate = flag.Bool("update", false, "rewrite testdata/ask_transcript.golden")

// askFixture is the fixed Ask-transcript-style message the golden pins: a heading, bold, a list,
// inline code, a fenced go block, a blockquote and a table — every construct the attribute layer
// owns. The syntax layer must not touch any of them (they never route to RenderCode).
const askFixture = "# Ask follow-up\n\n" +
	"Here is **why** the *band* matters, with `inline chip` inline.\n\n" +
	"- first item with a long body that wraps inside a narrow pane for sure yes\n" +
	"- second item\n\n" +
	"```go\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n```\n\n" +
	"> the operator said: ship the surface, not the reset\n\n" +
	"| a | b |\n|---|---|\n| 1 | 2 |\n"

// TestAskTranscriptGoldenUnchanged pins the Ask transcript rendering byte-for-byte BEFORE the syntax
// layer lands, so the later change proves it kept every existing md caller identical.
func TestAskTranscriptGoldenUnchanged(t *testing.T) {
	forceColor(t)
	chipFg, chipBg := "#e8e8e8", "#2a2a2a"
	SetCodeChip(chipFg, chipBg)
	t.Cleanup(func() { SetCodeChip("", "") })
	SetAccentColor("#33ccff", "#e0e0e0")
	t.Cleanup(func() { SetAccentColor("", "") })
	SetCodeBlock("#e0e0e0", "#202430")
	t.Cleanup(func() { SetCodeBlock("", "") })

	sf := Surface{Fg: "#e0e0e0", Bg: "#202430"}
	lines, _ := RenderOnSpans(askFixture, 72, sf, "⧉")
	got := strings.Join(lines, "\n")
	path := filepath.Join("testdata", "ask_transcript.golden")
	if *goldUpdate {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("golden %s is missing — mint it once with -update at the pre-change HEAD: %v", path, err)
	}
	if got != string(want) {
		t.Errorf("Ask transcript rendering changed (%d bytes vs golden %d) — the syntax layer must keep existing md callers byte-identical", len(got), len(want))
	}
}
