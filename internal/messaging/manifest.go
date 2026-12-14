package messaging

import (
	"context"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/channels/slack"
)

// GetSlackManifest returns the Slack app manifest (plan §5c) and the pre-filled
// "create from manifest" link for the "Create Slack app" button (tasks 9/10). The manifest is
// static and holds no secrets; an empty CreateAppUrl tells the UI to fall back to
// copy-the-manifest. Requires only messaging:read (RBAC).
func (s *Service) GetSlackManifest(_ context.Context, _ *connect.Request[apiv1.GetSlackManifestRequest]) (*connect.Response[apiv1.GetSlackManifestResponse], error) {
	return connect.NewResponse(&apiv1.GetSlackManifestResponse{
		ManifestJson: slack.ManifestJSON(),
		CreateAppUrl: slack.CreateAppURL(),
	}), nil
}