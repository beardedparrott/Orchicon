// sender.go — the delivery seam. *messaging.Bridge satisfies Sender (compile-asserted in the
// notifier package); tests use a recording fake.
package notifier

import (
	"context"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
)

// Sender queues one alert message to a link's DM. sourceID is the idempotency key
// ("alert:<eventID>" / "alert-digest:<key>"); the return value is whether THIS call inserted.
type Sender interface {
	EnqueueAlert(ctx context.Context, link db.MessagingLinkRow, sourceID, text string, buttons []channels.Button) (bool, error)
}
