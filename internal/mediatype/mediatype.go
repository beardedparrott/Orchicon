package mediatype

// mediatype.go — the non-IMAGE media allow-list shared by the adapter, storage and delivery layers.
//
// WHY A LEAF PACKAGE. `internal/scheduler` already re-exports these rules (IsFileMIME/FileExt), but
// scheduler depends on internal/mcpclient, so mcpclient cannot import scheduler back. Putting the
// allow-list here — a package that imports only `strings` — lets every layer consult the same rule
// without an import cycle.
//
// WHAT COUNTS AS A "FILE" HERE. Text, PDF, archive and generic binary artefacts that a tool produced
// and a platform can carry as a file attachment. Images are deliberately NOT files (they have their
// own path and their own size cap); anything not on the allow-list (e.g. application/x-msdownload)
// is refused — this list is the gate that keeps a compromised tool from smuggling an executable
// into a chat DM.

import "strings"

// MaxFileBytes is the per-item ceiling for a FILE artefact. It is deliberately larger than the image
// cap (scheduler.MaxMediaBytes, 10 MiB): a log, a report or a zip is routinely bigger than a
// screenshot, and the blob path is sized for it.
const MaxFileBytes = 25 << 20 // 25 MiB

// normalise lower-cases a mime type and cuts it to the media type (the part before ";"), because a
// server that answers `application/pdf; charset=binary` still produced a PDF.
func normalise(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	if i := strings.IndexByte(m, ';'); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	return m
}

// IsFile reports whether a mime type names a file artefact this pipeline may store, attach and
// deliver as a FILE (as opposed to an inline image or a refusal). The comparison is on the media
// type only, case-insensitively.
func IsFile(mime string) bool {
	m := normalise(mime)
	if m == "" {
		return false
	}
	if strings.HasPrefix(m, "text/") {
		return true
	}
	switch m {
	case "application/pdf",
		"application/zip",
		"application/json",
		"application/gzip",
		"application/x-gzip",
		"application/x-tar",
		"application/octet-stream":
		return true
	default:
		return false
	}
}

// FileExt maps a file mime type to a file extension (WITH the leading dot), for naming a stored
// blob. Unknown types get ".bin" — a wrong extension is recoverable, a panic or an empty name is not.
func FileExt(mime string) string {
	m := normalise(mime)
	switch m {
	case "application/pdf":
		return ".pdf"
	case "application/zip":
		return ".zip"
	case "application/json":
		return ".json"
	case "application/gzip", "application/x-gzip":
		return ".gz"
	case "application/x-tar":
		return ".tar"
	case "application/octet-stream", "":
		return ".bin"
	default:
		if strings.HasPrefix(m, "text/") {
			return ".txt"
		}
		return ".bin"
	}
}