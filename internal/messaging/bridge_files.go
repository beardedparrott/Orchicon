// bridge_files.go — inbound file ingestion (Messaging epic, task 4/11, Part A).
//
// One InboundEvent may carry platform files. Each one is downloaded through the SAME connector that
// delivered it, capped at min(connector MaxFileBytes, 50MB), and stored through the turn engine's
// StoreChannelAttachment — the same blob path as the web's UploadAttachment, audited with
// source="messaging". A file that is too large or fails to download gets ONE warning line on the DM
// and processing CONTINUES with the rest: one bad attachment never costs the operator their turn.
package messaging

import (
	"context"
	"fmt"
	"io"
	"strings"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/channels"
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