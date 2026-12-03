// Package tui — file_e2e_fixture_test.go — the shared E2E plane for the file-browser
// real-PTY gate (file_e2e_pty_test.go). It serves ProjectService through the REAL containment code
// (project.ReadFileInDir / project.ListFilesInDir, shared with the production server), so the
// containment assertions prove the server's own rules rather than a test-local reimplementation.
package tui

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/project"
	"github.com/creack/pty"
)

// FileBrowserE2ESecret is the outside-tree leak sentinel both harnesses grep for. It matches the
// OUTSIDE_SECRET_7f3a line scripts/file-browser-e2e-fixture.sh writes into <root>/outside/SECRET.txt.
const FileBrowserE2ESecret = "OUTSIDE_SECRET_7f3a"

// fileE2EProjectIDs are the three projects the E2E plane serves: a real project_dir, one with no
// project_dir (FailedPrecondition), and one whose directory never exists (real RPC listing error).
const (
	fileE2EMainID   = "p-main"
	fileE2ENoDirID  = "p-nodir"
	fileE2EBrokenID = "p-broken"
	fileE2EConvID   = "c-long"
)

// fileE2EFixture runs scripts/file-browser-e2e-fixture.sh into a fresh temp root and returns the
// project directory plus the outside directory (for leak assertions).
func fileE2EFixture(t *testing.T) (projectDir, outsideDir string) {
	t.Helper()
	root := t.TempDir()
	cmd := exec.Command("bash", "../../scripts/file-browser-e2e-fixture.sh", root)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture script: %v\n%s", err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(line, "PROJECT_DIR="); ok {
			projectDir = v
		}
		if v, ok := strings.CutPrefix(line, "OUTSIDE_DIR="); ok {
			outsideDir = v
		}
	}
	if projectDir == "" || outsideDir == "" {
		t.Fatalf("fixture script printed no dirs:\n%s", out)
	}
	t.Cleanup(func() {
		// The locked/ fixture dir is chmod 000; give TempDir removal its write bit back.
		_ = os.Chmod(filepath.Join(projectDir, "locked"), 0o755)
	})
	return projectDir, outsideDir
}

// fileE2EProjectService serves the three projects through the REAL containment wrappers, so an
// InvalidArgument refusal in the test is the same refusal the production server returns.
type fileE2EProjectService struct {
	apiv1connect.UnimplementedProjectServiceHandler
	dirs map[string]string
}

func (f *fileE2EProjectService) ListProjects(_ context.Context, _ *connect.Request[v1.ListProjectsRequest]) (*connect.Response[v1.ListProjectsResponse], error) {
	names := map[string]string{fileE2EMainID: "fbe2e-main", fileE2ENoDirID: "fbe2e-nodir", fileE2EBrokenID: "fbe2e-broken"}
	out := &v1.ListProjectsResponse{}
	for id, name := range names {
		out.Projects = append(out.Projects, &v1.Project{Id: id, Name: name, ProjectDir: f.dirs[id]})
	}
	return connect.NewResponse(out), nil
}

func (f *fileE2EProjectService) GetProject(_ context.Context, req *connect.Request[v1.GetProjectRequest]) (*connect.Response[v1.GetProjectResponse], error) {
	names := map[string]string{fileE2EMainID: "fbe2e-main", fileE2ENoDirID: "fbe2e-nodir", fileE2EBrokenID: "fbe2e-broken"}
	return connect.NewResponse(&v1.GetProjectResponse{
		Project: &v1.Project{Id: req.Msg.Id, Name: names[req.Msg.Id], ProjectDir: f.dirs[req.Msg.Id]},
	}), nil
}

func (f *fileE2EProjectService) ListProjectFiles(_ context.Context, req *connect.Request[v1.ListProjectFilesRequest]) (*connect.Response[v1.ListProjectFilesResponse], error) {
	resp, err := project.ListFilesInDir(f.dirs[req.Msg.Id], req.Msg.Subpath)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (f *fileE2EProjectService) ReadProjectFile(_ context.Context, req *connect.Request[v1.ReadProjectFileRequest]) (*connect.Response[v1.ReadProjectFileResponse], error) {
	resp, err := project.ReadFileInDir(f.dirs[req.Msg.Id], req.Msg.Path)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// fileE2EAskService serves one conversation bound to the main project with a 120-row alternating
// transcript — the content the resize/scroll test scrolls beneath the rail.
type fileE2EAskService struct {
	apiv1connect.UnimplementedAskOrchiconServiceHandler
}

func (fileE2EAskService) ListConversations(_ context.Context, _ *connect.Request[v1.ListConversationsRequest]) (*connect.Response[v1.ListConversationsResponse], error) {
	return connect.NewResponse(&v1.ListConversationsResponse{Conversations: []*v1.Conversation{
		{Id: fileE2EConvID, Title: "fbe2e-long", MessageCount: 120, ProjectId: fileE2EMainID},
	}}), nil
}

func (fileE2EAskService) ListMessages(_ context.Context, req *connect.Request[v1.ListMessagesRequest]) (*connect.Response[v1.ListMessagesResponse], error) {
	msgs := make([]*v1.ChatMessage, 0, 120)
	for i := 1; i <= 120; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		msgs = append(msgs, &v1.ChatMessage{
			Id:             fmt.Sprintf("m%03d", i),
			ConversationId: req.Msg.GetConversationId(),
			Role:           role,
			Content:        fmt.Sprintf("transcript row %03d", i),
		})
	}
	return connect.NewResponse(&v1.ListMessagesResponse{Messages: msgs}), nil
}

func (fileE2EAskService) GetConversation(_ context.Context, req *connect.Request[v1.GetConversationRequest]) (*connect.Response[v1.GetConversationResponse], error) {
	return connect.NewResponse(&v1.GetConversationResponse{Conversation: &v1.Conversation{
		Id: req.Msg.GetId(), Title: "fbe2e-long", MessageCount: 120,
	}}), nil
}

// fileE2EPlane starts the disposable plane the file-browser PTY tests launch against.
func fileE2EPlane(t *testing.T, dirs map[string]string) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/versionz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"v9.9.9-filee2e"}`))
	})
	pp, ph := apiv1connect.NewProjectServiceHandler(&fileE2EProjectService{dirs: dirs})
	mux.Handle(pp, ph)
	ap, ah := apiv1connect.NewAskOrchiconServiceHandler(fileE2EAskService{})
	mux.Handle(ap, ah)
	ep, eh := apiv1connect.NewExecutionServiceHandler(diffE2EExecutionService{})
	mux.Handle(ep, eh)
	fp, fh := apiv1connect.NewFileEditServiceHandler(&diffE2EFileEditService{files: diffE2EFixtureFiles()})
	mux.Handle(fp, fh)
	authPath, authHandler := apiv1connect.NewAuthServiceHandler(diffE2EAuthService{})
	mux.Handle(authPath, authHandler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// fileE2ELaunch starts orch with cmd.Dir=dir (launch-dir scoping) and waits for the composer prompt.
func fileE2ELaunch(t *testing.T, url, dir string, cols, rows int) *ptySession {
	t.Helper()
	bin := orchBinPath(t)
	home := t.TempDir()
	writeOrchConfig(t, home, url)
	s := startOrchPtyDir(t, bin, url, home, dir, cols, rows)
	waitForFrame(t, s, cols, rows, 8*time.Second, "❯")
	// Let the shell finish its capability handshake + first live loads before typing (diff gate idiom).
	time.Sleep(5 * time.Second)
	return s
}

// startOrchPtyDir is startOrchPtySized rooted at dir (launch-dir scoping), so the shell asks no
// launch question and the file rail scopes to that directory's project.
func startOrchPtyDir(t *testing.T, bin, planeURL, home, dir string, cols, rows int) *ptySession {
	t.Helper()
	cmd := exec.Command(bin)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"ORCHICON_URL="+planeURL,
		"ORCHICON_TOKEN=oc_file_e2e",
		"TERM=xterm-256color",
		"HOME="+home,
		"ORCHICON_CONFIG_DIR="+filepath.Join(home, ".orchicon"),
	)
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		t.Fatalf("pty start: %v", err)
	}
	s := &ptySession{cmd: cmd, tty: tty}
	t.Cleanup(s.close)
	go s.readLoop()
	return s
}

// contentFocus focuses the ASK tab's content pane (the F1-then-F4 idiom from
// file_rail_pty_test.go), so `f` opens the rail instead of typing into the composer or the wrong
// tab's pane. Fresh shells launch on Execution, and Execution's own j/k/G pane would swallow the rail
// navigation — the tests must be on Ask where transcript row 001 proves the pane.
func contentFocus(t *testing.T, s *ptySession, cols, rows int) *screen {
	t.Helper()
	_, _ = s.tty.WriteString("\x1bOP") // F1 → Ask (opens its submenu, file_rail_pty_test.go idiom)
	time.Sleep(time.Second)
	_, _ = s.tty.WriteString("\x1b") // esc closes the menu
	time.Sleep(1500 * time.Millisecond)
	_, _ = s.tty.WriteString("\x1bOS") // F4
	time.Sleep(time.Second)
	_, _ = s.tty.WriteString("\x1b") // esc closes the menu
	time.Sleep(1500 * time.Millisecond)
	_, _ = s.tty.WriteString("\x1b") // esc drops focus to content
	time.Sleep(500 * time.Millisecond)
	return waitForFrame(t, s, cols, rows, 6*time.Second, "ctrl+g composer")
}

// fileE2EDump writes the text frame plus a per-row fg/bg run summary for the rail columns (the
// highlight/band evidence the ANSI frame alone cannot carry).
func fileE2EDump(t *testing.T, name string, scr *screen) {
	t.Helper()
	dumpFrame(t, name, scr)
	dir := os.Getenv("ORCH_FILE_E2E_OUT")
	if dir == "" {
		return
	}
	var b strings.Builder
	for r := 0; r < scr.rows; r++ {
		fmt.Fprintf(&b, "row %02d text=%q\n", r, scr.row(r))
		var runs strings.Builder
		prevFG, prevBG, start := "", "", 0
		flush := func(c int) {
			if c > start {
				fmt.Fprintf(&runs, " [%d-%d fg=%q bg=%q]", start, c-1, prevFG, prevBG)
			}
		}
		for c := 0; c < scr.cols; c++ {
			if fg, bg := scr.cellFG(r, c), scr.cellBG(r, c); fg != prevFG || bg != prevBG {
				flush(c)
				prevFG, prevBG, start = fg, bg, c
			}
		}
		flush(scr.cols)
		fmt.Fprintf(&b, "row %02d runs:%s\n", r, runs.String())
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Logf("ansi dump skipped (mkdir): %v", err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, name+".ansi.txt"), []byte(b.String()), 0o644); err != nil {
		t.Logf("ansi dump skipped (write): %v", err)
	}
}

// railCursorRow scans the rail columns for the selected-row background (theme.DiffFileSel paints
// the cursor row): the tree always renders the cursor with a non-default bg, so the first rail-column
// cell with a bg set marks the cursor row. Returns -1 when no cursor paint is found.
func railCursorRow(scr *screen, railLeft int) int {
	for r := 0; r < scr.rows; r++ {
		for c := railLeft; c < scr.cols; c++ {
			if scr.grid[r][c] != ' ' && scr.cellBG(r, c) != "" {
				return r
			}
		}
	}
	return -1
}

// settleTree navigates only when the tree is stable: it polls until two consecutive frames are
// identical, draining any in-flight ListDoneMsg that would reset the cursor mid-navigation.
func settleTree(t *testing.T, s *ptySession, cols, rows int) *screen {
	t.Helper()
	prev := ""
	for i := 0; i < 10; i++ {
		time.Sleep(500 * time.Millisecond)
		scr := replay(t, s, cols, rows)
		txt := screenText(scr)
		if txt == prev && strings.Contains(txt, "main.go") {
			return scr
		}
		prev = txt
	}
	return replay(t, s, cols, rows)
}

// skipFileE2E skips unless ORCH_FILE_E2E=1, mirroring skipDiffE2E's opt-in shape.
func skipFileE2E(t *testing.T) {
	t.Helper()
	if os.Getenv("ORCH_FILE_E2E") != "1" {
		t.Skip("real-pty file-rail gate: set ORCH_FILE_E2E=1 (and ORCH_PTY_SMOKE=1 from a terminal) to run")
	}
	skipInteractivePTY(t)
	if testing.Short() {
		t.Skip("real-pty file-rail gate: skipped in -short")
	}
}

// assertNoSecret fails if the live PTY buffer (or a text blob) carries outside-tree bytes.
func assertNoSecret(t *testing.T, s *ptySession, outsideDir string, blobs ...string) {
	t.Helper()
	raw := s.readFor(0)
	for _, blob := range append([]string{raw}, blobs...) {
		if strings.Contains(blob, FileBrowserE2ESecret) {
			t.Fatalf("outside-tree sentinel leaked into a client surface:\n%s", tailOf(blob, 2000))
		}
		if outsideDir != "" && strings.Contains(blob, outsideDir) {
			t.Fatalf("outside-tree path leaked into a client surface:\n%s", tailOf(blob, 2000))
		}
	}
}
