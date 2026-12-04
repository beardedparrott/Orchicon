package server

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/config"
	"github.com/beardedparrott/orchicon/internal/localtls"
)

func TestPrimaryListenerAutoTLSNegotiatesHTTP2(t *testing.T) {
	tlsDir := t.TempDir()
	var buf syncBuf

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)

	cfg := config.Config{
		HTTPAddr: "127.0.0.1:0",
		TLS: config.TLSConfig{
			Mode:         "auto",
			Dir:          tlsDir,
			RedirectHTTP: true,
		},
	}
	s := newListenerTestServer(cfg, &buf)
	s.httpSrv.Protocols = protocols
	s.SetHandler(s.httpSrv.Handler)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ln := mustStartListeners(t, s, ctx)
	go func() { _ = s.httpSrv.Serve(ln) }()
	defer func() { _ = s.httpSrv.Close() }()

	addr := ln.Addr().String()
	caPath := filepath.Join(tlsDir, "rootCA.pem")

	// HTTPS client trusting the local CA must negotiate HTTP/2 (ProtoMajor == 2).
	tlsClient := localtls.HTTPClient(caPath, 5*time.Second)
	resp, err := tlsClient.Get("https://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("HTTPS /healthz: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("HTTPS /healthz = %d %q, want 200 ok", resp.StatusCode, string(body))
	}
	if resp.ProtoMajor != 2 {
		t.Fatalf("HTTPS /healthz negotiated HTTP/%d.%d, want HTTP/2", resp.ProtoMajor, resp.ProtoMinor)
	}

	// Plain HTTP /healthz on the same port still works (for probes & containers).
	if !getOK(t, addr, 2*time.Second) {
		t.Fatalf("plain HTTP /healthz did not answer 200 on auto dual-protocol port")
	}

	// Browser HTML navigation over plain HTTP gets 307 redirect to https://.
	noRedirect := &http.Client{
		Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/", nil)
	req.Header.Set("Accept", "text/html")
	r2, err := noRedirect.Do(req)
	if err != nil {
		t.Fatalf("plain browser GET /: %v", err)
	}
	r2.Body.Close()
	if r2.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("plain browser GET / status = %d, want 307", r2.StatusCode)
	}
	if got, want := r2.Header.Get("Location"), "https://"+addr+"/"; got != want {
		t.Fatalf("Location = %q, want %q", got, want)
	}
}

func TestPrimaryListenerStrictTLSRejectsPlainHTTP(t *testing.T) {
	tlsDir := t.TempDir()
	var buf syncBuf

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)

	cfg := config.Config{
		HTTPAddr: "127.0.0.1:0",
		TLS: config.TLSConfig{
			Mode: "on",
			Dir:  tlsDir,
		},
	}
	s := newListenerTestServer(cfg, &buf)
	s.httpSrv.Protocols = protocols

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ln := mustStartListeners(t, s, ctx)
	go func() { _ = s.httpSrv.Serve(ln) }()
	defer func() { _ = s.httpSrv.Close() }()

	addr := ln.Addr().String()
	caPath := filepath.Join(tlsDir, "rootCA.pem")

	tlsClient := localtls.HTTPClient(caPath, 5*time.Second)
	resp, err := tlsClient.Get("https://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("strict HTTPS /healthz: %v", err)
	}
	resp.Body.Close()
	if resp.ProtoMajor != 2 {
		t.Fatalf("strict HTTPS negotiated HTTP/%d.%d, want HTTP/2", resp.ProtoMajor, resp.ProtoMinor)
	}
}
