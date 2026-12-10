package files

// view.go — the rail's frame: exactly Width cells by Height rows, laid out
// [grip][pad][body BodyWidth][scrollbar]. Every state paints text: a blank body is never a state.

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/beardedparrott/orchicon/internal/tui/theme"
)

// headerLeft is the header's left-hand label, per mode and state.
func (m *Model) headerLeft() string {
	if m.mode == ModeFile {
		return "‹ tree  " + m.filePath
	}
	name := m.rootName
	if name == "" {
		name = "files"
	}
	return "Files · " + name
}

// headerLine renders the rail's header row: [grip][pad][label … ✕]. The grip column runs the rail's
// full height so the shell's divider hit-test can grab it on the header too, and the row is exactly
// Width cells so the rail cannot push its neighbour off the frame.
func (m *Model) headerLine() string {
	style := theme.HintText
	if m.focused {
		style = theme.DetailKey
	}
	inner := m.BodyWidth() + 1 // the pad column joins the header so the ✕ sits one cell in from the bar
	closeGlyph := "✕ "
	left := ansi.Truncate(m.headerLeft(), inner-ansi.StringWidth(closeGlyph)-1, "…")
	pad := inner - ansi.StringWidth(left) - ansi.StringWidth(closeGlyph)
	if pad < 0 {
		pad = 0
	}
	body := left + strings.Repeat(" ", pad) + closeGlyph
	return theme.DiffResizeHandle.Render(GripGlyph) + " " + fitToWidth(style.Render(body), inner)
}

// stateLines renders the RAIL-level state when the tree has nothing to show.
func (m *Model) stateLines() []string {
	switch m.state {
	case StateNoProject:
		return []string{"no project selected", "— /project picks a workspace"}
	case StateLoading:
		return []string{"loading…"}
	case StateNoProjectDir:
		return wrapBody([]string{
			"no project_dir for this project",
			"— set it in Work → Projects",
			"",
			m.err,
			"⟳ retry (r)",
		}, m.BodyWidth())
	case StateError:
		return wrapBody([]string{
			"could not list the project files",
			"",
			m.err,
			"⟳ retry (r)",
		}, m.BodyWidth())
	}
	return nil
}

// fileStateLines renders the FILE viewport's non-text states.
func (m *Model) fileStateLines() []string {
	switch m.file {
	case FileLoading:
		return []string{"loading " + m.filePath + "…"}
	case FileBinary:
		return []string{fmt.Sprintf("binary file — %s — not shown", humanSize(m.fileSize))}
	case FileEmpty:
		return []string{"(empty file)"}
	case FileError:
		return wrapBody([]string{
			"could not read " + m.filePath,
			"",
			m.fileErr,
			"⟳ retry (r)",
		}, m.BodyWidth())
	}
	return nil
}

// wrapBody hard-wraps each line to the body width so nothing overflows the rail.
func wrapBody(lines []string, width int) []string {
	if width < 1 {
		width = 1
	}
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		if ansi.StringWidth(ln) <= width {
			out = append(out, ln)
			continue
		}
		out = append(out, strings.Split(ansi.Hardwrap(ln, width, true), "\n")...)
	}
	return out
}

// treeLine renders one tree row: indent by depth, a glyph, then the name.
func treeLine(n *node, selected bool) string {
	glyph := " "
	if n.dir {
		if n.expanded {
			glyph = "▾"
		} else {
			glyph = "▸"
		}
	}
	name := n.name
	if n.binary {
		name += " (bin)"
	}
	row := strings.Repeat("  ", n.depth-1) + glyph + " " + name
	if n.err != "" {
		row += "  ⚠ " + n.err + " — r retries"
	} else if n.loading {
		row += "  loading…"
	}
	if selected {
		return theme.DiffFileSel.Render(row)
	}
	return theme.ListItem.Render(row)
}

// bodyLines is the rail's scrollable content for the active mode and state.
func (m *Model) bodyLines() []string {
	if m.mode == ModeFile {
		switch m.file {
		case FileText:
			m.ensureRendered()
			return m.fileLines
		case FileTruncated:
			banner := fmt.Sprintf("showing the first 2 MiB of %s", humanSize(m.fileSize))
			out := make([]string, 0, len(m.fileLines)+1)
			out = append(out, theme.HintText.Render(banner))
			out = append(out, m.fileLines...)
			return out
		default:
			return m.fileStateLines()
		}
	}
	if m.state != StateReady {
		return m.stateLines()
	}
	if len(m.rows) == 0 {
		return []string{"(empty directory)"}
	}
	out := make([]string, 0, len(m.rows))
	for i, n := range m.rows {
		out = append(out, treeLine(n, i == m.cursor))
	}
	return out
}

// View renders the rail: exactly Height lines of exactly Width cells.
func (m *Model) View() string {
	width, height := m.Width, m.Height
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	bodyW := m.BodyWidth()
	viewH := m.ViewHeight()

	lines := make([]string, 0, height)
	lines = append(lines, m.headerLine())

	content := m.bodyLines()
	scroll := m.ScrollOffset()
	// A FILE error/loading body is not scrollable content; its offset is pinned to 0 already.
	total := len(content)
	if total == 0 {
		content = []string{""}
		total = 1
	}
	for i := 0; i < viewH; i++ {
		idx := scroll + i
		body := ""
		if idx >= 0 && idx < len(content) {
			body = content[idx]
		}
		// The grip column is the shell's resize handle; the body follows it after one pad cell.
		lines = append(lines, theme.DiffResizeHandle.Render(GripGlyph)+" "+
			fitToWidth(body, bodyW)+ScrollbarCell(i, scroll, viewH, total))
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, theme.DiffResizeHandle.Render(GripGlyph)+" "+
			fitToWidth("", bodyW)+ScrollbarCell(0, scroll, viewH, total))
	}
	return strings.Join(lines, "\n")
}
