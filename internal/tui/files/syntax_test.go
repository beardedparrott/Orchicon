package files

import (
	"strings"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/theme"
	"github.com/charmbracelet/x/ansi"
)

// goFixtureSrc exercises every assertion below: a keyword line, a comment line and a string
// line, plus a tab (expanded to four spaces by the plain pipeline) and a trailing newline.
const goFixtureSrc = "package main\n\n// greet the operator\nfunc main() {\n\tprintln(\"hi\")\n}\n"

func goFile(content string) *apiv1.ReadProjectFileResponse {
	return &apiv1.ReadProjectFileResponse{Content: []byte(content), Size: int64(len(content))}
}

// TestGoFileRendersSyntaxColours (AC1 at the rail level): a Go file opened in the rail renders
// with syntax colour spans, and the SGR sequences on the file lines are the highlighter's
// surface-restoring spans — not md's markdown spans, and not bare resets.
func TestGoFileRendersSyntaxColours(t *testing.T) {
	if !theme.Use(theme.DefaultName) {
		t.Skip("no themes registered")
	}
	stub := sampleStub()
	stub.files["main.go"] = goFile(goFixtureSrc)
	m := newRail(t, stub, 80, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("main.go"))

	if m.FileStateOf() != FileText {
		t.Fatalf("file state is %s, want text", m.FileStateOf())
	}
	var coloured int
	for _, l := range m.fileLines {
		if strings.Contains(l, "\x1b[38;2;") {
			coloured++
		}
		if strings.Contains(l, "\x1b[0m") {
			t.Errorf("file line contains a full reset — the band rule is broken: %q", l)
		}
	}
	if coloured == 0 {
		t.Errorf("no syntax-coloured spans on any file line:\n%s", strings.Join(m.fileLines, "\n"))
	}
	// The source text survives (tabs expanded); the markdown renderer never ran on it.
	joined := ansi.Strip(strings.Join(m.fileLines, "\n"))
	if !strings.Contains(joined, "package main") || !strings.Contains(joined, "func main() {") {
		t.Errorf("the code text did not survive highlighting:\n%s", joined)
	}
	if !strings.Contains(joined, "    println") {
		t.Errorf("the tab was not expanded to four spaces:\n%q", joined)
	}
}

// TestCodeFileRerendersOnResize pins the SetSize fix: narrowing the rail re-renders the cached
// file at the new width (no stale wide lines), and every line still fits the new body.
func TestCodeFileRerendersOnResize(t *testing.T) {
	if !theme.Use(theme.DefaultName) {
		t.Skip("no themes registered")
	}
	stub := sampleStub()
	stub.files["main.go"] = goFile(goFixtureSrc + "var longLine = \"" + strings.Repeat("z", 200) + "\"\n")
	m := newRail(t, stub, 80, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("main.go"))
	if len(m.fileLines) == 0 {
		t.Fatal("no file lines rendered")
	}
	m.SetSize(40, 24)
	// The resize drops the rendered lines; the next paint re-renders them at the new width.
	_ = m.View()
	if m.fileLinesW != m.BodyWidth() {
		t.Fatalf("after resize fileLinesW=%d, BodyWidth=%d — the cache did not re-render", m.fileLinesW, m.BodyWidth())
	}
	for i, l := range m.fileLines {
		if w := ansi.StringWidth(l); w > m.BodyWidth() {
			t.Errorf("line %d is %d cells wide, body is %d: %q", i, w, m.BodyWidth(), l)
		}
	}
}

// TestCodeFileSanitizedBeforeHighlight asserts the control-byte contract carries over to
// highlighted files: an ESC in Go source never reaches the view raw.
func TestCodeFileSanitizedBeforeHighlight(t *testing.T) {
	if !theme.Use(theme.DefaultName) {
		t.Skip("no themes registered")
	}
	stub := sampleStub()
	stub.files["evil.go"] = goFile("package main\n// \x1b[31mRED\x07\n")
	m := newRail(t, stub, 80, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("evil.go"))

	v := m.View()
	if strings.Contains(v, "\x1b[31m") {
		t.Error("an ESC sequence from the Go file survived into the rendered view")
	}
	if strings.Contains(v, "\x07") {
		t.Error("a BEL from the Go file survived into the rendered view")
	}
}

// TestMarkdownStillRendersThroughMD guards the routing: .md files keep the md path
// (the highlighter must not claim them) — the heading marker is consumed by md.
func TestMarkdownStillRendersThroughMD(t *testing.T) {
	if !theme.Use(theme.DefaultName) {
		t.Skip("no themes registered")
	}
	stub := sampleStub()
	m := newRail(t, stub, 80, 24)
	openRail(t, m, stub)
	drive(t, m, m.OpenFile("README.md"))

	joined := strings.Join(m.fileLines, "\n")
	if strings.Contains(joined, "# Title") {
		t.Errorf("markdown source marker survived — routing changed:\n%s", joined)
	}
}
