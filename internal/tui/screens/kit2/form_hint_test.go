package kit2

import (
	"strings"
	"testing"
)

// The operator: "The tool tip word wrap is wrapping the tool title and shortcut on separate lines,
// it should keep those together."
func TestWrapHintKeepsShortcutWithItsMeaning(t *testing.T) {
	hint := "↑/↓ or tab: field · ←/→: move · ctrl+u: clear · enter: next · ctrl+s: save · esc: cancel"
	for _, width := range []int{80, 60, 40, 30} {
		lines := WrapHint(hint, width)
		for _, l := range lines {
			if l == "" {
				t.Fatalf("width %d: empty line in %q", width, lines)
			}
			// No line may END on a bare key with its meaning pushed away.
			trimmed := strings.TrimRight(l, " ")
			for _, bare := range []string{"ctrl+s:", "esc:", "ctrl+u:", "enter:", "←/→:", "↑/↓"} {
				if strings.HasSuffix(trimmed, bare) {
					t.Fatalf("width %d: line %q ends on a bare key", width, l)
				}
			}
		}
	}
}

// A hint that fits is returned unchanged (no gratuitous re-flow).
func TestWrapHintPassesThroughWhenItFits(t *testing.T) {
	hint := "ctrl+g text box · enter send"
	if got := WrapHint(hint, 80); len(got) != 1 || got[0] != hint {
		t.Fatalf("a fitting hint must pass through, got %q", got)
	}
}

// A single segment longer than the line still gets wrapped rather than
// overflowing (the panel would truncate it).
func TestWrapHintHardWrapsAnOversizedSegment(t *testing.T) {
	long := "ctrl+x: " + strings.Repeat("word ", 20)
	lines := WrapHint(long, 24)
	if len(lines) < 2 {
		t.Fatalf("an oversized segment must wrap, got %q", lines)
	}
	for _, l := range lines {
		if len([]rune(l)) > 24 {
			t.Fatalf("line %q exceeds the width", l)
		}
	}
}

// A WORD WIDER THAN THE LINE IS HARD-SPLIT, NOT CLIPPED. The plane-down remedy ends in a log path
// longer than the composer; it used to come back overlong, the dock clipped it, and the operator
// never saw "/serve/logs/..." — the one part of the remedy that says where to look.
func TestWrapHintHardSplitsAnOverlongWord(t *testing.T) {
	path := "/tmp/TestX992173630/002/.local/share/orchicon-ptygate/serve/logs/orchicon.log"
	line := "the plane for instance ptygate is down — /plane-start to start it, or read " + path
	for _, width := range []int{72, 40, 20} {
		rows := wrapHint(line, width)
		for _, r := range rows {
			if w := len([]rune(r)); w > width {
				t.Errorf("width %d: row %q is %d cells — the caller will clip it", width, r, w)
			}
		}
		if joined := strings.Join(rows, ""); !strings.Contains(joined, path) {
			t.Errorf("width %d: the path must survive intact across rows:\n%s", width, strings.Join(rows, "\n"))
		}
	}
}
