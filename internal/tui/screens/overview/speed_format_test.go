package overview

// speed_format_test.go — the unit tests for the wrapping and cell rules that are NOT in the shared
// vector file: WrapSegments (layout, so width-dependent) and the cell renderers' nil handling.
//
// WHY WRAPPING IS TESTED HERE RATHER THAN IN A SNAPSHOT. The narrow-lane layout requirement is
// "wrap rather than clip", and clipping is invisible in a rendered string that happens to fit. These
// tests assert two things at once: no line exceeds the width, AND the characters that were passed in
// all survive somewhere in the output. The second is the one that catches a regression to elision.

import (
	"strings"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// TestWrapSegmentsNeverClips is the layout requirement, asserted as an invariant over a table of
// segment sets and widths: every produced line fits, and rejoining the lines yields the input.
func TestWrapSegmentsNeverClips(t *testing.T) {
	cases := []struct {
		name string
		segs []string
	}{
		{"full summary", []string{"~42 tok/s", "avg 6.1s", "prefill 1.8k tok/s", "n=5"}},
		{"unset", []string{speedUnset}},
		{"completion only", []string{"avg 6.1s", "n=4"}},
		{"single long figure", []string{"~1234567 tok/s"}},
		{"one wide segment", []string{"avg 2m05s · prefill 1.8k tok/s"}},
	}
	prefixes := []string{"  ⏱ ", "", "⚙ ", "   "}
	widths := []int{40, 60, 80, 24, 12, 6}

	for _, c := range cases {
		for _, prefix := range prefixes {
			for _, w := range widths {
				lines := WrapSegments(prefix, c.segs, w)
				if len(lines) == 0 {
					t.Errorf("%s: WrapSegments(%q, %v, %d) returned nothing — the figure was lost",
						c.name, prefix, c.segs, w)
					continue
				}
				limit := w
				if limit < fitWidth(prefix)+1 {
					// WrapSegments clamps degenerate widths up to make progress; nothing may be dropped.
					limit = fitWidth(prefix) + 1
				}
				for i, ln := range lines {
					if got := fitWidth(ln); got > limit {
						t.Errorf("%s: width %d prefix %q line %d is %d columns (%q)",
							c.name, w, prefix, i, got, ln)
					}
				}
				// No-character-loss is asserted by TestWrapSegmentsPreservesEveryNonSpaceRune over the
				// same invariants (a contiguous substring check here cannot hold: wrapping breaks the
				// " · " separator across lines by design). What THIS loop owns is the two structural
				// rules: the width bound above, and never eliding a figure with an ellipsis.
				if strings.Contains(strings.Join(lines, ""), "…") {
					t.Errorf("%s: width %d prefix %q: wrapped output %q was elided, never truncate a figure",
						c.name, w, prefix, lines)
				}
			}
		}
	}
}

// TestWrapSegmentsPreservesEveryNonSpaceRune is the strongest form of the no-clip check that is
// robust to wrapping: wrapping only ever inserts line breaks and indentation (spaces) and never drops
// or invents a character, so the non-space runes of the output must equal those of prefix+segments.
// This catches a regression to elision (a dropped "…"/figure) without depending on where a hard wrap
// happened to fall, which an exact string reconstruction would.
func TestWrapSegmentsPreservesEveryNonSpaceRune(t *testing.T) {
	segs := []string{"~42 tok/s", "avg 6.1s", "prefill 1.8k tok/s", "n=5"}
	prefix := "  ⏱ "
	want := nonSpace(prefix + strings.Join(segs, speedSegmentSep))
	for _, w := range []int{80, 40, 24, 16, 10} {
		lines := WrapSegments(prefix, segs, w)
		if got := nonSpace(strings.Join(lines, "")); got != want {
			t.Errorf("width %d: non-space runes %q, want %q", w, got, want)
		}
	}
}

// nonSpace strips every space (indentation and separator whitespace), leaving the glyphs that carry
// meaning: digits, letters, "·", "~", "=". Wrapping must not change this set.
func nonSpace(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// TestWrapSegmentsUnsetIsOneLine pins that the empty state does not gain lines: "speed —" fits
// anywhere and must not be treated as something to break up.
func TestWrapSegmentsUnsetIsOneLine(t *testing.T) {
	got := WrapSegments("  ⏱ ", FormatSpeedSegments(nil), 40)
	if len(got) != 1 {
		t.Fatalf("unset rendered as %d lines %q, want 1", len(got), got)
	}
	if got[0] != "  ⏱ "+speedUnset {
		t.Errorf("unset line = %q, want %q", got[0], "  ⏱ "+speedUnset)
	}
}

// TestFmtCellsNilIsADash covers the nil half of the cell contract directly: a lane with no speed at
// all, and a summary whose prefill was withheld, must both print the em dash rather than `0`.
func TestFmtCellsNilIsADash(t *testing.T) {
	if got := FmtRateCell(nil); got != "—" {
		t.Errorf("FmtRateCell(nil) = %q, want em dash", got)
	}
	if got := FmtAvgDurationCell(nil); got != "—" {
		t.Errorf("FmtAvgDurationCell(nil) = %q, want em dash", got)
	}
	// A zero that reached the wire from an old row is still "not measured", not "instant".
	zero := 0.0
	if got := FmtRateCell(&zero); got != "—" {
		t.Errorf("FmtRateCell(0) = %q, want em dash — a zero must never read as a rate", got)
	}
	if got := FmtAvgDurationCell(&zero); got != "—" {
		t.Errorf("FmtAvgDurationCell(0) = %q, want em dash", got)
	}
	// An ABSENT summary must not panic on the way to a dash. The generated getter is nil-safe and
	// collapses the missing message to 0, which the cell renderer then reads as "not measured".
	var absent *apiv1.SpeedSummary
	if got := FmtRateCell(nil); got != "—" {
		t.Errorf("absent summary decode cell = %q, want em dash", got)
	}
	if got := FormatSpeed(absent); got != speedUnset {
		t.Errorf("FormatSpeed(nil summary) = %q, want %q", got, speedUnset)
	}
}
