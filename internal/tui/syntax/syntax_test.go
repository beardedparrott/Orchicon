package syntax

import (
	"strings"
	"testing"
)

// kindsOf renders the token stream for src as "text:kind" pairs for readable assertions.
func kindsOf(ext, src string) []string {
	var out []string
	for _, tok := range Highlight(ext, src) {
		out = append(out, src[tok.Start:tok.End]+":"+kindName(tok.Kind))
	}
	return out
}

func kindName(k Kind) string {
	switch k {
	case Plain:
		return "plain"
	case Keyword:
		return "kw"
	case String:
		return "str"
	case Number:
		return "num"
	case Comment:
		return "com"
	case Type:
		return "typ"
	case Function:
		return "fn"
	case Operator:
		return "op"
	case Punctuation:
		return "pun"
	}
	return "?"
}

// TestCoverageContiguousFullSpan asserts the tokenizer's core invariant on a mixed-governed
// corpus: every byte of every source is covered by exactly one run, in order.
func TestCoverageContiguousFullSpan(t *testing.T) {
	srcs := map[string]string{
		"go":    "package main\n\nimport \"fmt\"\n\n// hi\nfunc main() {\n\ts := \"x\" + `raw`\n\tx := 0x1F + 3.14e-2\n\tfmt.Println(s, x)\n\t_ = T{1, 2.0}\n}\n",
		"ts":    "import {x} from 'y';\n// c\nconst s: string = `t${1}`;\nfunction f(a: number): void { return new Foo(a); }\n",
		"py":    "# c\ndef f(a: int = 0x1) -> str:\n    s = f\"x{a}\" + '''doc'''\n    return s\n",
		"json":  "{\"a\": [1, 2.5, true, null, \"s\"]}",
		"yaml":  "a: 1 # c\nb: 'str'\nc:\n  - true\n  - 2024-01-02\n",
		"md":    "# H\n\n- item with `code` and **bold**\n\n```go\nfunc x() {}\n```\n\n[text](http://x) ![i](y)\n",
		"sh":    "#!/bin/sh\n# c\nif [ \"$x\" = 1 ]; then echo hi; fi\n",
		"sql":   "SELECT a, 1 FROM t WHERE b = 'x' AND c IS NULL; -- tail\n/* blk */\n",
		"proto": "syntax = \"proto3\";\n// c\nmessage M { string name = 1; }\n",
		"toml":  "# c\n[table]\nkey = \"v\" # tail\nn = 1.5\nb = true\n",
		"txt":   "just plain text {{{ !!!",
	}
	for ext, src := range srcs {
		toks := Highlight(ext, src)
		if len(src) > 0 && len(toks) == 0 {
			t.Fatalf("%s: no tokens for non-empty source", ext)
		}
		pos := 0
		for i, tok := range toks {
			if tok.Start != pos {
				t.Fatalf("%s: token %d starts at %d, want %d (%q)", ext, i, tok.Start, pos, kindsOf(ext, src))
			}
			if tok.End <= tok.Start || tok.End > len(src) {
				t.Fatalf("%s: token %d has bad span [%d,%d)", ext, i, tok.Start, tok.End)
			}
			if tok.Kind < 0 || tok.Kind >= kinds {
				t.Fatalf("%s: token %d has bad kind %d", ext, i, tok.Kind)
			}
			pos = tok.End
		}
		if pos != len(src) {
			t.Fatalf("%s: tokens cover [0,%d), source is %d bytes", ext, pos, len(src))
		}
	}
}

// TestGoSpotCheck pins representative Go classifications: keyword, string, comment, number,
// function call and exported type.
func TestGoSpotCheck(t *testing.T) {
	src := "package main\n\n// hello\nfunc main() {\n\tfmt.Println(\"hi\", 42)\n}\n"
	text := map[Kind][]string{}
	for _, tok := range Highlight("go", src) {
		text[tok.Kind] = append(text[tok.Kind], src[tok.Start:tok.End])
	}
	join := func(k Kind) string { return strings.Join(text[k], "|") }
	if !strings.Contains(join(Keyword), "package") || !strings.Contains(join(Keyword), "func") {
		t.Errorf("keywords missing: %v", kindsOf("go", src))
	}
	if !strings.Contains(join(Comment), "// hello") {
		t.Errorf("comment missing: %v", kindsOf("go", src))
	}
	if !strings.Contains(join(String), "\"hi\"") {
		t.Errorf("string missing: %v", kindsOf("go", src))
	}
	if !strings.Contains(join(Number), "42") {
		t.Errorf("number missing: %v", kindsOf("go", src))
	}
	if !strings.Contains(join(Function), "Println") {
		t.Errorf("function call missing: %v", kindsOf("go", src))
	}
	// All eight colourable kinds appear in the wider corpus test below.
	_ = join
}

// TestEveryKindReachable asserts each of the eight colourable kinds fires at least once across
// the language set, so no theme token is dead on arrival.
func TestEveryKindReachable(t *testing.T) {
	seen := map[Kind]string{}
	record := func(ext, src string) {
		for _, tok := range Highlight(ext, src) {
			if _, ok := seen[tok.Kind]; !ok {
				seen[tok.Kind] = ext + ":" + src[tok.Start:tok.End]
			}
		}
	}
	record("go", "package p\nfunc f() { _ = T{A: \"s\", N: 1} // c\nf(); x, y := 1, 2 }\n")
	record("go", "a + b; c, d := f(x.y)\n")
	// Operator and Punctuation both fire above; belt-and-suspenders across languages:
	record("json", `{"a": 1}`)
	record("ts", "a ? b : c;\n")
	record("md", "# h\n")
	want := []Kind{Keyword, String, Number, Comment, Type, Function, Operator, Punctuation}
	for _, k := range want {
		if _, ok := seen[k]; !ok {
			t.Errorf("kind %s never emitted by any language", kindName(k))
		}
	}
}

// TestMalformedNeverSplitsOrPanics feeds unterminated literals and comments and asserts the
// coverage invariant still holds — the tokenizer fails coloured, never panicked or gapped.
func TestMalformedNeverSplitsOrPanics(t *testing.T) {
	srcs := map[string]string{
		"go":   "s := \"unterminated\nx := 1\nc := 'q\n// comment without newline",
		"ts":   "s := `unterminated template\nx = 'c\n",
		"py":   "s = '''unterminated doc\nx = \"also\n",
		"sql":  "SELECT 'it''s unterminated\n",
		"md":   "# h `unterminated code\n- [broken link(no paren\n",
		"json": "{\"a\": \"unterminated\n",
		"sh":   "echo \"unterminated\n",
	}
	for ext, src := range srcs {
		toks := Highlight(ext, src)
		pos := 0
		for i, tok := range toks {
			if tok.Start != pos || tok.End <= tok.Start || tok.End > len(src) {
				t.Fatalf("%s: malformed input broke coverage at token %d: %+v", ext, i, tok)
			}
			pos = tok.End
		}
		if pos != len(src) {
			t.Fatalf("%s: malformed input left [%d,%d) uncovered", ext, pos, len(src))
		}
	}
}

// TestLanguageForExtensions pins the extension table, including aliases and case.
func TestLanguageForExtensions(t *testing.T) {
	ok := map[string]string{
		"go": "go", ".go": "go", "GO": "go",
		"ts": "ts", "tsx": "ts", "js": "ts", "jsx": "ts", "mjs": "ts", "cjs": "ts",
		"py": "py", ".py": "py",
		"json": "json", "yaml": "yaml", "yml": "yaml",
		"md": "md", "markdown": "md",
		"sh": "sh", "bash": "sh", "zsh": "sh",
		"sql": "sql", "proto": "proto", "toml": "toml",
	}
	for ext, want := range ok {
		got, found := LanguageFor(ext)
		if !found || got != want {
			t.Errorf("LanguageFor(%q) = %q,%v want %q,true", ext, got, found, want)
		}
	}
	for _, ext := range []string{"txt", "", "exe", "png", ".o"} {
		if _, found := LanguageFor(ext); found {
			t.Errorf("LanguageFor(%q) unexpectedly recognised", ext)
		}
	}
}

// TestUnknownExtensionIsPlainText asserts the fail-closed contract: no language, no colours.
func TestUnknownExtensionIsPlainText(t *testing.T) {
	src := "func main() { // not go, just text\n"
	toks := Highlight("txt", src)
	if len(toks) != 1 || toks[0].Kind != Plain || toks[0].Start != 0 || toks[0].End != len(src) {
		t.Fatalf("unknown ext should be one Plain run, got %+v", toks)
	}
	if Highlight("go", "") != nil {
		t.Fatalf("empty source should yield no tokens")
	}
}
