package files

// model.go — the right-side FILE RAIL: a lazily expanded tree of the active project's project_dir plus
// a file viewport, sharing one scrollbar and one set of scroll keys.
//
// The shell owns the rail's GEOMETRY (width, left column, when it is shown) and the mouse/keys that
// belong to it; this package owns the CONTENT and the scrolling inside it. Every coordinate the shell
// passes in is PANE-LOCAL X (x - fileRailLeft()) and terminal Y, the same convention diffs.Model uses.

import (
	"context"
	"errors"
	"path"
	"sort"
	"strings"
	"time"

	"connectrpc.com/connect"
	tea "github.com/charmbracelet/bubbletea"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/client"
)

// PaneTopRow is the rail's header row (terminal Y) — the same row the diff pane uses.
const PaneTopRow = 3

// PaneBodyRow is the rail's first body row (terminal Y).
const PaneBodyRow = 4

// rpcTimeout bounds one List/Read call, so a wedged plane cannot pin the rail in "loading…" forever.
const rpcTimeout = 20 * time.Second

// Mode is which of the rail's two views is showing.
type Mode int

const (
	// ModeTree lists the project's files.
	ModeTree Mode = iota
	// ModeFile shows one file's content.
	ModeFile
)

// String renders the mode for tests and debug output.
func (m Mode) String() string {
	if m == ModeFile {
		return "file"
	}
	return "tree"
}

// State is the RAIL-level state. It is never a blank region: every value has its own message.
type State int

const (
	// StateNoProject means no project resolved — there is no tree to root at all.
	StateNoProject State = iota
	// StateLoading means the root listing is in flight.
	StateLoading
	// StateReady means the tree has been listed.
	StateReady
	// StateNoProjectDir means the server said FailedPrecondition: the project has no usable project_dir.
	StateNoProjectDir
	// StateError means any other listing failure.
	StateError
)

// String renders the rail state.
func (s State) String() string {
	switch s {
	case StateNoProject:
		return "no-project"
	case StateLoading:
		return "loading"
	case StateReady:
		return "ready"
	case StateNoProjectDir:
		return "no-project-dir"
	case StateError:
		return "error"
	}
	return "unknown"
}

// FileState is the file viewport's state. Like State, every value renders text.
type FileState int

const (
	// FileLoading means the read is in flight.
	FileLoading FileState = iota
	// FileText means the content rendered.
	FileText
	// FileBinary means the server reported is_binary — content is empty by contract.
	FileBinary
	// FileTruncated means the content is the first 2 MiB of a larger file.
	FileTruncated
	// FileEmpty means the file exists and is empty.
	FileEmpty
	// FileError means the read failed.
	FileError
)

// String renders the file state.
func (s FileState) String() string {
	switch s {
	case FileLoading:
		return "loading"
	case FileText:
		return "text"
	case FileBinary:
		return "binary"
	case FileTruncated:
		return "truncated"
	case FileEmpty:
		return "empty"
	case FileError:
		return "error"
	}
	return "unknown"
}

// node is one row of the tree. `rel` is the path RELATIVE to the project_dir root, built with
// path.Join from parent + name — so there is no ".." row and no way to address a parent above the root.
type node struct {
	name string
	rel  string
	dir  bool

	size   int64
	binary bool

	depth    int
	expanded bool
	loaded   bool
	loading  bool
	err      string
	children []*node
}

// ListDoneMsg carries a completed ListProjectFiles call back to the rail.
type ListDoneMsg struct {
	Gen  int
	Rel  string
	Resp *apiv1.ListProjectFilesResponse
	Err  error
}

// ReadDoneMsg carries a completed ReadProjectFile call back to the rail.
type ReadDoneMsg struct {
	Gen  int
	Rel  string
	Resp *apiv1.ReadProjectFileResponse
	Err  error
}

// Model is the file rail.
type Model struct {
	Width, Height int
	cl            *client.Clients

	// gen is bumped by SetRoot: a Done msg from a previous root is dropped rather than painting the
	// wrong project's tree.
	gen       int
	projectID string
	rootName  string

	state State
	err   string
	root  *node
	rows  []*node // the flattened visible tree

	cursor     int
	treeScroll int

	mode     Mode
	filePath string
	file     FileState
	fileErr  string
	fileSize int64
	fileTrun bool

	fileLines  []string
	fileLinesW int
	fileScroll int
	// fileRaw is the raw content (plus media type) backing fileLines. SetSize clears the
	// rendered lines but KEEPS the raw bytes, so the shrink path can re-render at the new
	// width without a server round-trip. (Before the syntax layer landed, SetSize cleared
	// fileLines and nothing re-rendered them — the rail showed a stale-width file.)
	fileRaw      []byte
	fileMedia    string
	fileRendered bool // fileLines reflects fileRaw at fileLinesW (false after a theme switch)

	focused  bool
	closeReq bool

	dragActive bool
	dragFromY  int
	dragScroll int
}

// NewModel builds an empty rail. cl may be nil (the rail then reports "not connected" instead of
// panicking) so a test can exercise the degraded states without a server.
func NewModel(cl *client.Clients) *Model {
	return &Model{cl: cl, state: StateNoProject}
}

// SetSize records the rail's outer size in cells.
func (m *Model) SetSize(w, h int) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if m.Width != w {
		// The body width changed, so the render cache is stale — drop the RENDERED lines
		// but keep the raw bytes, and re-render lazily via ensureRendered. (Width is
		// checked rather than BodyWidth: equal outer widths always mean equal bodies.)
		m.fileLines, m.fileLinesW = nil, 0
		m.fileRendered = false
	}
	m.Width, m.Height = w, h
	m.clampScroll()
}

// ensureRendered re-renders the cached file when the rendered lines are stale: after a
// resize (SetSize cleared them) or a theme switch (the palette changed — syntax colours and
// the md chip/block colours alike). It is called from bodyLines, so every paint is current
// without the caller remembering why the cache went stale.
func (m *Model) ensureRendered() {
	if m.mode != ModeFile || m.file != FileText {
		return
	}
	if m.fileRendered && m.fileLinesW == m.BodyWidth() {
		return
	}
	m.fileLines = renderFile(m.filePath, m.fileMedia, m.fileRaw, m.BodyWidth())
	m.fileLinesW = m.BodyWidth()
	m.fileRendered = true
	m.clampScroll()
}

// RefreshTheme re-renders the cached file under the new theme's palette. The App calls it on
// every theme switch (like the panes it already refreshes): markdown chip colours and syntax
// token colours both live in md's colour state, so a switch without a re-render would leave
// the previous theme's colours on screen.
func (m *Model) RefreshTheme() {
	m.fileRendered = false
	m.ensureRendered()
}

// SetFocused tells the rail whether it holds the keyboard (the header style follows it).
func (m *Model) SetFocused(f bool) { m.focused = f }

// Focused reports the keyboard ownership.
func (m *Model) Focused() bool { return m.focused }

// BodyWidth is the column count the body (tree rows / file lines) gets: the rail minus its grip cell,
// its one-cell pad, and its scrollbar column.
func (m *Model) BodyWidth() int {
	w := m.Width - 3
	if w < 1 {
		w = 1
	}
	return w
}

// ViewHeight is the number of body rows the rail shows.
func (m *Model) ViewHeight() int {
	h := m.Height - 1 // the header row
	if h < 1 {
		h = 1
	}
	return h
}

// Gen is the current root generation: a Done msg carrying a different value belongs to a root the
// operator has already left and must be dropped. Exported so the shell and tests can build a message
// the rail will actually accept.
func (m *Model) Gen() int { return m.gen }

// Cursor is the tree cursor row index (tree mode only; file mode scrolls instead).
func (m *Model) Cursor() int { return m.cursor }

// Mode reports the active view.
func (m *Model) Mode() Mode { return m.mode }

// State reports the rail-level state.
func (m *Model) State() State { return m.state }

// FileStateOf reports the file viewport's state.
func (m *Model) FileStateOf() FileState { return m.file }

// ErrText is the current failure text, for tests that assert the message is not lost.
func (m *Model) ErrText() string {
	if m.mode == ModeFile {
		return m.fileErr
	}
	return m.err
}

// SelectedRel is the tree cursor's relative path ("" when the tree has no rows).
func (m *Model) SelectedRel() string {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return ""
	}
	return m.rows[m.cursor].rel
}

// OpenFilePath is the relative path of the file being shown ("" in tree mode).
func (m *Model) OpenFilePath() string {
	if m.mode != ModeFile {
		return ""
	}
	return m.filePath
}

// ScrollOffset is the ACTIVE viewport's offset.
func (m *Model) ScrollOffset() int {
	if m.mode == ModeFile {
		return m.fileScroll
	}
	return m.treeScroll
}

// LineCount is the ACTIVE viewport's line count.
func (m *Model) LineCount() int {
	if m.mode == ModeFile {
		return len(m.fileLines)
	}
	return len(m.rows)
}

// MaxScroll is the furthest the active viewport can scroll.
func (m *Model) MaxScroll() int {
	n := m.LineCount() - m.ViewHeight()
	if n < 0 {
		n = 0
	}
	return n
}

// TakeCloseRequest consumes the pending "close me" flag.
func (m *Model) TakeCloseRequest() bool {
	c := m.closeReq
	m.closeReq = false
	return c
}

// RequestClose sets the close flag (esc, or a click on the header ✕).
func (m *Model) RequestClose() { m.closeReq = true }

// projectIDFor is the id a request addresses.
func (m *Model) projectIDFor() string { return m.projectID }

// SetRoot points the rail at a project and starts its root listing. An empty projectID means "no
// project resolved" and issues no RPC at all.
func (m *Model) SetRoot(projectID, rootName string) tea.Cmd {
	m.gen++
	m.projectID, m.rootName = projectID, rootName
	m.root = nil
	m.rows = nil
	m.cursor, m.treeScroll = 0, 0
	m.mode = ModeTree
	m.filePath = ""
	m.file, m.fileErr = FileLoading, ""
	m.fileLines, m.fileLinesW = nil, 0
	m.fileRaw, m.fileMedia = nil, ""
	m.fileRendered = false
	m.fileScroll = 0
	m.dragActive = false
	m.err = ""

	if projectID == "" {
		m.state = StateNoProject
		return nil
	}
	m.state = StateLoading
	return m.listCmd("")
}

// Retry re-issues the request that failed: the root listing, the directory under the cursor, or the
// open file. With nothing failed it refreshes what is showing.
func (m *Model) Retry() tea.Cmd {
	if m.projectID == "" {
		return nil
	}
	switch {
	case m.mode == ModeFile && m.file == FileError:
		return m.readCmd(m.filePath)
	case m.mode == ModeFile:
		return m.readCmd(m.filePath)
	case m.state == StateError || m.state == StateNoProjectDir:
		m.state = StateLoading
		m.err = ""
		return m.listCmd("")
	}
	// A sub-directory's own failure, when the cursor is on it.
	if n := m.selected(); n != nil && n.err != "" {
		n.err = ""
		n.loading = true
		return m.listCmd(n.rel)
	}
	return m.listCmd(m.currentDirRel())
}

// currentDirRel is the directory the tree view is currently listing from: the root, unless the cursor
// sits on an expanded directory.
func (m *Model) currentDirRel() string {
	if n := m.selected(); n != nil && n.dir && n.expanded {
		return n.rel
	}
	return ""
}

// selected is the node under the cursor.
func (m *Model) selected() *node {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return nil
	}
	return m.rows[m.cursor]
}

// listCmd lists the IMMEDIATE children of rel.
func (m *Model) listCmd(rel string) tea.Cmd {
	gen, id := m.gen, m.projectID
	cl := m.cl
	return func() tea.Msg {
		if cl == nil || cl.Projects == nil {
			return ListDoneMsg{Gen: gen, Rel: rel, Err: errors.New("not connected")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		defer cancel()
		resp, err := cl.Projects.ListProjectFiles(ctx, connect.NewRequest(&apiv1.ListProjectFilesRequest{
			Id: id, Subpath: rel,
		}))
		if err != nil {
			return ListDoneMsg{Gen: gen, Rel: rel, Err: err}
		}
		return ListDoneMsg{Gen: gen, Rel: rel, Resp: resp.Msg}
	}
}

// readCmd reads one file.
func (m *Model) readCmd(rel string) tea.Cmd {
	gen, id := m.gen, m.projectID
	cl := m.cl
	return func() tea.Msg {
		if cl == nil || cl.Projects == nil {
			return ReadDoneMsg{Gen: gen, Rel: rel, Err: errors.New("not connected")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		defer cancel()
		resp, err := cl.Projects.ReadProjectFile(ctx, connect.NewRequest(&apiv1.ReadProjectFileRequest{
			Id: id, Path: rel,
		}))
		if err != nil {
			return ReadDoneMsg{Gen: gen, Rel: rel, Err: err}
		}
		return ReadDoneMsg{Gen: gen, Rel: rel, Resp: resp.Msg}
	}
}

// OpenFile switches to the file view for rel and starts the read.
func (m *Model) OpenFile(rel string) tea.Cmd {
	if rel == "" {
		return nil
	}
	m.mode = ModeFile
	m.filePath = rel
	m.file = FileLoading
	m.fileErr = ""
	m.fileSize, m.fileTrun = 0, false
	m.fileLines, m.fileLinesW = nil, 0
	m.fileRaw, m.fileMedia = nil, ""
	m.fileRendered = false
	m.fileScroll = 0
	return m.readCmd(rel)
}

// backToTree returns to the tree view, keeping its cursor and scroll.
func (m *Model) backToTree() {
	m.mode = ModeTree
	m.filePath = ""
	m.file = FileLoading
	m.fileErr = ""
	m.fileLines, m.fileLinesW = nil, 0
	m.fileRaw, m.fileMedia = nil, ""
	m.fileRendered = false
	m.fileScroll = 0
}

// nodeAtRel finds a node by relative path within the loaded tree.
func (m *Model) nodeAtRel(rel string) *node {
	if m.root == nil {
		return nil
	}
	if rel == "" {
		return m.root
	}
	var walk func(n *node) *node
	walk = func(n *node) *node {
		for _, c := range n.children {
			if c.rel == rel {
				return c
			}
			if c.dir {
				if found := walk(c); found != nil {
					return found
				}
			}
		}
		return nil
	}
	return walk(m.root)
}

// flatten rebuilds the visible row list from the tree and the expansion flags.
func (m *Model) flatten() {
	m.rows = m.rows[:0]
	if m.root == nil {
		return
	}
	var walk func(n *node)
	walk = func(n *node) {
		for _, c := range n.children {
			m.rows = append(m.rows, c)
			if c.dir && c.expanded {
				walk(c)
			}
		}
	}
	walk(m.root)
	if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.clampScroll()
}

// sortNodes puts directories first, then case-insensitive name — the server's order is not relied on.
func sortNodes(ns []*node) {
	sort.SliceStable(ns, func(i, j int) bool {
		if ns[i].dir != ns[j].dir {
			return ns[i].dir
		}
		return strings.ToLower(ns[i].name) < strings.ToLower(ns[j].name)
	})
}

// childRel builds a child's relative path from its parent's, so no ".." can ever be constructed.
func childRel(parentRel, name string) string {
	if parentRel == "" {
		return name
	}
	return path.Join(parentRel, name)
}

// clampScroll keeps both viewports inside their content.
func (m *Model) clampScroll() {
	if max := m.MaxScroll(); m.treeScroll > max {
		m.treeScroll = max
	}
	if m.treeScroll < 0 {
		m.treeScroll = 0
	}
	viewH := m.ViewHeight()
	max := len(m.fileLines) - viewH
	if max < 0 {
		max = 0
	}
	if m.fileScroll > max {
		m.fileScroll = max
	}
	if m.fileScroll < 0 {
		m.fileScroll = 0
	}
}

// Scroll moves the ACTIVE viewport by delta lines.
func (m *Model) Scroll(delta int) {
	if m.mode == ModeFile {
		m.fileScroll += delta
	} else {
		m.treeScroll += delta
	}
	m.clampScroll()
	// In tree mode the cursor follows the viewport, so a wheel does not leave the highlight off-screen.
	if m.mode == ModeTree && len(m.rows) > 0 {
		if m.cursor < m.treeScroll {
			m.cursor = m.treeScroll
		}
		if last := m.treeScroll + m.ViewHeight() - 1; m.cursor > last {
			m.cursor = last
		}
		if m.cursor >= len(m.rows) {
			m.cursor = len(m.rows) - 1
		}
	}
}
