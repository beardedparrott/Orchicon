package syntax

import "strings"

// tokenizer is the single-pass scanner behind Highlight. It walks the source byte by byte and
// emits contiguous runs; adjacent runs of the same kind are merged so a long comment is one
// Token, not a thousand. All positions are byte offsets — the renderer slices src with them,
// so rune decoding happens nowhere here.
type tokenizer struct {
	src  string
	lang string
	out  []Token
}

// emit appends a run, merging with the previous one when the kind matches.
func (t *tokenizer) emit(k Kind, s, e int) {
	if e <= s {
		return
	}
	if n := len(t.out); n > 0 && t.out[n-1].Kind == k && t.out[n-1].End == s {
		t.out[n-1].End = e
		return
	}
	t.out = append(t.out, Token{Kind: k, Start: s, End: e})
}

// run dispatches per language. Markdown has its own line-oriented scanner; everything else
// shares the C-like scanner with a per-language keyword table and string/comment grammar,
// plus small language hooks (backticks, sigils, hooks for JSON/YAML/TOML structure).
func (t *tokenizer) run() {
	switch t.lang {
	case "md":
		t.markdown()
	default:
		t.clike()
	}
}

func isWordByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func isDigitByte(c byte) bool { return c >= '0' && c <= '9' }

func isOpByte(c byte) bool {
	switch c {
	case '+', '-', '*', '/', '%', '=', '<', '>', '!', '&', '|', '^', '~', '?', ':':
		return true
	}
	return false
}

func isPunctByte(c byte) bool {
	switch c {
	case ',', ';', '.', '(', ')', '[', ']', '{', '}':
		return true
	}
	return false
}

// clike scans Go, TypeScript/JavaScript, Python, JSON, YAML, Shell, SQL, Proto and TOML. They
// differ in keywords, comment markers and string quotes, but the skeleton is one loop: skip
// plain bytes in bulk, then dispatch on a comment opener, a string quote, a number, a word
// (keyword lookup, call/paren lookahead, type heuristics), or symbolic punctuation.
func (t *tokenizer) clike() {
	s := t.src
	n := len(s)
	i := 0
	plain := 0 // start of the pending Plain run
	flush := func(to int) {
		t.emit(Plain, plain, to)
		plain = to
	}
	kw := keywordsFor(t.lang)

	for i < n {
		c := s[i]
		// Line comments: // in the brace languages and SQL; # in the hash-comment
		// languages; -- in SQL (requiring a non-word byte after so subtraction chains
		// elsewhere stay operators). JSON/YAML/TOML have no // comments.
		if c == '/' && i+1 < n && s[i+1] == '/' &&
			(t.lang == "go" || t.lang == "ts" || t.lang == "proto" || t.lang == "sql") {
			t.lineComment(&i, &plain, flush, n)
			continue
		}
		if c == '#' && (t.lang == "py" || t.lang == "sh" || t.lang == "sql" || t.lang == "toml" || t.lang == "yaml") {
			// In TOML a # inside a bare key value needs the same treatment — a # never
			// appears inside a bare scalar except as a comment, so treat uniformly.
			t.lineComment(&i, &plain, flush, n)
			continue
		}
		if c == '-' && i+1 < n && s[i+1] == '-' && t.lang == "sql" && (i+2 >= n || !isWordByte(s[i+2]) && s[i+2] != '-') {
			t.lineComment(&i, &plain, flush, n)
			continue
		}
		// Block comments: /* */ everywhere except py/sh/sql/yaml/toml/json; --[[ ]],
		// --[=[ ]=] no; SQL has /* */ too. Python triple-quoted strings double as doc
		// comments and are handled in strings.
		if c == '/' && i+1 < n && s[i+1] == '*' && (t.lang == "go" || t.lang == "ts" || t.lang == "proto" || t.lang == "sql") {
			flush(i)
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				t.emit(Comment, i, n)
				i, plain = n, n
			} else {
				t.emit(Comment, i, i+2+end+2)
				i, plain = i+2+end+2, i+2+end+2
			}
			continue
		}
		// Strings.
		if c == '"' || c == '\'' || c == '`' {
			if t.stringOpen(&i, &plain, flush, c, n) {
				continue
			}
			// Not a string in this grammar (backtick outside go/ts/sh). Leave the byte
			// for the plain scan below.
		}
		// Numbers: a digit, or a . followed by a digit (careful: .. ranges and .field stay
		// punctuation — only .digit enters a number).
		if isDigitByte(c) || (c == '.' && i+1 < n && isDigitByte(s[i+1])) {
			flush(i)
			i = scanNumber(s, i)
			t.emit(Number, plain, i)
			plain = i
			continue
		}
		// Words: keywords, booleans, calls, types, or plain identifiers.
		if isWordByte(c) && !(c >= '0' && c <= '9') {
			flush(i)
			j := i
			for j < n && isWordByte(s[j]) {
				j++
			}
			word := s[i:j]
			switch {
			case kw[word]:
				t.emit(Keyword, i, j)
			case t.isCall(s, j):
				t.emit(Function, i, j)
			case t.isType(word, s, i):
				t.emit(Type, i, j)
			default:
				t.emit(Plain, i, j)
			}
			i, plain = j, j
			continue
		}
		// Symbolic operators.
		if isOpByte(c) {
			// A # handled above; '-' handled above for sql; here '-' is an operator.
			// For sh, a leading $word is a variable — colour the word as a Type-ish
			// expansion? Keep it simple: $ stays operator, the word re-enters the loop.
			flush(i)
			j := i + 1
			for j < n && isOpByte(s[j]) {
				j++
			}
			t.emit(Operator, i, j)
			i, plain = j, j
			continue
		}
		// Structural punctuation.
		if isPunctByte(c) {
			flush(i)
			t.emit(Punctuation, i, i+1)
			i, plain = i+1, i+1
			continue
		}
		i++
	}
	flush(n)
}

// lineComment consumes to (not through) the newline; the newline itself stays Plain.
func (t *tokenizer) lineComment(i *int, plain *int, flush func(int), n int) {
	flush(*i)
	j := *i
	for j < n && t.src[j] != '\n' {
		j++
	}
	t.emit(Comment, *i, j)
	*i, *plain = j, j
}

// stringOpen tries to consume a quoted literal at s[*i] == quote. It reports whether it
// consumed one: single quotes lex a char literal in go/ts but a full string in sql/py/sh;
// backticks are raw strings in go, template literals in ts, command substitution in sh, and
// nothing elsewhere. On an unterminated literal the rest of the line (single-quote) or the
// rest of the source (double/backtick) is still a String — fail coloured, not split.
func (t *tokenizer) stringOpen(i *int, plain *int, flush func(int), quote byte, n int) bool {
	s := t.src
	lang := t.lang
	switch quote {
	case '`':
		if lang != "go" && lang != "ts" && lang != "sh" {
			return false
		}
	case '\'':
		// Always a string-capable quote in every supported language.
	default: // '"'
	}
	flush(*i)
	j := *i + 1
	// Python triple-quoted strings.
	triple := lang == "py" && (quote == '"' || quote == '\'') && j+1 < n && s[j] == quote && s[j+1] == quote
	if triple {
		j += 2
		close := strings.Repeat(string([]byte{quote}), 3)
		if k := strings.Index(s[j:], close); k >= 0 {
			t.emit(String, *i, j+k+3)
			*i, *plain = j+k+3, j+k+3
		} else {
			t.emit(String, *i, n)
			*i, *plain = n, n
		}
		return true
	}
	// Single-quoted one-line literals honour backslash escapes except in SQL, where ''
	// is the escape and backslash is literal. Backtick literals span newlines.
	multiline := quote == '`'
	for j < n {
		c := s[j]
		if !multiline && (c == '\n') {
			break
		}
		if lang == "sql" && quote == '\'' {
			if c == '\'' && j+1 < n && s[j+1] == '\'' {
				j += 2
				continue
			}
			if c == '\'' {
				t.emit(String, *i, j+1)
				*i, *plain = j+1, j+1
				return true
			}
			j++
			continue
		}
		if c == '\\' && j+1 < n {
			j += 2
			continue
		}
		if c == quote {
			t.emit(String, *i, j+1)
			*i, *plain = j+1, j+1
			return true
		}
		j++
	}
	if multiline {
		t.emit(String, *i, n)
		*i, *plain = n, n
	} else {
		// Unterminated on the line: colour to end of line, stay in sync.
		t.emit(String, *i, j)
		*i, *plain = j, j
	}
	return true
}

// isCall reports whether the identifier ending at j is followed (past spaces) by '('.
func (t *tokenizer) isCall(s string, j int) bool {
	k := j
	for k < len(s) && (s[k] == ' ' || s[k] == '\t') {
		k++
	}
	return k < len(s) && s[k] == '('
}

// isType applies cheap language-local heuristics for type names.
func (t *tokenizer) isType(word, s string, i int) bool {
	switch t.lang {
	case "go":
		// Exported identifiers read as types/qualifiers; predeclared types are keywords.
		if c := word[0]; c >= 'A' && c <= 'Z' {
			return true
		}
	case "ts":
		// After ':' or '<' the next word is a type annotation; `new X` / `extends X` /
		// `implements X` name a type; capitalised names are constructors/types.
		j := i - 1
		for j >= 0 && (s[j] == ' ' || s[j] == '\t') {
			j--
		}
		if j >= 0 && (s[j] == ':' || s[j] == '<') {
			return true
		}
		// `new X()` / `extends X` / `: X`.
		if q := strings.TrimRight(s[:i], " \t"); strings.HasSuffix(q, "new") || strings.HasSuffix(q, "extends") || strings.HasSuffix(q, "implements") {
			return true
		}
		// Capitalised constructor/type names.
		if c := word[0]; c >= 'A' && c <= 'Z' {
			return true
		}
	case "py", "sh", "sql", "proto", "json", "yaml", "toml":
		// Builtin scalar names are handled as keywords; user types are Plain.
	}
	// Go builtin types that are not keywords in the table stay Type via explicit list.
	if goBuiltinType[word] {
		return true
	}
	return false
}

// scanNumber consumes one numeric literal from s[i:], honouring 0x/0o/0b prefixes, decimal
// points, exponents, digit underscores, and (for the data languages) embedded '-' for dates.
func scanNumber(s string, i int) int {
	n := len(s)
	j := i
	if s[j] == '.' {
		j++
		for j < n && (isDigitByte(s[j]) || s[j] == '_') {
			j++
		}
		return j
	}
	if s[j] == '0' && j+1 < n && (s[j+1] == 'x' || s[j+1] == 'X' || s[j+1] == 'o' || s[j+1] == 'O' || s[j+1] == 'b' || s[j+1] == 'B') {
		j += 2
		for j < n && (isWordByte(s[j])) {
			j++
		}
		return j
	}
	for j < n && (isDigitByte(s[j]) || s[j] == '_') {
		j++
	}
	if j < n && s[j] == '.' && !(j+1 < n && s[j+1] == '.') {
		k := j + 1
		for k < n && (isDigitByte(s[k]) || s[k] == '_') {
			k++
		}
		if k > j+1 {
			j = k
		}
	}
	if j < n && (s[j] == 'e' || s[j] == 'E') {
		k := j + 1
		if k < n && (s[k] == '+' || s[k] == '-') {
			k++
		}
		m := k
		for m < n && (isDigitByte(s[m]) || s[m] == '_') {
			m++
		}
		if m > k {
			j = m
		}
	}
	return j
}

// keywordsFor returns the reserved-word set for a language, including boolean/null/nil
// literals (which the theme colours as keywords) and builtin scalar type names where they
// are unambiguously keywords (int, string, … in Go).
func keywordsFor(lang string) map[string]bool {
	switch lang {
	case "go":
		return goKeywords
	case "ts":
		return tsKeywords
	case "py":
		return pyKeywords
	case "json":
		return jsonKeywords
	case "yaml":
		return yamlKeywords
	case "sh":
		return shKeywords
	case "sql":
		return sqlKeywords
	case "proto":
		return protoKeywords
	case "toml":
		return tomlKeywords
	}
	return nil
}

var goKeywords = wordSet(`break case chan const continue default defer else fallthrough for func go goto if
import interface map package range return select struct switch type var
true false nil iota
int int8 int16 int32 int64 uint uint8 uint16 uint32 uint64 float32 float64 complex64 complex128
string bool byte rune error uintptr any comparable`)

var tsKeywords = wordSet(`break case catch class const continue debugger default delete do else export
extends finally for function if import in instanceof new return super switch this throw try
typeof var void while with yield let static enum implements interface package private protected
public abstract as from of get set async await
true false null undefined NaN Infinity
number string boolean symbol bigint object void never unknown`)

// goBuiltinType documents the isType fallback for Go builtin type names. It is empty on
// purpose: every Go builtin (int, string, …) is already in the keyword table, so the only
// Type heuristic Go needs is the capitalised-identifier rule in isType.
var goBuiltinType = map[string]bool{}

var pyKeywords = wordSet(`False None True and as assert async await break class continue def del elif else
except finally for from global if import in is lambda nonlocal not or pass raise return try while
with yield match case int str float bool bytes list dict set tuple object type`)

var jsonKeywords = wordSet(`true false null`)

var yamlKeywords = wordSet(`true True TRUE false False FALSE null Null NULL nil ~ on On ON off Off OFF yes Yes YES no No NO`)

var shKeywords = wordSet(`if then else elif fi for while until do done case esac in function select time
true false`)

var sqlKeywords = wordSet(`SELECT FROM WHERE GROUP BY ORDER HAVING LIMIT OFFSET JOIN INNER LEFT RIGHT FULL
OUTER ON AS AND OR NOT IN IS NULL LIKE BETWEEN EXISTS CASE WHEN THEN ELSE END DISTINCT ALL ANY
SOME UNION INTERSECT EXCEPT CREATE TABLE ALTER ADD DROP INDEX VIEW INSERT INTO VALUES UPDATE SET
DELETE PRIMARY KEY FOREIGN REFERENCES DEFAULT CONSTRAINT UNIQUE CHECK WITH RECURSIVE CAST
EXTRACT OVER PARTITION ROWS RANGE UNBOUNDED PRECEDING FOLLOWING CURRENT ROW ASC DESC NULLS FIRST
LAST select from where group by order having limit offset join inner left right full outer on as
and or not in is null like between exists case when then else end distinct all any some union
intersect except create table alter add drop index view insert into values update set delete
primary key foreign references default constraint unique check with recursive cast extract over
partition rows range unbounded preceding following current row asc desc nulls first last
TRUE FALSE true false INTEGER INT BIGINT SMALLINT REAL DOUBLE PRECISION FLOAT NUMERIC DECIMAL
TEXT VARCHAR CHAR BOOLEAN DATE TIME TIMESTAMP`)

var protoKeywords = wordSet(`syntax package import option message enum service rpc returns repeated
optional required oneof map reserved to max true false`)

var tomlKeywords = wordSet(`true false`)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}
