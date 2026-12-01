package md

import (
	"strings"

	"github.com/beardedparrott/orchicon/internal/tui/syntax"
	"github.com/charmbracelet/lipgloss"
)

// codeColors carries one colour per syntax kind, in syntax.Kind order (minus Plain, which
// renders in the host surface colour). The zero value is all-empty, which means "no
// highlighting": RenderCode treats it as plain text (see codeColorsUsable). The theme pushes
// a fresh set through SetCodeColors on every theme switch, exactly like
// SetCodeChip/SetCodeBlock.
type codeColors struct {
	kinds [8]string
}

// codeColorSet holds the current syntax palette. It starts empty so highlighted files render
// as plain text until the theme provides colours — fail closed, never half-coloured.
var codeColorSet codeColors

// SetCodeColors replaces the syntax palette. Partially empty or unparsable sets are treated
// as unusable by codeColorsUsable: a theme must supply every kind, never a subset.
func SetCodeColors(kw, str, num, com, typ, fn, op, pun string) {
	codeColorSet = codeColors{kinds: [8]string{kw, str, num, com, typ, fn, op, pun}}
}

// codeColorsUsable reports whether highlighting may run: the host surface must carry colours
// (an empty surface means the caller is not inside a band we can restore) and every token
// colour must parse, verified through sgr the same way chipActive does. Anything less
// renders plain text.
func codeColorsUsable(sf Surface) bool {
	if strings.TrimSpace(sf.Fg) == "" || strings.TrimSpace(sf.Bg) == "" {
		return false
	}
	if sgr(38, sf.Fg) == "" || sgr(48, sf.Bg) == "" {
		return false
	}
	for _, c := range codeColorSet.kinds {
		if strings.TrimSpace(c) == "" || sgr(38, c) == "" {
			return false
		}
	}
	return true
}

// RenderCode highlights src (a whole file's content in language ext, e.g. "go") into
// width-clamped display lines. It is the file rail's colour entry point — the Ask transcript
// never calls it; fenced code there keeps the existing renderCodeBlock path byte-for-byte.
//
// Contract (shared with every colour feature in this file):
//   - every opened colour span closes by re-asserting the host Surface (codeSpanClose),
//     never \x1b[0m or bare 39m/49m — no band holes;
//   - fail closed: unusable surface/colours, unknown extensions, or empty input return
//     plain-text clamped lines, never errors;
//   - transparent grounds render plain BY DESIGN: an empty Surface.Bg (transparent themes
//     leave PanelBg unset) means codeColorsUsable fails closed, because the only way to
//     restore a transparent ground would be a bare 49m — which the band rule forbids;
//   - width: every line satisfies lipgloss.Width(line) <= width. Over-wide lines are
//     hard-split on visible cells only (hardSplitCode), never sliced mid-escape-sequence.
//
// NOTE on clampWidth: the shared clampWidth/truncate pair counts SGR bytes as visible cells
// and can slice an escape in half, which is safe for its existing callers (their lines are
// short or already plain) but not for coloured code. Coloured lines therefore go through
// hardSplitCode instead; only the fail-closed plain-text path reuses clampWidth. truncate
// itself is deliberately untouched so existing callers stay byte-identical.
func RenderCode(ext, src string, width int, sf Surface) []string {
	toks := syntax.Highlight(ext, src)
	if len(toks) == 0 {
		return []string{}
	}
	if !codeColorsUsable(sf) {
		return clampWidth(strings.Split(src, "\n"), width)
	}
	opens := make([]string, 0, len(codeColorSet.kinds))
	for _, c := range codeColorSet.kinds {
		opens = append(opens, sgr(38, c))
	}
	close := codeSpanClose(sf)
	// Emit open+text+close per NEWLINE SEGMENT, never per token: a multi-line token
	// (block comment, raw string) must not leave a span open across a line boundary,
	// because display lines are padded and joined independently downstream.
	var lines []string
	var cur strings.Builder
	emitToken := func(kind syntax.Kind, text string) {
		if kind == syntax.Plain {
			cur.WriteString(text)
			return
		}
		cur.WriteString(opens[int(kind)-1])
		cur.WriteString(text)
		cur.WriteString(close)
	}
	for _, tok := range toks {
		text := src[tok.Start:tok.End]
		for {
			i := strings.IndexByte(text, '\n')
			if i < 0 {
				emitToken(tok.Kind, text)
				break
			}
			emitToken(tok.Kind, text[:i])
			lines = append(lines, hardSplitCode(cur.String(), width, close)...)
			cur.Reset()
			text = text[i+1:]
		}
	}
	lines = append(lines, hardSplitCode(cur.String(), width, close)...)
	return lines
}

// codeSpanClose builds the SGR that closes one token span: it re-asserts the host surface's
// foreground and background (attribute-only, same as chipClose/accentClose), so the band
// behind the code survives the span. Unreachable with a bad surface — codeColorsUsable
// rejects it first — but the guard stays: fail closed, never emit a bare reset.
func codeSpanClose(sf Surface) string {
	fg, bg := sgr(38, sf.Fg), sgr(48, sf.Bg)
	if fg == "" || bg == "" {
		return ""
	}
	return fg + bg
}

// hardSplitCode clamps one display line (no newlines, possibly carrying RenderCode's SGR
// spans) to width visible cells. Lines that fit pass through untouched; over-wide lines are
// cut on visible-cell boundaries only — SGR sequences are opaque zero-width units that move
// with their piece — and every piece re-opens the spans active at its start and closes them
// (via the surface-restoring close, never a reset) at its end. No escape sequence is ever
// sliced in half, and no colour leaks past its token.
func hardSplitCode(s string, width int, close string) []string {
	if width < 1 {
		width = 1
	}
	if lipgloss.Width(s) <= width {
		return []string{s}
	}
	var out []string
	var cur strings.Builder
	curW := 0
	var active []string // SGR openers currently in effect (never contains close)
	flush := func() {
		if curW > 0 || cur.Len() > 0 {
			if len(active) > 0 && close != "" {
				cur.WriteString(close)
			}
			out = append(out, cur.String())
			cur.Reset()
			curW = 0
		}
	}
	for _, u := range splitCodeUnits(s) {
		if u.sgr {
			cur.WriteString(u.text)
			if u.text == close {
				active = active[:0]
			} else {
				active = append(active, u.text)
			}
			continue
		}
		for _, r := range u.text {
			rw := lipgloss.Width(string(r))
			if curW+rw > width {
				flush()
				for _, a := range active {
					cur.WriteString(a)
				}
			}
			cur.WriteRune(r)
			curW += rw
		}
	}
	if curW > 0 || cur.Len() > 0 {
		if len(active) > 0 && close != "" {
			cur.WriteString(close)
		}
		out = append(out, cur.String())
	}
	if len(out) == 0 {
		return []string{s}
	}
	return out
}

// codeUnit is one opaque slice of a display line: either an SGR escape (zero-width, never
// split) or plain text (split rune by rune on visible cells).
type codeUnit struct {
	text string
	sgr  bool
}

// splitCodeUnits segments s into escape and text runs. A \x1b[ CSI sequence runs through its
// terminator byte (@–~); any other ESC byte is treated as opaque text of its own so a stray
// control byte from file content can never merge with or split a real sequence.
func splitCodeUnits(s string) []codeUnit {
	var out []codeUnit
	i := 0
	for i < len(s) {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !(s[j] >= '@' && s[j] <= '~') {
				j++
			}
			if j < len(s) {
				j++
			}
			out = append(out, codeUnit{text: s[i:j], sgr: true})
			i = j
			continue
		}
		j := i
		for j < len(s) && s[j] != 0x1b {
			j++
		}
		out = append(out, codeUnit{text: s[i:j]})
		i = j
	}
	return out
}
