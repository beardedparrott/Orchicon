package messaging

import (
	"context"
	"time"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/rbac"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Messaging epic 9/11: status/surface RPCs for the web GUI (clients: web task 9; TUI lands in
// task 10). All five are small additive endpoints the Control → Messaging page drives.

// connectorKindNames is the ordered platform list the GUI shows, with display names.
var connectorKindNames = []struct{ kind, display string }{
	{channels.KindSlack, "Slack"},
	{channels.KindDiscord, "Discord"},
	{channels.KindTelegram, "Telegram"},
}

// ListConnectorKinds reports which platforms the deployment can actually connect (registered in
// the channels registry). Discord/Telegram flip available=true in tasks 12-13 with no frontend
// change.
func (s *Service) ListConnectorKinds(ctx context.Context, req *connect.Request[apiv1.ListConnectorKindsRequest]) (*connect.Response[apiv1.ListConnectorKindsResponse], error) {
	out := &apiv1.ListConnectorKindsResponse{}
	for _, k := range connectorKindNames {
		out.Kinds = append(out.Kinds, &apiv1.ConnectorKind{
			Kind:        k.kind,
			DisplayName: k.display,
			Available:   s.kinds[k.kind],
		})
	}
	return connect.NewResponse(out), nil
}

// GetMessagingAccess tells the GUI whether the caller may mutate messaging state. Client-side
// entitlements are NOT in the session, and AuthService.ListEntitlements needs auth:read — a
// non-admin cannot call it — so the server computes it from the resolved identity.
func (s *Service) GetMessagingAccess(ctx context.Context, req *connect.Request[apiv1.GetMessagingAccessRequest]) (*connect.Response[apiv1.GetMessagingAccessResponse], error) {
	id, ok := auth.FromContext(ctx)
	if !ok {
		return connect.NewResponse(&apiv1.GetMessagingAccessResponse{}), nil
	}
	return connect.NewResponse(&apiv1.GetMessagingAccessResponse{
		CanWrite: id.IsAdmin || rbac.Has(id.Entitlements, rbac.Entitlement("messaging:write")),
		CanPair:  id.IsAdmin || rbac.Has(id.Entitlements, rbac.Entitlement("messaging:pair")),
		IsAdmin:  id.IsAdmin,
	}), nil
}

// ListDeadLetterDeliveries returns the newest dead-lettered deliveries of one connection, for
// the status page failures table.
func (s *Service) ListDeadLetterDeliveries(ctx context.Context, req *connect.Request[apiv1.ListDeadLetterDeliveriesRequest]) (*connect.Response[apiv1.ListDeadLetterDeliveriesResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetConnectionId() == "" {
		return nil, invalid("connection_id is required")
	}
	limit := int(req.Msg.GetLimit())
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("list dead letter deliveries", err)
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListDeadLetterMessagingDeliveries(ctx, ttx.Tx, tenantID, req.Msg.GetConnectionId(), limit)
	if err != nil {
		return nil, mapErr("list dead letter deliveries", err)
	}
	names, err := s.linkDisplayNames(ctx, ttx.Tx, tenantID, req.Msg.GetConnectionId())
	if err != nil {
		return nil, mapErr("list dead letter deliveries", err)
	}
	out := &apiv1.ListDeadLetterDeliveriesResponse{}
	for _, r := range rows {
		out.Deliveries = append(out.Deliveries, deliveryView(r, names[r.LinkID]))
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("list dead letter deliveries", err)
	}
	return connect.NewResponse(out), nil
}

// deliveryKicker is the optional bridge surface RetryDelivery nudges after committing.
type deliveryKicker interface{ Kick() }

// RetryDelivery requeues one dead-lettered delivery and wakes the delivery worker.
func (s *Service) RetryDelivery(ctx context.Context, req *connect.Request[apiv1.RetryDeliveryRequest]) (*connect.Response[apiv1.RetryDeliveryResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetId() == "" {
		return nil, invalid("id is required")
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("retry delivery", err)
	}
	defer ttx.Rollback(ctx)
	row, err := db.RequeueMessagingDelivery(ctx, ttx.Tx, tenantID, req.Msg.GetId())
	if err != nil {
		return nil, mapErr("retry delivery", err)
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "messaging.delivery.retry", "messaging_delivery", row.ID, nil, nil); err != nil {
		return nil, mapErr("retry delivery", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("retry delivery", err)
	}
	if k, ok := s.bridge.(deliveryKicker); ok {
		k.Kick()
	}
	return connect.NewResponse(&apiv1.RetryDeliveryResponse{
		Delivery: deliveryView(row, s.linkDisplayNameBestEffort(ctx, tenantID, row.LinkID)),
	}), nil
}

// linkDisplayNameBestEffort resolves a link's display name without failing the caller.
func (s *Service) linkDisplayNameBestEffort(ctx context.Context, tenantID, linkID string) string {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return ""
	}
	defer ttx.Rollback(ctx)
	names, err := s.linkDisplayNames(ctx, ttx.Tx, tenantID, "")
	if err != nil {
		return ""
	}
	return names[linkID]
}

// linkDisplayNames maps link_id -> platform_display_name across ALL links of one connection
// (including revoked ones). An empty connectionID resolves links for the whole tenant.
func (s *Service) linkDisplayNames(ctx context.Context, tx pgx.Tx, tenantID, connectionID string) (map[string]string, error) {
	rows, err := db.ListMessagingLinks(ctx, tx, tenantID, connectionID, true)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.PlatformDisplayName
	}
	return out, nil
}

// deliveryView renders a delivery row (payload deliberately excluded — it may contain user text).
func deliveryView(r db.MessagingDeliveryRow, platformDisplayName string) *apiv1.MessagingDelivery {
	d := &apiv1.MessagingDelivery{
		Id:                  r.ID,
		LinkId:              r.LinkID,
		Kind:                r.Kind,
		Status:              r.Status,
		Attempts:            int32(r.Attempts),
		LastError:           r.LastError,
		PlatformDisplayName: platformDisplayName,
	}
	if !r.CreatedAt.IsZero() {
		d.CreatedAt = timestamppb.New(r.CreatedAt)
	}
	if !r.UpdatedAt.IsZero() {
		d.UpdatedAt = timestamppb.New(r.UpdatedAt)
	}
	return d
}

// ListFullsendGrants returns the not-yet-expired fullsend grants of one connection, for the
// status page "on until HH:MM" chips.
func (s *Service) ListFullsendGrants(ctx context.Context, req *connect.Request[apiv1.ListFullsendGrantsRequest]) (*connect.Response[apiv1.ListFullsendGrantsResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetConnectionId() == "" {
		return nil, invalid("connection_id is required")
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("list fullsend grants", err)
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListActiveMessagingFullsendGrants(ctx, ttx.Tx, tenantID, req.Msg.GetConnectionId(), time.Now())
	if err != nil {
		return nil, mapErr("list fullsend grants", err)
	}
	names, err := s.linkDisplayNames(ctx, ttx.Tx, tenantID, req.Msg.GetConnectionId())
	if err != nil {
		return nil, mapErr("list fullsend grants", err)
	}
	out := &apiv1.ListFullsendGrantsResponse{}
	for _, r := range rows {
		out.Grants = append(out.Grants, &apiv1.MessagingFullsendGrant{
			ConversationId:      r.ConversationID,
			LinkId:              r.LinkID,
			PlatformDisplayName: names[r.LinkID],
			ExpiresAt:           timestamppb.New(r.ExpiresAt),
		})
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("list fullsend grants", err)
	}
	return connect.NewResponse(out), nil
}