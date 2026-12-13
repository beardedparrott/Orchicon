package channels

import (
	"context"
	"log/slog"
)

// DMOnly wraps sink so an inbound event whose chat is not a DM never reaches a handler. This is
// the SHARED guarantee: a connector also filters at the source, but this check is the one that
// holds regardless of connector behaviour.
//
// An event with an empty ChatKind counts as non-DM — fail closed.
//
// The Manager ALWAYS passes DMOnly(sink) to Connector.Start, so no code path hands a raw sink to
// a connector.
func DMOnly(sink Sink, log *slog.Logger) Sink {
	if log == nil {
		log = slog.Default()
	}
	return SinkFunc(func(ctx context.Context, ev InboundEvent) error {
		if ev.ChatKind != ChatDM {
			log.Debug("channels: dropping non-DM inbound event",
				"connection", ev.ConnectionID,
				"kind", string(ev.Kind),
				"chat_kind", string(ev.ChatKind),
				"message_id", ev.MessageID)
			return nil
		}
		return sink.Deliver(ctx, ev)
	})
}
