package files

// update.go — the rail's message handling: RPC results, the rail key set, and pane-local mouse.

import (
	"strings"

	"connectrpc.com/connect"
	tea "github.com/charmbracelet/bubbletea"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// railKeys are the chords the rail CLAIMS while it holds the keyboard. Everything not listed falls
// through to the shell, so f, ?, y and the ctrl chords keep working.
var railKeys = map[string]bool{
	"j": true, "down": true,
	"k": true, "up": true,
	"pgdown": true, "pgup": true,
	"g": true, "G": true,
	"enter": true, "l": true, "right": true,
	"h": true, "left": true, "backspace": true,
	"r":   true,
	"esc": true,
}

// ClaimsKey reports whether the rail should handle this key at all.
func (m *Model) ClaimsKey(k tea.KeyMsg) bool { return railKeys[k.String()] }

// Update handles the rail's messages. Keys and mouse arrive ONLY when the shell has already decided the
// rail owns them (focus, column ownership), so this never has to re-test those.
func (m *Model) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case ListDoneMsg:
		return m.onList(msg)
	case ReadDoneMsg:
		return m.onRead(msg)
	case tea.KeyMsg:
		return m.onKey(msg)
	case tea.MouseMsg:
		return m.onMouse(msg)
	}
	return nil
}

// onList applies a listing result.
func (m *Model) onList(msg ListDoneMsg) tea.Cmd {
	if msg.Gen != m.gen {
		return nil // a previous root's listing: dropping it is the point of the generation counter
	}
	if msg.Err != nil {
		if msg.Rel == "" {
			// The ROOT failed: that is a rail-level state, not a row's.
			if connect.CodeOf(msg.Err) == connect.CodeFailedPrecondition {
				m.state = StateNoProjectDir
			} else {
				m.state = StateError
			}
			m.err = errText(msg.Err)
			m.root = nil
			m.flatten()
			return nil
		}
		// A SUB-directory failed: the node carries the failure and a retry affordance.
		if n := m.nodeAtRel(msg.Rel); n != nil {
			n.loading = false
			n.err = errText(msg.Err)
		}
		m.flatten()
		return nil
	}

	var target *node
	if msg.Rel == "" {
		m.root = &node{rel: "", dir: true, expanded: true, loaded: true}
		target = m.root
	} else {
		target = m.nodeAtRel(msg.Rel)
		if target == nil {
			return nil // the tree changed under the response; ignore it
		}
	}
	target.loading = false
	target.loaded = true
	target.expanded = true
	target.err = ""
	target.children = m.childrenOf(target, msg.Resp)
	m.state = StateReady
	m.err = ""
	m.flatten()
	return nil
}

// childrenOf converts a listing into nodes, PRESERVING the expansion state of any directory already in
// the tree (a refresh must not collapse what the operator opened).
func (m *Model) childrenOf(parent *node, resp *apiv1.ListProjectFilesResponse) []*node {
	prev := make(map[string]*node, len(parent.children))
	for _, c := range parent.children {
		prev[c.rel] = c
	}
	out := make([]*node, 0, len(resp.GetEntries()))
	for _, e := range resp.GetEntries() {
		rel := childRel(parent.rel, e.GetName())
		n := &node{
			name:   e.GetName(),
			rel:    rel,
			dir:    e.GetIsDir(),
			size:   e.GetSize(),
			binary: e.GetIsBinary(),
			depth:  parent.depth + 1,
		}
		if old, ok := prev[rel]; ok && old.dir == n.dir {
			n.expanded, n.loaded, n.children = old.expanded, old.loaded, old.children
		}
		out = append(out, n)
	}
	sortNodes(out)
	return out
}

// onRead applies a file read result.
func (m *Model) onRead(msg ReadDoneMsg) tea.Cmd {
	if msg.Gen != m.gen {
		return nil
	}
	if msg.Rel != m.filePath {
		return nil // a file the operator already navigated away from
	}
	if msg.Err != nil {
		m.file = FileError
		m.fileErr = errText(msg.Err)
		m.fileLines, m.fileLinesW = nil, 0
		m.fileRaw, m.fileMedia = nil, ""
		m.fileRendered = false
		m.fileScroll = 0
		return nil
	}
	resp := msg.Resp
	m.fileSize = resp.GetSize()
	m.fileTrun = resp.GetTruncated()
	switch {
	case resp.GetIsBinary():
		m.file = FileBinary
	case resp.GetSize() == 0 && len(resp.GetContent()) == 0:
		m.file = FileEmpty
	case resp.GetTruncated():
		m.file = FileTruncated
	default:
		m.file = FileText
	}
	m.fileRaw = resp.GetContent()
	m.fileMedia = resp.GetMediaType()
	m.fileLines = renderFile(m.filePath, resp.GetMediaType(), resp.GetContent(), m.BodyWidth())
	m.fileLinesW = m.BodyWidth()
	m.fileRendered = true
	m.fileScroll = 0
	m.clampScroll()
	return nil
}

// errText flattens a Connect error to its message, so a row shows the server's own words.
func errText(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	// Connect prefixes the code; the rail already renders the code's meaning in its own words.
	if i := strings.Index(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	return msg
}

// onKey applies the rail key set.
func (m *Model) onKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "j", "down":
		return m.stepCursor(1)
	case "k", "up":
		return m.stepCursor(-1)
	case "pgdown":
		if m.mode == ModeTree {
			return m.stepCursor(m.ViewHeight())
		}
		m.Scroll(m.ViewHeight())
	case "pgup":
		if m.mode == ModeTree {
			return m.stepCursor(-m.ViewHeight())
		}
		m.Scroll(-m.ViewHeight())
	case "G":
		if m.mode == ModeTree {
			m.cursor = len(m.rows) - 1
			m.ensureCursorVisible()
		} else {
			m.fileScroll = m.MaxScroll()
			m.clampScroll()
		}
	case "g":
		if m.mode == ModeTree {
			m.cursor = 0
			m.treeScroll = 0
		} else {
			m.fileScroll = 0
		}
	case "enter", "l", "right":
		return m.activate()
	case "h", "left", "backspace":
		m.back()
	case "r":
		return m.Retry()
	case "esc":
		if m.mode == ModeFile {
			m.backToTree()
			return nil
		}
		m.RequestClose()
	}
	return nil
}

// stepCursor moves the tree cursor and follows it with the viewport.
func (m *Model) stepCursor(delta int) tea.Cmd {
	if m.mode == ModeFile {
		m.Scroll(delta)
		return nil
	}
	if len(m.rows) == 0 {
		return nil
	}
	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	m.ensureCursorVisible()
	return nil
}

// ensureCursorVisible scrolls the tree viewport so the cursor row is inside it.
func (m *Model) ensureCursorVisible() {
	viewH := m.ViewHeight()
	if m.cursor < m.treeScroll {
		m.treeScroll = m.cursor
	}
	if m.cursor >= m.treeScroll+viewH {
		m.treeScroll = m.cursor - viewH + 1
	}
	m.clampScroll()
}

// activate expands/collapses a directory or opens a file.
func (m *Model) activate() tea.Cmd {
	n := m.selected()
	if n == nil {
		return nil
	}
	if !n.dir {
		return m.OpenFile(n.rel)
	}
	if n.expanded {
		n.expanded = false
		m.flatten()
		return nil
	}
	n.expanded = true
	if !n.loaded {
		n.loading = true
		m.flatten()
		return m.listCmd(n.rel)
	}
	m.flatten()
	return nil
}

// back goes up one level: file→tree, or tree→the parent row of the current directory. It can never
// reach a row ABOVE the root, because the root has no parent row.
func (m *Model) back() {
	if m.mode == ModeFile {
		m.backToTree()
		return
	}
	n := m.selected()
	if n == nil {
		return
	}
	if n.dir && n.expanded {
		n.expanded = false
		m.flatten()
		return
	}
	// Jump to the parent row: the nearest row above with a smaller depth.
	for i := m.cursor - 1; i >= 0; i-- {
		if m.rows[i].depth < n.depth {
			m.cursor = i
			m.ensureCursorVisible()
			return
		}
	}
	// Already at a top-level row: there is nothing above the root to go to.
	m.cursor = 0
	m.treeScroll = 0
}

// onMouse handles pane-local mouse. The shell has already claimed the grip column and the scrollbar
// column, so those never arrive here.
func (m *Model) onMouse(mo tea.MouseMsg) tea.Cmd {
	switch mo.Action {
	case tea.MouseActionPress:
		if mo.Button == tea.MouseButtonWheelUp {
			m.Scroll(-3)
			return nil
		}
		if mo.Button == tea.MouseButtonWheelDown {
			m.Scroll(3)
			return nil
		}
		if mo.Button != tea.MouseButtonLeft {
			return nil
		}
		if mo.Y == PaneTopRow {
			m.headerClick(mo.X)
			return nil
		}
		if mo.Y < PaneBodyRow {
			return nil
		}
		return m.bodyClick(mo.Y - PaneBodyRow)
	}
	return nil
}

// headerClick handles the rail's header row: the ✕ (the row's last cell) closes, and in file mode the
// leading "‹ tree" crumb goes back to the tree.
func (m *Model) headerClick(localX int) {
	if localX >= m.Width-1 {
		if m.mode == ModeFile {
			m.backToTree()
			return
		}
		m.RequestClose()
		return
	}
	if m.mode == ModeFile && localX >= 2 && localX <= 9 {
		m.backToTree()
	}
}

// bodyClick selects the row under the pointer and activates it.
func (m *Model) bodyClick(row int) tea.Cmd {
	if row < 0 {
		return nil
	}
	// The retry affordance: a failed listing or a failed read both offer it on their own row.
	if m.mode == ModeFile {
		if m.file == FileError {
			return m.Retry()
		}
		return nil
	}
	switch m.state {
	case StateError, StateNoProjectDir:
		return m.Retry()
	}
	idx := m.treeScroll + row
	if idx < 0 || idx >= len(m.rows) {
		return nil
	}
	n := m.rows[idx]
	if n.err != "" {
		return m.Retry()
	}
	m.cursor = idx
	return m.activate()
}
