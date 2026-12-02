package dock

// fullsend_boxed_test.go — the badge must survive the BOX, not just statLine.
//
// statLine's truncation branch reserves room from the TRUNCATED stats but then appends the FULL
// stats string, so the assembled row can exceed the box's inner width. fitAll truncates the tail,
// and the tail is the FULLSEND badge and the mode pill — the two controls the row exists for.
// statLine-only tests pass anyway because they never run the row through fit.

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestFullsendBadgeSurvivesTheBoxedComposer(t *testing.T) {
	// A realistic strip: a long model ref, all four stat segments, a mode pill, the badge.
	const stats = "ctx 124K/200K · 1.2M tok · cache 78% (940K) · $1.2345"
	for _, width := range []int{120, 100, 80, 60, 40, 30, 24} {
		m := New()
		m.Width = width
		m.Model = "opencode/anthropic/claude-sonnet-4"
		m.Stats = stats
		m.Fullsend = "FULLSEND"
		m.Mode = "iteration"

		view := ansi.Strip(m.View())
		if !strings.Contains(view, "FULLSEND") {
			t.Fatalf("width=%d: the FULLSEND badge was truncated out of the composer:\n%s", width, view)
		}
		// The badge is the safety indicator; the mode pill sits right of it. Both fit or the
		// layout is wrong.
		for _, line := range strings.Split(view, "\n") {
			if strings.Contains(line, "FULLSEND") {
				if w := ansi.StringWidth(line); w > width {
					t.Fatalf("width=%d: the stat row overflows the composer (%d cols):\n%s", width, w, view)
				}
			}
		}
	}
}
