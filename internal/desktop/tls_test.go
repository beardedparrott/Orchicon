package desktop

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/localtls"
)

func TestShellTLSOriginAndHTTPSPlaneHTTP2(t *testing.T) {
	dir := t.TempDir()
	bundle, err := localtls.Ensure(dir, nil)
	if err != nil {
		t.Fatalf("localtls.Ensure: %v", err)
	}
	serverTLS, err := localtls.ServerTLSConfig(bundle.CertPath, bundle.KeyPath)
	if err != nil {
		t.Fatalf("ServerTLSConfig: %v", err)
	}

	// Start an HTTPS+HTTP/2 mock plane using the same local CA.
	plane := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/versionz":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"v0.9.0-test"}`))
		default:
			fmt.Fprintf(w, "plane-proto=%s path=%s", r.Proto, r.URL.Path)
		}
	}))
	plane.EnableHTTP2 = true
	plane.TLS = serverTLS.Clone()
	plane.StartTLS()
	defer plane.Close()

	client := localtls.HTTPClient(bundle.CAPath, 5*time.Second)

	shell, err := New(Config{
		PlaneURL:       plane.URL,
		FrontendFS:     testSPA(),
		HTTPClient:     client,
		TLSConfig:      serverTLS,
		ProxyTransport: localtls.HTTPTransport(bundle.CAPath, false),
		Logf:           t.Logf,
	})
	if err != nil {
		t.Fatalf("desktop.New: %v", err)
	}
	if err := shell.Start(); err != nil {
		t.Fatalf("shell.Start: %v", err)
	}
	defer shell.Close(t.Context())

	if got := shell.Info().PlaneTag; got != "v0.9.0-test" {
		t.Fatalf("PlaneTag = %q, want v0.9.0-test", got)
	}

	resp, err := client.Get(shell.OriginURL() + "/orchicon.api.v1.ProjectService/ListProjects")
	if err != nil {
		t.Fatalf("GET via TLS shell: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.ProtoMajor != 2 {
		t.Fatalf("shell negotiated HTTP/%d.%d, want HTTP/2", resp.ProtoMajor, resp.ProtoMinor)
	}
	if got := string(body); got != "plane-proto=HTTP/2.0 path=/orchicon.api.v1.ProjectService/ListProjects" {
		t.Fatalf("proxied response = %q, want HTTP/2.0 end-to-end", got)
	}
}
