package tui

// filerail.go — the shell half of the right-side FILE RAIL: its geometry (width, left column, the
// single clamp), the open/close toggle, the keyboard/mouse ownership rules, and the three-way column
// routing between the Ask transcript, the conversations rail and this rail.
//
// The CONTENT (tree, file viewport, scrolling) lives in internal/tui/files; this file never renders a
// tree row. The layout order left→right is:
//
//	[diff rail] [content] [FILE RAIL] [conversations rail]
//
// so the file rail sits INSIDE the content area, immediately left of the conversations rail, and both
// can be open at once.

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/beardedparrott/orchicon/internal/tui/files"
)

// FileRailMinWidth is the file rail's MINIMUM width (cells). The same floor as the diff rail, so the
// two rails feel identical when the operator resizes either.
const FileRailMinWidth = DiffRailMinWidth

// fileRailAutoShare is the share of the available columns the rail takes when the operator has set no
// override.
const fileRailAutoShare = 45

// fileResizeStep is how many cells one keyboard resize chord moves the rail — the diff rail's step, so
// ctrl+shift+← and ctrl+← move their rails by the same amount.
const fileResizeStep = diffResizeStep

// fileRailOpen reports whether the rail is on screen. It needs an open pane AND a terminal wide enough
// to hold it; the rail is not allowed to eat the content column entirely.
func (m *App) fileRailOpen() bool { return m.fileOpen && m.fileRail != nil && m.fileRailFits() }

// fileRailFits reports whether the terminal is wide enough for the rail to be shown at all. Below this
// the rail is HIDDEN WITH A NOTICE rather than painted at a width that would leave no content.
func (m *App) fileRailFits() bool {
	avail := m.fileAvailWidth()
	return avail >= FileRailMinWidth+minContentColumns
}

// minContentColumns is the narrowest the content column may be squeezed to by the file rail.
const minContentColumns = 20

// fileAvailWidth is the column budget the file rail and the content column share: the terminal, less
// the conversations rail and less the DIFF RAIL when it is open. Both rails are inside this budget, so
// opening one narrows the other's ceiling rather than overflowing the frame.
func (m *App) fileAvailWidth() int {
	avail := m.width
	if avail < 1 {
		avail = FileRailMinWidth * 2
	}
	if m.railVisible() {
		avail -= ConversationsRailWidth
	}
	if m.diffOpen && m.diffPane != nil {
		avail -= m.diffPaneWidth()
	}
	if avail < 1 {
		avail = 1
	}
	return avail
}

// clampFilePaneWidth is THE file rail's width clamp — the floor and the cap live in this one function
// and nowhere else, so neither an override nor the auto path can invent a third rule. A terminal
// SHRINK re-clamps the APPLIED width on every read; the stored override (m.filePaneW) is left alone so
// growing the terminal back restores the operator's chosen width.
func (m *App) clampFilePaneWidth(width int) int {
	avail := m.fileAvailWidth()
	if width < FileRailMinWidth {
		width = FileRailMinWidth
	}
	if max := avail / 2; width > max {
		width = max
	}
	// The floor wins over the half-terminal cap on a narrow terminal, and the content column keeps its
	// minimum: the rail never becomes the whole screen.
	if max := avail - minContentColumns; width > max && max > 0 {
		width = max
	}
	if width < FileRailMinWidth {
		width = FileRailMinWidth
	}
	return width
}

// filePaneAutoWidth is the PROPORTIONAL width the rail gets when the operator has set no override.
func (m *App) filePaneAutoWidth() int {
	return m.clampFilePaneWidth(m.fileAvailWidth() * fileRailAutoShare / 100)
}

// filePaneWidth is the rail's APPLIED width for the current terminal: the override when set, the
// proportional width otherwise, clamped in exactly one place. Every consumer — contentWidth,
// refreshLayout, the SetSize call, the mouse hit-tests, the selection-region guard — reads THIS.
func (m *App) filePaneWidth() int {
	w := m.filePaneAutoWidth()
	if m.filePaneW > 0 {
		w = m.filePaneW
	}
	return m.clampFilePaneWidth(w)
}

// fileRailLeft is the rail's first column: the frame width, less the conversations rail when it shows,
// less the rail itself. It is the ONE place the rail's x-origin is computed.
func (m *App) fileRailLeft() int {
	left := m.width
	if m.railVisible() {
		left -= ConversationsRailWidth
	}
	return left - m.filePaneWidth()
}

// fileRailOwnsX is the SINGLE column-ownership predicate for the rail: both the wheel and the click
// routing go through it, so a column can never be owned by the rail for one gesture and by the
// transcript for the other.
func (m *App) fileRailOwnsX(x int) bool {
	if !m.fileRailOpen() {
		return false
	}
	left := m.fileRailLeft()
	return x >= left && x < left+m.filePaneWidth()
}

// fileRailDividerHit reports whether a frame cell is the rail's LEFT-MOST column — the divider a drag
// grabs — over the rail's body rows. The divider is the rail's own first column, not a separate cell,
// so the grip glyph the pane paints IS the handle.
func (m *App) fileRailDividerHit(x, y int) bool {
	if !m.fileRailOpen() {
		return false
	}
	if x != m.fileRailLeft() {
		return false
	}
	return m.fileRailBodyY(y)
}

// fileRailBodyY reports whether a terminal row is inside the rail's vertical extent.
func (m *App) fileRailBodyY(y int) bool {
	top := tabBarRows + 1 // row 0 the tab bar, row 1 the rule, row 2 the blank separator
	bottom := top + m.screenRows() + m.panelRows() + m.dock.Lines() - 1
	if last := m.height - 2; bottom > last {
		bottom = last
	}
	return y >= top && y <= bottom
}

// fileRailScrollbarHit reports whether a terminal cell is on the rail's SCROLLBAR — the rail's
// RIGHT-most column, a different cell from the divider.
func (m *App) fileRailScrollbarHit(x, y int) bool {
	if !m.fileRailOpen() {
		return false
	}
	if !m.fileRailBodyY(y) {
		return false
	}
	left := m.fileRailLeft()
	return x == left+m.filePaneWidth()-1
}

// setFilePaneW records the operator's chosen rail width and re-lays the layout out.
func (m *App) setFilePaneW(cells int) {
	if cells < FileRailMinWidth {
		cells = FileRailMinWidth
	}
	m.filePaneW = cells
	m.refreshLayout()
}

// fileRailWidthStep grows (delta > 0) or shrinks (delta < 0) the rail by one step. Inert when the rail
// is closed, so the chord falls through rather than silently changing a width nobody draws.
func (m *App) fileRailWidthStep(delta int) bool {
	if !m.fileOpen || m.fileRail == nil {
		return false
	}
	// A step always produces a NON-ZERO override, so the first chord press pins the current width and
	// then moves it — the same contract the diff rail's step has.
	m.setFilePaneW(m.clampFilePaneWidth(m.filePaneWidth() + delta*fileResizeStep))
	m.persistFileRailWidth()
	return true
}

// fileRailWidthReset returns the rail to the automatic width (override 0) and clears the persisted
// override, so a restart does not resurrect the width the operator just abandoned.
func (m *App) fileRailWidthReset() bool {
	if !m.fileOpen || m.fileRail == nil {
		return false
	}
	m.filePaneW = 0
	m.refreshLayout()
	m.persistFileRailWidth()
	return true
}

// toggleFileRail opens or closes the rail. Opening roots it at the active project and focuses it, so the
// very next keystroke is a tree key rather than typing into the composer.
func (m *App) toggleFileRail() tea.Cmd {
	if m.fileOpen {
		m.closeFileRail()
		return nil
	}
	return m.openFileRail()
}

// openFileRail shows the rail. It refuses (with a notice, never a silent no-op) when the terminal is
// too narrow to hold it alongside the content column.
func (m *App) openFileRail() tea.Cmd {
	if m.fileRail == nil {
		m.fileRail = files.NewModel(m.clients)
	}
	if !m.fileRailFits() {
		m.dock.SetNotice("the file rail needs a wider terminal — resize, then press f again")
		return nil
	}
	m.fileOpen = true
	m.fileFocus = true
	// Opening the rail takes the keyboard off the composer: the rail is what the operator just asked for.
	m.setFocus(focusContent)
	m.refreshLayout()
	// The root listing is STAGED rather than returned, so every entry point — the f chord's route, the
	// /files slash command, a mouse click — reaches the rail's RPC through the shell's one command funnel.
	m.pendingFileCmd = m.rootFileRail()
	return nil
}

// closeFileRail hides the rail and drops any live gesture, so a drag cannot continue against a rail that
// is no longer painted.
func (m *App) closeFileRail() {
	m.fileOpen = false
	m.fileFocus = false
	m.fileResizing = false
	m.fileScrollDragging = false
	if m.fileRail != nil {
		m.fileRail.ScrollbarDragEnd()
	}
	m.refreshLayout()
}

// rootFileRail points the rail at the ACTIVE project's project_dir and starts the listing. A conversation
// with no project (or no conversation at all) leaves the rail in its explicit no-project state.
func (m *App) rootFileRail() tea.Cmd {
	if m.fileRail == nil {
		return nil
	}
	id := m.fileRailProjectID()
	if id == m.fileOwner {
		return nil // already rooted here; re-rooting would collapse the operator's expansion
	}
	m.fileOwner = id
	return m.fileRail.SetRoot(id, m.fileRailRootName())
}

// fileRailProjectID is the project the rail is rooted at: the active project scope, else the open
// conversation's project. Empty means "no project resolved" and the rail says so.
//
// projectScopeAll and unassignedScope are SCOPE values, not project ids: projectScope DEFAULTS to
// "__all__" on a fresh shell, so treating every non-empty scope as an id rooted the rail at a project
// named "__all__" — an RPC refused for an unknown project, on the default launch path. They fall
// through to the conversation's project, which is the only real id available there.
func (m *App) fileRailProjectID() string {
	if m.projectScope != "" && m.projectScope != projectScopeAll && m.projectScope != unassignedScope {
		return m.projectScope
	}
	if m.active == TabAsk && m.chatConvID != "" {
		for _, c := range m.conversations {
			if c.ID == m.chatConvID && c.ProjectID != "" {
				return c.ProjectID
			}
		}
	}
	return ""
}

// fileRailRootName is the label the rail's header shows.
func (m *App) fileRailRootName() string {
	id := m.fileRailProjectID()
	for _, p := range m.railProjects {
		if p.ID == id {
			if p.Dir != "" {
				// The last path segment reads better than a full filesystem path in a 48-cell header.
				if i := strings.LastIndex(strings.TrimRight(p.Dir, "/"), "/"); i >= 0 {
					return p.Dir[i+1:]
				}
				return p.Dir
			}
			return p.Name
		}
	}
	if id == "" {
		return ""
	}
	return id
}

// fileRailView renders the rail at its applied width and the body's row count.
func (m *App) fileRailView() string {
	if m.fileRail == nil {
		return ""
	}
	rows := m.screenRows() + m.panelRows() + m.dock.Lines()
	m.fileRail.SetSize(m.filePaneWidth(), rows)
	m.fileRail.SetFocused(m.fileFocus)
	return m.fileRail.View()
}

// fileMsg forwards a rail-scoped message to the pane and reports whether it consumed it.
func (m *App) fileMsg(msg tea.Msg) (bool, tea.Cmd) {
	if m.fileRail == nil {
		return false, nil
	}
	switch msg.(type) {
	case files.ListDoneMsg, files.ReadDoneMsg:
		return true, m.fileRail.Update(msg)
	}
	return false, nil
}

// fileRailKey handles a key while the rail holds the keyboard, reporting whether it owned it. A key the
// rail does not claim FALLS THROUGH, so f (toggle), /, ? and the ctrl chords keep working from the rail.
func (m *App) fileRailKey(k tea.KeyMsg) (bool, tea.Cmd) {
	if !m.fileRailOpen() || !m.fileFocus || m.fileRail == nil {
		return false, nil
	}
	if !m.fileRail.ClaimsKey(k) {
		return false, nil
	}
	cmd := m.fileRail.Update(k)
	// The rail's esc (from the tree) and a click on its ✕ both mean "close me".
	if m.fileRail.TakeCloseRequest() {
		m.closeFileRail()
	}
	return true, cmd
}

// fileRailMouse handles the rail's own mouse: the divider drag, the scrollbar gesture, then the pane.
// It is called ONLY for cells fileRailOwnsX claimed, so it never has to re-test the columns.
func (m *App) fileRailMouse(mo tea.MouseMsg) (bool, tea.Cmd) {
	if !m.fileRailOpen() || m.fileRail == nil {
		return false, nil
	}
	left := m.fileRailLeft()

	// DIVIDER DRAG — the rail's LEFT-MOST column, resolved before anything else so it can never leak a
	// click into the tree, the tabs, or the ✕.
	if mo.Action == tea.MouseActionPress && mo.Button == tea.MouseButtonLeft &&
		!m.menuHit(mo.X, mo.Y) && m.fileRailDividerHit(mo.X, mo.Y) {
		m.fileResizing = true
		m.fileResizeMoved = false                                        // a press is not yet a drag — see the release below
		m.fileResizePrev = m.filePaneW                                   // the override to restore if it never becomes one
		m.setFilePaneW(m.clampFilePaneWidth(m.fileResizeWidthFor(mo.X))) // seed the override from the column the operator grabbed
		return true, nil
	}
	if m.fileResizing {
		switch mo.Action {
		case tea.MouseActionMotion:
			// The button may arrive as MouseButtonNone on a cell-motion event — the HELD flag lives on the
			// App, not in the button, so the drag holds.
			if cells := m.clampFilePaneWidth(m.fileResizeWidthFor(mo.X)); cells != m.filePaneW {
				m.fileResizeMoved = true
				m.setFilePaneW(cells)
			}
			return true, nil
		case tea.MouseActionRelease:
			m.fileResizing = false
			if !m.fileResizeMoved {
				// A CLICK, NOT A DRAG: restore the width the press seeded and let the click be nothing.
				m.filePaneW = m.fileResizePrev
				m.refreshLayout()
				return true, nil
			}
			m.persistFileRailWidth()
			return true, nil
		}
		// Any other action while resizing (e.g. a wheel) falls through to normal handling.
	}

	// SCROLLBAR — the rail's RIGHT-MOST column, claimed for the same reason the divider is.
	if mo.Action == tea.MouseActionPress && mo.Button == tea.MouseButtonLeft &&
		!m.menuHit(mo.X, mo.Y) && m.fileRailScrollbarHit(mo.X, mo.Y) {
		m.fileScrollDragging = true
		m.fileRail.ScrollbarDragStart(mo.Y)
		return true, nil
	}
	if m.fileScrollDragging {
		if !m.fileRailOpen() {
			m.fileScrollDragging = false // the rail was closed mid-drag: drop the gesture
			return true, nil
		}
		switch mo.Action {
		case tea.MouseActionMotion:
			// NO X TEST: the gesture was claimed at the press, so the bar follows the pointer even when a
			// diagonal hand movement takes it out of the rail's columns.
			m.fileRail.ScrollbarDragTo(mo.Y)
			return true, nil
		case tea.MouseActionRelease:
			m.fileScrollDragging = false
			m.fileRail.ScrollbarDragEnd()
			return true, nil
		}
	}

	// The pane itself: a click selects/opens a row, a wheel scrolls the rail. Both are PANE-LOCAL.
	if mo.Action == tea.MouseActionPress || mo.Action == tea.MouseActionMotion {
		// A press on the rail takes the keyboard, so a subsequent j/k scrolls what was clicked.
		if mo.Action == tea.MouseActionPress && mo.Button == tea.MouseButtonLeft {
			m.fileFocus = true
			m.setFocus(focusContent)
		}
	}
	local := mo
	local.X = mo.X - left
	cmd := m.fileRail.Update(local)
	if m.fileRail.TakeCloseRequest() {
		m.closeFileRail()
	}
	return true, cmd
}

// fileResizeWidthFor converts a divider drag's terminal x into the rail width it implies. The rail grows
// to the LEFT (its right edge is fixed by the conversations rail / the frame), so the width is the
// distance from the pointer to the rail's fixed right edge — never the pointer's own column.
func (m *App) fileResizeWidthFor(x int) int {
	right := m.width
	if m.railVisible() {
		right -= ConversationsRailWidth
	}
	w := right - x
	if w < FileRailMinWidth {
		w = FileRailMinWidth
	}
	return w
}
