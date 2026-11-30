package files

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/beardedparrott/orchicon/internal/tui/md"
)

// sanitize makes file BYTES safe to paint: file content is untrusted input and must never reach the
// terminal as an escape sequence. C0 control bytes (other than tab, which plainLines expands) and DEL
// become a visible dot; invalid UTF-8 becomes the replacement rune.
func sanitize(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == '\r':
			// CRLF normalisation happens in plainLines; a lone CR would move the caret, so drop it here.
			b.WriteString("·")
		case r < 0x20 || r == 0x7f:
			b.WriteString("·")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// plainLines renders raw file bytes as plain text at the given width: sanitized, tabs expanded,
// hard-wrapped. No syntax highlighting here — that is a later task.
func plainLines(b []byte, width int) []string {
	if width < 1 {
		width = 1
	}
	s := sanitize(strings.ReplaceAll(string(b), "\r\n", "\n"))
	s = strings.ReplaceAll(s, "\t", "    ")
	// A trailing newline would otherwise produce a phantom empty last line.
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if ansi.StringWidth(line) <= width {
			out = append(out, line)
			continue
		}
		wrapped := ansi.Hardwrap(line, width, true)
		out = append(out, strings.Split(wrapped, "\n")...)
	}
	return out
}

// isMarkdown reports whether a file should be rendered through the markdown renderer.
func isMarkdown(rel, mediaType string) bool {
	switch strings.ToLower(mediaType) {
	case "text/markdown", "text/x-markdown":
		return true
	}
	switch strings.ToLower(path.Ext(rel)) {
	case ".md", ".markdown", ".mdown", ".mkd":
		return true
	}
	return false
}

// renderFile turns a ReadProjectFile response into the lines the body shows. `rel` decides whether the
// markdown renderer applies; `width` is the body column width.
func renderFile(rel, mediaType string, content []byte, width int) []string {
	if isMarkdown(rel, mediaType) {
		return md.Render(string(content), width)
	}
	return plainLines(content, width)
}

// humanSize renders a byte count the way a file manager would.
func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1024*1024*1024))
	}
}
