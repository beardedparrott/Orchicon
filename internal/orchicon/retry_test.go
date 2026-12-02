package orchicon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// --- Retry / backoff / resilience (D11) ---------------------------------------

func TestRetryableStatus(t *testing.T) {
	for _, code := range []int{408, 409, 429, 500, 502, 503, 529} {
		if !retryableStatus(code) {
			t.Fatalf("%d must be retryable", code)
		}
	}
	for _, code := range []int{400, 401, 403, 404, 422} {
		if retryableStatus(code) {
			t.Fatalf("%d must NOT be retryable (403 is a transport flip, not a retry)", code)
		}
	}
}

func TestRetryAfterHeader(t *testing.T) {
	d, ok := RetryAfter("3", time.Now())
	if !ok || d != 3*time.Second {
		t.Fatalf("delta-seconds = %v ok=%v", d, ok)
	}
	d, ok = RetryAfter("-1", time.Now())
	if ok {
		t.Fatal("negative must be rejected")
	}
	d, ok = RetryAfter("", time.Now())
	if ok {
		t.Fatal("empty must be rejected")
	}
	future := time.Now().Add(2 * time.Second).UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT")
	d, ok = RetryAfter(future, time.Now())
	if !ok || d <= 0 {
		t.Fatalf("http-date = %v ok=%v", d, ok)
	}
}

func TestBackoffExponentialWithJitter(t *testing.T) {
	p := RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 800 * time.Millisecond}
	seen := map[time.Duration]bool{}
	for i := 0; i < 20; i++ {
		d := backoffDelay(p, 3, 0) // 100→200→400→800 capped
		if d < p.BaseDelay || d > p.MaxDelay {
			t.Fatalf("delay %v out of [base,max]", d)
		}
		seen[d] = true
	}
	if len(seen) < 2 {
		t.Fatal("jitter must vary the delay")
	}
	// Retry-After hint wins over backoff.
	if d := backoffDelay(p, 2, 5*time.Second); d != 5*time.Second {
		t.Fatalf("retry-after hint ignored: %v", d)
	}
}

func TestDoWithRetriesExhaustion(t *testing.T) {
	p := RetryPolicy{MaxAttempts: 3, Sleep: func(time.Duration) {}}
	attempts := 0
	err := doWithRetries(context.Background(), p, func(attempt int) (bool, error, time.Duration) {
		attempts++
		return true, errors.New("still down"), 0
	})
	if err == nil || attempts != 3 {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
	// Non-retryable fails immediately.
	attempts = 0
	err = doWithRetries(context.Background(), p, func(attempt int) (bool, error, time.Duration) {
		attempts++
		return false, errors.New("auth"), 0
	})
	if attempts != 1 || err == nil {
		t.Fatalf("non-retryable must stop: attempts=%d", attempts)
	}
	// Success first try.
	attempts = 0
	err = doWithRetries(context.Background(), p, func(attempt int) (bool, error, time.Duration) {
		attempts++
		return false, nil, 0
	})
	if err != nil || attempts != 1 {
		t.Fatalf("success: attempts=%d err=%v", attempts, err)
	}
}

func TestIsConnectionErr(t *testing.T) {
	for _, s := range []string{"connection refused", "connection reset by peer", "no such host", "i/o timeout", "Client.Timeout exceeded"} {
		if !isConnectionErr(errors.New(s)) {
			t.Fatalf("%q must classify as connection error", s)
		}
	}
	if isConnectionErr(nil) {
		t.Fatal("nil is not a connection error")
	}
	if isConnectionErr(context.Canceled) {
		t.Fatal("cancellation is not a connection error")
	}
}

// --- Retry-After capping and canceled-context abort ---------------------------

// TestRetryHugeRetryAfterFailsFast proves a 429 carrying a quota-reset Retry-After surfaces the
// provider's own *StatusError immediately instead of sleeping hours until the 600s noProgress stall
// monitor kills the execution as stalled:no_progress.
func TestRetryHugeRetryAfterFailsFast(t *testing.T) {
	var slept []time.Duration
	p := RetryPolicy{MaxAttempts: 3, Sleep: func(d time.Duration) { slept = append(slept, d) }}
	attempts := 0
	err := doWithRetries(context.Background(), p, func(attempt int) (bool, error, time.Duration) {
		attempts++
		return true, httpStatusError(429, "429 Too Many Requests", []byte("weekly quota exhausted")), 7 * 24 * time.Hour
	})
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (a huge Retry-After must fail fast)", attempts)
	}
	if len(slept) != 0 {
		t.Fatalf("slept = %v, want none", slept)
	}
	var se *StatusError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v (%T), want *StatusError", err, err)
	}
	if se.StatusCode != 429 {
		t.Fatalf("StatusCode = %d, want 429", se.StatusCode)
	}
	if !strings.Contains(se.Body, "weekly quota") {
		t.Fatalf("Body = %q, want the provider's message", se.Body)
	}
}

// TestRetryShortRetryAfterStillHonored proves the cap does not break an ordinary short rate-limit hint.
func TestRetryShortRetryAfterStillHonored(t *testing.T) {
	var slept []time.Duration
	p := RetryPolicy{MaxAttempts: 3, Sleep: func(d time.Duration) { slept = append(slept, d) }}
	attempts := 0
	err := doWithRetries(context.Background(), p, func(attempt int) (bool, error, time.Duration) {
		attempts++
		if attempt < 2 {
			return true, httpStatusError(429, "429 Too Many Requests", []byte("slow down")), 5 * time.Second
		}
		return false, nil, 0
	})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	want := []time.Duration{5 * time.Second, 5 * time.Second}
	if len(slept) != len(want) {
		t.Fatalf("slept = %v, want %v", slept, want)
	}
	for i := range want {
		if slept[i] != want[i] {
			t.Fatalf("slept = %v, want %v", slept, want)
		}
	}
}

// TestRetryBackoffClampsHugeRetryAfter proves the second line of defence: a policy that DID get
// defaults never hands the sleeper more than MaxRetryAfter.
func TestRetryBackoffClampsHugeRetryAfter(t *testing.T) {
	p := RetryPolicy{MaxAttempts: 3, BaseDelay: 100 * time.Millisecond, MaxDelay: 800 * time.Millisecond}.withDefaults()
	if got := backoffDelay(p, 0, 7*24*time.Hour); got != defaultMaxRetryAfter {
		t.Fatalf("clamp = %v, want %v", got, defaultMaxRetryAfter)
	}
	if got := backoffDelay(p, 0, 5*time.Second); got != 5*time.Second {
		t.Fatalf("short hint = %v, want 5s", got)
	}
}

// TestRetrySendWithRepair429HugeRetryAfter is the end-to-end shape: a provider answering 429 with a
// week-long Retry-After must be hit exactly once and surface its *StatusError.
func TestRetrySendWithRepair429HugeRetryAfter(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Retry-After", "604800")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("weekly quota exhausted"))
	}))
	defer srv.Close()
	t.Setenv("ORCHICON_STREAM_IDLE_TIMEOUT", "0")

	p := RetryPolicy{MaxAttempts: 3, Sleep: func(time.Duration) {}}
	post := func(ctx context.Context, body []byte) (*http.Response, error) {
		return postJSON(ctx, srv.Client(), srv.URL, nil, body)
	}
	marshal := func() ([]byte, error) { return []byte("{}"), nil }

	_, err := sendWithRepair(context.Background(), p, nil, post, marshal, &TurnRequest{}, nil)
	if hits != 1 {
		t.Fatalf("server hits = %d, want 1 (no retry on a quota-reset Retry-After)", hits)
	}
	var se *StatusError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v (%T), want *StatusError", err, err)
	}
	if se.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("StatusCode = %d, want 429", se.StatusCode)
	}
	if !strings.Contains(se.Body, "weekly quota") {
		t.Fatalf("Body = %q, want the provider's message", se.Body)
	}
}

// TestRetryCtxCanceledDuringBackoffStopsAttempts proves a ctx canceled while backing off aborts the
// loop instead of firing another request on a dead context ("Post ...: context canceled").
func TestRetryCtxCanceledDuringBackoffStopsAttempts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := RetryPolicy{MaxAttempts: 3, Sleep: func(time.Duration) { cancel() }}
	attempts := 0
	err := doWithRetries(ctx, p, func(attempt int) (bool, error, time.Duration) {
		attempts++
		return true, errors.New("503 service unavailable"), 0
	})
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (no attempt on a canceled ctx)", attempts)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// TestRetryCtxCanceledDuringRealSleep is the same guarantee on the real-timer path (no test hook).
func TestRetryCtxCanceledDuringRealSleep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(20*time.Millisecond, cancel)
	p := RetryPolicy{MaxAttempts: 3, BaseDelay: 10 * time.Second, MaxDelay: 10 * time.Second, NoJitter: true}
	attempts := 0
	start := time.Now()
	err := doWithRetries(ctx, p, func(attempt int) (bool, error, time.Duration) {
		attempts++
		return true, errors.New("503 service unavailable"), 0
	})
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("doWithRetries took %v — the backoff did not abort on cancel", d)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestIsHeaderTimeoutErr(t *testing.T) {
	hdrErr := &url.Error{
		Op:  "Post",
		URL: "https://x/v1/chat/completions",
		Err: errors.New("net/http: timeout awaiting response headers"),
	}
	if !isHeaderTimeoutErr(hdrErr) {
		t.Fatal("net/http header timeout must be detected by isHeaderTimeoutErr")
	}
	for _, other := range []error{
		errors.New("i/o timeout"),
		errors.New("connection refused"),
		nil,
		context.Canceled,
	} {
		if isHeaderTimeoutErr(other) {
			t.Fatalf("%v must NOT be detected as header timeout", other)
		}
	}
	if !isConnectionErr(errors.New("i/o timeout")) {
		t.Fatal("i/o timeout must still classify as connection error")
	}
}
