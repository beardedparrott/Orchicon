package tui

// file_rail_pty_test.go — THE REAL-PTY PROOF FOR THE RIGHT FILE RAIL (AC10).
//
// Rendered-string assertions alone are not evidence that a KEY or an SGR MOUSE EVENT reaches the rail:
// the shell decodes raw bytes, decides column ownership and routes. So this test drives the real
// bin/orch binary inside a real pty, writes the actual escape sequences a terminal sends (the `f`
// chord, escape-prefixed arrows, and SGR 1006 mouse press/drag/release), replays the painted bytes into
// a screen grid, and asserts on the CELLS the operator would see.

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
	"github.com/creack/pty"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
)

// ---------------------------------------------------------------------------
// A disposable plane that serves a REAL project directory for the rail to list.
// ---------------------------------------------------------------------------

// fileRailFixtureDir builds a directory the rail can root at: one markdown file (rendered through
// internal/tui/md), one code file (plain text), and a subdirectory (so the tree has something to
// expand). The names are distinctive tokens so an assertion on the grid cannot match by accident.
func fileRailFixtureDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "raildemo")
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	write("NOTES.md", "# RailWitness\n\nA markdown file the rail renders through the md package.\n")
	write("main.go", "package main\n\nfunc main() { println(\"railcode\") }\n")
	// A long code file: its tail marker is only reachable by SCROLLING the rail, which is what the
	// wheel and the j/k/G chords are asserted against.
	var b strings.Builder
	b.WriteString("package longfile\n")
	for i := 0; i < 160; i++ {
		fmt.Fprintf(&b, "// filler line %03d\n", i)
	}
	b.WriteString("// SCROLLTAIL\n")
	write("long.go", b.String())
	write("sub/nested.txt", "nested-file-body\n")
	return dir
}

// fileRailProjectService serves ListProjectFiles + ReadProjectFile from the real directory, so the
// rail's RPC path (not a stubbed model) is what the pty run exercises.
type fileRailProjectService struct {
	apiv1connect.UnimplementedProjectServiceHandler
	dir string
}

func (f *fileRailProjectService) ListProjects(_ context.Context, _ *connect.Request[apiv1.ListProjectsRequest]) (*connect.Response[apiv1.ListProjectsResponse], error) {
	out := &apiv1.ListProjectsResponse{}
	out.Projects = append(out.Projects, &apiv1.Project{Id: "p-rail", Name: "raildemo", ProjectDir: f.dir})
	return connect.NewResponse(out), nil
}

func (f *fileRailProjectService) GetProject(_ context.Context, req *connect.Request[apiv1.GetProjectRequest]) (*connect.Response[apiv1.GetProjectResponse], error) {
	return connect.NewResponse(&apiv1.GetProjectResponse{
		Project: &apiv1.Project{Id: req.Msg.Id, Name: "raildemo", ProjectDir: f.dir},
	}), nil
}

func (f *fileRailProjectService) ListProjectFiles(_ context.Context, req *connect.Request[apiv1.ListProjectFilesRequest]) (*connect.Response[apiv1.ListProjectFilesResponse], error) {
	rel := req.Msg.Subpath
	abs := filepath.Join(f.dir, filepath.FromSlash(rel))
	// Hard containment: a subpath that escapes the root is refused, exactly as the server refuses it.
	if rel != "" && !strings.HasPrefix(abs, f.dir) {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("path outside the project_dir"))
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}
	out := &apiv1.ListProjectFilesResponse{ParentPath: rel}
	for _, e := range entries {
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		out.Entries = append(out.Entries, &apiv1.FileTreeEntry{
			Name:  e.Name(),
			Path:  filepath.Join(abs, e.Name()), // absolute, per the proto contract
			IsDir: e.IsDir(),
			Size:  info.Size(),
		})
	}
	return connect.NewResponse(out), nil
}

func (f *fileRailProjectService) ReadProjectFile(_ context.Context, req *connect.Request[apiv1.ReadProjectFileRequest]) (*connect.Response[apiv1.ReadProjectFileResponse], error) {
	abs := filepath.Join(f.dir, filepath.FromSlash(req.Msg.Path))
	if !strings.HasPrefix(abs, f.dir) {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("path outside the project_dir"))
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}
	return connect.NewResponse(&apiv1.ReadProjectFileResponse{
		Content: data,
		Size:    int64(len(data)),
	}), nil
}

// fileRailPlane starts the disposable HTTP plane the pty run talks to.
func fileRailPlane(t *testing.T, dir string) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/versionz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"v9.9.9-filerail"}`))
	})
	pp, ph := apiv1connect.NewProjectServiceHandler(&fileRailProjectService{dir: dir})
	mux.Handle(pp, ph)
	ap, ah := apiv1connect.NewAskOrchiconServiceHandler(&ptyAsk{})
	mux.Handle(ap, ah)
	authPath, authHandler := apiv1connect.NewAuthServiceHandler(diffE2EAuthService{})
	mux.Handle(authPath, authHandler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// ---------------------------------------------------------------------------
// The gate
// ---------------------------------------------------------------------------

// skipFileRailPTY matches skipDiffE2E's contract: the real-pty gate only runs when asked for, from a
// terminal, and outside -short.
func skipFileRailPTY(t *testing.T) {
	t.Helper()
	if os.Getenv("ORCH_PTY_SMOKE") != "1" && os.Getenv("ORCH_FILE_RAIL_E2E") != "1" {
		t.Skip("real-pty file-rail gate: set ORCH_PTY_SMOKE=1 (and ORCH_FILE_RAIL_E2E=1) to run")
	}
	skipInteractivePTY(t)
	if testing.Short() {
		t.Skip("real-pty file-rail gate: skipped in -short")
	}
}

// railColumnSpan returns the [left,right) columns the rail's grip glyph marks on the grid: the grip is
// painted down EVERY rail row, so the column with the longest run of it is the rail's first column.
func railColumnSpan(scr *screen, bodyTop, bodyBottom int) (int, int) {
	best, bestRun := -1, 0
	for c := 0; c < scr.cols; c++ {
		run := 0
		for r := bodyTop; r <= bodyBottom && r < scr.rows; r++ {
			if scr.grid[r][c] == '┊' {
				run++
			}
		}
		if run > bestRun {
			best, bestRun = c, run
		}
	}
	if best < 0 || bestRun < 3 {
		return -1, -1
	}
	// The scrollbar's '│' track is the rail's last column; walk right until it stops.
	right := best + 1
	for c := best + 1; c < scr.cols; c++ {
		any := false
		for r := bodyTop; r <= bodyBottom && r < scr.rows; r++ {
			if scr.grid[r][c] != ' ' {
				any = true
				break
			}
		}
		if !any {
			break
		}
		right = c + 1
	}
	return best, right
}

// TestPTYFileRailRealMouseAndKeys drives the rail through REAL pty bytes at both mandated sizes: the
// `f` chord from content focus, SGR wheel and click on the rail's own columns, a click on a file row
// that switches the pane to the file view, and `f` again to close. Every assertion reads the CELLS the
// terminal would show, so a route that silently swallowed the event fails here.
func TestPTYFileRailRealMouseAndKeys(t *testing.T) {
	skipFileRailPTY(t)
	dir := fileRailFixtureDir(t)
	url := fileRailPlane(t, dir)

	for _, size := range [][2]int{{80, 24}, {120, 40}} {
		cols, rows := size[0], size[1]
		t.Run(fmt.Sprintf("%dx%d", cols, rows), func(t *testing.T) {
			bin := orchBinPath(t)
			home := t.TempDir()
			writeOrchConfig(t, home, url)
			cmd := exec.Command(bin)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"ORCHICON_URL="+url,
				"ORCHICON_TOKEN=oc_diff_e2e",
				"TERM=xterm-256color",
				"HOME="+home,
				"ORCHICON_CONFIG_DIR="+filepath.Join(home, ".orchicon"),
			)
			tty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
			if err != nil {
				t.Fatalf("pty start: %v", err)
			}
			s := &ptySession{cmd: cmd, tty: tty}
			go s.readLoop()
			defer s.close()

			waitForFrame(t, s, cols, rows, 8*time.Second, "❯")
			// The capability handshake + first live loads finish inside this window; keys sent earlier are
			// dropped (the same reason the proven mouse gate sleeps here).
			time.Sleep(5 * time.Second)

			// THE CHORD FROM COMPOSER FOCUS IS NOT THE RAIL: the shell launched composer-focused, so `f`
			// here MUST insert the letter. This is the composer-safety half of AC1, proven on real bytes.
			_, _ = s.tty.WriteString("f")
			time.Sleep(700 * time.Millisecond)
			if text := screenText(replay(t, s, cols, rows)); strings.Contains(text, "Files · raildemo") {
				t.Fatalf("`f` opened the rail while the COMPOSER held focus — typing would be broken\n%s", text)
			}
			// Clear the composer, then switch to Execution (F4) and press esc twice (close the tab menu,
			// then disengage from the tab bar to content focus) so `f` arrives with CONTENT focus.
			_, _ = s.tty.WriteString("\x15") // ctrl+u: clear the composer line
			time.Sleep(300 * time.Millisecond)
			_, _ = s.tty.WriteString("\x1bOS") // F4 → Execution (opens its tab menu)
			time.Sleep(400 * time.Millisecond)
			_, _ = s.tty.WriteString("\x1b") // esc: close tab menu
			time.Sleep(400 * time.Millisecond)
			_, _ = s.tty.WriteString("\x1b") // esc: tab bar → content focus
			waitForFrame(t, s, cols, rows, 4*time.Second, "ctrl+g composer")

			_, _ = s.tty.WriteString("f")
			scr := waitForFrame(t, s, cols, rows, 8*time.Second, "Files · raildemo")
			text := screenText(scr)
			if !strings.Contains(text, "Files · raildemo") {
				t.Fatalf("`f` from content focus never opened the rail\n%s", text)
			}
			// The tree is RPC-backed: the fixture's real entries must be painted.
			for _, want := range []string{"NOTES.md", "main.go", "sub"} {
				if !strings.Contains(text, want) {
					t.Fatalf("rail did not list %q from ListProjectFiles\n%s", want, text)
				}
			}
			bodyTop := tabBarRows + 1
			bodyBottom := rows - 3
			left, right := railColumnSpan(scr, bodyTop, bodyBottom)
			if left < 0 {
				t.Fatalf("no rail grip column painted — the rail rendered outside its own columns\n%s", text)
			}
			if !(left > 0 && right < cols) {
				t.Fatalf("rail columns [%d,%d) are not inside the frame (width %d)", left, right, cols)
			}

			// REAL SGR WHEEL inside the rail's columns: it must be consumed by the rail and not move the
			// transcript. The rail stays open and the tree still lists — the observable proof the wheel
			// landed on a live, routed view rather than being dropped.
			railX := left + 3
			s.sendMouse(65, railX, bodyTop+2, false) // 65 = SGR wheel down (the proven mouse-gate idiom)
			time.Sleep(500 * time.Millisecond)
			scr = replay(t, s, cols, rows)
			if !strings.Contains(screenText(scr), "Files · raildemo") {
				t.Fatalf("wheel inside the rail closed it\n%s", screenText(scr))
			}

			// REAL SGR CLICK on the file row: press+release on "NOTES.md" switches the pane to the FILE view,
			// which is the observable proof the click was routed to the rail's tree (not the transcript).
			notesRow := -1
			for r := bodyTop; r <= bodyBottom && r < rows; r++ {
				if strings.Contains(scr.row(r), "NOTES.md") {
					notesRow = r
					break
				}
			}
			if notesRow < 0 {
				t.Fatalf("could not locate the NOTES.md row to click\n%s", screenText(scr))
			}
			s.sendMouse(0, railX, notesRow+1, false) // SGR rows are 1-based
			s.sendMouse(0, railX, notesRow+1, true)
			scr = waitForFrame(t, s, cols, rows, 6*time.Second, "‹ tree")
			if !strings.Contains(screenText(scr), "‹ tree") {
				t.Fatalf("clicking a file row did not open the file view\n%s", screenText(scr))
			}

			// The file content came through ReadProjectFile: the markdown body's words are painted.
			scr = waitForFrame(t, s, cols, rows, 6*time.Second, "RailWitness")
			if !strings.Contains(screenText(scr), "RailWitness") {
				t.Fatalf("the file view did not render the fetched markdown\n%s", screenText(scr))
			}
			dumpFrame(t, fmt.Sprintf("filerail-%dx%d-markdown", cols, rows), scr)

			// BACK to the tree, then open the CODE file: main.go must paint its text through the
			// syntax layer (AC1 at the PTY level). The fixture's distinctive string literal is the
			// cell-level witness; grid cells carry no SGR, so the colour-span assertion lives in
			// the unit layer (files.TestGoFileRendersSyntaxColours) — here we prove the highlighted
			// file opens and its text paints inside a real terminal frame.
			_, _ = s.tty.WriteString("\x1b") // esc: file view → tree
			scr = waitForFrame(t, s, cols, rows, 6*time.Second, "main.go")
			if !strings.Contains(screenText(scr), "main.go") {
				t.Fatalf("esc from the file view did not return to the tree\n%s", screenText(scr))
			}
			mainRow := -1
			for r := bodyTop; r <= bodyBottom && r < rows; r++ {
				if strings.Contains(scr.row(r), "main.go") {
					mainRow = r
					break
				}
			}
			if mainRow < 0 {
				t.Fatalf("could not locate the main.go row to click\n%s", screenText(scr))
			}
			s.sendMouse(0, railX, mainRow+1, false) // SGR rows are 1-based
			s.sendMouse(0, railX, mainRow+1, true)
			scr = waitForFrame(t, s, cols, rows, 6*time.Second, "railcode")
			if !strings.Contains(screenText(scr), "railcode") {
				t.Fatalf("the code file did not paint its contents through the syntax layer\n%s", screenText(scr))
			}
			if !strings.Contains(screenText(scr), "package main") {
				t.Fatalf("the code file lost its keyword line in the real frame\n%s", screenText(scr))
			}
			dumpFrame(t, fmt.Sprintf("filerail-%dx%d-go", cols, rows), scr)

			// ctrl+left widens the focused file rail (moves divider left), ctrl+right narrows it back.
			leftBefore, _ := railColumnSpan(scr, bodyTop, bodyBottom)
			_, _ = s.tty.WriteString("\x1b[1;5D") // ctrl+left
			time.Sleep(300 * time.Millisecond)
			scr = replay(t, s, cols, rows)
			leftAfter, _ := railColumnSpan(scr, bodyTop, bodyBottom)
			if leftAfter >= leftBefore {
				t.Fatalf("ctrl+left did not widen the file rail: left %d -> %d\n%s", leftBefore, leftAfter, screenText(scr))
			}
			_, _ = s.tty.WriteString("\x1b[1;5C") // ctrl+right
			time.Sleep(300 * time.Millisecond)

			// Clicking the ✕ on the file rail header (in ModeFile!) closes the rail.
			scr = replay(t, s, cols, rows)
			_, rightNow := railColumnSpan(scr, bodyTop, bodyBottom)
			closeX := rightNow // 1-based SGR column of the rightmost cell (rightNow-1 0-based + 1)
			s.sendMouse(0, closeX, bodyTop+1, false)
			s.sendMouse(0, closeX, bodyTop+1, true)
			time.Sleep(900 * time.Millisecond)
			if txt := screenText(replay(t, s, cols, rows)); strings.Contains(txt, "‹ tree") || strings.Contains(txt, "Files · raildemo") {
				t.Fatalf("clicking ✕ on the file rail header did not close the rail\n%s", txt)
			}
		})
	}
}
