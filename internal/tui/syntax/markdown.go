package syntax

// markdown scans Markdown line by line. Structure is Comment, content is Plain, and code spans
// inside a paragraph are String — the rail shows structure dimmed and code lit, which matches
// how the Ask transcript treats fences (Comment-hued) versus chips. Links keep their text
// Plain and their brackets/destinations Comment; emphasis markers are Comment; fenced code
// bodies stay Plain (the fence's language tag is a file, not a span, so no nested lexing).
func (t *tokenizer) markdown() {
	s := t.src
	n := len(s)
	i := 0
	inFence := false
	for i < n {
		j := i
		for j < n && s[j] != '\n' {
			j++
		}
		eol := j // line is [i, eol); the newline rejoins Plain below
		t.markdownLine(i, eol, &inFence)
		i = eol
		if i < n { // the newline itself
			t.emit(Plain, i, i+1)
			i++
		}
	}
}

// markdownLine emits the runs for one line (no trailing newline). inFence tracks ```/~~~
// spans across lines; the fence delimiter lines themselves are Comment.
func (t *tokenizer) markdownLine(s, e int, inFence *bool) {
	src := t.src
	// Blank line: nothing to emit (the caller already handles newlines); emit nothing.
	if s >= e {
		return
	}
	// Fence delimiter?
	trim := s
	for trim < e && (src[trim] == ' ' || src[trim] == '\t') && trim-s < 3 {
		trim++
	}
	if e-trim >= 3 && (src[trim] == '`' || src[trim] == '~') {
		q := src[trim]
		k := trim
		for k < e && src[k] == q {
			k++
		}
		if k-trim >= 3 {
			t.emit(Comment, s, e)
			*inFence = !*inFence
			return
		}
	}
	if *inFence {
		t.emit(Plain, s, e)
		return
	}
	// Heading: leading #s through the following space.
	if src[s] == '#' {
		k := s
		for k < e && src[k] == '#' {
			k++
		}
		if k < e && (src[k] == ' ' || src[k] == '\t') {
			t.emit(Comment, s, k+1)
			t.markdownInline(k+1, e)
			return
		}
	}
	// Blockquote prefix.
	if src[s] == '>' {
		k := s + 1
		if k < e && (src[k] == ' ' || src[k] == '\t') {
			k++
		}
		t.emit(Comment, s, k)
		t.markdownLine(k, e, inFence)
		return
	}
	// List bullet: optional indent + (-, *, +, 1., 1)) + space.
	k := s
	for k < e && (src[k] == ' ' || src[k] == '\t') {
		k++
	}
	if k < e {
		switch src[k] {
		case '-', '*', '+':
			if k+1 < e && (src[k+1] == ' ' || src[k+1] == '\t' || src[k+1] == '\n') {
				t.emit(Plain, s, k)
				t.emit(Comment, k, k+1)
				t.markdownInline(k+1, e)
				return
			}
		default:
			if src[k] >= '0' && src[k] <= '9' {
				m := k
				for m < e && src[m] >= '0' && src[m] <= '9' {
					m++
				}
				if m < e && (src[m] == '.' || src[m] == ')') && m+1 < e && (src[m+1] == ' ' || src[m+1] == '\t') {
					t.emit(Plain, s, k)
					t.emit(Comment, k, m+1)
					t.markdownInline(m+1, e)
					return
				}
			}
		}
	}
	t.markdownInline(s, e)
}

// markdownInline scans paragraph content: code spans become String, emphasis/link markers
// become Comment, everything else stays Plain.
func (t *tokenizer) markdownInline(s, e int) {
	src := t.src
	i := s
	plain := s
	flush := func(to int) {
		t.emit(Plain, plain, to)
		plain = to
	}
	for i < e {
		c := src[i]
		// Code span: one or more backticks to the matching run.
		if c == '`' {
			k := i
			for k < e && src[k] == '`' {
				k++
			}
			open := k - i
			// Find the matching close run of exactly the same length.
			m := k
			found := -1
			for m < e {
				if src[m] == '`' {
					r := m
					for r < e && src[r] == '`' {
						r++
					}
					if r-m == open {
						found = m
						break
					}
					m = r
					continue
				}
				m++
			}
			if found >= 0 {
				flush(i)
				t.emit(String, i, found+open)
				i, plain = found+open, found+open
			} else {
				// Unterminated: the opener is Comment, the rest stays inline text.
				flush(i)
				t.emit(Comment, i, k)
				i, plain = k, k
			}
			continue
		}
		// Emphasis markers: runs of * or _.
		if c == '*' || c == '_' {
			flush(i)
			k := i + 1
			for k < e && src[k] == c {
				k++
			}
			t.emit(Comment, i, k)
			i, plain = k, k
			continue
		}
		// Link/image: [text](dest) — brackets and destination are Comment.
		if c == '[' || (c == '!' && i+1 < e && src[i+1] == '[') {
			// Find ] then (dest).
			textStart := i
			if c == '!' {
				textStart++ // the ! is part of the marker
			}
			depth := 0
			m := textStart
			closeBracket := -1
			for m < e {
				if src[m] == '[' {
					depth++
				} else if src[m] == ']' {
					depth--
					if depth == 0 {
						closeBracket = m
						break
					}
				}
				m++
			}
			if closeBracket > 0 && closeBracket+1 < e && src[closeBracket+1] == '(' {
				d := closeBracket + 2
				for d < e && src[d] != ')' {
					d++
				}
				if d < e {
					flush(i)
					t.emit(Comment, i, textStart+1)
					t.markdownInline(textStart+1, closeBracket)
					t.emit(Comment, closeBracket, d+1)
					i, plain = d+1, d+1
					continue
				}
			}
			// Not a link: the bracket is plain text.
			i++
			continue
		}
		i++
	}
	flush(e)
}
