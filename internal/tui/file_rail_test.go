package tui

// file_rail_test.go — the harness the file rail's shell tests share: a REAL Connect server serving
// project files, wrapped in an App whose rail is open. Everything below asserts on the composed view,
// not on struct fields, so a test that passes means the operator would see it.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	tea "github.com/charmbracelet/bubbletea"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/tui/client"
	"github.com/beardedparrott/orchicon/internal/tui/config"
)

// fileStub is a ProjectService over a fixed in-memory project_dir.
type fileStub struct {
	apiv1connect.UnimplementedProjectServiceHandler

	tree  map[string][]*apiv1.FileTreeEntry // subpath ("" = root) → immediate children
	files map[string]*apiv1.ReadProjectFileResponse

	rootErr error
	readErr map[string]error

	mu        sync.Mutex
	listCalls []string
	readCalls []string
}

func (s *fileStub) ListProjectFiles(_ context.Context, req *connect.Request[apiv1.ListProjectFilesRequest]) (*connect.Response[apiv1.ListProjectFilesResponse], error) {
	s.mu.Lock()
	s.listCalls = append(s.listCalls, req.Msg.GetSubpath())
	s.mu.Unlock()
	if s.rootErr != nil {
		return nil, s.rootErr
	}
	sub := req.Msg.GetSubpath()
	return connect.NewResponse(&apiv1.ListProjectFilesResponse{
		ParentPath: sub,
		DirName:    sub,
		Entries:    s.tree[sub],
	}), nil
}

func (s *fileStub) ReadProjectFile(_ context.Context, req *connect.Request[apiv1.ReadProjectFileRequest]) (*connect.Response[apiv1.ReadProjectFileResponse], error) {
	s.mu.Lock()
	s.readCalls = append(s.readCalls, req.Msg.GetPath())
	s.mu.Unlock()
	if err, ok := s.readErr[req.Msg.GetPath()]; ok {
		return nil, err
	}
	resp, ok := s.files[req.Msg.GetPath()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such file"))
	}
	return connect.NewResponse(resp), nil
}

func (s *fileStub) lists() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.listCalls...)
}

func (s *fileStub) reads() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.readCalls...)
}

// fileEntry is a FileTreeEntry builder.
func fileEntry(name string, dir bool) *apiv1.FileTreeEntry {
	return &apiv1.FileTreeEntry{Name: name, IsDir: dir}
}

// standardFileStub is the fixture tree: a mix of directories, text, markdown and a binary.
func standardFileStub() *fileStub {
	return &fileStub{
		tree: map[string][]*apiv1.FileTreeEntry{
			"": {
				fileEntry("cmd", true),
				fileEntry("docs", true),
				fileEntry("README.md", false),
				fileEntry("logo.png", false),
				fileEntry("main.go", false),
			},
			"cmd":  {fileEntry("root.go", false)},
			"docs": {fileEntry("guide.md", false)},
		},
		files: map[string]*apiv1.ReadProjectFileResponse{
			"README.md":   {Content: []byte("# Project\n\nsome text\n"), Size: 20, MediaType: "text/markdown"},
			"main.go":     {Content: []byte("package main\n\nfunc main() {}\n"), Size: 30},
			"logo.png":    {IsBinary: true, Size: 2048},
			"cmd/root.go": {Content: []byte("package cmd\n"), Size: 12},
		},
	}
}

// longFileStub is standardFileStub with a root directory TALLER THAN ANY VIEWPORT this suite builds,
// and enough file rows that a viewport CAN scroll. A fixture that already fits makes every scroll
// assertion vacuous: MaxScroll is 0, the test skips, and a skip is indistinguishable from a pass.
func longFileStub() *fileStub {
	s := standardFileStub()
	root := s.tree[""]
	for i := 0; i < 200; i++ {
		name := fmt.Sprintf("file%03d.go", i)
		root = append(root, fileEntry(name, false))
		s.files[name] = &apiv1.ReadProjectFileResponse{
			Content: []byte(strings.Repeat("line\n", 500)), Size: 2500,
		}
	}
	s.tree[""] = root
	return s
}

// newLongFileRailApp is newFileRailApp over the scrolling fixture.
func newLongFileRailApp(t *testing.T, w, h int) (*App, *fileStub) {
	t.Helper()
	stub := longFileStub()
	return newFileRailAppWith(t, w, h, stub), stub
}

// runeKey is how a test presses a PRINTABLE key. tea.KeyMsg{Type: tea.KeyRunes} is the only encoding
// whose String() is the character itself; KeyHome/KeyEnd stringify to "home"/"end", which the rail
// does not claim, so G/g must be pressed as runes or the assertion tests nothing but the fixture.
func runeKey(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

// newFileRailApp builds a shell whose file rail is OPEN over a marker screen, backed by a real server.
// The returned App has already drained the root listing, so a test starts from a painted tree.
func newFileRailApp(t *testing.T, w, h int) (*App, *fileStub) {
	t.Helper()
	stub := standardFileStub()
	return newFileRailAppWith(t, w, h, stub), stub
}

// fileMarkerScreen renders the marker run and KEEPS ITS TYPE across Update. The shared stubScreen
// satisfies Screen by returning the embedded pointer, so the shell writes a bare *stubScreen back into
// m.screens and the marker vanishes on the first key — which silently breaks every assertion that
// locates the content area in the composed frame.
type fileMarkerScreen struct{ id string }

func (s *fileMarkerScreen) Init() tea.Cmd                    { return nil }
func (s *fileMarkerScreen) Name() string                     { return s.id }
func (s *fileMarkerScreen) View() string                     { return strings.Repeat(markerRun, 20) }
func (s *fileMarkerScreen) Update(tea.Msg) (Screen, tea.Cmd) { return s, nil }
func (s *fileMarkerScreen) SetSize(w, h int)                 {}
func (s *fileMarkerScreen) Close()                           {}

// newFileRailAppWith is newFileRailApp with a caller-supplied stub.
func newFileRailAppWith(t *testing.T, w, h int, stub *fileStub) *App {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(apiv1connect.NewProjectServiceHandler(stub))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	m := NewApp(
		client.NewWithHTTPClient(client.Options{BaseURL: srv.URL}, srv.Client()),
		&config.Profile{Name: "default", URL: srv.URL}, "v9.9.9",
	)
	m.RegisterScreen(TabExecution, &fileMarkerScreen{id: "exec"})
	m.dispatch(tea.WindowSizeMsg{Width: w, Height: h})
	m.SwitchTo(TabExecution)
	// Root the rail at a project, as the shell does for a scoped workspace.
	m.projectScope = "proj-1"
	m.railProjects = []railProject{{ID: "proj-1", Name: "demo", Dir: "/home/op/demo"}}
	m.openFileRail()
	m.drainFileRail(t)
	return m
}

// drainFileRail runs every queued rail command to completion, so the tree is painted before a test
// asserts on it. It is a bounded loop: a command that re-queues itself must not hang the suite.
func (m *App) drainFileRail(t *testing.T) {
	t.Helper()
	for i := 0; i < 8; i++ {
		cmd := m.drainStaged()
		if cmd == nil {
			return
		}
		msg := cmd()
		if msg == nil {
			continue
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				if c == nil {
					continue
				}
				if inner := c(); inner != nil {
					m.dispatch(inner)
				}
			}
			continue
		}
		m.dispatch(msg)
	}
}

// composeBody is the composed frame's body row for a given terminal row, as an operator would see it.
func composeBody(t *testing.T, m *App, y int) string {
	t.Helper()
	rows := strings.Split(m.View(), "\n")
	if y < 0 || y >= len(rows) {
		t.Fatalf("row %d is outside the %d-row frame", y, len(rows))
	}
	return rows[y]
}

// fileRailCellIs is the printable text at one frame cell — how a test asserts "the rail is painted here"
// without depending on any struct field.
func fileRailCellIs(t *testing.T, m *App, x, y int) string {
	t.Helper()
	row := composeBody(t, m, y)
	runes := []rune(stripANSI(row))
	if x < 0 || x >= len(runes) {
		t.Fatalf("column %d is outside the %d-column row", x, len(runes))
	}
	return string(runes[x])
}

// runSlashCommand runs a slash command through the REAL registry, draining the command it returns so
// the rail's listing actually lands before the caller asserts.
func runSlashCommand(t *testing.T, m *App, text string) {
	t.Helper()
	name, args, _, ok := ParseSlash(text)
	if !ok {
		t.Fatalf("%q did not parse as a slash command", text)
	}
	cmd, found := m.slash.byName[name]
	if !found {
		t.Fatalf("%s is not in the registry", name)
	}
	m.dock.SetNotice("")
	if c := cmd.Run(m, args); c != nil {
		m.dispatch(c())
	}
}

// ---------------------------------------------------------------------------------------------------
// AC1 — TOGGLE & COMPOSER SAFETY
// ---------------------------------------------------------------------------------------------------

// THE TOGGLE ROUTE IS REGISTERED and `f` is NOT in composerBypassKeys: a printable chord there would
// break typing the letter.
func TestFileRailToggleRouteExistsAndFIsNotABypassChord(t *testing.T) {
	var route *KeyRoute
	routes := GlobalKeyRoutes(Tabs)
	for i := range routes {
		if routes[i].Keys == "f" {
			route = &routes[i]
		}
	}
	if route == nil {
		t.Fatal("no GlobalKeyRoutes entry toggles the file rail on `f`")
	}
	if route.Scope != "global" {
		t.Errorf("the file-rail route's scope is %q, want global", route.Scope)
	}
	if composerBypassKeys["f"] || composerBypassKeys["F"] || composerBypassKeys["shift+f"] {
		t.Error("f/F is in composerBypassKeys — typing the letter f in the composer would toggle the rail")
	}
}

// FROM CONTENT FOCUS, `f` and `F` both toggle the rail, and the composed frame shows it appear and go.
func TestFileRailTogglesFromContentFocus(t *testing.T) {
	m, _ := newFileRailApp(t, 120, 40)
	m.closeFileRail()
	if m.fileRailOpen() {
		t.Fatal("the rail is open before the chord was pressed")
	}
	if strings.Contains(stripANSI(m.View()), "| Files") && strings.Contains(stripANSI(m.View()), "README.md") {
		t.Fatal("the tree is painted before the rail was opened")
	}

	m.setFocus(focusContent)
	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
	m = nm.(*App)
	m.drainFileRail(t)
	if !m.fileRailOpen() {
		t.Fatal("`f` from content focus did not open the file rail")
	}
	if !strings.Contains(stripANSI(m.View()), "main.go") {
		t.Errorf("the opened rail does not paint the tree:\n%s", stripANSI(m.View()))
	}

	// SHIFT+F closes it again.
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("F")})
	m = nm.(*App)
	if m.fileRailOpen() {
		t.Fatal("`F` did not close the file rail")
	}
	if strings.Contains(stripANSI(m.View()), "logo.png") {
		t.Error("the closed rail still paints tree rows")
	}
}

// WHILE THE COMPOSER HOLDS THE FOCUS, `f` and `F` are LITERAL TEXT and must never toggle the rail — the
// printable half of the chord contract (the idiom of TestScreenKeyClaimBypassesShellRoutes).
func TestFileRailPrintableFStaysTextInTheComposer(t *testing.T) {
	m, _ := newFileRailApp(t, 120, 40)
	m.closeFileRail()
	m.setFocus(focusComposer)
	m.footer.ComposerFocus = true
	before := m.dock.Value()

	for _, r := range []string{"f", "F", "o", "o"} {
		nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)})
		m = nm.(*App)
	}
	if m.fileRailOpen() {
		t.Fatal("typing f in the composer toggled the file rail")
	}
	got := m.dock.Value()
	if want := before + "fFoo"; got != want {
		t.Errorf("the composer holds %q, want %q — a printable chord was stolen by the rail's route", got, want)
	}
}

// `/files` TOGGLES THE RAIL FROM THE COMPOSER, which is the chord a typing operator can actually use.
func TestFileRailSlashCommandToggles(t *testing.T) {
	m, _ := newFileRailApp(t, 120, 40)
	m.closeFileRail()

	runSlashCommand(t, m, "/files")
	m.drainFileRail(t)
	if !m.fileRailOpen() {
		t.Fatalf("/files did not open the rail (notice: %q)", m.dock.Notice)
	}
	if !strings.Contains(stripANSI(m.View()), "main.go") {
		t.Error("the rail /files opened paints no tree")
	}

	runSlashCommand(t, m, "/files")
	if m.fileRailOpen() {
		t.Error("/files did not close the rail on the second invocation")
	}
}

// WITH NO PROJECT RESOLVED the rail refuses and SAYS WHY rather than opening an empty pane.
func TestFileRailSlashCommandRefusesWithoutAProject(t *testing.T) {
	m, _ := newFileRailApp(t, 120, 40)
	m.closeFileRail()
	m.projectScope = ""
	m.chatConvID = ""
	m.active = TabExecution

	runSlashCommand(t, m, "/files")
	if m.fileRailOpen() {
		t.Fatal("the rail opened with no project resolved")
	}
	if notice := m.dock.Notice; !strings.Contains(notice, "no project") {
		t.Errorf("the refusal notice is %q, want it to name the missing project", notice)
	}
}

// AN OPEN SCREEN FORM (`ClaimsKeys`) keeps `f` and `F` as literal form text, never toggling the rail.
func TestFileRailFRespectsAScreenKeyClaim(t *testing.T) {
	m, _ := newFileRailApp(t, 120, 40)
	m.closeFileRail()
	cs := &claimStub{id: TabAutomation, claim: true}
	m.RegisterScreen(TabAutomation, cs)
	m.SwitchTo(TabAutomation)
	m.setFocus(focusContent)

	for _, r := range []string{"f", "F"} {
		nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)})
		m = nm.(*App)
	}
	if m.fileRailOpen() {
		t.Fatal("f/F toggled the file rail while a screen claimed keys")
	}
	if len(cs.keys) != 2 || cs.keys[0] != "f" || cs.keys[1] != "F" {
		t.Errorf("screen claimed keys = %v, want [f F]", cs.keys)
	}
}

func TestFileRailEscFromComposerHandsFocusToContentAndF(t *testing.T) {
	m, _ := newFileRailApp(t, 120, 40)
	m.closeFileRail()
	m.SwitchTo(TabAsk)
	m.setFocus(focusComposer)
	m.dock.SetValue("")

	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = nm.(*App)
	if m.chatFocus != focusContent {
		t.Fatalf("esc from composer left chatFocus=%v, want focusContent", m.chatFocus)
	}
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
	m = nm.(*App)
	m.drainFileRail(t)
	if !m.fileRailOpen() {
		t.Fatal("f after esc did not open file rail")
	}
}
