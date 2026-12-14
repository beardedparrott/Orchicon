package messaging

import (
	"context"
	"errors"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
)

// PostSelfTestPermission posts a synthetic permission card (ask id prefixed "selftest-") into
// the link's DM so RunSelfTest can exercise the button path. The card's buttons are signed by the
// bridge's signer, so a real click passes handleButton's authorization; handleButton recognises the
// "selftest-" prefix and settles the card WITHOUT an engine call (there is no real ask behind it).
func (b *Bridge) PostSelfTestPermission(ctx context.Context, link db.MessagingLinkRow, chatRef, convID string) (string, error) {
	askID := "selftest-" + db.NewID()
	ask := &apiv1.PermissionAsk{
		AskId:          askID,
		ConversationId: convID,
		Summary:        "Orchicon self-test permission card",
	}
	t := b.target(link.TenantID, link, chatRef, "")
	inserted, err := b.postAskCard(ctx, t, convID, ask, nil)
	if err != nil {
		return "", err
	}
	if !inserted {
		return "", errors.New("messaging: self-test permission card was not posted")
	}
	return askID, nil
}
