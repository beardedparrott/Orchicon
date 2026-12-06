package dock

// speed_rows_test.go — AC6's geometry half: the speed figures WRAP inside the dock at 40, 60 and 80
// columns without pushing the input box or the send/mode controls off-screen.
//
// The rule the composer learned the hard way (a stat strip truncated to hide its tail) is inverted
// here: the tail of the speed figures is `n=5`, the sample count, which is the segment that says
// whether the average means anything. So these tests assert the tail SURVIVES at every width — by
// wrapping to another line, never by clipping.

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/beardedparrott/orchicon/internal/tui/theme"
)

// fullSpeed is the four-segment shape a healthy composer shows.
var fullSpeed = []string{"~42 tok/s", "avg 6.1s", "prefill 1.8k tok/s", "n=5"}

func TestSpeedRowsWrapAtEveryDockWidth(t *testing.T) {
	for _, width := range []int{40, 60, 80, 120} {
		m := New()
		m.Width = width
		m.Focus()
		m.SetValue("draft text here")
		m.Speed = fullSpeed
		m.SpeedThin = false

		rows := m.SpeedRows()
		if rows < 1 {
			t.Fatalf("width=%d: SpeedRows = %d, want at least one row", width, rows)
		}
		v := ansi.Strip(m.View())

		// (1) NOTHING IS LOST: every segment appears somewhere in the painted frame. This is the
		//     anti-truncation assertion — a clip would drop the tail and the tail is the sample count.
		for _, seg := range fullSpeed {
			if !strings.Contains(v, seg) {
				t.Errorf("width=%d: segment %q is missing from the frame:\n%s", width, seg, v)
			}
		}

		// (2) EVERY LINE FITS: no painted row is wider than the dock, so nothing can be clipped by the
		//     pane edge either.
		for _, line := range strings.Split(v, "\n") {
			if w := ansi.Truncate(line, width+200, "…"); strings.Contains(w, "…") {
				t.Errorf("width=%d: a painted row overflows the dock (%d cells): %q", width,
					ansi.StringWidth(line), line)
			}
		}

		// (3) THE CONTROLS ARE STILL THERE. The mode pill is a control: it must never be the thing the
		//     speed figures push off-screen.
		m.Mode = "brainstorm"
		mv := ansi.Strip(m.View())
		if !strings.Contains(mv, "[brainstorm]") {
			t.Fatalf("width=%d: the mode pill disappeared once the speed rows wrapped:\n%s", width, mv)
		}
		// And the prompt itself: the operator's draft must still be on screen.
		if !strings.Contains(mv, "draft text here") {
			t.Errorf("width=%d: the composer's draft is no longer visible:\n%s", width, mv)
		}
	}
}

// TestSpeedRowsReserveTheirLines pins the reservation: Lines() counts the speed rows, which is what
// keeps the shell from clipping the dock's top.
func TestSpeedRowsReserveTheirLines(t *testing.T) {
	for _, width := range []int{40, 60, 80} {
		blank := New()
		blank.Width = width
		blank.Focus()

		withSpeed := New()
		withSpeed.Width = width
		withSpeed.Focus()
		withSpeed.Speed = fullSpeed

		got := withSpeed.Lines() - blank.Lines()
		if got != withSpeed.SpeedRows() {
			t.Errorf("width=%d: speed rows claim %d line(s) but SpeedRows() reports %d — the shell "+
				"reserves the former and paints the latter", width, got, withSpeed.SpeedRows())
		}
	}
}

// TestSpeedRowsNarrowWrapKeepsEverySegment checks the wrap itself at the narrowest width the
// acceptance criteria name: at 40 columns the four segments cannot fit on one line, so they must land
// on SEVERAL lines — and each line must be a whole number of segments, never a split figure.
func TestSpeedRowsNarrowWrapKeepsEverySegment(t *testing.T) {
	m := New()
	m.Width = 40
	m.Speed = fullSpeed

	lines := m.speedLines(m.boxInner())
	if len(lines) < 2 {
		t.Fatalf("width=40: the figures fit on %d line(s), want a wrap:\n%v", len(lines), lines)
	}
	joined := strings.Join(lines, " ")
	for _, seg := range fullSpeed {
		if !strings.Contains(joined, seg) {
			t.Errorf("width=40: %q was dropped by the wrap (%q)", seg, joined)
		}
	}
	// No line may end mid-figure: a wrap between "~42 tok" and "/s" is unreadable.
	for _, l := range lines {
		if strings.HasSuffix(l, "tok") || strings.HasSuffix(l, "/s") {
			t.Errorf("width=40: a figure was split across lines at %q", l)
		}
	}
}

// TestSpeedRowsThinStyledRowKeepsEveryCharacter is the regression guard for the thin count's
// styling. The count is re-rendered from the row's PLAIN text so the warning colour lands on `n=5`
// and the right-alignment padding survives — and a first version of that re-render trimmed trailing
// spaces off the head, which ate the space belonging to the ` · ` separator and painted `·n=5`. The
// figures were then run together at the exact moment the operator is being told the figure is
// indicative. So the assertion is not "the count is coloured": it is that the STYLED row strips to the
// EXACT plain row, character for character, at every width the AC names.
func TestSpeedRowsThinStyledRowKeepsEveryCharacter(t *testing.T) {
	for _, width := range []int{40, 60, 80, 120} {
		m := New()
		m.Width = width
		m.Speed = fullSpeed
		m.SpeedThin = true

		inner := m.boxInner()
		plain := m.speedLines(inner)
		styled := m.speedLinesStyled(inner)
		if len(plain) != len(styled) {
			t.Fatalf("width=%d: plain rows=%d but styled rows=%d — styling changed the geometry",
				width, len(plain), len(styled))
		}
		for i := range plain {
			got := ansi.Strip(styled[i])
			if got != plain[i] {
				t.Errorf("width=%d row %d: the thin count changed the row\n  plain  %q\n  styled %q",
					width, i, plain[i], got)
			}
			// Spelled out as well, so a failure names the bug rather than a diff.
			if strings.Contains(got, "\u00b7n=") {
				t.Errorf("width=%d: the separator space before the count was stripped (%q)", width, got)
			}
		}
		// The count lands on the LAST wrapped row (it is the last segment), and there it is separated
		// from the figure before it.
		last := ansi.Strip(styled[len(styled)-1])
		if !strings.Contains(last, " \u00b7 n=5") {
			t.Errorf("width=%d: the last row %q does not end in a separated sample count", width, last)
		}
	}
}

// TestSpeedRowsUnsetRowIsPainted pins the other half of the unset state at the dock: the composer is
// TOLD "speed \u2014", it does not go quiet. A dock handed the shared formatter's unset segments must
// claim one row and paint it \u2014 the row's absence is how "no data" gets confused with "not implemented".
func TestSpeedRowsUnsetRowIsPainted(t *testing.T) {
	for _, width := range []int{40, 60, 80} {
		m := New()
		m.Width = width
		m.Speed = []string{"speed \u2014"}

		if m.SpeedRows() != 1 {
			t.Fatalf("width=%d: the unset row claims %d line(s), want 1", width, m.SpeedRows())
		}
		v := ansi.Strip(m.View())
		if !strings.Contains(v, "speed \u2014") {
			t.Errorf("width=%d: a composer with nothing measured painted no em dash:\n%s", width, v)
		}
		if strings.Contains(v, "0 tok/s") {
			t.Errorf("width=%d: the unset state rendered a zero rate:\n%s", width, v)
		}
	}
}

// TestSpeedRowsThinCountIsStyled is the low-sample state: the count is the segment that carries the
// warning, and a thin figure must be visually distinguishable from a measured one.
//
// THE PROFILE IS PINNED TO TrueColor ON PURPOSE. The default profile in a test binary emits no SGR
// at all, so "the styled render differs from the plain render" was true only while styling was
// CORRUPTING the row (the old code trimmed the separator space off the head and printed `·n=5`). A
// test that passes for the wrong reason protects nothing, so this one asks the question directly:
// under a colour profile, does the warn colour land on the count and nothing else?
func TestSpeedRowsThinCountIsStyled(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })

	const width = 120
	m := New()
	m.Width = width
	m.Speed = fullSpeed
	m.SpeedThin = true

	v := m.View()
	if !strings.Contains(v, "n=5") {
		t.Fatalf("the sample count must still render:\n%s", ansi.Strip(v))
	}
	warn := theme.StatusWarn.Render("n=5")
	if !strings.Contains(v, warn) {
		t.Errorf("the sample count is not painted in the warning colour\n  want %q inside:\n%s",
			warn, ansi.Strip(v))
	}
	// And the colour is on the COUNT ALONE: a figure before it must keep the ordinary meta colour, or
	// the whole row would go amber and say nothing about which figure is indicative.
	if strings.Contains(v, theme.StatusWarn.Render(ansi.Strip(strings.Join(fullSpeed, " · ")))) {
		t.Error("the warning colour covers more than the sample count")
	}
	plain := New()
	plain.Width = width
	plain.Speed = fullSpeed
	if m.View() == plain.View() {
		t.Error("a thin count renders identically to a healthy one — the warning style is missing")
	}
	// The geometry is untouched by the colour: same number of rows, same text.
	if ansi.StringWidth(ansi.Strip(v)) != ansi.StringWidth(ansi.Strip(plain.View())) {
		t.Error("the warning colour changed the rendered width")
	}
}

// TestSpeedRowsAbsentByDefault keeps the blank composer's geometry untouched: no figures, no rows.
func TestSpeedRowsAbsentByDefault(t *testing.T) {
	m := New()
	if m.SpeedRows() != 0 {
		t.Fatalf("SpeedRows = %d for a composer with no speed figures, want 0", m.SpeedRows())
	}
	if strings.Contains(ansi.Strip(m.View()), "n=") {
		t.Error("a composer with no speed figures must paint no figure row")
	}
}

// TestSpeedRowsOverlongSegmentHardWraps covers the pathological figure: a rate string wider than the
// whole row is wrapped, never dropped.
func TestSpeedRowsOverlongSegmentHardWraps(t *testing.T) {
	m := New()
	m.Width = 30 // the dock chrome leaves very little inner width
	m.Speed = []string{"~999999999 tok/s", "n=1"}
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "tok/s") || !strings.Contains(v, "n=1") {
		t.Errorf("an overlong figure was dropped rather than wrapped:\n%s", v)
	}
}
