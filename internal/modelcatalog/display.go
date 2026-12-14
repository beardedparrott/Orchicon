package modelcatalog

import (
	"strconv"
	"strings"
)

// ModelMeta is a model row's dim right-hand context: the context window the
// compaction math depends on, the reasoning flag, the missing-context warning.
// Byte-identical to modelpick.ModelMeta (bound by parity_test.go).
func ModelMeta(contextTokens int64, reasoning, warnNoContext bool, source string) string {
	parts := make([]string, 0, 4)
	switch {
	case contextTokens > 0:
		parts = append(parts, FmtTokens(contextTokens)+" ctx")
	case warnNoContext:
		parts = append(parts, "⚠ no ctx hint")
	}
	if reasoning {
		parts = append(parts, "reasoning")
	}
	if short := shortSource(source); short != "" {
		parts = append(parts, short)
	}
	return strings.Join(parts, " · ")
}

// Meta renders the model's display meta.
func (m Model) Meta() string {
	return ModelMeta(m.ContextTokens, m.Reasoning, m.WarnNoContext, m.Source)
}

// shortSource renders a provenance for a picker row.
func shortSource(source string) string {
	switch {
	case source == "", source == "probe":
		return ""
	case strings.HasPrefix(source, "registry:"):
		return strings.TrimPrefix(source, "registry:")
	}
	return source
}

// FmtTokens renders a token count compactly (200K, 1.0M).
func FmtTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1_000_000, 'f', 1, 64) + "M"
	case n >= 1_000:
		return strconv.FormatInt(n/1_000, 10) + "K"
	default:
		return strconv.FormatInt(n, 10)
	}
}

// FriendlyErr turns a raw load failure into something an operator can act on.
func FriendlyErr(err error) string {
	if err == nil {
		return ""
	}
	txt := err.Error()
	low := strings.ToLower(txt)
	if strings.Contains(low, "unimplemented") || strings.Contains(low, "not configured") {
		hint := planeHint(txt)
		if hint == "" {
			hint = "install opencode on the plane's PATH, or set ORCHICON_OPENCODE_BIN"
		}
		return "model discovery is not configured on this plane — " + hint + " — then try again"
	}
	return txt
}

// planeHint extracts the trailing parenthetical from a plane error.
func planeHint(txt string) string {
	i := strings.LastIndex(txt, "(")
	j := strings.LastIndex(txt, ")")
	if i < 0 || j < i {
		return ""
	}
	return strings.TrimSpace(strings.Trim(txt[i:j+1], "()"))
}