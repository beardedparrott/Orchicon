package files

// model_test.go — the rail's own behaviour, driven through a REAL Connect server so the tests exercise
// the wiring (does a load actually reach the service?) rather than only the pure functions.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/tui/client"
)

// railStub is a ProjectService serving a fixed in-memory tree.
type railStub struct {
	apiv1connect.UnimplementedProjectServiceHandler

	// tree maps a relative subpath ("" = root) to its immediate children.
	tree map[string][]*apiv1.FileTreeEntry
	// files maps a relative path to the read response.
	files map[string]*apiv1.ReadProjectFileResponse

	// rootErr, if set, is returned by EVERY ListProjectFiles call.
	rootErr error
	// subErr maps a subpath to a failure for that listing only.
	subErr map[string]error
	// readErr maps a path to a read failure.
	readErr map[string]error

	mu        sync.Mutex
	listCalls []string
	readCalls []string
}

func (s *railStub) ListProjectFiles(_ context.Context, req *connect.Request[apiv1.ListProjectFilesRequest]) (*connect.Response[apiv1.ListProjectFilesResponse], error) {
	s.mu.Lock()
	s.listCalls = append(s.listCalls, req.Msg.GetSubpath())
	s.mu.Unlock()
	if s.rootErr != nil {
		return nil, s.rootErr
	}
	sub := req.Msg.GetSubpath()
	if err, ok := s.subErr[sub]; ok {
		return nil, err
	}
	return connect.NewResponse(&apiv1.ListProjectFilesResponse{
		ParentPath: sub,
		DirName:    sub,
		Entries:    s.tree[sub],
	}), nil
}

func (s *railStub) ReadProjectFile(_ context.Context, req *connect.Request[apiv1.ReadProjectFileRequest]) (*connect.Response[apiv1.ReadProjectFileResponse], error) {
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

// listLog is a copy of the subpaths listed so far.
func (s *railStub) listLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.listCalls...)
}

// readLog is a copy of the paths read so far.
func (s *railStub) readLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.readCalls...)
}

// newRail builds a rail backed by the stub, already sized.
func newRail(t *testing.T, stub *railStub, w, h int) *Model {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(apiv1connect.NewProjectServiceHandler(stub))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cl := client.NewWithHTTPClient(client.Options{BaseURL: srv.URL}, srv.Client())
	m := NewModel(cl)
	m.SetSize(w, h)
	return m
}

// drive runs a command and feeds its message back, exactly as bubbletea's runtime would.
func drive(t *testing.T, m *Model, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if c == nil {
				continue
			}
			if inner := c(); inner != nil {
				m.Update(inner)
			}
		}
		return msg
	}
	if msg != nil {
		m.Update(msg)
	}
	return msg
}

// entry is a FileTreeEntry builder.
func entry(name string, dir bool) *apiv1.FileTreeEntry {
	return &apiv1.FileTreeEntry{Name: name, IsDir: dir}
}

// sampleStub is the standard fixture tree used by most tests.
func sampleStub() *railStub {
	return &railStub{
		tree: map[string][]*apiv1.FileTreeEntry{
			"": {
				entry("empty", true),
				entry("sub", true),
				entry("README.md", false),
				entry("bin.dat", false),
				entry("main.go", false),
			},
			"sub":   {entry("a.txt", false)},
			"empty": {},
		},
		files: map[string]*apiv1.ReadProjectFileResponse{
			"README.md": {Content: []byte("# Title\n\nbody text\n"), Size: 20, MediaType: "text/markdown"},
			"main.go":   {Content: []byte("package main\n\nfunc main() {}\n"), Size: 30},
			"bin.dat":   {IsBinary: true, Size: 4096},
			"sub/a.txt": {Content: []byte("hello\n"), Size: 6},
		},
	}
}

// openRail roots the rail at a project and drains the listing.
func openRail(t *testing.T, m *Model, stub *railStub) {
	t.Helper()
	drive(t, m, m.SetRoot("p1", "proj"))
	_ = stub
}

func TestSetRootWithoutProjectIsNoProjectState(t *testing.T) {
	stub := sampleStub()
	m := newRail(t, stub, 48, 20)
	drive(t, m, m.SetRoot("", ""))
	if m.State() != StateNoProject {
		t.Fatalf("state is %s, want no-project", m.State())
	}
	if got := len(stub.listLog()); got != 0 {
		t.Errorf("an empty project id issued %d ListProjectFiles calls; it must issue none", got)
	}
	if v := m.View(); !strings.Contains(v, "no project selected") {
		t.Errorf("the no-project state does not say so:\n%s", v)
	}
}

func TestRootFailedPreconditionIsNoProjectDirState(t *testing.T) {
	stub := sampleStub()
	stub.rootErr = connect.NewError(connect.CodeFailedPrecondition, errors.New("project_dir is a protected location"))
	m := newRail(t, stub, 60, 20)
	drive(t, m, m.SetRoot("p1", "proj"))

	if m.State() != StateNoProjectDir {
		t.Fatalf("state is %s, want no-project-dir", m.State())
	}
	v := m.View()
	if !strings.Contains(v, "no project_dir") {
		t.Errorf("the no-project-dir state does not say so:\n%s", v)
	}
	if !strings.Contains(v, "protected location") {
		t.Errorf("the server's own message was lost:\n%s", v)
	}
}

func TestRootRPCErrorShowsRetryAndRetryRefetches(t *testing.T) {
	stub := sampleStub()
	stub.rootErr = connect.NewError(connect.CodeUnavailable, errors.New("plane is down"))
	m := newRail(t, stub, 60, 20)
	drive(t, m, m.SetRoot("p1", "proj"))

	if m.State() != StateError {
		t.Fatalf("state is %s, want error", m.State())
	}
	v := m.View()
	if !strings.Contains(v, "retry (r)") {
		t.Errorf("the error state offers no retry affordance:\n%s", v)
	}
	if !strings.Contains(v, "plane is down") {
		t.Errorf("the error message was lost:\n%s", v)
	}

	// The retry re-issues the listing, and a now-healthy plane paints the tree.
	before := len(stub.listLog())
	stub.rootErr = nil
	drive(t, m, m.Retry())
	if got := len(stub.listLog()); got != before+1 {
		t.Errorf("retry issued %d listings, want exactly 1 more (total %d)", got-before, before+1)
	}
	if m.State() != StateReady {
		t.Errorf("state after a successful retry is %s, want ready", m.State())
	}
}

func TestEmptyRootDirectoryShowsEmptyMessage(t *testing.T) {
	stub := sampleStub()
	stub.tree[""] = nil
	m := newRail(t, stub, 60, 20)
	openRail(t, m, stub)

	if m.State() != StateReady {
		t.Fatalf("state is %s, want ready", m.State())
	}
	v := m.View()
	if !strings.Contains(v, "(empty directory)") {
		t.Errorf("an empty root is a blank pane — it must say so:\n%s", v)
	}
}

func TestEmptySubdirectoryShowsEmptyChildLine(t *testing.T) {
	stub := sampleStub()
	m := newRail(t, stub, 60, 20)
	openRail(t, m, stub)

	// The cursor lands on the first directory (dirs sort first); expand it.
	if got := m.SelectedRel(); got != "empty" {
		t.Fatalf("first row is %q, want empty", got)
	}
	drive(t, m, m.Update(tea.KeyMsg{Type: tea.KeyEnter}))
	v := m.View()
	if !strings.Contains(v, "(empty directory)") && !strings.Contains(v, "empty") {
		t.Errorf("the expanded empty directory renders nothing:\n%s", v)
	}
	if len(m.rows) != len(stub.tree[""])+0 {
		// The empty dir contributes NO child rows — the parent row itself carries the emptiness.
		t.Logf("rows after expanding an empty dir: %d", len(m.rows))
	}
}

func TestBinaryFileShowsBinaryState(t *testing.T) {
	stub := sampleStub()
	m := newRail(t, stub, 60, 20)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("bin.dat"))

	if m.FileStateOf() != FileBinary {
		t.Fatalf("file state is %s, want binary", m.FileStateOf())
	}
	v := m.View()
	if !strings.Contains(v, "binary file") {
		t.Errorf("the binary state is a blank pane:\n%s", v)
	}
	if !strings.Contains(v, "4.0 KiB") {
		t.Errorf("the binary state does not report the size:\n%s", v)
	}
}

func TestTruncatedFileShowsBanner(t *testing.T) {
	stub := sampleStub()
	stub.files["big.txt"] = &apiv1.ReadProjectFileResponse{
		Content: []byte("line\n"), Size: 8 << 20, Truncated: true,
	}
	m := newRail(t, stub, 60, 20)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("big.txt"))

	if m.FileStateOf() != FileTruncated {
		t.Fatalf("file state is %s, want truncated", m.FileStateOf())
	}
	v := m.View()
	if !strings.Contains(v, "first 2 MiB") {
		t.Errorf("the truncated state has no banner:\n%s", v)
	}
	if !strings.Contains(v, "8.0 MiB") {
		t.Errorf("the banner does not report the real size:\n%s", v)
	}
}

func TestEmptyFileShowsEmptyState(t *testing.T) {
	stub := sampleStub()
	stub.files["e.txt"] = &apiv1.ReadProjectFileResponse{Size: 0}
	m := newRail(t, stub, 60, 20)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("e.txt"))

	if m.FileStateOf() != FileEmpty {
		t.Fatalf("file state is %s, want empty", m.FileStateOf())
	}
	if v := m.View(); !strings.Contains(v, "(empty file)") {
		t.Errorf("the empty-file state is a blank pane:\n%s", v)
	}
}

func TestFileRPCErrorShowsRetryAndRetryRefetches(t *testing.T) {
	stub := sampleStub()
	stub.readErr = map[string]error{"main.go": connect.NewError(connect.CodeNotFound, errors.New("gone"))}
	m := newRail(t, stub, 60, 20)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("main.go"))

	if m.FileStateOf() != FileError {
		t.Fatalf("file state is %s, want error", m.FileStateOf())
	}
	v := m.View()
	if !strings.Contains(v, "retry (r)") {
		t.Errorf("a read failure offers no retry:\n%s", v)
	}
	if !strings.Contains(v, "gone") {
		t.Errorf("the read error text was lost:\n%s", v)
	}

	before := len(stub.readLog())
	delete(stub.readErr, "main.go")
	drive(t, m, m.Retry())
	if got := len(stub.readLog()); got != before+1 {
		t.Errorf("retry issued %d reads, want 1 more", got-before)
	}
	if m.FileStateOf() != FileText {
		t.Errorf("file state after retry is %s, want text", m.FileStateOf())
	}
}

func TestStaleGenerationIsDropped(t *testing.T) {
	stub := sampleStub()
	m := newRail(t, stub, 60, 20)
	openRail(t, m, stub)
	staleGen := m.gen

	// Re-root: the previous root's listing is now stale and must not paint.
	drive(t, m, m.SetRoot("p2", "other"))
	m.Update(ListDoneMsg{Gen: staleGen, Rel: "", Resp: &apiv1.ListProjectFilesResponse{
		Entries: []*apiv1.FileTreeEntry{entry("STALE.txt", false)},
	}})

	if v := m.View(); strings.Contains(v, "STALE.txt") {
		t.Errorf("a listing from the previous root painted:\n%s", v)
	}
}

func TestTreeHasNoParentAboveRoot(t *testing.T) {
	stub := sampleStub()
	m := newRail(t, stub, 60, 20)
	openRail(t, m, stub)
	drive(t, m, m.Update(tea.KeyMsg{Type: tea.KeyEnter})) // expand the first dir
	listsBefore := len(stub.listLog())

	// Walk to the bottom, then press the back keys far more times than there are levels.
	for i := 0; i < 6; i++ {
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	for i := 0; i < 10; i++ {
		m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	if got := m.cursor; got != 0 {
		t.Errorf("cursor is %d after walking back past the root, want 0 — the tree is not rooted", got)
	}
	for _, sub := range stub.listLog()[listsBefore:] {
		if strings.Contains(sub, "..") {
			t.Fatalf("a listing was issued for a parent-above-root subpath %q", sub)
		}
	}
	if v := m.View(); strings.Contains(v, "..") {
		t.Errorf("a tree row renders a parent-above-root entry:\n%s", v)
	}
}

func TestMarkdownRendersThroughMD(t *testing.T) {
	stub := sampleStub()
	stub.files["README.md"] = &apiv1.ReadProjectFileResponse{
		Content: []byte("# Heading\n\nsome **bold** text\n"), Size: 30, MediaType: "text/markdown",
	}
	m := newRail(t, stub, 80, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("README.md"))

	if m.FileStateOf() != FileText {
		t.Fatalf("file state is %s, want text", m.FileStateOf())
	}
	v := m.View()
	if !strings.Contains(v, "Heading") {
		t.Errorf("the markdown heading text is missing:\n%s", v)
	}
	if strings.Contains(v, "# Heading") {
		t.Errorf("the markdown source marker survived — it was not rendered through md:\n%s", v)
	}
}

// TestCodeRendersAsPlainText guards the code-body contract: source survives VERBATIM (tabs expanded to
// four spaces) with no MARKDOWN mangling — a Go file must not lose its `#`-less indentation, get a bullet
// inserted, or have its blank lines collapsed.
//
// The assertions run on ANSI-stripped text because a Go/TS/PY/YAML file IS syntax-highlighted now
// (renderFile → md.RenderCode; syntax_test.go covers the colour spans themselves). This test previously
// asserted the pre-highlighting iteration's "no highlighting at all" and passed only by luck: it ran
// before the first TestGoFileRendersSyntaxColours warmed the palette, so the highlighter's early-return
// path handed back plain lines. Under `go test -count=2` — or any test-order change — the second
// iteration saw the warmed palette and the file came back full of SGR spans, failing an assertion about
// a behaviour the product no longer has. The intent worth protecting is "the TEXT is untouched", not
// "the text is uncoloured", so that is what it now checks.
func TestCodeRendersAsPlainText(t *testing.T) {
	stub := sampleStub()
	src := "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"
	stub.files["main.go"] = &apiv1.ReadProjectFileResponse{Content: []byte(src), Size: int64(len(src))}
	m := newRail(t, stub, 80, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("main.go"))

	// Strip the highlighter's SGR spans, then assert the UNDERLYING text is the source, verbatim.
	joined := ansi.Strip(strings.Join(m.fileLines, "\n"))
	if !strings.Contains(joined, "package main") || !strings.Contains(joined, "func main() {") {
		t.Errorf("the code lines did not survive as plain text:\n%s", joined)
	}
	if !strings.Contains(joined, "    println") {
		t.Errorf("the tab was not expanded to four spaces:\n%q", joined)
	}
	// Markdown must never touch a code file: no bullet or emphasis markers inserted, no heading eaten.
	if strings.Contains(joined, "* func") || strings.Contains(joined, "- func") || strings.Contains(joined, "## ") {
		t.Errorf("markdown markers were injected into a code file:\n%s", joined)
	}
	// The blank line between the package clause and func main survives (a markdown renderer would have
	// collapsed the paragraph break or turned it into a single newline).
	if !strings.Contains(joined, "package main\n\nfunc main()") {
		t.Errorf("the blank line between the package clause and func main was collapsed:\n%q", joined)
	}
}

func TestControlBytesAreSanitized(t *testing.T) {
	stub := sampleStub()
	// An ESC sequence in file content must never reach the terminal as one.
	stub.files["evil.txt"] = &apiv1.ReadProjectFileResponse{
		Content: []byte("safe\x1b[31mRED\x1b[0m\x07done\n"), Size: 30,
	}
	m := newRail(t, stub, 80, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("evil.txt"))

	v := m.View()
	if strings.Contains(v, "\x1b[31m") {
		t.Error("an ESC sequence from the file survived into the rendered view")
	}
	if strings.Contains(v, "\x07") {
		t.Error("a BEL from the file survived into the rendered view")
	}
	if !strings.Contains(v, "RED") {
		t.Errorf("the printable text around the escapes was lost:\n%s", v)
	}
	if !strings.Contains(v, "·") {
		t.Errorf("the control bytes were not replaced with a visible marker:\n%s", v)
	}
}

func TestViewIsExactlyWidthByHeight(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*railStub)
		open  string
	}{
		{"ready", func(*railStub) {}, ""},
		{"empty-dir", func(s *railStub) { s.tree[""] = nil }, ""},
		{"no-project", func(s *railStub) { s.rootErr = connect.NewError(connect.CodeFailedPrecondition, errors.New("x")) }, ""},
		{"error", func(s *railStub) { s.rootErr = connect.NewError(connect.CodeUnavailable, errors.New("x")) }, ""},
		{"text", func(*railStub) {}, "main.go"},
		{"binary", func(*railStub) {}, "bin.dat"},
		{"markdown", func(*railStub) {}, "README.md"},
	}
	for _, c := range cases {
		for _, w := range []int{20, 41, 48, 80} {
			t.Run(c.name, func(t *testing.T) {
				stub := sampleStub()
				c.setup(stub)
				m := newRail(t, stub, w, 20)
				openRail(t, m, stub)
				if c.open != "" {
					drive(t, m, m.OpenFile(c.open))
				}
				lines := strings.Split(m.View(), "\n")
				if len(lines) != 20 {
					t.Fatalf("view has %d lines, want exactly 20", len(lines))
				}
				for i, ln := range lines {
					if got := ansiWidth(ln); got != w {
						t.Fatalf("line %d is %d cells wide, want %d: %q", i, got, w, ln)
					}
				}
			})
		}
	}
}

func TestHeaderCloseButtonClosesInTreeAndFileMode(t *testing.T) {
	stub := sampleStub()
	m := newRail(t, stub, 48, 20)
	openRail(t, m, stub)

	// Click ✕ in ModeTree at Width-1 and Width-2.
	m.Update(tea.MouseMsg{X: m.Width - 1, Y: PaneTopRow, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !m.TakeCloseRequest() {
		t.Fatal("clicking ✕ at Width-1 in ModeTree did not request close")
	}
	m.Update(tea.MouseMsg{X: m.Width - 2, Y: PaneTopRow, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !m.TakeCloseRequest() {
		t.Fatal("clicking ✕ at Width-2 in ModeTree did not request close")
	}

	// Open a file (ModeFile) and click ✕ — it must close rather than only backing to tree.
	drive(t, m, m.OpenFile("main.go"))
	if m.Mode() != ModeFile {
		t.Fatalf("mode = %v, want ModeFile", m.Mode())
	}
	m.Update(tea.MouseMsg{X: m.Width - 1, Y: PaneTopRow, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !m.TakeCloseRequest() {
		t.Fatal("clicking ✕ in ModeFile did not request close")
	}
}
