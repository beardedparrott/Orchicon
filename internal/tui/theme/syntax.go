package theme

import (
	"github.com/beardedparrott/orchicon/internal/tui/md"
)

// syntax.go — the file rail's syntax colours: one foreground per token kind, every theme.
//
// The eight token colours are DERIVED from the palette, never authored per theme: two hue
// families anchored on the theme accent (keyword, type, function), two warm literal hues
// (string, number), a dimmed comment, and two neutral structural tones (operator,
// punctuation). Derivation lives next to the bubble derivation (bubble.go) for the same
// reason: a new palette gets legible syntax colours for free, and there is no per-theme table
// to fall out of sync.
//
// Contrast (AC5): every token foreground clears 3.0:1 against the theme background — the
// same floor dimmed text (TextDim) is held to in TestStructuralContrast. Tokens are
// figure-on-ground exactly like dimmed text: they must be READABLE, not merely
// distinguishable. Comments may sit lower than body text, but never below the dimmed floor.
//
// Transparency: all eight tokens are FOREGROUNDS on the terminal's own ground in transparent
// mode, so adaptTransparentForTerminal passes them through readableOnAll exactly like the
// other foregrounds — documented in transparent_adapt.go, measured in contrast_test.go.

// syntaxTarget is the contrast floor for a syntax token foreground against the theme
// background — the dimmed-text floor (3.0:1).
const syntaxTarget = 3.0

// SyntaxColors is the file rail's per-kind foreground set, in md.SetCodeColors order:
// keyword, string, number, comment, type, function, operator, punctuation.
type SyntaxColors struct {
	Keyword, String, Number, Comment, Type, Function, Operator, Punctuation string
}

// syntaxFor derives the token foregrounds for a palette. bg is the surface the tokens are
// read against; accent, text and textDim anchor the hue families; dark selects the
// lightening-vs-darkening direction for the nudges.
func syntaxFor(bg, accent, text, textDim string, dark bool) SyntaxColors {
	ground := bg
	opaque := ground
	if ground == "" {
		// A transparent palette has no ground of its own: derive against the terminal's
		// ground at Use() time (adaptTransparentForTerminal re-derives after adapting,
		// so the tokens follow the real background there too).
		ground = terminalGroundHex()
		opaque = "#000000"
		if !isDarkHex(ground) {
			opaque = "#ffffff"
		}
	}
	// Hue families: keywords ride the accent, types/functions its +30/+60 neighbours
	// (the Accent/AccentCyan/AccentIndigo triad the palette already builds); strings and
	// numbers are warm literal hues; comments dim below body text; operators and punctuation
	// are neutral steps between text and dim.
	kw := readableOn(accent, ground, syntaxTarget)
	typ := readableOn(hexBlend(accent, "#7c6cf0", 0.45), ground, syntaxTarget)
	fn := readableOn(hexBlend(accent, "#4cc9e8", 0.45), ground, syntaxTarget)
	str := "#7fb069"
	if !dark {
		str = "#2d6a4f"
	}
	str = readableOn(str, ground, syntaxTarget)
	num := "#e8833a"
	if !dark {
		num = "#9c4a00"
	}
	num = readableOn(num, ground, syntaxTarget)
	com := readableOn(hexBlend(text, opaque, 0.38), ground, syntaxTarget)
	op := readableOn(hexBlend(text, opaque, 0.12), ground, syntaxTarget)
	pun := readableOn(textDim, ground, syntaxTarget)
	return SyntaxColors{
		Keyword: kw, String: str, Number: num, Comment: com,
		Type: typ, Function: fn, Operator: op, Punctuation: pun,
	}
}

// SyntaxFor returns the ACTIVE theme's token foregrounds.
func SyntaxFor() SyntaxColors {
	t := Active()
	dark := isDarkHex(string(t.Bg))
	if t.Bg == "" {
		dark = isDarkHex(terminalGroundHex())
	}
	return syntaxFor(string(t.Bg), string(t.Accent), string(t.Text), string(t.TextDim), dark)
}

// pushSyntaxColors pins the active palette's token foregrounds into md, the same way Use()
// already pins the chip, accent, block and search colours.
func pushSyntaxColors() {
	sc := SyntaxFor()
	md.SetCodeColors(sc.Keyword, sc.String, sc.Number, sc.Comment, sc.Type, sc.Function, sc.Operator, sc.Punctuation)
}

// syntaxContrastPairs exposes every token foreground with the background it is read against,
// for the contrast gate (contrast_test.go). Transparent themes measure against BOTH terminal
// grounds, because the emulator behind them is unknown.
func syntaxContrastPairs(t *Theme) map[string][2]string {
	bg := string(t.Bg)
	grounds := []string{bg}
	if t.Transparent || bg == "" {
		grounds = []string{"#000000", "#ffffff"}
	}
	sc := SyntaxColors{}
	dark := true
	if bg != "" {
		dark = isDarkHex(bg)
	}
	// The rendered values: what pushSyntaxColors pins for this theme.
	if t.Transparent || bg == "" {
		// Transparent: the adapted theme in the registry already carries adapted
		// foregrounds; measure those against both grounds.
		sc = adaptedSyntaxFor(t)
	} else {
		sc = syntaxFor(bg, string(t.Accent), string(t.Text), string(t.TextDim), dark)
	}
	pairs := map[string][2]string{}
	add := func(label, fg string) {
		for _, g := range grounds {
			pairs[label+" on "+g] = [2]string{fg, g}
		}
	}
	add("keyword", sc.Keyword)
	add("string", sc.String)
	add("number", sc.Number)
	add("comment", sc.Comment)
	add("type", sc.Type)
	add("function", sc.Function)
	add("operator", sc.Operator)
	add("punctuation", sc.Punctuation)
	return pairs
}

// adaptedSyntaxFor re-derives token foregrounds for an already-adapted transparent theme:
// the raw syntaxFor would measure against the terminal ground anyway, so this is the same
// call — kept as a named step so the audit trail (transparent_adapt.go) names it.
func adaptedSyntaxFor(t *Theme) SyntaxColors {
	ground := terminalGroundHex()
	dark := isDarkHex(ground)
	return syntaxFor(ground, string(t.Accent), string(t.Text), string(t.TextDim), dark)
}
