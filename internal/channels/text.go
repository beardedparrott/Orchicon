package channels

import (
	"strings"
)

// MarkdownConverter turns neutral Markdown into a platform's dialect (Slack mrkdwn, Discord MD,
// Telegram HTML/MDV2). Each connector supplies its own.
type MarkdownConverter interface {
	Convert(md string) string
}

// MarkdownFunc adapts a function to MarkdownConverter.
type MarkdownFunc func(string) string

// Convert implements MarkdownConverter.
func (f MarkdownFunc) Convert(md string) string { return f(md) }

// IdentityMarkdown passes text through unchanged.
var IdentityMarkdown MarkdownConverter = MarkdownFunc(func(s string) string { return s })

// splitMinLen is the floor for maxLen: below it the chunker cannot reserve room for the synthetic
// fence close and the result would be unreliable.
const splitMinLen = 16

// fenceMarker is the ``` line that opens or closes a fenced code block.
const fenceMarker = "```"

// SplitText splits text into chunks of at most maxLen bytes.
//
// It breaks at line boundaries (paragraph breaks "\n\n" included); a single line longer than
// maxLen is hard-split at rune boundaries. A chunk NEVER ends inside a fenced code block: when a
// chunk would end with a fence open, it is closed with "\n```" and the next chunk reopens with
// the same opening fence line (including its info string, e.g. "```go"). Every returned chunk
// therefore contains an EVEN number of fence markers. maxLen < 16 is clamped to 16.
//
// Converters run BEFORE splitting (a connector does SplitText(conv.Convert(md),
// Limits().MaxTextLen)), because conversion changes length.
func SplitText(text string, maxLen int) []string {
	if maxLen < splitMinLen {
		maxLen = splitMinLen
	}
	if text == "" {
		return nil
	}
	if len(text) <= maxLen {
		return []string{text}
	}
	s := &textSplitter{maxLen: maxLen}
	// strings.Split round-trips exactly: strings.Join(lines, "\n") == text.
	for _, ln := range strings.Split(text, "\n") {
		s.add(ln)
	}
	s.emit()
	return s.chunks
}

// textSplitter accumulates chunks. Invariant: after every add, the pending chunk (cur) is either
// empty or joins to at most maxLen - reserveForItsEnding, where reserveForItsEnding is the size
// of the synthetic fence close (if the chunk ends with a fence open) or zero.
type textSplitter struct {
	maxLen    int
	chunks    []string
	cur       []string
	curLen    int // len(strings.Join(cur, "\n"))
	open      bool
	fenceLine string // opening fence line of the current block (e.g. "```go")
}

// add appends one line, splitting the chunk (and hard-splitting the line) when it would not fit.
func (s *textSplitter) add(ln string) {
	isFence := isFenceLine(ln)
	openAfter := s.open
	if isFence {
		openAfter = !s.open
	}
	// If the chunk would END with a fence open, reserve room for the synthetic close "\n```".
	reserve := 0
	if openAfter {
		reserve = 1 + len(fenceMarker)
	}
	add := len(ln)
	if len(s.cur) > 0 {
		add++
	}
	if len(s.cur) == 0 {
		if len(ln)+reserve > s.maxLen {
			// The line alone cannot fit in one chunk: hard-split it.
			s.hardSplit(ln, openAfter)
			return
		}
	} else if s.curLen+add+reserve > s.maxLen {
		s.emit()
		s.reopen()
		// Recompute inside the fresh chunk.
		add = len(ln)
		if len(s.cur) > 0 {
			add++
		}
		if s.curLen+add+reserve > s.maxLen {
			s.hardSplit(ln, openAfter)
			return
		}
	}
	s.cur = append(s.cur, ln)
	if len(s.cur) == 1 {
		s.curLen = len(ln)
	} else {
		s.curLen += 1 + len(ln)
	}
	if isFence {
		s.open = openAfter
		if s.open {
			s.fenceLine = strings.TrimRight(strings.TrimLeft(ln, " \t"), "\r")
		} else {
			s.fenceLine = ""
		}
	}
}

// emit closes the current chunk, appending the synthetic close fence when a fence is open. By
// the splitter invariant the emitted chunk is always ≤ maxLen with an even fence count.
func (s *textSplitter) emit() {
	if len(s.cur) == 0 {
		return
	}
	str := strings.Join(s.cur, "\n")
	if s.open {
		str += "\n" + fenceMarker
	}
	s.chunks = append(s.chunks, str)
	s.cur = nil
	s.curLen = 0
}

// reopen starts a fresh chunk inside an open fence: the opening fence line leads it, and its
// length is charged against the new chunk's budget.
func (s *textSplitter) reopen() {
	if s.open && s.fenceLine != "" {
		fl := s.fenceLine
		if len(fl) > s.maxLen-8 {
			// Pathologically long fence line: fall back to the bare marker.
			fl = fenceMarker
		}
		s.cur = append(s.cur, fl)
		s.curLen = len(fl)
	}
}

// hardSplit splits a line that cannot fit in a single chunk, on rune boundaries. Every emitted
// piece is ≤ maxLen and fence-balanced; the remainder (if any) is left pending behind a reopen
// marker so the fence state survives into the next chunk.
func (s *textSplitter) hardSplit(ln string, openAfter bool) {
	// Flush pending content first: it cannot fit together with the split.
	s.emit()
	if !openAfter {
		// No fence involved: plain rune-boundary pieces.
		for len(ln) > s.maxLen {
			cut := runeCut(ln, s.maxLen)
			s.chunks = append(s.chunks, ln[:cut])
			ln = ln[cut:]
		}
		s.cur = []string{ln}
		s.curLen = len(ln)
		return
	}
	// The fence stays open: each complete piece is "```\n" + piece + "\n```" — two fence markers,
	// even — so the continuation still renders as code.
	budget := s.maxLen - 8 // 3 (open) + 1 + piece + 1 + 3 (close)
	if budget < 4 {
		budget = 4
	}
	for len(ln) > budget {
		cut := runeCut(ln, budget)
		s.chunks = append(s.chunks, fenceMarker+"\n"+ln[:cut]+"\n"+fenceMarker)
		ln = ln[cut:]
	}
	if ln == "" {
		// Nothing pending; the fence stays open for the next line.
		s.cur = nil
		s.curLen = 0
		return
	}
	// Remainder goes into a fresh chunk behind a reopen marker. curLen ≤ 3+1+budget ≤ maxLen-4,
	// so the eventual synthetic close still fits.
	s.cur = []string{fenceMarker, ln}
	s.curLen = len(fenceMarker) + 1 + len(ln)
}

// isFenceLine reports whether the line is a fenced-code-block marker (a line whose left-trimmed
// form starts with ```).
func isFenceLine(ln string) bool {
	return strings.HasPrefix(strings.TrimLeft(ln, " \t"), fenceMarker)
}

// runeCut returns the largest byte offset <= maxLen that is a rune boundary.
func runeCut(str string, maxLen int) int {
	if maxLen >= len(str) {
		return len(str)
	}
	cut := maxLen
	for cut > 0 && !isRuneStart(str, cut) {
		cut--
	}
	if cut == 0 {
		// A single rune wider than maxLen: take it whole (defensive; maxLen >= 16 here).
		return maxLen
	}
	return cut
}

// isRuneStart reports whether s[i] begins a UTF-8 rune.
func isRuneStart(s string, i int) bool {
	return s[i]&0xC0 != 0x80
}

// MarkdownProvider is the optional interface a connector implements to expose its platform's
// Markdown dialect. Connectors that do not implement it get IdentityMarkdown via ConverterFor
// (Messaging epic, task 3).
type MarkdownProvider interface {
	Markdown() MarkdownConverter
}

// ConverterFor returns the connector's Markdown converter, falling back to IdentityMarkdown for
// connectors that do not implement MarkdownProvider.
func ConverterFor(c Connector) MarkdownConverter {
	if p, ok := c.(MarkdownProvider); ok {
		if conv := p.Markdown(); conv != nil {
			return conv
		}
	}
	return IdentityMarkdown
}
