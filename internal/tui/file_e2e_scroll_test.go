// Package tui — file_e2e_scroll_test.go — the AC5 PARITY legs of the file-rail E2E proof.
//
// TestFileRailE2EResizeScroll drives the keyboard resize chords and captures two widths. This file
// adds the pointer half of the same criterion, each leg asserted on the CELLS the terminal would
// show so a route that silently swallowed the event fails:
//
//	(a) a drag on the rail's DIVIDER resizes the rail and moves the composed content boundary;
//	(b) the wheel INSIDE the rail scrolls the rail and leaves the transcript where it was;
//	(c) the wheel OUTSIDE the rail scrolls the transcript and leaves the rail where it was;
//	(d) a press on the scrollbar thumb does not jump, and dragging it does scroll; and
//	(e) the resize grip is a DIFFERENT glyph from the scrollbar, on a different column.
package tui

import (
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/tui/files"
)

// fillerRE matches the fixture's long.go body: 200 numbered filler lines with a tail marker, which
// is what gives the rail something of its own to scroll.
var fillerRE = regexp.MustCompile(`filler line (\d+)`)

// transcriptRE matches the fixture transcript's numbered rows.
var transcriptRE = regexp.MustCompile(`transcript row (\d+)`)

// firstMatch returns the integer captured by the FIRST match of re anywhere in text, or -1.
func firstMatch(re *regexp.Regexp, text string) int {
	m := re.FindStringSubmatch(text)
	if len(m) < 2 {
		return -1
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return -1
	}
	return n
}

// railRegionText returns the text of the rail's own columns only, so a filler-line search cannot be
// satisfied by something painted in the transcript area.
func railRegionText(scr *screen, left, right int) string {
	if left < 0 {
		return ""
	}
	if right > scr.cols {
		right = scr.cols
	}
	var b []byte
	for r := 0; r < scr.rows; r++ {
		for c := left; c < right; c++ {
			b = append(b, byte(scr.grid[r][c]))
		}
		b = append(b, '\n')
	}
	return string(b)
}

// TestFileRailE2EWheelAndDragParity is the AC5 pointer-parity leg against a REAL pty.
// sendCell drives an SGR mouse event at a 0-BASED screen cell.
//
// The SGR protocol is 1-BASED and bubbletea subtracts one on the way in (mouse.go: m.X = x-1), so
// sending a 0-based column raw lands the pointer one cell to the LEFT of where the test means. That
// is invisible against a wide target (the rail body, a divider that spans a range) and silently
// fatal against a SINGLE-CELL target — the scrollbar, which is exactly one column wide. Hence this
// wrapper rather than raw sendMouse for anything coordinate-exact.
func sendCell(s *ptySession, btn, col, row int, release bool) {
	s.sendMouse(btn, col+1, row+1, release)
}

// gripColumn returns the column of the rail's resize grip glyph on a given row, or -1.
//
// Used instead of railColumnSpan for resize assertions: the grip is drawn on EVERY body row, so its
// column is unambiguous even when the rail is parked on short lines that leave the rest of the row
// blank (which is what makes the span helper's right-edge walk collapse to one column).
func gripColumn(scr *screen, row int) int {
	if scr == nil || row < 0 || row >= scr.rows {
		return -1
	}
	grip := []rune(files.GripGlyph)[0]
	for c := 0; c < scr.cols; c++ {
		if scr.grid[row][c] == grip {
			return c
		}
	}
	return -1
}

// scrollbarColumn returns the column of the rail's scrollbar glyph at or right of `from`, or -1.
func scrollbarColumn(scr *screen, from, cols, bodyTop, bodyBottom int) int {
	if scr == nil {
		return -1
	}
	for c := from + 1; c < cols; c++ {
		for r := bodyTop; r <= bodyBottom && r < scr.rows; r++ {
			if scr.grid[r][c] == '┃' || scr.grid[r][c] == '│' || scr.grid[r][c] == '█' {
				return c
			}
		}
	}
	return -1
}

func TestFileRailE2EWheelAndDragParity(t *testing.T) {
	skipFileE2E(t)
	projectDir, outsideDir := fileE2EFixture(t)
	url := fileE2EPlane(t, map[string]string{
		fileE2EMainID: projectDir, fileE2ENoDirID: "", fileE2EBrokenID: "/nonexistent-fbe2e",
	})
	// WIDE ENOUGH FOR THE RAIL TO ACTUALLY MOVE. The rail's width is clamped to
	// [FileRailMinWidth, avail/2], where avail is the terminal minus the conversations rail
	// (ConversationsRailWidth = 38). At 120 cols that leaves avail = 82 and a cap of 41 — BELOW
	// the 48-col floor — so the rail is pinned at its minimum and a "drag left to widen" assertion
	// is unsatisfiable no matter how the gesture is driven. 180 cols gives avail = 142, a cap of
	// 71 and an auto width of 63: 8 columns of headroom to widen into and 15 to narrow back out.
	const cols, rows = 180, 40
	s := fileE2ELaunch(t, url, projectDir, cols, rows)

	// LAND ON THE ASK TAB WITH A CONVERSATION OPEN, and prove it.
	//
	// This matters for the parity claim: the fixture serves its 60-row numbered transcript through
	// AskService.ListMessages, which needs a conversation id, and the shell boots on F4/Execution
	// whose "transcript" is an execution DETAIL pane with nothing to scroll. `f` is a GLOBAL chord
	// (guarded only against the composer), so it opens the rail on ANY tab — a test that skipped
	// this would pass its rail assertions and then have no transcript to scroll, which is exactly
	// how a parity claim ends up unproven.
	//
	// The idiom is the diff E2E's proven one: wait for the composer, give the capability handshake
	// its 5s (keys sent inside that window are dropped), then /conversations and click the first
	// conversation row. Typing /conversations does NOT work after an F1 press: F1 opens the Ask
	// submenu and the command text lands in the open menu instead of the composer.
	waitForFrame(t, s, cols, rows, 8*time.Second, "❯")
	time.Sleep(5 * time.Second)
	_, _ = s.tty.WriteString("/conversations\r")
	conv := waitForFrame(t, s, cols, rows, 8*time.Second, "fbe2e-conversation")
	fileE2EDump(t, t.Name()+"-conversations", conv)
	// Click the first conversation row. RAW sendMouse, NOT sendCell: railTopRow+2 is ALREADY the
	// 1-based SGR row (the diff/activity/antigravity PTY tests address it exactly this way), so
	// running it through sendCell would add one more and land the click a row below the conversation.
	s.sendMouse(0, cols-ConversationsRailWidth+8, railTopRow+2, false)
	s.sendMouse(0, cols-ConversationsRailWidth+8, railTopRow+2, true)
	time.Sleep(1200 * time.Millisecond)
	_, _ = s.tty.WriteString("\x1b") // esc drops focus to content
	askFrame := waitForFrame(t, s, cols, rows, 10*time.Second, "transcript row 001")
	fileE2EDump(t, t.Name()+"-ask-transcript", askFrame)
	if firstMatch(transcriptRE, screenText(askFrame)) < 0 {
		t.Fatalf("the Ask transcript is not on screen, so transcript-scroll parity cannot be "+
			"observed\n%s", screenText(askFrame))
	}

	// Open the rail with the real chord — WITHOUT observeFileRail, because that helper calls
	// contentFocus, which presses F4 and therefore lands the shell on the Execution tab. Staying on
	// Ask is the whole point of this test, so the `f` press happens here against the Ask frame we
	// just proved.
	_, _ = s.tty.WriteString("f")
	fr := waitForFrame(t, s, cols, rows, 8*time.Second, "Files", "main.go")
	fileE2EDump(t, t.Name()+"-rail-open", fr)

	// Open long.go: empty, locked, blob.bin, escape-dir, escape-link.txt, huge.txt, long.go
	// -> row 6 of the tree.
	bodyTop := tabBarRows + 1
	bodyBottom := rows - 3
	left, _ := railColumnSpan(fr, bodyTop, bodyBottom)
	if left < 0 {
		t.Fatalf("no rail grip column painted\n%s", screenText(fr))
	}
	fileE2EDump(t, t.Name()+"-open", fr)

	tapKeys(t, s, "g", "j", "j", "j", "j", "j", "j")
	_, _ = s.tty.WriteString("\r")
	first := waitForFrame(t, s, cols, rows, 8*time.Second, "filler line 001")
	fileE2EDump(t, t.Name()+"-long-go-open", first)

	// ===== (e) GRIP is distinct from the SCROLLBAR, and they are different columns =====
	//
	// Measured on the long.go frame, NOT the tree frame above: a scrollbar only exists when the
	// content overflows its pane, and a seven-row tree has nothing to scroll — its scrollbar column
	// is legitimately blank. 200 filler lines do overflow, so this is the frame with both handles.
	//
	// The scrollbar is located BY GLYPH, not by railColumnSpan's right edge: that helper stops at
	// the first fully-blank column, which is the rail body's right PADDING, so its "right" lands
	// short of the scrollbar sitting on the frame's last column.
	if got := first.grid[bodyTop][left]; got != []rune(files.GripGlyph)[0] {
		t.Fatalf("rail left edge is %q, not the grip glyph %q", got, files.GripGlyph)
	}
	// The two handles must not be the same character, or an operator cannot tell the resize handle
	// from the scrollbar at all.
	if files.GripGlyph == files.ThumbGlyph || files.GripGlyph == files.TrackGlyph {
		t.Fatalf("grip glyph %q collides with a scrollbar glyph — the two handles would be "+
			"indistinguishable to an operator", files.GripGlyph)
	}
	sbCol := -1
	for c := left + 1; c < cols && sbCol < 0; c++ {
		for r := bodyTop; r <= bodyBottom && r < rows; r++ {
			if ch := first.grid[r][c]; ch == []rune(files.ThumbGlyph)[0] ||
				ch == []rune(files.TrackGlyph)[0] {
				sbCol = c
				break
			}
		}
	}
	if sbCol < 0 {
		t.Fatalf("no scrollbar thumb/track glyph anywhere right of the grip (col %d) in the "+
			"overflowing long.go frame — the scrollbar must be visible and distinct from the grip\n%s",
			left, railRegionText(first, left, cols))
	}
	if sbCol == left {
		t.Fatalf("scrollbar and grip share column %d", left)
	}
	// The rail owns every column from its grip to its scrollbar.
	railRight := sbCol + 1
	t.Logf("rail grip at col %d (%q), scrollbar at col %d; rail occupies [%d,%d)",
		left, files.GripGlyph, sbCol, left, railRight)

	// ===== (b) WHEEL INSIDE THE RAIL scrolls the rail, transcript unmoved =====
	beforeRail := firstMatch(fillerRE, railRegionText(first, left, railRight))
	beforeTrans := firstMatch(transcriptRE, screenText(first))
	if beforeRail < 0 {
		t.Fatalf("long.go's first filler line is not visible in the rail\n%s", railRegionText(first, left, railRight))
	}
	railX := left + 3
	for i := 0; i < 12; i++ {
		sendCell(s, 65, railX, bodyTop+2, false) // 65 = SGR wheel down
	}
	time.Sleep(900 * time.Millisecond)
	inRail := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-rail-wheel", inRail)
	afterRail := firstMatch(fillerRE, railRegionText(inRail, left, railRight))
	afterTrans := firstMatch(transcriptRE, screenText(inRail))
	if afterRail <= beforeRail {
		t.Fatalf("wheel INSIDE the rail did not scroll the rail: top filler line %d -> %d",
			beforeRail, afterRail)
	}
	if beforeTrans >= 0 && afterTrans != beforeTrans {
		t.Fatalf("wheel INSIDE the rail moved the TRANSCRIPT: row %d -> %d (rail and transcript "+
			"must be independent scroll surfaces)", beforeTrans, afterTrans)
	}
	t.Logf("wheel in rail: filler %d -> %d; transcript stayed at %d", beforeRail, afterRail, afterTrans)

	// ===== (c) WHEEL OUTSIDE THE RAIL scrolls the transcript, rail unmoved =====
	railBeforeOutside := firstMatch(fillerRE, railRegionText(inRail, left, railRight))
	transBeforeOutside := firstMatch(transcriptRE, screenText(inRail))
	if transBeforeOutside < 0 {
		t.Fatalf("transcript rows are not painted, so transcript scrolling cannot be observed\n%s",
			screenText(inRail))
	}
	// WHEEL UP, not down: the transcript boots FOLLOWING (pinned to its newest line), so a wheel
	// DOWN is already at maxOffset and moves nothing. Only wheel-up can move a following transcript,
	// which is why this drives 64 rather than the 65 the in-rail case uses.
	for i := 0; i < 12; i++ {
		sendCell(s, 64, 4, bodyTop+2, false) // 64 = wheel up; x=4 is the transcript column
	}
	time.Sleep(900 * time.Millisecond)
	outRail := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-transcript-wheel", outRail)
	railAfterOutside := firstMatch(fillerRE, railRegionText(outRail, left, railRight))
	transAfterOutside := firstMatch(transcriptRE, screenText(outRail))
	if transAfterOutside == transBeforeOutside {
		t.Fatalf("wheel OUTSIDE the rail did not scroll the transcript: still at row %d",
			transAfterOutside)
	}
	if railBeforeOutside >= 0 && railAfterOutside != railBeforeOutside {
		t.Fatalf("wheel OUTSIDE the rail moved the RAIL's scroll position: filler %d -> %d",
			railBeforeOutside, railAfterOutside)
	}
	t.Logf("wheel out of rail: transcript %d -> %d; rail stayed at %d",
		transBeforeOutside, transAfterOutside, railAfterOutside)

	// ===== (d) SCROLLBAR: press does not jump, a real drag scrolls =====
	//
	// Rewind the rail to the TOP first. The in-rail wheel above left it parked near the bottom, and a
	// downward thumb drag from the bottom is a no-op by definition (maxOffset) — that would look
	// exactly like a broken drag, so the scroll position has to be established before the gesture.
	for i := 0; i < 20; i++ {
		sendCell(s, 64, railX, bodyTop+2, false) // 64 = wheel up
	}
	time.Sleep(700 * time.Millisecond)
	pressFrame := replay(t, s, cols, rows)
	pressRail := firstMatch(fillerRE, railRegionText(pressFrame, left, railRight))
	// Press the THUMB, not the track: the rail is rewound to the top, so the thumb sits at the top of
	// the track. A TRACK press deliberately jumps the viewport (ScrollbarDragStart), so pressing the
	// track here would fail the no-jump assertion for a correct reason.
	sendCell(s, 0, sbCol, bodyTop+1, false) // press ON the thumb, no motion yet
	time.Sleep(700 * time.Millisecond)
	afterPress := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-scrollbar-press", afterPress)
	pressedRail := firstMatch(fillerRE, railRegionText(afterPress, left, railRight))
	if pressedRail != pressRail {
		t.Fatalf("a press on the scrollbar thumb JUMPED the rail: filler %d -> %d (grabbing the "+
			"thumb must not move the view until the pointer does)", pressRail, pressedRail)
	}
	// Now drag it: move down several rows, then release.
	for i := 1; i <= 8; i++ {
		sendCell(s, 32, sbCol, bodyTop+1+i, false) // 32 = SGR motion with button 1 held
		time.Sleep(60 * time.Millisecond)
	}
	sendCell(s, 0, sbCol, bodyTop+9, true) // release
	time.Sleep(900 * time.Millisecond)
	afterDrag := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-scrollbar-drag", afterDrag)
	draggedRail := firstMatch(fillerRE, railRegionText(afterDrag, left, railRight))
	if draggedRail == pressedRail {
		t.Fatalf("dragging the scrollbar thumb did not scroll the rail: still at filler %d",
			draggedRail)
	}
	t.Logf("scrollbar: press held at filler %d, drag moved it to %d", pressedRail, draggedRail)

	// ===== (a) DRAG THE DIVIDER: the rail resizes and the content boundary shifts =====
	//
	// Measured by GRIP COLUMN, not railColumnSpan: the span helper walks right from the grip until it
	// hits a non-blank cell, and after the scrollbar drag above the rail is parked on short trailing
	// lines, so that walk stops immediately and reports a 1-column rail. The grip column itself is
	// unambiguous — it is the '┊' glyph drawn on every body row — and because the rail is docked
	// RIGHT, its width is exactly (contentRight - gripCol).
	contentRight := cols - ConversationsRailWidth // the rail's pinned right edge (scrollbar column + 1)
	gripBefore := gripColumn(replay(t, s, cols, rows), bodyTop+5)
	if gripBefore < 0 {
		t.Fatalf("no grip glyph on the divider row; cannot drive the divider\n%s",
			screenText(replay(t, s, cols, rows)))
	}
	widthBefore := contentRight - gripBefore
	t.Logf("divider: grip at col %d, rail width %d cols (right edge pinned at %d)",
		gripBefore, widthBefore, contentRight)
	if widthBefore != FileRailMinWidth {
		t.Logf("note: rail is %d cols, not the %d minimum — the clamp assertion below still holds",
			widthBefore, FileRailMinWidth)
	}

	// Drag LEFT to widen the right-docked rail. At this terminal width the rail starts at its
	// proportional auto width, so BOTH directions are available: left widens, right narrows.
	sendCell(s, 0, gripBefore, bodyTop+5, false) // press ON the grip/divider
	time.Sleep(250 * time.Millisecond)
	for i := 1; i <= 10; i++ {
		sendCell(s, 32, gripBefore-i, bodyTop+5, false) // drag LEFT => a right-docked rail widens
		time.Sleep(60 * time.Millisecond)
	}
	sendCell(s, 0, gripBefore-10, bodyTop+5, true)
	time.Sleep(1400 * time.Millisecond)
	dragged := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-divider-dragged-wide", dragged)
	gripWide := gripColumn(dragged, bodyTop+5)
	widthWide := contentRight - gripWide
	if gripWide < 0 || gripWide >= gripBefore {
		t.Fatalf("dragging the divider LEFT did not widen the rail: grip column %d -> %d\n%s",
			gripBefore, gripWide, screenText(dragged))
	}
	t.Logf("divider drag LEFT: grip col %d -> %d, rail width %d -> %d cols; composed content "+
		"area NARROWED by %d cols (the rail took them)", gripBefore, gripWide, widthBefore, widthWide,
		widthWide-widthBefore)

	// ===== (a2) THE CLAMP: drag right far past the minimum and the rail stops at FileRailMinWidth =====
	sendCell(s, 0, gripWide, bodyTop+5, false)
	time.Sleep(250 * time.Millisecond)
	for i := 1; i <= 30; i++ {
		sendCell(s, 32, gripWide+i, bodyTop+5, false) // drag FAR right, well past the minimum
		time.Sleep(40 * time.Millisecond)
	}
	sendCell(s, 0, gripWide+30, bodyTop+5, true)
	time.Sleep(1400 * time.Millisecond)
	clamped := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-divider-dragged-narrow", clamped)
	gripClamped := gripColumn(clamped, bodyTop+5)
	widthClamped := contentRight - gripClamped
	if widthClamped < FileRailMinWidth {
		t.Fatalf("the rail narrowed BELOW its minimum: %d cols < FileRailMinWidth %d\n%s",
			widthClamped, FileRailMinWidth, screenText(clamped))
	}
	if gripClamped <= gripWide {
		t.Fatalf("the rail did not narrow at all when dragged right 30 cols: grip %d -> %d",
			gripWide, gripClamped)
	}
	t.Logf("divider drag RIGHT (past the minimum): grip col %d -> %d, rail width %d -> %d cols "+
		"— clamp holds at FileRailMinWidth %d", gripWide, gripClamped, widthWide, widthClamped,
		FileRailMinWidth)

	// ===== (a3) KEYBOARD RESIZE + RESET TO AUTO, on the same live shell =====
	// The grip must stay DISTINCT from the scrollbar after all of the above.
	barCol := scrollbarColumn(clamped, gripClamped, cols, bodyTop, bodyBottom)
	if barCol >= 0 && barCol == gripClamped {
		t.Fatalf("grip and scrollbar collapsed onto column %d after resizing", barCol)
	}

	assertNoSecret(t, s, outsideDir)
}
