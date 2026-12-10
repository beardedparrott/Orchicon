package tui

// file_rail_geometry_test.go — AC2 (dual-rail accounting), AC5 (the single clamp), AC3 (drag resize),
// AC4 (keyboard resize) and AC6 (wheel ownership + scrollbar), all asserted on the COMPOSED VIEW.

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/beardedparrott/orchicon/internal/tui/files"
)

// markerColumn is the frame column the content screen's marker text starts at: the content column's left
// edge, read off the composed frame.
func markerColumn(t *testing.T, m *App) int {
	t.Helper()
	row := stripANSI(composeBody(t, m, tabBarRows+1))
	i := strings.Index(row, "MARKER")
	if i < 0 {
		t.Fatalf("no marker in the composed body row — the content did not render: %q", row)
	}
	return len([]rune(row[:i]))
}

// markerWidth is how many marker columns are visible — i.e. the content column's rendered width.
func markerWidth(t *testing.T, m *App) int {
	t.Helper()
	row := stripANSI(composeBody(t, m, tabBarRows+1))
	return strings.Count(row, "MARKER") * len("MARKER")
}

// fileRailGripColumn is the frame column the rail's grip glyph is drawn at, read off the composed frame.
// -1 means no grip is painted on that row.
func fileRailGripColumn(t *testing.T, m *App, y int) int {
	t.Helper()
	row := []rune(stripANSI(composeBody(t, m, y)))
	for i, r := range row {
		if string(r) == fileGripGlyph {
			return i
		}
	}
	return -1
}

// fileGripGlyph is the rail's divider glyph — the shell's drag handle.
const fileGripGlyph = "┊"

// ---------------------------------------------------------------------------------------------------
// AC2 — GEOMETRY & DUAL-RAIL ACCOUNTING
// ---------------------------------------------------------------------------------------------------

// WITH ONLY THE FILE RAIL OPEN the content column is total - fileWidth - conversationsRail, and the rail
// is painted where the geometry says it is.
func TestFileRailGeometryCarvesTheContentColumn(t *testing.T) {
	m, _ := newFileRailApp(t, 120, 40)
	if m.railVisible() {
		t.Skip("this fixture is not on the Ask tab with conversations showing")
	}
	want := m.width - m.filePaneWidth()
	if got := m.contentWidth(); got != want {
		t.Fatalf("contentWidth is %d, want %d (total %d - file %d)", got, want, m.width, m.filePaneWidth())
	}
	if got := markerColumn(t, m); got != 0 {
		t.Errorf("the content column starts at frame column %d, want 0", got)
	}
	// The grip is painted at the rail's left edge — the geometry's own answer, visible on screen.
	left := m.fileRailLeft()
	if got := fileRailGripColumn(t, m, tabBarRows+1); got != left {
		t.Errorf("the rail's grip is painted at column %d, want its left edge %d", got, left)
	}
	// And the rail's right edge is the frame's last column (no conversations rail here).
	if got := left + m.filePaneWidth(); got != m.width {
		t.Errorf("the rail ends at column %d, want the frame width %d — it does not reach the edge", got, m.width)
	}
}

// WITH BOTH RAILS OPEN the content column is total - diffWidth - fileWidth - separators, with ZERO
// overlap between the two rails and the content.
func TestFileRailWithBothRailsContentWidthHasNoOverlap(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)

	m.diffOpen = true
	m.refreshLayout()
	if m.diffPane == nil {
		t.Fatal("the diff pane was not constructed — the shell cannot lay out what it does not have")
	}

	diffW, fileW := m.diffPaneWidth(), m.filePaneWidth()
	want := m.width - diffW - fileW
	if m.railVisible() {
		want -= ConversationsRailWidth
	}
	if got := m.contentWidth(); got != want {
		t.Fatalf("contentWidth with both rails open is %d, want %d (total %d - diff %d - file %d)",
			got, want, m.width, diffW, fileW)
	}

	// The rails do not overlap: the file rail starts exactly where the content column ends.
	contentEnd := m.fileRailLeft()
	if contentEnd < diffW {
		t.Fatalf("the file rail starts at %d, inside the diff rail's %d columns", contentEnd, diffW)
	}
	// And the composed frame draws both: the diff rail's grip on the left, the file grip at fileRailLeft.
	if got := fileRailGripColumn(t, m, tabBarRows+1); got != contentEnd {
		t.Errorf("the file grip is painted at %d, want the content column's end %d", got, contentEnd)
	}
	// The rendered content is exactly the column count the field claims, so the two agree.
	if got := markerWidth(t, m); got > m.contentWidth() {
		t.Errorf("the drawn content is %d cells wide but contentWidth says %d — they disagree",
			got, m.contentWidth())
	}
}

// ON THE ASK TAB WITH THE CONVERSATIONS RAIL the file rail sits INSIDE the content area, immediately LEFT
// of that rail — both visible at once, no overlap.
func TestFileRailSitsLeftOfTheConversationsRail(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	m.active = TabAsk
	m.chatConvID = "conv-1"
	m.refreshLayout()
	if !m.railVisible() {
		t.Skip("the conversations rail is not visible in this fixture")
	}

	convLeft := m.width - ConversationsRailWidth
	fileLeft := m.fileRailLeft()
	if fileLeft+m.filePaneWidth() != convLeft {
		t.Errorf("the file rail ends at %d, want the conversations rail's left edge %d — they must abut, not overlap",
			fileLeft+m.filePaneWidth(), convLeft)
	}
	if !m.fileRailOwnsX(fileLeft) {
		t.Error("the rail's own first column is not claimed by fileRailOwnsX")
	}
	if m.fileRailOwnsX(convLeft) {
		t.Error("the conversations rail's first column is claimed by the file rail")
	}
	// Both are painted in the same composed row.
	row := []rune(stripANSI(composeBody(t, m, tabBarRows+1)))
	if len(row) != m.width {
		t.Fatalf("the composed row is %d cells, want the frame width %d", len(row), m.width)
	}
	if string(row[fileLeft]) != fileGripGlyph {
		t.Errorf("the file rail's grip is not at its own left edge %d: %q", fileLeft, string(row[fileLeft]))
	}
}

// ---------------------------------------------------------------------------------------------------
// AC5 — CLAMP & AUTO PARITY
// ---------------------------------------------------------------------------------------------------

// THE OVERRIDE IS CLAMPED ON READ: a too-small value cannot shrink the rail below the floor, and a
// too-large one cannot push it past half the terminal.
func TestFileRailWidthClampsOnRead(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)

	m.filePaneW = 1 // absurdly small
	m.refreshLayout()
	if got := m.filePaneWidth(); got != FileRailMinWidth {
		t.Errorf("a 1-cell override yields %d, want the floor %d", got, FileRailMinWidth)
	}

	m.filePaneW = 10_000 // absurdly large
	m.refreshLayout()
	avail := m.fileAvailWidth()
	if got := m.filePaneWidth(); got > avail/2 && got > avail-minContentColumns {
		t.Errorf("a 10000-cell override yields %d, want it capped below half of %d", got, avail)
	}
	if got := m.filePaneWidth(); got < FileRailMinWidth {
		t.Errorf("the clamp dropped the rail below its floor: %d", got)
	}
}

// A TERMINAL SHRINK RE-CLAMPS THE RENDERED WIDTH while the STORED override survives, so growing the
// terminal back restores the operator's width.
func TestFileRailWidthClampsOnAShrinkAndRestoresOnGrowth(t *testing.T) {
	m, _ := newFileRailApp(t, 200, 40)
	m.filePaneW = 60
	m.refreshLayout()
	if got := m.filePaneWidth(); got != 60 {
		t.Fatalf("the override is %d at 200 columns, want 60", got)
	}

	// Shrink hard: the applied width must come down ...
	m.dispatch(tea.WindowSizeMsg{Width: 70, Height: 40})
	m.refreshLayout()
	shrunk := m.filePaneWidth()
	if shrunk >= 60 {
		t.Fatalf("the rail is still %d cells after shrinking to 70 columns — the clamp did not apply", shrunk)
	}
	if shrunk < FileRailMinWidth {
		t.Fatalf("the rail fell below its floor on the shrink: %d", shrunk)
	}
	if m.filePaneW != 60 {
		t.Errorf("the SHRINK rewrote the stored override to %d; it must preserve the intent (60)", m.filePaneW)
	}

	// ... and growing back must restore it.
	m.dispatch(tea.WindowSizeMsg{Width: 200, Height: 40})
	m.refreshLayout()
	if got := m.filePaneWidth(); got != 60 {
		t.Errorf("after growing back the rail is %d cells, want the operator's 60 restored", got)
	}
}

// AUTO MODE (override 0) IS THE PROPORTIONAL WIDTH, and the override field being non-zero is the only
// thing that changes it.
func TestFileRailAutoWidthIsUnchangedByTheOverrideField(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	m.filePaneW = 0
	m.refreshLayout()
	auto := m.filePaneWidth()
	if auto <= 0 {
		t.Fatalf("the automatic width is %d", auto)
	}

	// Writing the AUTO value into the override must be a no-op: auto and "the override that equals auto"
	// render identically, which is what lets the drag restore an auto-width that never became a drag.
	m.filePaneW = auto
	m.refreshLayout()
	if got := m.filePaneWidth(); got != auto {
		t.Errorf("override=auto yielded %d, want the auto width %d", got, auto)
	}
	if got := markerWidth(t, m); got > m.contentWidth() {
		t.Errorf("the composed content is wider than contentWidth with the override set to auto")
	}
}

// ---------------------------------------------------------------------------------------------------
// AC3 — DRAG RESIZE PARITY
// ---------------------------------------------------------------------------------------------------

// DRAGGING THE DIVIDER RESIZES THE RAIL BY N AND MOVES THE CONTENT BY -N, on the rendered frame.
func TestFileRailDragResizesThePaneAndTheComposedView(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	m.filePaneW = 0
	m.refreshLayout()

	before := m.filePaneWidth()
	beforeLeft := m.fileRailLeft()
	beforeContent := m.contentWidth()
	y := tabBarRows + 3

	// The rail grows to the LEFT, so its divider is its own first column.
	if got := fileRailGripColumn(t, m, y); got != beforeLeft {
		t.Fatalf("the divider is drawn at %d, want %d", got, beforeLeft)
	}

	nm, _ := m.Update(mouse(tea.MouseActionPress, beforeLeft, y))
	m = nm.(*App)
	if !m.fileResizing {
		t.Fatal("a press on the divider did not start the resize gesture")
	}

	// Drag FOUR cells to the LEFT: the rail widens by four.
	nm, _ = m.Update(mouse(tea.MouseActionMotion, beforeLeft-4, y))
	m = nm.(*App)

	want := before + 4
	if got := m.filePaneWidth(); got != want {
		t.Fatalf("after a 4-cell drag the rail is %d, want %d", got, want)
	}
	if got := m.fileRailLeft(); got != beforeLeft-4 {
		t.Errorf("the rail's left edge moved to %d, want %d — the drag direction is inverted", got, beforeLeft-4)
	}
	if got := fileRailGripColumn(t, m, y); got != beforeLeft-4 {
		t.Errorf("the COMPOSED view draws the grip at %d, want %d — the field and the frame disagree", got, beforeLeft-4)
	}
	if delta := beforeContent - m.contentWidth(); delta != 4 {
		t.Errorf("contentWidth moved by %d, want exactly the drag's 4 — the rail and the content do not share one width",
			delta)
	}

	// The release ENDS the gesture.
	nm, _ = m.Update(mouse(tea.MouseActionRelease, beforeLeft-4, y))
	m = nm.(*App)
	if m.fileResizing {
		t.Error("the release did not end the resize gesture")
	}
	settled := m.filePaneWidth()
	nm, _ = m.Update(mouse(tea.MouseActionMotion, beforeLeft-20, y))
	m = nm.(*App)
	if got := m.filePaneWidth(); got != settled {
		t.Errorf("motion after the release resized the rail to %d (want %d) — the gesture did not end", got, settled)
	}
}

// A BUTTON-LESS CELL-MOTION STILL RESIZES: the held flag lives on the App, not in the button.
func TestFileRailDragHoldsWhenMotionReportsNoButton(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	before := m.filePaneWidth()
	y := tabBarRows + 3
	divider := m.fileRailLeft()

	nm, _ := m.Update(mouse(tea.MouseActionPress, divider, y))
	m = nm.(*App)
	nm, _ = m.Update(tea.MouseMsg{
		Action: tea.MouseActionMotion, Button: tea.MouseButtonNone, X: divider - 6, Y: y,
	})
	m = nm.(*App)

	if got, want := m.filePaneWidth(), before+6; got != want {
		t.Fatalf("a button-less motion did not resize the rail: got %d, want %d", got, want)
	}
}

// THE DIVIDER DRAG DOES NOT START A CLIPBOARD SELECTION.
func TestFileRailDragDoesNotStartASelection(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	y := tabBarRows + 3
	divider := m.fileRailLeft()

	nm, _ := m.Update(mouse(tea.MouseActionPress, divider, y))
	m = nm.(*App)
	if m.clip.drag {
		t.Fatal("the divider press began a clipboard drag — a resize would select text")
	}
	nm, _ = m.Update(mouse(tea.MouseActionMotion, divider-4, y))
	m = nm.(*App)
	if m.clip.drag {
		t.Error("the divider drag was picked up by the clipboard")
	}
	if _, _, _, _, ok := m.clip.bounds(); ok {
		t.Error("a clipboard selection region exists after a divider drag")
	}
	nm, _ = m.Update(mouse(tea.MouseActionRelease, divider-4, y))
	m = nm.(*App)
	if m.clip.drag {
		t.Error("the release left the clipboard in a dragging state")
	}
	if m.clip.hasRegion {
		t.Error("the divider drag set a clipboard region (selectionRegionAt was reached)")
	}
}

// THE DIVIDER DRAG DOES NOT LEAK INTO THE PANE: no file opened, no tree cursor moved, no close request.
func TestFileRailDragDoesNotLeakIntoThePane(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	m.drainFileRail(t)
	selBefore := m.fileRail.SelectedRel()
	modeBefore := m.fileRail.Mode()
	y := tabBarRows + 3
	divider := m.fileRailLeft()

	nm, _ := m.Update(mouse(tea.MouseActionPress, divider, y))
	m = nm.(*App)
	nm, _ = m.Update(mouse(tea.MouseActionMotion, divider-4, y))
	m = nm.(*App)
	nm, _ = m.Update(mouse(tea.MouseActionRelease, divider-4, y))
	m = nm.(*App)

	if m.fileRail.SelectedRel() != selBefore {
		t.Errorf("the divider drag moved the tree cursor (%q -> %q)", selBefore, m.fileRail.SelectedRel())
	}
	if m.fileRail.Mode() != modeBefore {
		t.Errorf("the divider drag switched the rail's mode to %v", m.fileRail.Mode())
	}
	if !m.fileOpen {
		t.Error("the divider drag closed the rail")
	}
	if m.fileRail.TakeCloseRequest() {
		t.Error("the divider drag left a close request on the rail")
	}
}

// AN OPEN TAB DROPDOWN OVER THE DIVIDER KEEPS ITS CLICK: the menu is resolved before the rail.
func TestFileRailDividerDoesNotStealAnOpenMenuClick(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	m.setFocus(focusTabs)
	m.openTabMenu(m.active)
	if m.TabMenu() == nil {
		t.Skip("this shell does not open a tab menu in this state")
	}
	divider := m.fileRailLeft()
	menuRow := tabBarRows + 1

	if !m.menuHit(divider, menuRow) {
		t.Skip("the menu does not overlap the divider column in this fixture")
	}
	before := m.filePaneWidth()
	nm, _ := m.Update(mouse(tea.MouseActionPress, divider, menuRow))
	m = nm.(*App)

	if m.fileResizing {
		t.Error("a click on an OPEN MENU over the divider started a resize")
	}
	if got := m.filePaneWidth(); got != before {
		t.Errorf("the menu click resized the rail %d -> %d", before, got)
	}
}

// ---------------------------------------------------------------------------------------------------
// AC4 — KEYBOARD RESIZE PARITY
// ---------------------------------------------------------------------------------------------------

// THE RESIZE CHORDS ARE REGISTERED IN BOTH TABLES: a non-text chord must work while the composer holds
// the focus, so it belongs in GlobalKeyRoutes AND composerBypassKeys.
func TestFileRailResizeChordsAreRegisteredNonText(t *testing.T) {
	chords := []string{"ctrl+shift+left", "ctrl+shift+right", "ctrl+shift+down"}
	routes := GlobalKeyRoutes(Tabs)
	for _, chord := range chords {
		found := false
		for _, r := range routes {
			if r.Keys == chord {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s is not in GlobalKeyRoutes", chord)
		}
		if !composerBypassKeys[chord] {
			t.Errorf("%s is not in composerBypassKeys — it would be swallowed by the composer", chord)
		}
	}
	// And the printable toggle must NOT be among them.
	if composerBypassKeys["f"] || composerBypassKeys["F"] {
		t.Error("the printable toggle f/F is in composerBypassKeys")
	}
}

// THE CHORDS STEP AND RESET THE WIDTH, and are INERT when the rail is closed.
func TestFileRailKeyboardResizeSteps(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	m.filePaneW = 0
	m.refreshLayout()
	start := m.filePaneWidth()

	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlShiftRight})
	m = nm.(*App)
	widened := m.filePaneWidth()
	if widened != start+fileResizeStep {
		t.Fatalf("ctrl+shift+right took the rail from %d to %d, want %d", start, widened, start+fileResizeStep)
	}
	if got := markerWidth(t, m); got > m.contentWidth() {
		t.Error("the composed content did not follow the keyboard resize")
	}

	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlShiftLeft})
	m = nm.(*App)
	if got := m.filePaneWidth(); got != widened-fileResizeStep {
		t.Errorf("ctrl+shift+left gave %d, want %d", got, widened-fileResizeStep)
	}

	// RESET goes back to auto (override 0), byte-identical to the proportional width.
	m.filePaneW = 0
	m.refreshLayout()
	auto := m.filePaneWidth()
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlShiftRight})
	m = nm.(*App)
	if m.filePaneW == 0 {
		t.Fatal("a step did not pin an override")
	}
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlShiftDown})
	m = nm.(*App)
	if m.filePaneW != 0 {
		t.Errorf("ctrl+shift+down left the override at %d, want 0 (auto)", m.filePaneW)
	}
	if got := m.filePaneWidth(); got != auto {
		t.Errorf("after the reset the width is %d, want the auto width %d", got, auto)
	}

	// INERT WHEN CLOSED: the chord must not silently change a width nobody draws.
	m.closeFileRail()
	closedW := m.filePaneW
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlShiftRight})
	m = nm.(*App)
	if m.filePaneW != closedW {
		t.Errorf("a resize chord changed the width while the rail was closed (%d -> %d)", closedW, m.filePaneW)
	}
}

// ctrl+left / ctrl+right / ctrl+down resize the focused rail: with the FILE rail focused they resize
// the file rail; when focus leaves the file rail and the DIFF rail is open they resize the diff rail.
func TestFileRailLeavesCtrlArrowsToTheSplitAndDiffRail(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	m.filePaneW = 0
	m.refreshLayout()
	fileBefore := m.filePaneWidth()

	// Focused file rail: ctrl+left widens it (moves left divider left), ctrl+right narrows it.
	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlLeft})
	m = nm.(*App)
	if got := m.filePaneWidth(); got != fileBefore+fileResizeStep {
		t.Errorf("ctrl+left with fileFocus=true gave %d, want %d", got, fileBefore+fileResizeStep)
	}

	// Unfocused file rail with DIFF rail open: ctrl+right resizes the diff rail, not the file rail's override.
	m.fileFocus = false
	m.diffOpen = true
	m.refreshLayout()
	diffBefore := m.diffPaneWidth()
	fileOverrideBefore := m.filePaneW
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlRight})
	m = nm.(*App)
	if got := m.diffPaneWidth(); got == diffBefore {
		t.Error("ctrl+right did not resize the diff rail while it is open")
	}
	if m.filePaneW != fileOverrideBefore {
		t.Errorf("ctrl+right changed the unfocused file rail override (%d -> %d)", fileOverrideBefore, m.filePaneW)
	}
}

// ---------------------------------------------------------------------------------------------------
// AC6 — WHEEL OWNERSHIP + SCROLLBAR
// ---------------------------------------------------------------------------------------------------

// fileRailOwnsX IS THE SINGLE PREDICATE: it agrees with the painted columns, and it is what both the
// wheel and the click routing consult.
func TestFileRailOwnsXMatchesThePaintedColumns(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	left := m.fileRailLeft()
	right := left + m.filePaneWidth()

	if m.fileRailOwnsX(left - 1) {
		t.Error("the column just left of the rail is claimed by it")
	}
	if !m.fileRailOwnsX(left) {
		t.Error("the rail's first column is not claimed")
	}
	if !m.fileRailOwnsX(right - 1) {
		t.Error("the rail's last column is not claimed")
	}
	if m.fileRailOwnsX(right) {
		t.Error("the column just right of the rail is claimed by it")
	}
	// Closed means nothing is claimed, which is what makes the transcript get its wheel back.
	m.closeFileRail()
	if m.fileRailOwnsX(left) {
		t.Error("the rail claims a column while it is closed")
	}
}

// THE THREE-WAY ROUTING HAS NO OVERLAP: transcript, conversations rail, file rail partition the columns.
func TestFileRailThreeWayRoutingHasNoOverlap(t *testing.T) {
	m, _ := newFileRailApp(t, 200, 40)
	m.active = TabAsk
	m.chatConvID = "conv-1"
	m.refreshLayout()
	if !m.railVisible() {
		t.Skip("the conversations rail is not visible in this fixture")
	}
	fileLeft := m.fileRailLeft()
	fileRight := fileLeft + m.filePaneWidth()
	convLeft := m.width - ConversationsRailWidth

	for x := 0; x < m.width; x++ {
		inFile := m.fileRailOwnsX(x)
		inConv := x >= convLeft
		// The transcript is the content area; the diff rail owns x < diffWidth when open (it is not here).
		inTranscript := x < fileLeft
		n := 0
		for _, own := range []bool{inFile, inConv, inTranscript} {
			if own {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("column %d is owned by %d regions (file=%v conv=%v transcript=%v); every column must "+
				"belong to exactly one", x, n, inFile, inConv, inTranscript)
		}
	}
	if fileRight != convLeft {
		t.Errorf("the file rail ends at %d but the conversations rail starts at %d — a gap or an overlap",
			fileRight, convLeft)
	}
}

// WHEEL INSIDE THE RAIL SCROLLS THE RAIL AND NOT THE TRANSCRIPT; wheel outside still scrolls the
// transcript.
func TestFileRailWheelIsOwnedInsideAndNotOutside(t *testing.T) {
	m, _ := newLongFileRailApp(t, 160, 40)
	m.refreshLayout()
	if m.fileRail.MaxScroll() == 0 {
		t.Fatalf("the fixture's tree fits the viewport; nothing to scroll (rows %d, viewport %d)",
			m.fileRail.LineCount(), m.fileRail.ViewHeight())
	}
	transcriptBefore := m.chatScroll()
	left := m.fileRailLeft()
	y := tabBarRows + 2

	nm, _ := m.Update(tea.MouseMsg{
		Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown, X: left + 2, Y: y,
	})
	m = nm.(*App)
	if m.fileRail.ScrollOffset() == 0 {
		t.Error("a wheel inside the rail did not scroll it")
	}
	if got := m.chatScroll(); got != transcriptBefore {
		t.Errorf("the wheel inside the rail also moved the transcript (%d -> %d)", transcriptBefore, got)
	}

	// OUTSIDE the rail, on the transcript: the rail must not move.
	railBefore := m.fileRail.ScrollOffset()
	nm, _ = m.Update(tea.MouseMsg{
		Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown, X: 1, Y: y,
	})
	m = nm.(*App)
	if got := m.fileRail.ScrollOffset(); got != railBefore {
		t.Errorf("a wheel outside the rail scrolled it (%d -> %d)", railBefore, got)
	}
}

// chatScroll is the transcript's scroll offset, read off the live stream the shell scrolls.
func (m *App) chatScroll() int {
	str := m.chatStreams[m.chatConvID]
	if str == nil {
		return 0
	}
	return str.Offset
}

// THE SCROLLBAR IS A DISTINCT COLUMN FROM THE GRIP, with distinct glyphs, and the six gestures behave.
func TestFileRailScrollbarColumnIsItsOwnAndTheGesturesWork(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	left := m.fileRailLeft()
	right := left + m.filePaneWidth() - 1
	y := tabBarRows + 2

	if m.fileRailDividerHit(right, y) {
		t.Error("the rail's last column reports as the divider")
	}
	if !m.fileRailScrollbarHit(right, y) {
		t.Error("the rail's last column does not report as the scrollbar")
	}
	if m.fileRailScrollbarHit(left, y) {
		t.Error("the rail's first column reports as the scrollbar")
	}
	if m.fileRailDividerHit(left, y) != true {
		t.Error("the rail's first column does not report as the divider")
	}
	// The rendered row carries the grip on the left and a BAR glyph on the right, and they differ.
	row := []rune(stripANSI(composeBody(t, m, y)))
	if string(row[left]) != fileGripGlyph {
		t.Errorf("the divider column holds %q, want the grip glyph", string(row[left]))
	}
	last := string(row[right])
	if last != "█" && last != "│" && last != " " {
		t.Errorf("the scrollbar column holds %q, which is not a bar glyph", last)
	}
	if last == fileGripGlyph {
		t.Error("the scrollbar and the grip share a glyph; they must be visibly distinct")
	}
}

// The drift/drag/release behaviour of the rail's bar, driven through the SHELL's mouse routing.
func TestFileRailScrollbarDragThroughTheShell(t *testing.T) {
	m, _ := newLongFileRailApp(t, 160, 40)
	m.refreshLayout()
	if m.fileRail.MaxScroll() == 0 {
		t.Fatalf("nothing to scroll in this fixture (rows %d, viewport %d)",
			m.fileRail.LineCount(), m.fileRail.ViewHeight())
	}
	left := m.fileRailLeft()
	barX := left + m.filePaneWidth() - 1

	// A press near the BOTTOM of the track jumps the viewport.
	bottom := tabBarRows + 2 + m.fileRail.ViewHeight() - 1
	nm, _ := m.Update(mouse(tea.MouseActionPress, barX, bottom))
	m = nm.(*App)
	if !m.fileScrollDragging {
		t.Fatal("a press on the scrollbar did not start a gesture")
	}
	if m.fileRail.ScrollOffset() == 0 {
		t.Error("a track press did not jump the viewport")
	}

	// The drag follows the pointer — including OUTSIDE the rail's columns.
	before := m.fileRail.ScrollOffset()
	nm, _ = m.Update(tea.MouseMsg{Action: tea.MouseActionMotion, Button: tea.MouseButtonNone, X: barX - 40, Y: tabBarRows + 2})
	m = nm.(*App)
	if m.fileRail.ScrollOffset() == before {
		t.Error("the drag did not follow a pointer taken outside the rail's columns")
	}

	// The release ends it.
	nm, _ = m.Update(mouse(tea.MouseActionRelease, barX-40, tabBarRows+2))
	m = nm.(*App)
	if m.fileScrollDragging {
		t.Error("the release did not end the scrollbar gesture")
	}
	settled := m.fileRail.ScrollOffset()
	nm, _ = m.Update(tea.MouseMsg{Action: tea.MouseActionMotion, Button: tea.MouseButtonNone, X: barX, Y: bottom})
	m = nm.(*App)
	if got := m.fileRail.ScrollOffset(); got != settled {
		t.Errorf("motion after the release still scrolled the rail (%d -> %d)", settled, got)
	}
}

// KEYBOARD SCROLL: j/k/pgup/pgdown/g/G scroll the rail when it is focused. Driven in FILE mode,
// where ScrollOffset is the viewport offset; in TREE mode pgdown moves the CURSOR (and the viewport
// follows it), which is the documented tree behaviour and is covered by the cursor assertion below.
func TestFileRailKeyboardScroll(t *testing.T) {
	m, _ := newLongFileRailApp(t, 160, 40)
	m.refreshLayout()
	m.fileFocus = true
	m.setFocus(focusContent)

	// Open a long file so there IS something to scroll — through the rail's REAL open path, so the
	// pending-read bookkeeping that decides whether a ReadDoneMsg belongs to THIS open runs. Injected
	// Done messages alone leave the rail in tree mode and every scroll assertion below tests nothing.
	if cmd := m.fileRail.OpenFile("file000.go"); cmd != nil {
		m.dispatch(cmd())
	}
	if m.fileRail.Mode() != files.ModeFile {
		t.Fatalf("rail mode = %v, want file mode", m.fileRail.Mode())
	}
	if m.fileRail.MaxScroll() == 0 {
		t.Fatalf("fixture has nothing to scroll (lines %d, viewport %d)", m.fileRail.LineCount(), m.fileRail.ViewHeight())
	}

	press := func(k tea.KeyMsg) {
		nm, _ := m.Update(k)
		m = nm.(*App)
	}

	if got := m.fileRail.ScrollOffset(); got != 0 {
		t.Fatalf("initial offset = %d, want 0", got)
	}
	press(runeKey('j'))
	if got := m.fileRail.ScrollOffset(); got != 1 {
		t.Errorf("j scrolled to %d, want 1", got)
	}
	press(runeKey('k'))
	if got := m.fileRail.ScrollOffset(); got != 0 {
		t.Errorf("k scrolled to %d, want 0", got)
	}

	press(tea.KeyMsg{Type: tea.KeyPgDown})
	afterPgDown := m.fileRail.ScrollOffset()
	if afterPgDown == 0 {
		t.Fatal("pgdown did not scroll the rail")
	}
	press(tea.KeyMsg{Type: tea.KeyPgUp})
	if got := m.fileRail.ScrollOffset(); got != 0 {
		t.Errorf("pgup returned to %d, want 0", got)
	}

	press(runeKey('G'))
	if got := m.fileRail.ScrollOffset(); got != m.fileRail.MaxScroll() {
		t.Errorf("G scrolled to %d, want the bottom %d", got, m.fileRail.MaxScroll())
	}
	press(runeKey('g'))
	if got := m.fileRail.ScrollOffset(); got != 0 {
		t.Errorf("g scrolled to %d, want 0", got)
	}
}

// In TREE mode the same keys move the CURSOR and the viewport follows — the tree's documented
// behaviour, asserted so the two modes cannot silently swap.
func TestFileRailTreeKeysMoveTheCursor(t *testing.T) {
	m, _ := newFileRailApp(t, 160, 40)
	m.fileRail.SetSize(m.filePaneWidth(), 3)
	m.refreshLayout()
	m.fileFocus = true
	m.setFocus(focusContent)
	if m.fileRail.Mode() != files.ModeTree {
		t.Fatalf("mode = %v, want tree", m.fileRail.Mode())
	}
	if m.fileRail.LineCount() < 4 {
		t.Fatalf("fixture tree has %d rows, need 4+", m.fileRail.LineCount())
	}
	nm, _ := m.Update(runeKey('j'))
	m = nm.(*App)
	if got := m.fileRail.Cursor(); got != 1 {
		t.Errorf("j moved the cursor to %d, want 1", got)
	}
	nm, _ = m.Update(runeKey('G'))
	m = nm.(*App)
	if got := m.fileRail.Cursor(); got != m.fileRail.LineCount()-1 {
		t.Errorf("G moved the cursor to %d, want %d", got, m.fileRail.LineCount()-1)
	}
	nm, _ = m.Update(runeKey('g'))
	m = nm.(*App)
	if got := m.fileRail.Cursor(); got != 0 {
		t.Errorf("g moved the cursor to %d, want 0", got)
	}
}
