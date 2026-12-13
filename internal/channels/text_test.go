package channels

import (
	"strings"
	"testing"
)

// TestSplitTextShort checks the trivial cases.
func TestSplitTextShort(t *testing.T) {
	if got := SplitText("", 100); len(got) != 0 {
		t.Errorf("empty text = %v, want no chunks", got)
	}
	got := SplitText("hello world", 100)
	if len(got) != 1 || got[0] != "hello world" {
		t.Errorf("short text = %q, want one unchanged chunk", got)
	}
	// maxLen below the floor is clamped to 16, not rejected.
	got = SplitText("a", 1)
	if len(got) != 1 || got[0] != "a" {
		t.Errorf("clamped maxLen = %q, want one unchanged chunk", got)
	}
}

// TestSplitTextFences is the AC2 property test: a generated ≥10,000-char input interleaving prose
// and fenced code blocks, some blocks longer than maxLen. For every maxLen, every chunk is ≤
// maxLen with an EVEN fence count, and no text is lost (joining the chunks after stripping the
// synthetic close/reopen fences reproduces the original non-whitespace content).
func TestSplitTextFences(t *testing.T) {
	input := generateMixedText(10000)
	if len(input) < 10000 {
		t.Fatalf("generated input is %d chars, want >= 10000", len(input))
	}

	for _, maxLen := range []int{100, 500, 2000, 4000} {
		chunks := SplitText(input, maxLen)
		if len(chunks) == 0 {
			t.Fatalf("maxLen=%d: no chunks", maxLen)
		}
		for i, c := range chunks {
			if len(c) > maxLen {
				t.Errorf("maxLen=%d chunk %d is %d bytes, want <= %d", maxLen, i, len(c), maxLen)
			}
			if n := strings.Count(c, "```"); n%2 != 0 {
				t.Errorf("maxLen=%d chunk %d has an unbalanced fence (count %d)", maxLen, i, n)
			}
		}
		// Content preservation: fences are bookkeeping the splitter manages (it closes and
		// reopens them, and hard-split lines rejoin across chunk boundaries), so strip every
		// fence-delimiter line from BOTH the original and the rejoined chunks, then compare
		// the NON-WHITESPACE content — exactly the plan's criterion: "joining chunks after
		// stripping the synthetic close/reopen fences reproduces the original non-whitespace
		// content (no text lost)".
		joined := joinChunks(chunks)
		want := nonSpace(nonFenceContent(input))
		got := nonSpace(nonFenceContent(joined))
		if got != want {
			t.Errorf("maxLen=%d: content changed in split\n  got  %d chars\n  want %d chars\n  first diff: %s",
				maxLen, len(got), len(want), firstDiff(got, want))
		}
	}
}

// joinChunks joins chunks with a newline, as the platform would render them in sequence.
func joinChunks(chunks []string) string {
	return strings.Join(chunks, "\n")
}

// nonFenceContent removes every fence-delimiter line (a line whose trimmed form starts with ```),
// since SplitText adds and removes those as bookkeeping. What remains must be identical to the
// original's non-fence content.
func nonFenceContent(s string) string {
	var b strings.Builder
	for _, ln := range strings.Split(s, "\n") {
		if isFenceLine(ln) {
			continue
		}
		b.WriteString(ln)
		b.WriteString("\n")
	}
	return b.String()
}

// nonSpace strips all whitespace so the comparison is about CONTENT: hard-split lines rejoin
// across chunk boundaries, and the splitter manages separator newlines.
func nonSpace(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r != ' ' && r != '\n' && r != '\t' && r != '\r' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// firstDiff returns a short description of where two strings first differ.
func firstDiff(a, b string) string {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			lo := max(0, i-20)
			return "…" + a[lo:min(len(a), i+20)] + " …"
		}
	}
	return "length differs"
}

// generateMixedText builds a ≥ minChars document: prose paragraphs, fenced code blocks (some
// longer than maxLen so a hard split inside a block is exercised), and indented fence markers.
func generateMixedText(minChars int) string {
	var b strings.Builder
	para := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 2) // ~44 chars/line-ish
	code := "func main() {\n\tfmt.Println(\"hello, world — this line is deliberately long so blocks exceed maxLen too\")\n}\n"
	n := 0
	i := 0
	for n < minChars+100 {
		switch i % 5 {
		case 0, 2:
			b.WriteString(para)
			b.WriteString("\n\n")
			n += len(para) + 2
		case 1:
			b.WriteString("```go\n")
			b.WriteString(code)
			b.WriteString("```\n\n")
			n += 6 + len(code) + 4
		case 3:
			// A very long single line inside a fence (forces a rune-boundary hard split).
			long := strings.Repeat("x", 3000)
			b.WriteString("```\n")
			b.WriteString(long)
			b.WriteString("\n```\n\n")
			n += 6 + len(long) + 5
		case 4:
			b.WriteString("```python\nprint('hello')\n```\n\n")
			n += 40
		}
		i++
	}
	return b.String()
}

// TestSplitTextNoFenceContent covers plain text without fences.
func TestSplitTextNoFence(t *testing.T) {
	text := strings.Repeat("paragraph of prose that is long enough to need splitting more than once.\n\n", 50)
	for _, maxLen := range []int{16, 64, 256} {
		for i, c := range SplitText(text, maxLen) {
			if len(c) > maxLen {
				t.Errorf("maxLen=%d chunk %d = %d bytes", maxLen, i, len(c))
			}
		}
	}
}
