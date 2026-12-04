package md

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// testCodePalette installs a deterministic palette and restores the empty set afterwards.
func testCodePalette(t *testing.T) Surface {
	t.Helper()
	SetCodeColors("#ff0000", "#00ff00", "#0000ff", "#888888", "#00ffff", "#ff00ff", "#ffff00", "#ffffff")
	t.Cleanup(func() { SetCodeColors("", "", "", "", "", "", "", "") })
	return Surface{Fg: "#e0e0e0", Bg: "#202430"}
}

// TestRenderCodeDistinctColours asserts AC1 at the unit level: a Go fixture renders keyword,
// string and comment spans with three distinct SGR colour codes.
func TestRenderCodeDistinctColours(t *testing.T) {
	forceColor(t)
	sf := testCodePalette(t)
	src := "package main\n\n// hello\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n"
	lines := RenderCode("go", src, 72, sf)
	if len(lines) != strings.Count(src, "\n")+1 {
		t.Fatalf("RenderCode returned %d lines for %d source lines", len(lines), strings.Count(src, "\n")+1)
	}
	var kwOpen, strOpen, comOpen string
	kwOpen = sgr(38, "#ff0000")
	strOpen = sgr(38, "#00ff00")
	comOpen = sgr(38, "#888888")
	joined := strings.Join(lines, "\n")
	for name, open := range map[string]string{"keyword": kwOpen, "string": strOpen, "comment": comOpen} {
		if !strings.Contains(joined, open) {
			t.Errorf("%s opener %q missing from output:\n%s", name, open, joined)
		}
	}
	if kwOpen == strOpen || kwOpen == comOpen || strOpen == comOpen {
		t.Fatalf("palette openers are not distinct")
	}
}

// TestRenderCodeSurfaceRestore asserts the band rule (AC2): no \x1b[0m or bare 39m/49m
// anywhere, and every line that opened a colour restores the host surface colours.
func TestRenderCodeSurfaceRestore(t *testing.T) {
	forceColor(t)
	sf := testCodePalette(t)
	close := codeSpanClose(sf)
	src := "package main\n\n// a very long comment that will definitely exceed a narrow width and hard-split somewhere in the middle of the words\nfunc main() {\n\ts := \"a string token that is also far too long for the pane and must split cleanly\"\n\t_ = s\n}\n"
	for _, width := range []int{16, 32, 72} {
		lines := RenderCode("go", src, width, sf)
		for i, l := range lines {
			if strings.Contains(l, "\x1b[0m") {
				t.Errorf("width %d line %d contains full reset: %q", width, i, l)
			}
			if strings.Contains(l, "\x1b[39m") || strings.Contains(l, "\x1b[49m") ||
				strings.Contains(l, "\x1b[39;") || strings.Contains(l, "\x1b[49;") {
				t.Errorf("width %d line %d contains bare fg/bg reset: %q", width, i, l)
			}
			// Every opener on the line must be matched by the surface close.
			opens := 0
			for _, sgr := range []string{
				sgr(38, "#ff0000"), sgr(38, "#00ff00"),
				sgr(38, "#0000ff"), sgr(38, "#888888"),
				sgr(38, "#00ffff"), sgr(38, "#ff00ff"),
				sgr(38, "#ffff00"), sgr(38, "#ffffff"),
			} {
				opens += strings.Count(l, sgr)
			}
			if closes := strings.Count(l, close); closes < opens {
				t.Errorf("width %d line %d: %d opens but %d surface closes: %q", width, i, opens, closes, l)
			}
		}
	}
}

// TestRenderCodeFailClosed asserts every degenerate input renders plain clamped text.
func TestRenderCodeFailClosed(t *testing.T) {
	forceColor(t)
	sf := testCodePalette(t)
	src := "package main\n// hi\n"
	// Empty/partial surface.
	for _, got := range RenderCode("go", src, 72, Surface{}) {
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("empty surface produced escapes: %q", got)
		}
	}
	// Unknown extension renders plain (but clamped) text.
	for _, got := range RenderCode("txt", src, 72, sf) {
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("unknown ext produced escapes: %q", got)
		}
	}
	// Empty palette (zero value after cleanup-style reset).
	SetCodeColors("", "", "", "", "", "", "", "")
	t.Cleanup(func() {
		SetCodeColors("#ff0000", "#00ff00", "#0000ff", "#888888", "#00ffff", "#ff00ff", "#ffff00", "#ffffff")
	})
	for _, got := range RenderCode("go", src, 72, sf) {
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("empty palette produced escapes: %q", got)
		}
	}
	SetCodeColors("#ff0000", "#00ff00", "not-a-color", "#888888", "#00ffff", "#ff00ff", "#ffff00", "#ffffff")
	for _, got := range RenderCode("go", src, 72, sf) {
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("bad palette produced escapes: %q", got)
		}
	}
	if got := RenderCode("go", "", 72, sf); len(got) != 0 {
		t.Fatalf("empty source produced %d lines", len(got))
	}
	// The fail-closed path still clamps.
	wide := strings.Repeat("x", 100)
	if got := RenderCode("txt", wide, 20, sf); len(got) != 1 {
		t.Fatalf("plain clamped path produced %d lines: %q", len(got), got)
	}
}

// TestRenderCodeWidthHolds asserts AC6: every line fits the width — including tokens wider
// than the pane — and no escape sequence was sliced (every ESC byte still opens a valid CSI
// ... terminator run, verified via splitCodeUnits round-trip).
func TestRenderCodeWidthHolds(t *testing.T) {
	forceColor(t)
	sf := testCodePalette(t)
	longTok := strings.Repeat("abcdefghij", 20) // one 200-cell "word"
	src := "package " + longTok + "\n// " + strings.Repeat("comment ", 30) + "\ns := \"" + strings.Repeat("z", 120) + "\"\n短 中文混排 mixed CJK " + strings.Repeat("宽", 40) + "\n"
	for _, width := range []int{8, 20, 40, 80} {
		lines := RenderCode("go", src, width, sf)
		if len(lines) == 0 {
			t.Fatalf("width %d: no lines", width)
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w > width {
				t.Errorf("width %d line %d: visible width %d exceeds: %q", width, i, w, l)
			}
			// No sliced escapes: re-segmenting must reproduce the line exactly.
			var sb strings.Builder
			for _, u := range splitCodeUnits(l) {
				sb.WriteString(u.text)
			}
			if sb.String() != l {
				t.Errorf("width %d line %d: segmentation round-trip mismatch", width, i)
			}
			for _, u := range splitCodeUnits(l) {
				if u.sgr && (!strings.HasPrefix(u.text, "\x1b[") || !isTerminator(u.text[len(u.text)-1])) {
					t.Errorf("width %d line %d: sliced escape %q", width, i, u.text)
				}
			}
		}
	}
}

// TestRenderCodeFitPassthrough asserts short lines pass through unsplit and unclosed: a line
// with no spans gains no close SGR, so Plain-heavy files stay as cheap as plain text.
func TestRenderCodeFitPassthrough(t *testing.T) {
	forceColor(t)
	sf := testCodePalette(t)
	close := codeSpanClose(sf)
	lines := RenderCode("go", "x := 1\n", 72, sf)
	if len(lines) != 2 { // trailing newline yields the final empty line
		t.Fatalf("got %d lines: %q", len(lines), lines)
	}
	if strings.Contains(lines[0], close) && !strings.Contains(lines[0], "\x1b[38;") {
		t.Errorf("plain-only line gained a stray close: %q", lines[0])
	}
}

// TestRenderCodeMultilineTokenResetsPerLine builds a block comment spanning three lines and
// asserts each display line is self-contained: opens == closes on every line.
func TestRenderCodeMultilineTokenResetsPerLine(t *testing.T) {
	forceColor(t)
	sf := testCodePalette(t)
	close := codeSpanClose(sf)
	src := "/* line one\nline two\nline three */\n"
	lines := RenderCode("go", src, 72, sf)
	if len(lines) != 4 {
		t.Fatalf("got %d lines: %q", len(lines), lines)
	}
	for i, l := range lines[:3] {
		opens := strings.Count(l, sgr(38, "#888888"))
		closes := strings.Count(l, close)
		if opens != 1 || closes != 1 {
			t.Errorf("line %d: want exactly 1 open + 1 close, got %d + %d: %q", i, opens, closes, l)
		}
	}
}

func isTerminator(c byte) bool { return c >= '@' && c <= '~' }
