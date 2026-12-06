package workflow

import (
	"context"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// opsDefaultLookahead is the Incoming window when the caller passes 0 (24h).
const opsDefaultLookahead int64 = 86400

// Ops snapshot bounds. Both windows are clamped so a caller cannot ask for a
// zero-width or unbounded look-ahead.
const (
	opsMinLookahead int64 = 3600
	opsMaxLookahead int64 = 604800
)

// clampLookahead resolves the effective Incoming window: 0 means the 24h
// default, then the result is clamped to [1h, 7d].
func clampLookahead(seconds int64) int64 {
	if seconds == 0 {
		return opsDefaultLookahead
	}
	if seconds < opsMinLookahead {
		return opsMinLookahead
	}
	if seconds > opsMaxLookahead {
		return opsMaxLookahead
	}
	return seconds
}

// GetOpsSnapshot returns the tenant-wide operations picture for the Ops Deck:
// every live run as a lane (with resolved names + breadcrumb), what is incoming
// within the look-ahead, what needs a human, and headline vitals. READ-ONLY.
func (s *Service) GetOpsSnapshot(ctx context.Context, req *connect.Request[apiv1.GetOpsSnapshotRequest]) (*connect.Response[apiv1.GetOpsSnapshotResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)

	var approvals []*apiv1.ApprovalRequest
	if s.pendingApprovals != nil {
		approvals = s.pendingApprovals()
	}

	snap, err := assembleOpsSnapshot(ctx, ttx.Tx, tenantID, opsInput{
		projectID:  req.Msg.GetProjectId(),
		lookahead:  clampLookahead(req.Msg.GetLookaheadSeconds()),
		now:        time.Now().UTC(),
		approvals:  approvals,
		perRequest: s.speedPerRequest,
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	return connect.NewResponse(&apiv1.GetOpsSnapshotResponse{Snapshot: snap}), nil
}
