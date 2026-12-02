package theme

import (
	"strings"
	"testing"
)

// TestSyntaxTokensDefinedPerTheme (AC4): every named theme — solid and transparent — defines
// the full eight-token set with non-empty, parseable colours.
func TestSyntaxTokensDefinedPerTheme(t *testing.T) {
	for _, name := range Names() {
		if !Use(name) {
			t.Fatalf("Use(%s) failed", name)
		}
		sc := SyntaxFor()
		fields := map[string]string{
			"keyword": sc.Keyword, "string": sc.String, "number": sc.Number, "comment": sc.Comment,
			"type": sc.Type, "function": sc.Function, "operator": sc.Operator, "punctuation": sc.Punctuation,
		}
		if len(fields) != 8 {
			t.Fatalf("%s: want 8 token colours, got %d", name, len(fields))
		}
		for label, c := range fields {
			if strings.TrimSpace(c) == "" {
				t.Errorf("%s: token %s is empty", name, label)
				continue
			}
			if len(c) != 7 || c[0] != '#' {
				t.Errorf("%s: token %s = %q is not a #rrggbb colour", name, label, c)
			}
		}
		// The eight tokens must not collapse to fewer than five distinct colours: keyword,
		// string, number and comment at minimum must read as different hues (punctuation
		// deliberately rides near body text).
		distinct := map[string]bool{}
		for _, c := range fields {
			distinct[strings.ToLower(c)] = true
		}
		if len(distinct) < 5 {
			t.Errorf("%s: only %d distinct token colours %v — keyword/string/number/comment must differ", name, len(distinct), fields)
		}
		t.Logf("%s: %+v", name, fields)
	}
	Use(DefaultName)
}

// TestSyntaxTokenContrast (AC5): every token foreground clears the dimmed-text floor (3.0:1)
// against the background it is read on. Transparent themes are measured per ground — the
// derivation follows the terminal (terminalGroundHex), exactly like the foreground
// adaptation TestTransparentThemesAreLegibleOnEitherGround measures.
func TestSyntaxTokenContrast(t *testing.T) {
	for _, name := range Names() {
		th := Lookup(name)
		if th == nil {
			t.Fatalf("Lookup(%s) = nil", name)
		}
		if th.Transparent {
			for _, ground := range []string{"dark", "light"} {
				withGround(t, ground)
				if !Use(name) {
					t.Fatalf("Use(%s) failed", name)
				}
				sc := SyntaxFor()
				bg := string(Active().Bg)
				for label, fg := range map[string]string{
					"keyword": sc.Keyword, "string": sc.String, "number": sc.Number, "comment": sc.Comment,
					"type": sc.Type, "function": sc.Function, "operator": sc.Operator, "punctuation": sc.Punctuation,
				} {
					if r := contrastRatio(fg, bg); r < syntaxTarget {
						t.Errorf("%s on a %s terminal: %s contrast %.2f (%s on %s), want >= %.1f",
							name, ground, label, r, fg, bg, syntaxTarget)
					} else {
						t.Logf("%s on %s: %s %.2f:1", name, ground, label, r)
					}
				}
			}
			continue
		}
		for label, pair := range syntaxContrastPairs(th) {
			r := contrastRatio(pair[0], pair[1])
			if r < syntaxTarget {
				t.Errorf("%s %s: contrast %.2f (%s on %s), want >= %.1f", name, label, r, pair[0], pair[1], syntaxTarget)
			} else {
				t.Logf("%s %s: %.2f:1", name, label, r)
			}
		}
	}
	Use(DefaultName)
}

// TestSyntaxPushOnThemeSwitch asserts the Use() wiring: switching themes re-pins md's palette
// (the file rail never calls SetCodeColors itself).
func TestSyntaxPushOnThemeSwitch(t *testing.T) {
	names := Names()
	if len(names) < 2 {
		t.Skip("need two themes to test the switch")
	}
	Use(names[0])
	first := SyntaxFor()
	Use(names[1])
	second := SyntaxFor()
	if first == second {
		// Two palettes could theoretically derive identically — but the registry spans
		// accents from amber to violet, so identical sets mean the push never ran.
		t.Errorf("theme switch %s -> %s left the token set unchanged: %+v", names[0], names[1], second)
	}
	Use(DefaultName)
}
