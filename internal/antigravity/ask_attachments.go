package antigravity

// ask_attachments.go — inline attachments on an Ask turn (screenshots, files).
//
// WHY THIS FILE EXISTS. askorchicon type-asserts the OPTIONAL scheduler.SendTurnMessageWithAttachments
// capability before it will send a turn that carries attachments, and refuses the turn with "adapter for
// this conversation does not support attachments to Ask chat" when the adapter lacks it. agy supports
// them natively — its ACP initialize advertises promptCapabilities.image (and embeddedContext) — so the
// refusal was this bridge never implementing the capability, not agy being unable to read an image.
//
// THE MAPPING, the claude Ask transport's rule (internal/claude/ask.go askUserContent) restated for ACP:
//
//   - an image media type agy accepts   -> an ACP `image` block (raw base64 + mimeType)
//   - any other attachment that is UTF-8 -> a fenced text block carrying the file's name and type, so the
//     model sees WHICH file it is reading
//   - anything else (a PDF, a BMP)       -> a refusal that names the file and says why, instead of a
//     block agy would silently drop
//
// FENCED TEXT, NOT AN ACP `resource` BLOCK, for text files: agy advertises embeddedContext but no recording
// ever exercised it (acp/types.go says so), whereas a text block is the one shape every recorded turn used.
// A mapping that depends on an unexercised path would fail silently at run time.
//
// THE CAPS ARE THE ASK ONES (5 files, 10 MB each, 20 MB total), the same numbers the claude transport and
// the server-side validator use, so an attachment accepted by one adapter is not refused by another.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// Compile-time proof the bridge satisfies the optional attachment-aware sender.
var _ scheduler.SendTurnMessageWithAttachments = (*Bridge)(nil)

const (
	agyAskMaxAttachments           = 5
	agyAskMaxAttachmentBytes       = 10 * 1024 * 1024
	agyAskMaxAttachmentsTotalBytes = 20 * 1024 * 1024
)

// agyAskImageMediaTypes is the set of media types the bridge sends as an ACP `image` block. It is the set
// every Messages-style vision input accepts; anything outside it is not guessed at.
var agyAskImageMediaTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/gif":  true,
	"image/webp": true,
}

// SendTurnMessageWithAttachments implements scheduler.SendTurnMessageWithAttachments: the same turn as
// SendTurnMessage, with the attachments carried as extra prompt blocks after the text.
func (b *Bridge) SendTurnMessageWithAttachments(ctx context.Context, conversationID, sessionID, system, modelRef, text string, attachments []scheduler.ChatAttachment) error {
	// VALIDATE AND CONVERT BEFORE ANY SPAWN: a refused attachment must not cost a child process, and must
	// leave the conversation exactly as it was.
	blocks, err := attachmentBlocks(attachments)
	if err != nil {
		return err
	}
	return b.sendTurn(ctx, conversationID, sessionID, system, modelRef, text, blocks)
}

// attachmentBlocks converts a turn's attachments into ACP prompt blocks, enforcing the Ask caps.
func attachmentBlocks(attachments []scheduler.ChatAttachment) ([]acp.ContentBlock, error) {
	if len(attachments) > agyAskMaxAttachments {
		return nil, fmt.Errorf("antigravity ask: too many attachments (%d, max %d)", len(attachments), agyAskMaxAttachments)
	}
	var (
		out   []acp.ContentBlock
		total int
	)
	for _, a := range attachments {
		if len(a.Data) == 0 {
			continue
		}
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = "attachment"
		}
		if len(a.Data) > agyAskMaxAttachmentBytes {
			return nil, fmt.Errorf("antigravity ask: attachment %q too large (max 10MB)", name)
		}
		total += len(a.Data)
		if total > agyAskMaxAttachmentsTotalBytes {
			return nil, errors.New("antigravity ask: attachments too large (max 20MB total)")
		}
		mime := normalizeAttachmentMime(a.MimeType)
		if mime == "" {
			mime = "application/octet-stream"
		}
		if agyAskImageMediaTypes[mime] {
			// RAW base64: the ACP image block separates the media type from the bytes, so a `data:` URL
			// here would be a malformed block.
			out = append(out, acp.ImageBlock(mime, base64.StdEncoding.EncodeToString(a.Data)))
			continue
		}
		if utf8.Valid(a.Data) {
			out = append(out, acp.TextBlock("--- attachment: "+name+" ("+mime+") ---\n"+string(a.Data)))
			continue
		}
		return nil, fmt.Errorf("antigravity ask: attachment %q (%s) is a binary document the antigravity Ask transport cannot carry — send it as text, or attach an image (png, jpeg, gif, webp)", name, mime)
	}
	return out, nil
}

// normalizeAttachmentMime lowercases a media type and drops any parameters, so "IMAGE/PNG; charset=binary"
// still matches the accepted set.
func normalizeAttachmentMime(mime string) string {
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = mime[:i]
	}
	return strings.ToLower(strings.TrimSpace(mime))
}
