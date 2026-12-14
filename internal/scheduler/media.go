package scheduler

// media.go — the adapter-NEUTRAL helpers every Ask adapter uses to turn a transport-specific image
// payload (an MCP ImageContent, an Anthropic base64 image block, an OpenCode `data:` URL, an ACP
// content block) into the one neutral shape the rest of the pipeline speaks: ChatAttachment.
//
// WHY HERE RATHER THAN PER ADAPTER. All four adapters already import this package (they build
// SessionEvent), so putting the decoding rules here adds no import edge and — more importantly — makes
// the CAPS one rule instead of four slightly-different rules. An adapter that forgets the size cap puts
// a 20 MiB PNG into an in-process event channel; that is the failure this file exists to prevent.
//
// WHAT IS DELIBERATELY NOT HERE. Rendering. This repository's server side stores and references media;
// painting it in web/TUI/desktop is Feature 2 (Task 2.1). Nothing in this file knows about a client.

import (
	"encoding/base64"
	"fmt"
	"path"
	"strings"

	"github.com/beardedparrott/orchicon/internal/mediatype"
)

const (
	// MaxMediaBytes is the per-item ceiling: one attachment larger than this is dropped rather than
	// carried into an event channel or a blob write.
	MaxMediaBytes = 10 << 20 // 10 MiB
	// MaxMediaPerEvent is the per-event ceiling: a tool that returns forty screenshots must not turn
	// into forty 10 MiB buffers in one event. Callers truncate; the tail is logged, not lost silently.
	MaxMediaPerEvent = 8
	// MaxFileMediaBytes is the per-item ceiling for a FILE artefact (a PDF, a zip, a log). It is
	// larger than MaxMediaBytes because file artefacts are routinely bigger than screenshots.
	// The rule itself lives in internal/mediatype (a leaf package mcpclient can import).
	MaxFileMediaBytes = mediatype.MaxFileBytes
)

// IsFileMIME reports whether a mime type names a file artefact (as opposed to an image or a refusal).
// Thin wrapper over mediatype.IsFile — see that package for the allow-list and why it lives there.
func IsFileMIME(mime string) bool { return mediatype.IsFile(mime) }

// FileExt maps a file mime type to a file extension (WITH the leading dot). Thin wrapper over
// mediatype.FileExt.
func FileExt(mime string) string { return mediatype.FileExt(mime) }

// mediaDataURL is the prefix a data: URL carries before its metadata.
const mediaDataURL = "data:"

// mediaSemicolon separates the metadata part of a data: URL from the payload.
const mediaSemicolon = ";"

// mediaComma separates a data: URL's metadata from its base64 payload.
const mediaComma = ","

// mediaBase64Token is the marker inside a data: URL's metadata that says the payload is base64.
const mediaBase64Token = "base64"

// IsImageMIME reports whether a mime type names an image. The comparison is on the media type only
// (the part before ";"), case-insensitively, because a server that answers `image/png; charset=binary`
// still produced a PNG.
func IsImageMIME(mime string) bool {
	m := strings.ToLower(strings.TrimSpace(mime))
	if i := strings.IndexByte(m, ';'); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	if m == "" {
		return false
	}
	return strings.HasPrefix(m, "image/")
}

// MediaExt maps an image mime type to a file extension (WITH the leading dot), for naming a stored
// blob so a client can tell one image from another without inspecting bytes. Unknown image types get
// ".bin" — a wrong extension is recoverable, a panic or an empty name is not.
func MediaExt(mime string) string {
	m := strings.ToLower(strings.TrimSpace(mime))
	if i := strings.IndexByte(m, ';'); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	switch m {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	case "image/bmp":
		return ".bmp"
	case "image/avif":
		return ".avif"
	case "image/tiff":
		return ".tiff"
	case "image/heic", "image/heif":
		return ".heic"
	case "":
		return ".bin"
	default:
		if strings.HasPrefix(m, "image/") {
			return "." + strings.TrimPrefix(m, "image/")
		}
		return ".bin"
	}
}

// MediaFromDataURL parses an RFC-2397 `data:[<mediatype>][;base64],<data>` URL into a ChatAttachment.
// It is the ONLY accepted form of an inline image in this package: a `file://` (or any other scheme)
// URL is refused, because reading a host path out of a model's tool output is a file-read primitive,
// not an attachment.
//
// The second return is false when the input is not a data: URL, when the media type is missing or is
// not an image, when the payload is not base64, when the bytes are empty or exceed MaxMediaBytes.
func MediaFromDataURL(name, dataURL string) (ChatAttachment, bool) {
	s := strings.TrimSpace(dataURL)
	if !strings.HasPrefix(strings.ToLower(s), mediaDataURL) {
		return ChatAttachment{}, false
	}
	s = s[len(mediaDataURL):]
	comma := strings.IndexByte(s, ',')
	if comma < 0 {
		return ChatAttachment{}, false
	}
	meta, payload := s[:comma], s[comma+1:]

	mime := "application/octet-stream"
	isB64 := false
	for _, part := range strings.Split(meta, mediaSemicolon) {
		part = strings.ToLower(strings.TrimSpace(part))
		switch {
		case part == "":
		case part == mediaBase64Token:
			isB64 = true
		case strings.Contains(part, "/"):
			mime = part
		}
	}
	if !isB64 {
		// A percent-encoded data: URL is legal but this pipeline never produces one; refusing it keeps
		// the decoding rules to exactly one.
		return ChatAttachment{}, false
	}
	if !IsImageMIME(mime) {
		return ChatAttachment{}, false
	}
	return mediaFromDecoded(name, mime, payload)
}

// MediaFromBase64 decodes a bare base64 payload (no `data:` wrapper) that arrives alongside its own
// media type — the shape Anthropic and ACP use. Same rejection rules as MediaFromDataURL, plus: the
// payload may legitimately carry whitespace or padding, which is trimmed before decoding.
func MediaFromBase64(name, mime, b64 string) (ChatAttachment, bool) {
	if !IsImageMIME(mime) {
		return ChatAttachment{}, false
	}
	return mediaFromDecoded(name, mime, strings.TrimSpace(b64))
}

// mediaFromDecoded is the shared tail: decode, then apply the size caps, then name.
func mediaFromDecoded(name, mime, payload string) (ChatAttachment, bool) {
	if payload == "" {
		return ChatAttachment{}, false
	}
	// Cheap pre-check: a base64 payload of 4 chars is 3 bytes, so a payload longer than the cap can
	// only be longer than the cap. This keeps a hostile 500 MiB string from being decoded first.
	if len(payload) > (MaxMediaBytes/3+4)*4 {
		return ChatAttachment{}, false
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
	if err != nil {
		// Tolerate URL-safe alphabets and missing padding, which real servers do emit.
		if data, err = base64.URLEncoding.DecodeString(strings.TrimSpace(payload)); err != nil {
			return ChatAttachment{}, false
		}
	}
	if len(data) == 0 || len(data) > MaxMediaBytes {
		return ChatAttachment{}, false
	}
	return ChatAttachment{
		Name:     mediaName(name, mime),
		MimeType: strings.TrimSpace(mime),
		Data:     data,
	}, true
}

// mediaName fills in a usable attachment name: the caller's name when it is safe and non-empty,
// otherwise a deterministic `image<ext>` placeholder. It never returns a path.
func mediaName(name, mime string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return fmt.Sprintf("image%s", MediaExt(mime))
	}
	return SanitizeMediaName(n)
}

// SanitizeMediaName reduces an arbitrary name to a single safe path segment: the base name only, no
// separators, no "..", no control characters, and at most 128 bytes. It is what keeps a model-chosen
// name (`../../etc/passwd`, `a/b.png`) from becoming a traversal in the blob ref it is stored under.
// An empty result is caller-visible as "" so the caller can substitute its own default.
func SanitizeMediaName(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	// Take the base name under BOTH separators: a Windows-style backslash is a path separator to the
	// systems that will later serve this ref.
	n = path.Base(strings.ReplaceAll(n, "\\", "/"))
	n = strings.ReplaceAll(n, "..", "")
	n = strings.ReplaceAll(n, "/", "")
	n = strings.ReplaceAll(n, "\\", "")

	var b strings.Builder
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			continue // drop control characters rather than store them
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." {
		return ""
	}
	const maxName = 128
	if len(out) > maxName {
		ext := path.Ext(out)
		if len(ext) <= 12 {
			keep := maxName - len(ext)
			if keep > 0 && len(out) > keep {
				out = out[:keep] + ext
			} else {
				out = out[:maxName]
			}
		} else {
			out = out[:maxName]
		}
	}
	return out
}
