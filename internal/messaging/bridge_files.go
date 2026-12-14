// bridge_files.go — inbound file ingestion (Messaging epic, task 4/11, Part A).
//
// One InboundEvent may carry platform files. Each one is downloaded through the SAME connector that
// delivered it, capped at min(connector MaxFileBytes, 50MB), and stored through the turn engine's
// StoreChannelAttachment — the same blob path as the web's UploadAttachment, audited with
// source="messaging". A file that is too large or fails to download gets ONE warning line on the DM
// and processing CONTINUES with the rest: one bad attachment never costs the operator their turn.
package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/blobstore"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
)

// inboundFileCap is the per-file inbound ceiling: the smaller of the platform's own file limit and
// the attachment cap. A zero/negative MaxFileBytes means "the platform did not tell us", so only
// the attachment cap binds.
func inboundFileCap(l channels.Limits) int64 {
	if l.MaxFileBytes > 0 && l.MaxFileBytes < maxInboundFileBytes {
		return l.MaxFileBytes
	}
	return maxInboundFileBytes
}

// downloadCapped downloads one platform file and refuses it when it exceeds cap. It is factored out
// so the cap logic is unit-testable without a connector or a bridge.
//
// The size is checked TWICE: the ref's reported Size rejects an oversize file BEFORE any bytes move,
// and the stream is read through a cap+1 limiter so a platform that under-reports its size is still
// cut off. The returned mime is the connector's answer, falling back to the ref's.
func downloadCapped(ctx context.Context, c channels.Connector, f channels.FileRef, capBytes int64) ([]byte, string, error) {
	if capBytes <= 0 {
		return nil, "", fmt.Errorf("messaging: no inbound file cap configured")
	}
	if f.Size > capBytes {
		return nil, "", fmt.Errorf("messaging: file %q reports %d bytes, over the %d cap", f.Name, f.Size, capBytes)
	}
	rc, mime, err := c.DownloadFile(ctx, f)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, capBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > capBytes {
		return nil, "", fmt.Errorf("messaging: file %q streamed past the %d cap", f.Name, capBytes)
	}
	if strings.TrimSpace(mime) == "" {
		mime = f.MIME
	}
	if strings.TrimSpace(mime) == "" {
		mime = "application/octet-stream"
	}
	return data, mime, nil
}

// ingestFiles stores every file of one inbound event as a turn attachment. Failures are per-file: a
// warning notice goes out and the loop CONTINUES. The returned slice is what StartTurnForChannel
// carries; an empty slice means "nothing usable arrived".
func (b *Bridge) ingestFiles(ctx context.Context, li LinkInfo, ev channels.InboundEvent, convID string, limits channels.Limits) []*apiv1.AttachmentInput {
	if len(ev.Files) == 0 {
		return nil
	}
	capBytes := inboundFileCap(limits)
	c, ok := b.opts.Outbound(ev.ConnectionID)
	var atts []*apiv1.AttachmentInput
	for _, f := range ev.Files {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			name = f.ID
		}
		if name == "" {
			name = "attachment"
		}
		if !ok {
			// No connector for the connection that delivered the file: nothing can download it.
			b.log.Warn("messaging bridge: no connector for inbound file", "conversation", convID, "file", name)
			b.enqueueNotice(ctx, li, ev, fmt.Sprintf(NoticeFileFailedFmt, name))
			continue
		}
		data, mime, err := downloadCapped(ctx, c, f, capBytes)
		if err != nil {
			b.log.Warn("messaging bridge: inbound file refused", "conversation", convID, "file", name, "error", err)
			b.enqueueNotice(ctx, li, ev, fmt.Sprintf(NoticeFileFailedFmt, name))
			continue
		}
		if len(data) == 0 {
			b.log.Warn("messaging bridge: inbound file was empty", "conversation", convID, "file", name)
			b.enqueueNotice(ctx, li, ev, fmt.Sprintf(NoticeFileFailedFmt, name))
			continue
		}
		input, _, err := b.opts.Engine.StoreChannelAttachment(ctx, convID, name, mime, data)
		if err != nil {
			b.log.Warn("messaging bridge: inbound file store failed", "conversation", convID, "file", name, "error", err)
			b.enqueueNotice(ctx, li, ev, fmt.Sprintf(NoticeFileFailedFmt, name))
			continue
		}
		atts = append(atts, input)
	}
	return atts
}

// --- Part C: outbound files (agent → platform) ---------------------------------------

// FileLinkPrefix opens the "too large to send here" line; tests pin it.
const FileLinkPrefix = "📎 "

// blobURLPrefix is the HTTP route turn-media attachments reference; the outbound queue stores the
// ref WITHOUT it.
const blobURLPrefix = "/api/v1/blobs/"

// finalFiles extracts the OUTBOUND file attachments of a final reply row: the entries of the row's
// attachments JSON that point at a stored blob. User-row inputs carry no url and never reach here.
func finalFiles(msg db.MessageRow, convID string) []filePayload {
	if len(msg.Attachments) == 0 {
		return nil
	}
	var items []*apiv1.Attachment
	if err := json.Unmarshal(msg.Attachments, &items); err != nil {
		return nil
	}
	var out []filePayload
	for _, it := range items {
		if it == nil || !strings.HasPrefix(it.Url, blobURLPrefix) {
			continue
		}
		out = append(out, filePayload{
			Name:     it.Name,
			MimeType: it.MimeType,
			BlobRef:  strings.TrimPrefix(it.Url, blobURLPrefix),
			ConvID:   convID,
			Size:     it.Size,
		})
	}
	return out
}

// sendFile delivers one "file" delivery row. A file the platform cannot take (over its limit, no
// blob store, missing blob) degrades to a text line with a console deep link — the operator still
// learns the artefact exists and where it lives. A missing blob is never retried; a transient store
// error is (returned, so the queue backs off).
func (b *Bridge) sendFile(ctx context.Context, c channels.Connector, row db.MessagingDeliveryRow, payload deliveryPayload) error {
	f := payload.File
	if f == nil {
		return b.markDelivered(ctx, row, channels.PlatformMsgRef{}, "dropped: file row with no file")
	}
	max := c.Limits().MaxFileBytes
	if b.opts.Blobs == nil || (max > 0 && f.Size > max) {
		ref, err := c.Send(ctx, channels.OutMsg{ChatRef: payload.ChatRef, ThreadRef: payload.ThreadRef, Text: b.fileTooLargeLine(*f)})
		if err != nil {
			return err
		}
		return b.markDelivered(ctx, row, ref, "file over limit: link sent")
	}
	var rc io.ReadCloser
	var err error
	if max > 0 {
		rc, err = b.opts.Blobs.Get(ctx, f.BlobRef)
		if err == nil {
			data, rerr := io.ReadAll(io.LimitReader(rc, max+1))
			rc.Close()
			if rerr != nil {
				return rerr
			}
			if int64(len(data)) > max {
				ref, serr := c.Send(ctx, channels.OutMsg{ChatRef: payload.ChatRef, ThreadRef: payload.ThreadRef, Text: b.fileTooLargeLine(*f)})
				if serr != nil {
					return serr
				}
				return b.markDelivered(ctx, row, ref, "file over limit: link sent")
			}
			if err := c.UploadFile(ctx, payload.ChatRef, f.Name, f.MimeType, bytes.NewReader(data)); err != nil {
				return err
			}
			return b.markDelivered(ctx, row, channels.PlatformMsgRef{ChatRef: payload.ChatRef})
		}
	} else {
		rc, err = b.opts.Blobs.Get(ctx, f.BlobRef)
	}
	if err != nil {
		if errors.Is(err, blobstore.ErrNotFound) {
			// The blob is gone: never retry a missing blob — link the console instead.
			ref, serr := c.Send(ctx, channels.OutMsg{ChatRef: payload.ChatRef, ThreadRef: payload.ThreadRef, Text: b.fileTooLargeLine(*f)})
			if serr != nil {
				return serr
			}
			return b.markDelivered(ctx, row, ref, "file blob missing: link sent")
		}
		return err // transient store error: let the queue back off
	}
	defer rc.Close()
	if err := c.UploadFile(ctx, payload.ChatRef, f.Name, f.MimeType, rc); err != nil {
		return err
	}
	return b.markDelivered(ctx, row, channels.PlatformMsgRef{ChatRef: payload.ChatRef})
}

// fileTooLargeLine is the text fallback when a file cannot be uploaded here.
func (b *Bridge) fileTooLargeLine(f filePayload) string {
	return fmt.Sprintf("%s%s (%s) is too large to send here — open it in Orchicon: %s",
		FileLinkPrefix, f.Name, humanBytes(f.Size), b.consoleLink(f.ConvID))
}

// consoleLink is the deep link into the console's Ask view for a conversation.
func (b *Bridge) consoleLink(convID string) string {
	return strings.TrimRight(b.opts.ConsoleBaseURL, "/") + "/ask-orchicon?conversationId=" + url.QueryEscape(convID)
}

// humanBytes renders a size the way the web chat does (B / KB / MB).
func humanBytes(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1f KB", float64(n)/1000)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/1_000_000)
	}
}
