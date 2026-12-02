// Package textutil holds small string helpers shared across the plane.
package textutil

import (
	"strings"
	"unicode/utf8"
)

// TruncateUTF8 returns s shortened to at most maxBytes BYTES without splitting a UTF-8 rune, and
// with any invalid byte sequence replaced by U+FFFD, so the result is ALWAYS valid UTF-8.
//
// Why this is not just s[:maxBytes]: a preview is carried in a protobuf `string` field, and
// protobuf REFUSES to marshal a Go string holding invalid UTF-8 — the WHOLE response fails, not
// just that field. A byte slice splits a multibyte rune whenever the cut lands inside it, so one
// pasted em dash (or CJK glyph, or emoji) at byte 120 made ListConversations return `internal`
// for the entire tenant and every conversation vanished from the rail. See
// internal/db/ask_orchicon.go LastMessagePreview.
func TruncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	// s[cut] is the first byte NOT included. It must begin a rune, or the slice ends mid-rune.
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
