package textutil

// truncate_test.go — TruncateUTF8 must never emit a half-decoded rune.
//
// The defect it pins: LastMessagePreview cut content with content[:120] (BYTES). A user message
// whose byte 120 fell inside a multibyte glyph produced an invalid-UTF-8 preview, protobuf
// refused to marshal the whole ListConversations response, and every conversation disappeared
// from the web app and the TUI rail.

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateUTF8NeverSplitsARune(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		max      int
		want     string
		wantSame bool
	}{
		{"ascii under cap is untouched", "hello", 120, "hello", true},
		{"ascii over cap", "abcdefghij", 4, "abcd", false},
		// "abcdé": 'é' occupies bytes 4-5. A cap of 5 would split it, so the cut backs off to 4.
		{"two-byte rune straddles the cap", "abcdé", 5, "abcd", false},
		// "—" (em dash) is 3 bytes: 0xE2 0x80 0x94. "abc—def" with cap 4 splits it; back off to 3.
		{"three-byte rune straddles the cap", "abc—def", 4, "abc", false},
		{"four-byte rune straddles the cap", "a😀bc", 3, "a", false},
		{"cut exactly on a boundary keeps the rune", "abcdé", 6, "abcdé", true},
		{"cap of zero yields empty", "anything", 0, "", false},
		{"negative cap yields empty", "anything", -1, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := TruncateUTF8(tc.in, tc.max)
			if got != tc.want {
				t.Fatalf("TruncateUTF8(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("TruncateUTF8(%q, %d) returned invalid UTF-8", tc.in, tc.max)
			}
		})
	}
}

// The exact shape of the production row: a JSON paste with a multibyte glyph whose bytes straddle
// offset 120. This must come back valid and within the cap.
func TestTruncateUTF8RepairsInvalidInput(t *testing.T) {
	in := "abc\xff\xfe—def"
	got := TruncateUTF8(in, 120)
	if !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8 survived: %q", got)
	}
	if !strings.Contains(got, "\uFFFD") {
		t.Fatalf("expected invalid bytes replaced with U+FFFD, got %q", got)
	}
}

func TestTruncateUTF8StaysWithinTheByteCap(t *testing.T) {
	in := strings.Repeat("—", 100) // 300 bytes
	got := TruncateUTF8(in, 120)
	if len(got) > 120 {
		t.Fatalf("result is %d bytes, cap was 120", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("result is not valid UTF-8")
	}
	if got != strings.Repeat("—", 40) {
		t.Fatalf("expected 40 whole em dashes, got %q", got)
	}
}
