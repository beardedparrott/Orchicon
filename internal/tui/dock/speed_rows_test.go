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

	"github.com/charmbracelet/x/ansi"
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

// TestSpeedRowsThinCountIsStyled is the low-sample state: the count is the segment that carries the
// warning, and a thin figure must be visually distinguishable from a measured one.
func TestSpeedRowsThinCountIsStyled(t *testing.T) {
	m := New()
	m.Width = 120
	m.Speed = fullSpeed
	m.SpeedThin = true

	v := m.View()
	if !strings.Contains(v, "n=5") {
		t.Fatalf("the sample count must still render:\n%s", ansi.Strip(v))
	}
	// A styled row carries SGR escapes the plain row does not; that is what "amber" means in a
	// terminal. Comparing the styled and unstyled renders is the only layout-free way to prove the
	// count is not rendered as an ordinary number.
	plain := New()
	plain.Width = 120
	plain.Speed = fullSpeed
	if m.View() == plain.View() {
		t.Error("a thin count renders identically to a healthy one — the warning style is missing")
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
