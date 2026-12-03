package files

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/beardedparrott/orchicon/internal/tui/theme"
)

// The file rail's frame is [grip][pad][body][scrollbar]: the GRIP is the rail's left-most cell (the
// shell's drag handle for the width) and the SCROLLBAR is its right-most cell. They are different
// COLUMNS and different GLYPHS, so a press can never be mistaken for the other.
const (
	// ThumbGlyph is the scrollbar's moving thumb.
	ThumbGlyph = "█"
	// TrackGlyph is the scrollbar's empty track.
	TrackGlyph = "│"
	// GripGlyph marks the rail's resize edge — the cell the shell's divider hit-test claims.
	GripGlyph = "┊"
)

// ScrollbarThumb is the thumb's row range within the track, for a viewport of viewH rows showing
// total lines scrolled to scroll. It is the same arithmetic the diff rail uses; it lives here too
// rather than being shared, so neither rail can change the other's scroll feel.
func ScrollbarThumb(scroll, viewH, total int) (start, length int) {
	if viewH < 1 || total <= viewH {
		return 0, 0
	}
	length = viewH * viewH / total
	if length < 1 {
		length = 1
	}
	if length > viewH {
		length = viewH
	}
	track := viewH - length
	denom := total - viewH
	if denom > 0 && track > 0 {
		start = scroll * track / denom
	}
	return start, length
}

// ScrollbarCell returns the single-cell bar for viewport row i (0-based, within a viewport of viewH
// rows showing total content lines scrolled to scroll).
func ScrollbarCell(i, scroll, viewH, total int) string {
	if viewH < 1 || total <= viewH {
		return " "
	}
	thumbStart, thumbLen := ScrollbarThumb(scroll, viewH, total)
	if i >= thumbStart && i < thumbStart+thumbLen {
		return theme.DiffScrollThumb.Render(ThumbGlyph)
	}
	return theme.DiffScrollTrack.Render(TrackGlyph)
}

// fitToWidth pins a rendered line to exactly w printable columns: overlong lines are clipped
// ANSI-aware (never mid-rune) and short lines are padded.
func fitToWidth(s string, w int) string {
	if w < 1 {
		w = 1
	}
	cur := ansi.StringWidth(s)
	if cur > w {
		s = ansi.Truncate(s, w, "")
		cur = w
	}
	if cur < w {
		s += strings.Repeat(" ", w-cur)
	}
	return s
}
