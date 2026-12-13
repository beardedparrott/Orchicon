package channels

import (
	"errors"
	"fmt"
	"time"
)

var (
	// ErrNotSupported reports an operation the connector's platform cannot do (e.g. Edit when
	// Limits().CanEdit is false).
	ErrNotSupported = errors.New("channels: not supported by this connector")

	errEmptyButtonID    = errors.New("channels: button id must not be empty")
	errEmptyButtonLabel = errors.New("channels: button label must not be empty")
	errPayloadTooLarge  = errors.New("channels: button payload exceeds the 2KB cap")
)

// RateLimitedError is what a connector returns for a platform 429. RetryAfter is the platform's
// Retry-After hint (0 = unknown — the delivery worker then falls back to its exponential backoff).
// The bridge's delivery worker honours it via RetryAfterOf (Messaging epic, task 3).
type RateLimitedError struct {
	RetryAfter time.Duration
	Err        error
}

func (e *RateLimitedError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("channels: rate limited, retry after %s", e.RetryAfter)
	}
	return "channels: rate limited"
}

func (e *RateLimitedError) Unwrap() error { return e.Err }

// RetryAfterOf extracts a platform Retry-After from a send/edit error, when it carries one.
func RetryAfterOf(err error) (time.Duration, bool) {
	var rl *RateLimitedError
	if errors.As(err, &rl) && rl.RetryAfter > 0 {
		return rl.RetryAfter, true
	}
	return 0, false
}
