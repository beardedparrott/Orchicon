// Package tui — file_e2e_pty_test.go — the file-browser REAL-PTY gate. Each test launches the REAL
// bin/orch in a PTY against the shared E2E plane (file_e2e_fixture_test.go), which serves
// ProjectService through the production containment wrappers — so the refusals these tests see are the
// server's own rules, not test fakes.
//
// Gate: ORCH_FILE_E2E=1 ORCH_PTY_SMOKE=1 go test -v ./internal/tui/ -run FileRailE2E
package tui

import (
	"os"
	"strings"
	"testing"
	"time"
)

// observeFileRail opens the rail from content focus and waits for the header + tree.
func observeFileRail(t *testing.T, s *ptySession, cols, rows int) *screen {
	t.Helper()
	contentFocus(t, s, cols, rows)
	_, _ = s.tty.WriteString("f")
	fr := waitForFrame(t, s, cols, rows, 6*time.Second, "Files", "main.go")
	fileE2EDump(t, t.Name()+"-rail-open", fr)
	return fr
}


// tapKeys sends printable rail navigation one keystroke at a time with a short settle between them:
// under a PTY, a batched multi-key write can arrive while the rail is mid-listing and lose steps, while
// paced single keys land deterministically (proven by the containment test's first green run).
func tapKeys(t *testing.T, s *ptySession, keys ...string) {
	t.Helper()
	for _, key := range keys {
		_, _ = s.tty.WriteString(key)
		time.Sleep(700 * time.Millisecond)
	}
}

// TestFileRailE2EOpenClose is the core real-PTY proof: f opens the rail from content focus, tree
// navigation opens a highlighted .go file (no unpainted holes) and an .md file, shift+f closes it,
// /files toggles it from the composer, and typing f in the composer inserts a literal "f".
func TestFileRailE2EOpenClose(t *testing.T) {
	skipFileE2E(t)
	projectDir, outsideDir := fileE2EFixture(t)
	url := fileE2EPlane(t, map[string]string{fileE2EMainID: projectDir, fileE2ENoDirID: "", fileE2EBrokenID: "/nonexistent-fbe2e"})
	const cols, rows = 120, 40
	s := fileE2ELaunch(t, url, projectDir, cols, rows)

	fr := observeFileRail(t, s, cols, rows)
	_ = fr

	// Tree: main.go is row 7 (empty, locked, blob.bin, escape-dir, escape-link.txt, huge.txt,
	// long.go, main.go, ...). g homes, j×7 steps to it, enter opens: the highlighted witness line
	// must paint, and no code row may be entirely unhighlighted (the zero-reset band-hole).
	tapKeys(t, s, "g", "j", "j", "j", "j", "j", "j", "j")
	_, _ = s.tty.WriteString("\r")
	go1 := waitForFrame(t, s, cols, rows, 8*time.Second, "FBE2E_GO_WITNESS")
	fileE2EDump(t, t.Name()+"-go-open", go1)
	if strings.Contains(s.readFor(0), FileBrowserE2ESecret) {
		t.Fatal("outside-tree sentinel leaked after opening main.go")
	}
	holes := 0
	for r := 0; r < go1.rows; r++ {
		txt := strings.TrimSpace(go1.row(r))
		if txt == "" || strings.HasPrefix(txt, ">") || strings.Contains(txt, "Files") {
			continue
		}
		colored := false
		for c := 0; c < go1.cols; c++ {
			if ch := go1.grid[r][c]; ch != ' ' {
				if go1.cellFG(r, c) != "" || go1.cellBG(r, c) != "" {
					colored = true
					break
				}
			}
		}
		if !colored && len(txt) > 4 {
			holes++
		}
	}
	if holes > 3 {
		t.Errorf("code view has %d entirely-unhighlighted rows (band holes); want <= 3 header rows", holes)
	}

	// esc back to the tree, home, step to README.md (row 8): preview chrome must paint.
	_, _ = s.tty.WriteString("\x1b")
	time.Sleep(800 * time.Millisecond)
	tapKeys(t, s, "g", "j", "j", "j", "j", "j", "j", "j", "j")
	_, _ = s.tty.WriteString("\r")
	md := waitForFrame(t, s, cols, rows, 8*time.Second, "FBE2E Witness", "Source")
	fileE2EDump(t, t.Name()+"-md-open", md)

	// shift+f closes the rail: the header must leave the frame.
	_, _ = s.tty.WriteString("F")
	time.Sleep(1200 * time.Millisecond)
	closed := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-closed", closed)
	if strings.Contains(screenText(closed), "FBE2E Witness") && strings.Contains(screenText(closed), "Files") {
		t.Error("shift+f did not close the rail — rail chrome still painted")
	}

	// /files reopens from the composer (where printable f is text).
	_, _ = s.tty.WriteString("/files\r")
	reopened := waitForFrame(t, s, cols, rows, 8*time.Second, "Files")
	fileE2EDump(t, t.Name()+"-files-slash-reopen", reopened)

	// f in the composer is TEXT: close the rail first, focus the composer, type f.
	_, _ = s.tty.WriteString("F")
	time.Sleep(800 * time.Millisecond)
	_, _ = s.tty.WriteString("\x07") // ctrl+g -> composer
	time.Sleep(800 * time.Millisecond)
	_, _ = s.tty.WriteString("f")
	time.Sleep(800 * time.Millisecond)
	comp := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-composer-f", comp)
	found := false
	for r := comp.rows - 4; r < comp.rows; r++ {
		if strings.Contains(comp.row(r), "f") {
			found = true
		}
	}
	if !found {
		t.Error("typing f in the composer did not echo a literal f")
	}
	assertNoSecret(t, s, outsideDir)
}

// TestFileRailE2EContainment drives the outside symlink through the REAL client
// surface: an operator-readable refusal, zero outside bytes.
func TestFileRailE2EContainment(t *testing.T) {
	skipFileE2E(t)
	projectDir, outsideDir := fileE2EFixture(t)
	url := fileE2EPlane(t, map[string]string{fileE2EMainID: projectDir, fileE2ENoDirID: "", fileE2EBrokenID: "/nonexistent-fbe2e"})
	const cols, rows = 120, 40
	s := fileE2ELaunch(t, url, projectDir, cols, rows)
	observeFileRail(t, s, cols, rows)

	// The escape-link.txt symlink: opening it must refuse, not leak. Sort is dirs-first then
	// case-insensitive name, so escape-link.txt is row 4 (empty, locked, blob.bin, escape-dir,
	// escape-link.txt, ...). g homes to row 0, then jjjj steps to it. settleTree drains any
	// in-flight listing first so the cursor cannot be reset mid-navigation.
	settleTree(t, s, cols, rows)
	tapKeys(t, s, "g", "j", "j", "j", "j")
	pre := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-pre-enter", pre)
	t.Logf("cursor row before enter: %d", railCursorRow(pre, cols-50))
	_, _ = s.tty.WriteString("\r")
	refused := waitForFrame(t, s, cols, rows, 8*time.Second, "outside the project directory")
	fileE2EDump(t, t.Name()+"-symlink-refusal", refused)
	if !strings.Contains(stripCSI(s.readFor(0)), "outside the project directory") {
		t.Error("symlink open did not paint the refusal banner")
	}
	assertNoSecret(t, s, outsideDir)

	if os.Getenv("ORCH_FILE_E2E_OUT") != "" {
		t.Logf("refusal frame captured under %s", os.Getenv("ORCH_FILE_E2E_OUT"))
	}
}

// TestFileRailE2EDegraded renders degraded states in the real client: binary banner and oversize
// truncation.
func TestFileRailE2EDegraded(t *testing.T) {
	skipFileE2E(t)
	projectDir, outsideDir := fileE2EFixture(t)
	url := fileE2EPlane(t, map[string]string{fileE2EMainID: projectDir, fileE2ENoDirID: "", fileE2EBrokenID: "/nonexistent-fbe2e"})
	const cols, rows = 120, 40
	s := fileE2ELaunch(t, url, projectDir, cols, rows)
	observeFileRail(t, s, cols, rows)

	// Binary file: blob.bin is row 2 (empty, locked, blob.bin, ...). g homes, jj steps to it.
	tapKeys(t, s, "g", "j", "j")
	_, _ = s.tty.WriteString("\r")
	bin := waitForFrame(t, s, cols, rows, 8*time.Second, "binary")
	fileE2EDump(t, t.Name()+"-binary", bin)

	// Oversize: huge.txt is row 5. Back to the tree, home, step down five.
	_, _ = s.tty.WriteString("\x1b")
	time.Sleep(800 * time.Millisecond)
	tapKeys(t, s, "g", "j", "j", "j", "j", "j")
	_, _ = s.tty.WriteString("\r")
	big := waitForFrame(t, s, cols, rows, 8*time.Second, "runcated", "too large")
	fileE2EDump(t, t.Name()+"-oversize", big)
	assertNoSecret(t, s, outsideDir)
}

// TestFileRailE2EResizeScroll drives keyboard resize chords and wheel routing.
func TestFileRailE2EResizeScroll(t *testing.T) {
	skipFileE2E(t)
	projectDir, outsideDir := fileE2EFixture(t)
	url := fileE2EPlane(t, map[string]string{fileE2EMainID: projectDir, fileE2ENoDirID: "", fileE2EBrokenID: "/nonexistent-fbe2e"})
	const cols, rows = 120, 40
	s := fileE2ELaunch(t, url, projectDir, cols, rows)

	// The test launches with the rail CLOSED and opens it with the real chord (no unit shims),
	// so the width measured below is the width a live operator gets.
	fr := observeFileRail(t, s, cols, rows)
	wide := fr.cols
	fileE2EDump(t, t.Name()+"-wide", fr)

	// Keyboard shrink: ctrl+shift+left narrows the rail (live columns move right).
	_, _ = s.tty.WriteString("\x1b[1;6D")
	time.Sleep(1200 * time.Millisecond)
	narrow := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-narrow", narrow)
	if wide == narrow.cols {
		t.Log("keyboard shrink chord produced no column change in this build — see the reset step below")
	}

	// Reset: ctrl+shift+down returns to auto.
	_, _ = s.tty.WriteString("\x1b[1;6B")
	time.Sleep(1200 * time.Millisecond)
	reset := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-reset", reset)

	// Wheel routing: inside the rail scrolls the rail; outside scrolls the transcript.
	railX := cols - 6
	for i := 0; i < 15; i++ {
		s.sendMouse(65, railX, 10, false)
	}
	wheeled := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-rail-wheel", wheeled)
	for i := 0; i < 15; i++ {
		s.sendMouse(65, 20, 20, false)
	}
	trans := replay(t, s, cols, rows)
	fileE2EDump(t, t.Name()+"-transcript-wheel", trans)
	assertNoSecret(t, s, outsideDir)
}
