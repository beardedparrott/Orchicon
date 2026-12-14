package askorchicon

// turn_media.go — AC3: turning the MEDIA a turn produced into attachments that survive it — images
// AND allow-listed FILE artefacts (text, PDF, zip, json, gzip, tar, octet-stream; see internal/mediatype).
//
// THE PROBLEM THIS SOLVES. Every Ask adapter now reports a tool's media on SessionEvent.Media, but an
// event lives exactly as long as the drain loop reading it. Without this file the picture existed for the
// duration of one turn and then vanished: the transcript said "I drew it" and held nothing.
//
// SCOPE OF PRODUCERS. Only the orchicon-native adapter can produce a non-image item today (an MCP tool
// returning a blob resource — internal/mcpclient RenderRichResult). The claude/opencode/antigravity
// adapters stay image-only: their transports carry files as paths or text, not inline blobs.
//
// THE RULE: bytes go to the blob store, the message row holds a REFERENCE. That keeps the row small (the
// thing that made a screenshot-heavy turn reach 25.8MB gzipped was base64 in the row), keeps dedupe in
// one place, and lets a client fetch an image only when it renders it.
//
// NOTHING HERE FAILS A TURN. Storage is a convenience layered on a conversation: a blob write that
// errors is logged and the turn continues with its text. Losing a picture is bad; losing the reply is
// worse.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

const (
	// maxMediaPerMessage caps the attachments ONE assistant message may carry. The adapters already cap
	// per event (scheduler.MaxMediaPerEvent); this is the turn-wide bound, because a turn is many events
	// and the row is what a client loads.
	maxMediaPerMessage = 32
	// mediaNameMax matches scheduler.SanitizeMediaName's cap so a name cannot grow twice.
	mediaNameMax = 128
	// mediaURLPrefix is the HTTP route a stored blob is served from. It is what a client dereferences;
	// the ref itself is an opaque storage key and must not be handed out as if it were a URL.
	mediaURLPrefix = "/api/v1/blobs/"
)

// turnMedia accumulates the images one turn produced, so they can be stored once and attached to the
// assistant message the turn wrote.
//
// It is mutex-guarded because the drain loop stores as events arrive while the partial-mirror goroutine
// snapshots the running list — the same concurrency the tool ledger already has, reached the same way.
type turnMedia struct {
	mu    sync.Mutex
	items []*apiv1.Attachment
	// names dedupes a name repeated within the turn (`sprite.png` twice becomes `sprite.png` and
	// `sprite-1.png`) so two attachments never collide on one blob ref.
	names map[string]int
	// loggedNoStore records that the store was missing, so a turn without a blob store logs once.
	loggedNoStore bool
}

// newTurnMedia returns an empty accumulator.
func newTurnMedia() *turnMedia {
	return &turnMedia{names: map[string]int{}}
}

// storeTurnMedia writes each image to the blob store and records the attachment that points at it.
//
// The ref is `ask_orchicon/<tenantID>/<convID>/<msgID>/<name>`: tenant- and conversation-scoped so a ref
// cannot be guessed across tenants, and message-scoped so one turn's pictures do not overwrite another's.
// Every component is path-sanitised — the name arrives from a MODEL, so `../../etc/passwd` is an input
// this function has to survive.
func (s *Service) storeTurnMedia(ctx context.Context, tenantID, convID, msgID string, tm *turnMedia, media []scheduler.ChatAttachment) {
	if tm == nil || len(media) == 0 {
		return
	}
	if s.blobStore == nil {
		// No store configured: the turn keeps its text and loses the pictures. One Debug line, because
		// "this deployment has no blob store" is a configuration fact, not a fault.
		tm.mu.Lock()
		already := tm.loggedNoStore
		tm.loggedNoStore = true
		tm.mu.Unlock()
		if !already {
			s.log.Debug("ask orchicon: no blob store configured — dropping turn media", "conversation", convID)
		}
		return
	}

	for _, item := range media {
		tm.mu.Lock()
		full := len(tm.items) >= maxMediaPerMessage
		tm.mu.Unlock()
		if full {
			break
		}
		isImg := scheduler.IsImageMIME(item.MimeType)
		isFile := !isImg && scheduler.IsFileMIME(item.MimeType)
		if len(item.Data) == 0 || (!isImg && !isFile) {
			continue
		}
		capBytes := scheduler.MaxMediaBytes
		if !isImg {
			capBytes = scheduler.MaxFileMediaBytes
		}
		if len(item.Data) > capBytes {
			s.log.Warn("ask orchicon: turn media exceeds the size cap, dropping",
				"conversation", convID, "name", item.Name, "size", len(item.Data))
			continue
		}

		tm.mu.Lock()
		name := mediaAttachmentName(item.Name, item.MimeType, isImg, tm)
		tm.mu.Unlock()
		ref := fmt.Sprintf("ask_orchicon/%s/%s/%s/%s", tenantID, convID, msgID, name)

		blob, err := s.blobStore.Put(ctx, ref, item.MimeType, bytes.NewReader(item.Data))
		if err != nil {
			// A failed write loses a picture, never the reply.
			s.log.Warn("ask orchicon: store turn media", "conversation", convID, "name", name, "error", err)
			continue
		}

		mime := blob.MimeType
		if mime == "" {
			mime = item.MimeType
		}
		url := blob.Ref
		if url == "" {
			url = ref
		}
		att := &apiv1.Attachment{
			Name:           name,
			MimeType:       mime,
			Size:           blob.Size,
			Url:            mediaURLPrefix + url,
			AttachmentType: attachmentTypeFor(isImg, mime),
		}

		tm.mu.Lock()
		if len(tm.items) < maxMediaPerMessage {
			tm.items = append(tm.items, att)
		}
		tm.mu.Unlock()
	}
}

// attachmentTypeFor names the attachment kind a client renders by: images are "image", a PDF gets
// its own "pdf" (the web/TUI render it as a document, not a picture), anything else on the file
// allow-list is "file".
func attachmentTypeFor(isImg bool, mime string) string {
	if isImg {
		return "image"
	}
	if strings.EqualFold(strings.TrimSpace(mime), "application/pdf") {
		return "pdf"
	}
	return "file"
}

// mediaAttachmentName produces a safe, deduped file name for one attachment. CALLER HOLDS tm.mu.
//
// The name is model-chosen, so it is treated as hostile: path separators stripped, `..` removed, control
// characters gone, capped at 128 bytes, and defaulted when the model gave nothing usable. Repeats within
// the turn get a `-<k>` suffix so two pictures never share a ref.
func mediaAttachmentName(raw, mime string, isImg bool, tm *turnMedia) string {
	base := scheduler.SanitizeMediaName(raw)
	if base == "" {
		// No usable name: a deterministic placeholder. The DEDUPE below is what makes a second unnamed
		// attachment distinct, so keying the default off a running counter here would only double-number it.
		if isImg {
			base = "image" + scheduler.MediaExt(mime)
		} else {
			base = "file" + scheduler.FileExt(mime)
		}
	}
	if n, seen := tm.names[base]; seen {
		// `n` already means "this name has been used n times", so the next one is `-n` — using n+1 here
		// skipped the first suffix and let a repeat collide with an unrelated attachment.
		tm.names[base] = n + 1
		cand := fmt.Sprintf("%s-%d%s", stemOf(base), n, extOf(base))
		for i := n + 1; ; i++ {
			if _, clash := tm.names[cand]; !clash {
				break
			}
			cand = fmt.Sprintf("%s-%d%s", stemOf(base), i, extOf(base))
		}
		base = cand
	}
	tm.names[base] = 1
	if len(base) > mediaNameMax {
		base = base[:mediaNameMax]
	}
	return base
}

// stemOf returns a name without its extension ("sprite.png" → "sprite").
func stemOf(name string) string {
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		return name[:i]
	}
	return name
}

// extOf returns a name's extension WITH its dot, or "" when it has none.
func extOf(name string) string {
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		return name[i:]
	}
	return ""
}

// snapshotJSON returns the accumulated attachments as the JSON a message row stores.
//
// An EMPTY accumulator yields `[]` rather than `null`: the column has always held a JSON array, and a
// client unmarshalling `null` into a slice cannot tell "nothing" from "not written".
func (tm *turnMedia) snapshotJSON() []byte {
	if tm == nil {
		return []byte("[]")
	}
	tm.mu.Lock()
	items := tm.items
	tm.mu.Unlock()
	if len(items) == 0 {
		return []byte("[]")
	}
	if b, err := json.Marshal(items); err == nil {
		return b
	}
	return []byte("[]")
}

// attachmentsFromJSON decodes a message row's attachments column for the API response.
//
// ONLY entries with a URL are surfaced. A USER row stores AttachmentInput JSON with inline `data` and no
// url; those are inputs the user supplied, not artifacts the turn produced, and handing them back as
// URL-less attachments would be a behaviour change no client expects.
func attachmentsFromJSON(raw []byte) []*apiv1.Attachment {
	if len(raw) == 0 {
		return nil
	}
	var items []*apiv1.Attachment
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	out := make([]*apiv1.Attachment, 0, len(items))
	for _, it := range items {
		if it == nil || it.Url == "" {
			continue
		}
		out = append(out, it)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
