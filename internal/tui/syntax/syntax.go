// Package syntax is a zero-dependency, hand-written tokenizer for the TUI file rail's
// syntax highlighting. It was chosen over github.com/alecthomas/chroma because chroma would
// add a new dependency tree for ten core file types, and over glamour because glamour pulls
// an untagged lipgloss commit that shifts the measured tab-bar padding and click columns
// (internal/tui/md/md.go). `go.mod`/`go.sum` are unchanged by this package.
//
// The tokenizer emits plain style runs — byte offsets into the source with a token kind — and
// knows NOTHING about colour. Colouring is the md layer's job (RenderCode), which maps these
// kinds onto theme tokens and closes every colour span by re-asserting the host surface.
// A wrong token here degrades to a mis-coloured word; a wrong escape there punches a hole in
// the background band. That asymmetry is why the boundary sits where it does.
package syntax

// Kind is one syntax token class. The set is deliberately coarse — the theme maps each kind to
// one colour, so a finer grammar would buy nothing the rail can show.
type Kind int

const (
	// Plain is unremarkable text: identifiers that are none of the below, whitespace, and
	// anything the tokenizer does not understand. It renders in the host surface colour.
	Plain Kind = iota
	// Keyword is a language reserved word (func, if, return, …) — plus, by deliberate
	// overloading, booleans and null/nil literals, which read as keywords in every editor.
	Keyword
	// String is a quoted literal, including a char literal and a template literal.
	String
	// Number is an integer, float, hex/octal/binary literal, and (in YAML/TOML/JSON) dates
	// and bare scalars that lex as numbers.
	Number
	// Comment is a line or block comment, and — for Markdown — headings, emphasis marks,
	// list bullets, code fences and link punctuation, which function as the document's
	// structural dimming rather than its content.
	Comment
	// Type is a builtin or user type name where the grammar makes one cheap to recognise
	// (a capitalised identifier in Go, a word after : or < in TypeScript, …). It is
	// best-effort everywhere: an unrecognised type is Plain, never wrong-coloured.
	Type
	// Function is a call or declaration name: the identifier immediately before an opening
	// parenthesis.
	Function
	// Operator is symbolic punctuation that operates (+ - * = < > ! & | : ; …), including
	// brackets. Delimiters that merely separate (commas, periods, line ends) stay Plain so
	// the colour stays on the operators the operator actually scans for.
	Operator
	// Punctuation is the structural remainder a theme may want dimmed differently from
	// operators: commas, semicolons, periods, colons, brackets. The default token set maps
	// it to the plain text colour, but the KIND is distinct so a theme can split them.
	Punctuation
)

// kinds counts the token classes, including Plain at zero.
const kinds = 9

// Token is one style run: the half-open byte range [Start, End) of the source carries Kind.
type Token struct {
	Kind       Kind
	Start, End int
}

// LanguageFor maps a file extension (with or without the dot, any case) to a language name.
// The second result is false for unknown extensions, and Highlight treats the source as
// plain text in that case.
func LanguageFor(ext string) (string, bool) {
	if len(ext) > 0 && ext[0] == '.' {
		ext = ext[1:]
	}
	for i := 0; i < len(ext); i++ {
		c := ext[i]
		if c >= 'A' && c <= 'Z' {
			ext = ext[:i] + string(c+'a'-'A') + ext[i+1:]
		}
	}
	switch ext {
	case "go":
		return "go", true
	case "ts", "tsx", "js", "jsx", "mjs", "cjs":
		return "ts", true
	case "py":
		return "py", true
	case "json":
		return "json", true
	case "yaml", "yml":
		return "yaml", true
	case "md", "markdown":
		return "md", true
	case "sh", "bash", "zsh":
		return "sh", true
	case "sql":
		return "sql", true
	case "proto":
		return "proto", true
	case "toml":
		return "toml", true
	}
	return "", false
}

// Highlight tokenizes src as the language for ext (see LanguageFor) and returns the style runs
// in order. Runs are contiguous, non-overlapping, and cover [0, len(src)): every byte has
// exactly one kind, so the renderer can walk them without gap-filling. Unknown extensions and
// empty sources yield a single Plain run (or none for empty input) — highlighting fails closed
// to plain text.
func Highlight(ext, src string) []Token {
	if src == "" {
		return nil
	}
	lang, ok := LanguageFor(ext)
	if !ok {
		return []Token{{Kind: Plain, Start: 0, End: len(src)}}
	}
	t := &tokenizer{src: src, lang: lang}
	t.run()
	return t.out
}
