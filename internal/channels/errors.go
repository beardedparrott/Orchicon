package channels

import "errors"

var (
	// ErrNotSupported reports an operation the connector's platform cannot do (e.g. Edit when
	// Limits().CanEdit is false).
	ErrNotSupported = errors.New("channels: not supported by this connector")

	errEmptyButtonID    = errors.New("channels: button id must not be empty")
	errEmptyButtonLabel = errors.New("channels: button label must not be empty")
	errPayloadTooLarge  = errors.New("channels: button payload exceeds the 2KB cap")
)
