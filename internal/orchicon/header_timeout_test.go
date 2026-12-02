package orchicon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// hangingServer returns an httptest.Server that accepts requests, increments the hit
// counter, and blocks without sending response headers until the request context is
// canceled or the test cleans up.
func hangingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	return srv, &hits
}

func shortHeaderClient(d time.Duration) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			ResponseHeaderTimeout: d,
		},
	}
}

func TestDefaultHTTPClientHeaderTimeoutBounded(t *testing.T) {
	t.Setenv("ORCHICON_PROVIDER_HEADER_TIMEOUT", "")
	tr := defaultHTTPClient().Transport.(*http.Transport)
	if tr.ResponseHeaderTimeout != 90*time.Second || tr.ResponseHeaderTimeout > 90*time.Second {
		t.Fatalf("default ResponseHeaderTimeout = %v, want 90s (<= 90s)", tr.ResponseHeaderTimeout)
	}

	t.Setenv("ORCHICON_PROVIDER_HEADER_TIMEOUT", "45s")
	tr = defaultHTTPClient().Transport.(*http.Transport)
	if tr.ResponseHeaderTimeout != 45*time.Second {
		t.Fatalf("override ResponseHeaderTimeout = %v, want 45s", tr.ResponseHeaderTimeout)
	}

	for _, bad := range []string{"garbage", "-1s", "0s"} {
		t.Setenv("ORCHICON_PROVIDER_HEADER_TIMEOUT", bad)
		tr = defaultHTTPClient().Transport.(*http.Transport)
		if tr.ResponseHeaderTimeout != 90*time.Second {
			t.Fatalf("invalid %q ResponseHeaderTimeout = %v, want fallback 90s", bad, tr.ResponseHeaderTimeout)
		}
	}
}

func TestStreamTurnHeaderTimeoutFailsFastNotRetried(t *testing.T) {
	srv, hits := hangingServer(t)
	c := &OpenAICompatClient{
		BaseURL:    srv.URL,
		APIKey:     "k",
		ProviderID: "openai",
		HTTP:       shortHeaderClient(200 * time.Millisecond),
		Retry:      RetryPolicy{Sleep: func(time.Duration) {}},
	}

	start := time.Now()
	_, err := c.StreamTurn(context.Background(), TurnRequest{Model: "gpt-5"})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error from hanging server, got nil")
	}
	var hte *HeaderTimeoutError
	if !errors.As(err, &hte) {
		t.Fatalf("expected *HeaderTimeoutError, got %T: %v", err, err)
	}
	msg := err.Error()
	for _, want := range []string{srv.URL, "response headers", "attempt 1/3"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q missing %q", msg, want)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("server hits = %d, want 1 (pre-header timeout must not be retried)", got)
	}
	if elapsed >= 3*time.Second {
		t.Errorf("elapsed = %v, want < 3s", elapsed)
	}
	var ue *url.Error
	if !errors.As(err, &ue) {
		t.Errorf("errors.As(*url.Error) failed on wrapped HeaderTimeoutError: %v", err)
	}
}

type toolCapableProvider struct {
	Provider
}

func (p *toolCapableProvider) Capabilities() Capabilities {
	return Capabilities{Streaming: true, Tools: true}
}

func TestSessionRunSurfacesHeaderTimeout(t *testing.T) {
	srv, hits := hangingServer(t)
	c := &OpenAICompatClient{
		BaseURL:    srv.URL,
		APIKey:     "k",
		ProviderID: "openai",
		HTTP:       shortHeaderClient(200 * time.Millisecond),
		Retry:      RetryPolicy{Sleep: func(time.Duration) {}},
	}

	s := qaSession(t, &toolCapableProvider{Provider: c}, nil)
	cb := &recordedCallback{}

	start := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(context.Background(), cb)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Session.Run did not terminate within 10s on hanging provider")
	}
	elapsed := time.Since(start)
	if elapsed >= 10*time.Second {
		t.Fatalf("elapsed = %v, want < 10s", elapsed)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("server hits = %d, want 1", got)
	}

	_, _, _, _, _, _, results := cb.snapshot()
	if len(results) != 1 || results[0].succeeded {
		t.Fatalf("OnResult = %+v, want single failed result", results)
	}
	if !strings.Contains(results[0].errMsg, "provider stream failed") || !strings.Contains(results[0].errMsg, "response headers") {
		t.Errorf("OnResult errMsg = %q, want provider stream failed + response headers", results[0].errMsg)
	}

	evs, err := Load(s.TranscriptPath())
	if err != nil {
		t.Fatalf("Load transcript: %v", err)
	}
	found := false
	for _, e := range evs {
		if e.Type == TransError {
			var d map[string]any
			_ = json.Unmarshal(e.Data, &d)
			if strings.Contains(fmt.Sprint(d["error"]), "response headers") {
				found = true
				break
			}
		}
	}
	if !found {
		t.Errorf("no TransError transcript event mentioning response headers")
	}
}
