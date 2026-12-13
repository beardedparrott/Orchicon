package channels

import (
	"context"
	"io"
)

// Sink receives inbound events a connector delivers. The Manager always wraps a sink in DMOnly
// before handing it to a connector, so the DM-only guarantee lives in the shared layer.
type Sink interface {
	Deliver(ctx context.Context, ev InboundEvent) error
}

// SinkFunc adapts a function to Sink.
type SinkFunc func(context.Context, InboundEvent) error

// Deliver implements Sink.
func (f SinkFunc) Deliver(ctx context.Context, ev InboundEvent) error { return f(ctx, ev) }

// Connector is one chat-platform connection. Implementations are Slack, Discord, Telegram and the
// test FakeConnector; they all satisfy this interface and run the same contract suite
// (channeltest.RunConnectorContract).
type Connector interface {
	// Kind returns the connection kind (slack | discord | telegram).
	Kind() string
	// Start blocks until ctx is cancelled or the platform connection drops. A non-nil error
	// returned after a drop is what makes the Manager reconnect.
	Start(ctx context.Context, sink Sink) error
	// Send delivers an outgoing message and returns the platform message ref.
	Send(ctx context.Context, m OutMsg) (PlatformMsgRef, error)
	// Edit replaces the content of a previously sent message. Connectors whose platform cannot
	// edit return ErrNotSupported (Limits().CanEdit is false).
	Edit(ctx context.Context, ref PlatformMsgRef, m OutMsg) error
	// UploadFile sends a file to a chat.
	UploadFile(ctx context.Context, chatRef, name, mime string, r io.Reader) error
	// DownloadFile returns a reader for a platform file, plus its MIME type.
	DownloadFile(ctx context.Context, f FileRef) (io.ReadCloser, string, error)
	// RegisterCommands registers slash commands with the platform.
	RegisterCommands(ctx context.Context, cmds []CommandSpec) error
	// Limits reports the connector's platform constraints.
	Limits() Limits
}
