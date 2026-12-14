package messaging

import (
	"context"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/slack"
	"github.com/beardedparrott/orchicon/internal/db"
)

// ValidateCredentials checks pasted (or stored) Slack credentials without ever storing or
// echoing them (AC4). The response is built only from slack.ValidateResult, whose Detail fields
// are already scrubbed of token text — no token can leak through here.
func (s *Service) ValidateCredentials(ctx context.Context, req *connect.Request[apiv1.ValidateCredentialsRequest]) (*connect.Response[apiv1.ValidateCredentialsResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetKind() != channels.KindSlack {
		return nil, invalid("credential validation is implemented for slack only (got %q)", req.Msg.GetKind())
	}

	app, bot := req.Msg.GetAppToken(), req.Msg.GetBotToken()

	// connection_id set and a pasted field empty ⇒ fill from the stored credentials.
	if req.Msg.GetConnectionId() != "" && (app == "" || bot == "") {
		ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
		if err != nil {
			return nil, mapErr("validate credentials", err)
		}
		row, gerr := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, req.Msg.GetConnectionId())
		_ = ttx.Rollback(ctx)
		if gerr != nil {
			return nil, mapErr("validate credentials", gerr)
		}
		if row.Kind != channels.KindSlack {
			return nil, invalid("connection %q is kind %q, not slack", row.ID, row.Kind)
		}
		creds, rerr := s.resolveCredentials(ctx, tenantID, row)
		if rerr != nil {
			return nil, mapErr("validate credentials", rerr)
		}
		if app == "" {
			app = creds["app_token"]
		}
		if bot == "" {
			bot = creds["bot_token"]
		}
	}

	res, verr := slack.Validate(ctx, s.slackOpts, app, bot)
	if verr != nil {
		// Validate only errors on programming faults; provider failures come back as Checks.
		return nil, mapErr("validate credentials", verr)
	}

	resp := &apiv1.ValidateCredentialsResponse{
		Ok:        res.OK,
		TeamName:  res.TeamName,
		TeamId:    res.TeamID,
		BotUserId: res.BotUserID,
		SocketOk:  res.SocketOK,
	}
	for _, c := range res.Checks {
		resp.Checks = append(resp.Checks, &apiv1.CredentialCheck{Name: c.Name, Ok: c.OK, Detail: c.Detail})
	}
	return connect.NewResponse(resp), nil
}