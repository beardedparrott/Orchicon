package askorchicon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/blobstore"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// MaxAttachmentBytes is the cap on one attachment through the RPC upload path and the messaging
// inbound path alike. The messaging bridge keeps its own mirror (messaging.maxInboundFileBytes)
// because it must not import this package; keep the two equal.
const MaxAttachmentBytes = 50 << 20 // 50 MiB

// errBlobStoreUnavailable is the sentinel StoreAttachment returns when the deployment has no blob
// store; callers map it to the right code (CodeUnavailable on the RPC path, a per-file warning on
// the bridge path).
var errBlobStoreUnavailable = errors.New("blob store is not available")

// SanitizeAttachmentName reduces a platform- or user-chosen name to a single safe path segment for
// the blob ref `ask_orchicon/<tenant>/<conv>/<name>`: whitespace trimmed, capped at 255 bytes, and
// — because a platform filename is attacker-chosen and the ref is a PATH — separators, `..` and
// control characters stripped. An unusable name becomes "attachment".
func SanitizeAttachmentName(raw string) string {
	name := strings.TrimSpace(raw)
	if len(name) > 255 {
		name = name[:255]
	}
	// A name carrying a path separator (or a traversal) cannot go into a ref unescaped: reuse the
	// adapter media sanitiser, which takes the base name under both separators, drops ".." and
	// control characters, and refuses nothing silently (empty → caller substitutes its own default).
	if strings.ContainsAny(name, `/\`) || name == "." || strings.Contains(name, "..") {
		if base := scheduler.SanitizeMediaName(name); base != "" {
			name = base
		} else {
			name = "attachment"
		}
	}
	if name == "" || name == "." || name == ".." {
		name = "attachment"
	}
	return name
}

// StoreAttachment writes one attachment to the blob store under the shared ref scheme
// `ask_orchicon/<tenantID>/<convID>/<name>`, audits `conversation.attachment_uploaded`, and returns
// the stored blob plus the sanitised name actually used. It is the ONE storage path: the RPC
// UploadAttachment and the messaging bridge's StoreChannelAttachment both go through it, so the
// ref scheme, the name sanitisation and the audit snapshot cannot drift between them.
//
// source labels the audit snapshot when it is not empty ("messaging" for the bridge; "" for the
// RPC path, whose snapshot is unchanged).
func (s *Service) StoreAttachment(ctx context.Context, tenantID, convID, name, mime string, data []byte, source string) (blobstore.Blob, string, error) {
	if len(data) == 0 {
		return blobstore.Blob{}, "", errors.New("data must not be empty")
	}
	if len(data) > MaxAttachmentBytes {
		return blobstore.Blob{}, "", errors.New("file too large (max 50MB)")
	}
	if s.blobStore == nil {
		return blobstore.Blob{}, "", errBlobStoreUnavailable
	}

	sanitised := SanitizeAttachmentName(name)
	mimeType := mime
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	blobRef := fmt.Sprintf("ask_orchicon/%s/%s/%s", tenantID, convID, sanitised)
	blob, err := s.blobStore.Put(ctx, blobRef, mimeType, bytes.NewReader(data))
	if err != nil {
		return blobstore.Blob{}, sanitised, fmt.Errorf("store attachment: %w", err)
	}

	// Audit the upload in a short tenant tx (the blob write itself has no
	// DB row to share a tx with). The attachment content is never snapshotted.
	snapshot := map[string]any{"attachment_id": blob.Ref, "name": sanitised, "mime_type": mimeType}
	if source != "" {
		snapshot["source"] = source
	}
	if s.pool != nil {
		attx, err := s.pool.BeginTenantTx(ctx, tenantID)
		if err == nil {
			defer attx.Rollback(ctx)
			if err := recordAudit(ctx, attx.Tx, tenantID, "conversation.attachment_uploaded", "conversation", convID,
				nil, audit.Snapshot(snapshot)); err == nil {
				_ = attx.Commit(ctx)
			}
		}
	}

	return blob, sanitised, nil
}

// UploadAttachment handles file attachment uploads for the Ask Orchicon chat.
// Files are stored via the BlobStore and referenced by URL in messages.
func (s *Service) UploadAttachment(ctx context.Context, req *connect.Request[apiv1.UploadAttachmentRequest]) (*connect.Response[apiv1.UploadAttachmentResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.Name == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("name must not be empty"))
	}
	if len(req.Msg.Data) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("data must not be empty"))
	}
	if len(req.Msg.Data) > MaxAttachmentBytes {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("file too large (max 50MB)"))
	}

	// Verify conversation exists.
	if req.Msg.ConversationId != "" {
		ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		_, err = db.GetConversation(ctx, ttx.Tx, tenantID, req.Msg.ConversationId)
		ttx.Rollback(ctx)
		if err != nil {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("conversation not found"))
		}
	}

	if s.blobStore == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errBlobStoreUnavailable)
	}

	// Sanitize the filename for the blob ref.
	name := strings.TrimSpace(req.Msg.Name)
	if len(name) > 255 {
		name = name[:255]
	}

	blobRef := fmt.Sprintf("ask_orchicon/%s/%s/%s", tenantID, req.Msg.ConversationId, name)
	mimeType := req.Msg.MimeType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	blob, err := s.blobStore.Put(ctx, blobRef, mimeType, bytes.NewReader(req.Msg.Data))
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("store attachment: %w", err))
	}

	// Audit the upload in a short tenant tx (the blob write itself has no
	// DB row to share a tx with). The attachment content is never snapshotted.
	attx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err == nil {
		defer attx.Rollback(ctx)
		if err := recordAudit(ctx, attx.Tx, tenantID, "conversation.attachment_uploaded", "conversation", req.Msg.ConversationId,
			nil, audit.Snapshot(map[string]any{"attachment_id": blob.Ref, "name": name, "mime_type": mimeType})); err == nil {
			_ = attx.Commit(ctx)
		}
	}

	return connect.NewResponse(&apiv1.UploadAttachmentResponse{
		AttachmentId: blob.Ref,
		Url:          blob.Ref,
	}), nil
}
