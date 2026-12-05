package scheduler

import (
	"encoding/base64"
	"strings"
	"testing"
)

// mediaB64 is the base64 of the fake PNG payload the media tests use. Nothing decodes these bytes, so
// a handful of literal bytes is enough — and it keeps the test hermetic (no image fixture on disk).
var mediaB64 = base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nfake"))

func TestMediaFromDataURLDecodesBase64Image(t *testing.T) {
	got, ok := MediaFromDataURL("sprite.png", "data:image/png;base64,"+mediaB64)
	if !ok {
		t.Fatalf("MediaFromDataURL: refused a valid image data URL")
	}
	if got.Name != "sprite.png" {
		t.Errorf("Name = %q, want sprite.png", got.Name)
	}
	if got.MimeType != "image/png" {
		t.Errorf("MimeType = %q, want image/png", got.MimeType)
	}
	if string(got.Data) != "\x89PNG\r\n\x1a\nfake" {
		t.Errorf("Data = %q, want the decoded bytes", got.Data)
	}
}

func TestMediaFromDataURLRejectsNonDataURL(t *testing.T) {
	// The security case: a file:// URL is a host-path read primitive, not an attachment.
	for _, in := range []string{
		"file:///etc/passwd",
		"http://example.com/a.png",
		"/tmp/a.png",
		"",
	} {
		if _, ok := MediaFromDataURL("a.png", in); ok {
			t.Errorf("MediaFromDataURL(%q) accepted a non-data URL", in)
		}
	}
}

func TestMediaFromDataURLRejectsNonImage(t *testing.T) {
	pdf := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4"))
	if _, ok := MediaFromDataURL("doc.pdf", "data:application/pdf;base64,"+pdf); ok {
		t.Errorf("a non-image data URL must be refused")
	}
	// Percent-encoded (non-base64) data URLs are refused: one decoding rule, not two.
	if _, ok := MediaFromDataURL("a.png", "data:image/png,notbase64!"); ok {
		t.Errorf("a percent-encoded data URL must be refused")
	}
	if _, ok := MediaFromDataURL("a.png", "data:image/png;base64,"); ok {
		t.Errorf("an empty payload must be refused")
	}
}

func TestMediaFromDataURLRejectsOversize(t *testing.T) {
	huge := strings.Repeat("A", (MaxMediaBytes/3+2)*4)
	if _, ok := MediaFromDataURL("big.png", "data:image/png;base64,"+huge); ok {
		t.Fatalf("an oversize payload must be refused before decoding")
	}
}

func TestMediaFromBase64(t *testing.T) {
	got, ok := MediaFromBase64("", "image/png", mediaB64)
	if !ok {
		t.Fatal("MediaFromBase64 refused a valid payload")
	}
	if got.Name != "image.png" {
		t.Errorf("an empty name must fall back to image.png, got %q", got.Name)
	}
	if _, ok := MediaFromBase64("a.png", "text/plain", mediaB64); ok {
		t.Errorf("a non-image mime must be refused")
	}
	if _, ok := MediaFromBase64("a.png", "image/png", "!!!not base64!!!"); ok {
		t.Errorf("invalid base64 must be refused")
	}
	// URL-safe alphabet and stripped padding are what real servers emit.
	raw := []byte{0xfb, 0xff, 0xbf}
	urlSafe := strings.TrimRight(base64.URLEncoding.EncodeToString(raw), "=")
	if _, ok := MediaFromBase64("a.png", "image/png", urlSafe); !ok {
		t.Errorf("a URL-safe unpadded payload must decode")
	}
}

func TestSanitizeMediaName(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd": "passwd",
		"/abs/path/a.png":  "a.png",
		`win\path\a.png`:   "a.png",
		"..":               "",
		"a\x00b.png":       "ab.png",
		"   ":              "",
		"strings.png":      "strings.png",
	}
	for in, want := range cases {
		got := SanitizeMediaName(in)
		if want == "" {
			if got != "" && len(got) <= 128 {
				// Only the fully-erasing inputs must produce "".
				if strings.Contains(in, "..") || strings.TrimSpace(in) == "" {
					t.Errorf("SanitizeMediaName(%q) = %q, want empty", in, got)
				}
			}
			continue
		}
		if got != want {
			t.Errorf("SanitizeMediaName(%q) = %q, want %q", in, got, want)
		}
	}
	if n := SanitizeMediaName(strings.Repeat("n", 200)); len(n) > 128 {
		t.Errorf("SanitizeMediaName did not cap at 128 bytes: %d", len(n))
	}
	// No sanitised name may ever contain a separator or a traversal.
	for _, in := range []string{"a/../b", "..\\..\\x.png", "./", "."} {
		if got := SanitizeMediaName(in); strings.ContainsAny(got, "/\\") || got == ".." {
			t.Errorf("SanitizeMediaName(%q) = %q still contains a separator", in, got)
		}
	}
}

func TestIsImageMIMEAndExt(t *testing.T) {
	if !IsImageMIME("image/png") || !IsImageMIME("IMAGE/PNG") || !IsImageMIME("image/png; charset=binary") {
		t.Errorf("IsImageMIME rejected an image type")
	}
	if IsImageMIME("text/plain") || IsImageMIME("") {
		t.Errorf("IsImageMIME accepted a non-image type")
	}
	if got := MediaExt("image/png"); got != ".png" {
		t.Errorf("MediaExt(image/png) = %q", got)
	}
	if got := MediaExt("image/svg+xml"); got != ".svg" {
		t.Errorf("MediaExt(svg) = %q", got)
	}
	if got := MediaExt("image/unknown"); got != ".unknown" {
		t.Errorf("MediaExt(unknown image) = %q", got)
	}
	if got := MediaExt("text/plain"); got != ".bin" {
		t.Errorf("MediaExt(non-image) = %q", got)
	}
}
