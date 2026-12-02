package orchicon

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// defaultMaxRetryAfter bounds how long a provider's Retry-After hint may park a turn. A longer hint
// (a daily/weekly quota reset) is not a transient blip: fail fast with the provider's own error.
const defaultMaxRetryAfter = 30 * time.Second

// RetryPolicy configures transient-failure retries (D11).
type RetryPolicy struct {
	MaxAttempts int           // default 3 (first try + 2 retries)
	BaseDelay   time.Duration // default 500ms
	MaxDelay    time.Duration // default 8s
	// MaxRetryAfter is the longest Retry-After hint honored; a longer one ends the retry loop with the
	// provider's error instead of sleeping. Default 30s.
	MaxRetryAfter time.Duration
	// NoJitter disables the default full-jitter delay variation (D11).
	NoJitter bool
	// Sleep allows tests to intercept delays; nil means a ctx-aware sleep.
	Sleep func(d time.Duration)
}

func (p RetryPolicy) withDefaults() RetryPolicy {
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = 3
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = 500 * time.Millisecond
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = 8 * time.Second
	}
	if p.MaxRetryAfter <= 0 {
		p.MaxRetryAfter = defaultMaxRetryAfter
	}
	return p
}

// RetryAfter parses a Retry-After header value (delta-seconds or HTTP-date).
func RetryAfter(h string, now time.Time) (time.Duration, bool) {
	if h == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(h); err == nil {
		if secs < 0 {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(h); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// retryableStatus reports whether an HTTP status is transient per D11 (408/409/429/5xx).
func retryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusConflict, http.StatusTooManyRequests:
		return true
	}
	return code >= 500 && code <= 599
}

// isConnectionErr reports whether err is a transport-level failure (as opposed to a provider
// response).
func isConnectionErr(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if v, ok := err.(interface{ Timeout() bool }); ok && v.Timeout() {
		return true
	}
	s := err.Error()
	for _, marker := range []string{
		"connection refused", "connection reset", "EOF", "broken pipe",
		"no such host", "i/o timeout", "TLS handshake", "proxyconnect",
		"server closed idle connection", "Client.Timeout", "connect:",
	} {
		if containsFoldString(s, marker) {
			return true
		}
	}
	return false
}

// isHeaderTimeoutErr reports whether err is a net/http pre-header response timeout.
func isHeaderTimeoutErr(err error) bool {
	return err != nil && containsFoldString(err.Error(), "timeout awaiting response headers")
}

// HeaderTimeoutError surfaces a provider pre-header timeout with URL and attempt context.
type HeaderTimeoutError struct {
	URL         string
	Attempt     int
	MaxAttempts int
	Err         error
}

func (e *HeaderTimeoutError) Error() string {
	return fmt.Sprintf(
		"provider did not send response headers for POST %s within the header timeout (attempt %d/%d, pre-header timeouts are not retried; ORCHICON_PROVIDER_HEADER_TIMEOUT): %v",
		e.URL, e.Attempt, e.MaxAttempts, e.Err,
	)
}

func (e *HeaderTimeoutError) Unwrap() error {
	return e.Err
}

func newHeaderTimeoutError(err error, attempt, max int) *HeaderTimeoutError {
	targetURL := "<unknown URL>"
	var ue *url.Error
	if errors.As(err, &ue) && ue.URL != "" {
		targetURL = ue.URL
	}
	return &HeaderTimeoutError{
		URL:         targetURL,
		Attempt:     attempt + 1,
		MaxAttempts: max,
		Err:         err,
	}
}

func containsFoldString(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && containsFold([]byte(s), []byte(sub))
}

// backoffDelay computes the exponential backoff delay with full jitter for
// attempt n (0-based), honoring an optional Retry-After hint.
func backoffDelay(p RetryPolicy, attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		// A Retry-After hint is honored, but never past MaxRetryAfter: a weekly-quota hint must not park the
		// turn until the stall monitor kills it. doWithRetries fails fast in that case; this clamp is the
		// second line of defence (and leaves a zero MaxRetryAfter — a policy built without withDefaults —
		// behaving exactly as before).
		if p.MaxRetryAfter > 0 && retryAfter > p.MaxRetryAfter {
			return p.MaxRetryAfter
		}
		return retryAfter
	}
	d := p.BaseDelay
	for i := 0; i < attempt && d < p.MaxDelay; i++ {
		d <<= 1
	}
	if d > p.MaxDelay {
		d = p.MaxDelay
	}
	if p.NoJitter || d <= p.BaseDelay {
		return d
	}
	// full jitter: uniform in [base, d]
	return p.BaseDelay + time.Duration(rand.Int63n(int64(d-p.BaseDelay)+1))
}

// doWithRetries runs fn for attempts 0..MaxAttempts-1.
func doWithRetries(ctx context.Context, p RetryPolicy, fn func(attempt int) (retryable bool, err error, retryAfter time.Duration)) error {
	p = p.withDefaults()
	var (
		lastErr        error
		lastRetryAfter time.Duration
	)
	for attempt := 0; attempt < p.MaxAttempts; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, p, backoffDelay(p, attempt-1, lastRetryAfter)); err != nil {
				return err // ctx canceled mid-backoff: never fire another request on a dead context
			}
		}
		retryable, err, ra := fn(attempt)
		if err == nil || !retryable {
			return err
		}
		if ra > p.MaxRetryAfter {
			// e.g. 429 with a quota-reset Retry-After: surface the provider's *StatusError NOW rather than
			// sleeping for hours until the stall monitor kills the execution as stalled:no_progress.
			return err
		}
		lastErr, lastRetryAfter = err, ra
	}
	return lastErr
}

// sleep waits d, aborting early when ctx is cancelled and returning ctx.Err() so the caller stops the
// retry loop instead of firing another request on a dead context; test hook overrides.
func sleep(ctx context.Context, p RetryPolicy, d time.Duration) error {
	if p.Sleep != nil {
		p.Sleep(d)
		return ctx.Err()
	}
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
