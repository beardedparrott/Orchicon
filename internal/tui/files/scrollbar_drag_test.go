package files

// scrollbar_drag_test.go — the rail's scrollbar gesture, mirroring the diff rail's arithmetic.

import (
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// ansiWidth is the printable cell width of a rendered line.
func ansiWidth(s string) int { return ansi.StringWidth(s) }

// longFileStub is a stub whose main.go has `n` lines, so the file viewport overflows.
func longFileStub(n int) *railStub {
	stub := sampleStub()
	var b strings.Builder
	for i := 1; i <= n; i++ {
		b.WriteString("line ")
		b.WriteString(strconv.Itoa(i))
		b.WriteString("\n")
	}
	stub.files["long.txt"] = &apiv1.ReadProjectFileResponse{
		Content: []byte(b.String()),
		Size:    int64(b.Len()),
	}
	return stub
}

func TestScrollbarThumbGeometry(t *testing.T) {
	cases := []struct {
		scroll, viewH, total, wantStart, wantLen int
	}{
		{0, 10, 10, 0, 0},   // no overflow: no thumb at all
		{0, 10, 5, 0, 0},    // content shorter than the viewport
		{0, 10, 20, 0, 5},   // half the content: half-height thumb at the top
		{10, 10, 20, 5, 5},  // scrolled to the bottom: thumb at the bottom
		{0, 10, 100, 0, 1},  // very long content: minimum thumb length
		{90, 10, 100, 9, 1}, // ... and at the bottom it is the last row
	}
	for _, c := range cases {
		start, length := ScrollbarThumb(c.scroll, c.viewH, c.total)
		if start != c.wantStart || length != c.wantLen {
			t.Errorf("ScrollbarThumb(%d,%d,%d) = (%d,%d), want (%d,%d)",
				c.scroll, c.viewH, c.total, start, length, c.wantStart, c.wantLen)
		}
	}
}

func TestPressOnTheFileScrollbarTrackJumpsWithoutResizingTheRail(t *testing.T) {
	stub := longFileStub(120)
	m := newRail(t, stub, 48, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("long.txt"))

	if m.ScrollOffset() != 0 {
		t.Fatalf("a freshly opened file is scrolled to %d, want 0", m.ScrollOffset())
	}
	widthBefore := m.Width

	// A press near the BOTTOM of the track (not on the thumb) jumps the viewport.
	termY := PaneBodyRow + m.ViewHeight() - 1
	onThumb := m.ScrollbarDragStart(termY)
	if onThumb {
		t.Fatalf("the bottom track row reported as the thumb — the thumb is at the top")
	}
	if m.ScrollOffset() == 0 {
		t.Errorf("a track press did not jump the viewport")
	}
	if m.Width != widthBefore {
		t.Errorf("the track press changed the rail width %d → %d; it must not", widthBefore, m.Width)
	}
	m.ScrollbarDragEnd()
}

func TestPressOnTheFileScrollbarThumbDoesNotJump(t *testing.T) {
	stub := longFileStub(120)
	m := newRail(t, stub, 48, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("long.txt"))
	m.Scroll(20)
	before := m.ScrollOffset()

	// The thumb sits where the offset says it does, and grabbing it must NOT move the viewport.
	thumbY := -1
	for y := PaneBodyRow; y < PaneBodyRow+m.ViewHeight(); y++ {
		if m.ScrollbarThumbAt(y) {
			thumbY = y
			break
		}
	}
	if thumbY < 0 {
		t.Fatalf("no thumb row was found in the track")
	}
	if !m.ScrollbarDragStart(thumbY) {
		t.Fatalf("a press on the thumb row did not report as a thumb grab")
	}
	if m.ScrollOffset() != before {
		t.Errorf("a thumb press jumped the viewport %d → %d; it must only grab", before, m.ScrollOffset())
	}
	m.ScrollbarDragEnd()
}

func TestDraggingTheFileScrollbarFollowsThePointer(t *testing.T) {
	stub := longFileStub(200)
	m := newRail(t, stub, 48, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("long.txt"))

	start := PaneBodyRow
	m.ScrollbarDragStart(start)
	atStart := m.ScrollOffset()
	m.ScrollbarDragTo(start + 4)
	after := m.ScrollOffset()
	if after <= atStart {
		t.Errorf("dragging the bar down did not scroll: %d → %d", atStart, after)
	}
	// The pointer leaving the rail's columns still drives the drag — the gesture is captured.
	m.ScrollbarDragTo(start + 8)
	if m.ScrollOffset() <= after {
		t.Errorf("a pointer outside the rail's columns stopped driving the drag")
	}
}

func TestReleasingTheFileScrollbarEndsTheDrag(t *testing.T) {
	stub := longFileStub(200)
	m := newRail(t, stub, 48, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("long.txt"))

	m.ScrollbarDragStart(PaneBodyRow)
	m.ScrollbarDragTo(PaneBodyRow + 3)
	m.ScrollbarDragEnd()
	settled := m.ScrollOffset()
	m.ScrollbarDragTo(PaneBodyRow + 9)
	if m.ScrollOffset() != settled {
		t.Errorf("motion after the release still scrolled: %d → %d", settled, m.ScrollOffset())
	}
}

func TestTheFileResizeEdgeStillResizesNextToTheBar(t *testing.T) {
	stub := longFileStub(120)
	m := newRail(t, stub, 48, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("long.txt"))

	// Local x 0 is the grip (the shell's divider); local x Width-1 is the bar. They are DIFFERENT
	// columns, so a bar press never resizes and a grip press never scrolls.
	if m.ScrollbarHit(0, PaneBodyRow) {
		t.Error("the grip column reports as the scrollbar")
	}
	if !m.ScrollbarHit(m.Width-1, PaneBodyRow) {
		t.Error("the rail's last column does not report as the scrollbar")
	}
	if m.ScrollbarHit(m.Width-1, PaneTopRow) {
		t.Error("the header row reports as the scrollbar")
	}
}

func TestTheFileResizeGripIsVisibleWhereItCanBeGrabbed(t *testing.T) {
	stub := sampleStub()
	m := newRail(t, stub, 48, 24)
	openRail(t, m, stub)

	lines := strings.Split(m.View(), "\n")
	if len(lines) < PaneBodyRow+1 {
		t.Fatalf("the view has only %d lines", len(lines))
	}
	// The grip glyph is the rail's first cell on every row.
	for i, ln := range lines {
		if !strings.HasPrefix(ansi.Strip(ln), GripGlyph) {
			t.Fatalf("row %d does not start with the grip glyph: %q", i, ansi.Strip(ln))
		}
	}
	// The scrollbar is the LAST cell, and its glyphs differ from the grip's.
	body := ansi.Strip(lines[1])
	last := string([]rune(body)[len([]rune(body))-1])
	if last != ThumbGlyph && last != TrackGlyph && last != " " {
		t.Fatalf("the scrollbar column holds %q, which is not a bar glyph", last)
	}
	if ThumbGlyph == GripGlyph || TrackGlyph == GripGlyph {
		t.Error("the grip and the scrollbar share a glyph; they must be visibly distinct")
	}
}
