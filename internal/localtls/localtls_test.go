package localtls

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEnsureProvisionsAndReusesCerts(t *testing.T) {
	dir := t.TempDir()

	b1, err := Ensure(dir, nil)
	if err != nil {
		t.Fatalf("first Ensure: %v", err)
	}
	if !b1.CreatedCA || !b1.CreatedLeaf {
		t.Fatalf("expected both CA and leaf created on first Ensure, got CA=%v leaf=%v", b1.CreatedCA, b1.CreatedLeaf)
	}
	if got := b1.LeafCert.NotAfter.Sub(b1.LeafCert.NotBefore); got > 825*24*time.Hour {
		t.Fatalf("leaf lifetime %v exceeds Apple/Chrome 825-day maximum", got)
	}

	// Second Ensure with the same SANs must reuse both without regenerating.
	b2, err := Ensure(dir, nil)
	if err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	if b2.CreatedCA || b2.CreatedLeaf {
		t.Fatalf("expected reuse on second Ensure, got CreatedCA=%v CreatedLeaf=%v", b2.CreatedCA, b2.CreatedLeaf)
	}
	if b1.LeafCert.SerialNumber.Cmp(b2.LeafCert.SerialNumber) != 0 {
		t.Fatalf("leaf serial changed on idempotent Ensure")
	}

	// Adding an extra SAN regenerates the leaf while reusing the Root CA.
	b3, err := Ensure(dir, []string{"172.17.0.1:8080", "orch.local"})
	if err != nil {
		t.Fatalf("third Ensure with extra hosts: %v", err)
	}
	if b3.CreatedCA {
		t.Fatalf("Root CA should not be regenerated when extra SANs are added")
	}
	if !b3.CreatedLeaf {
		t.Fatalf("leaf should regenerate when new SANs are requested")
	}
	if b1.CACert.SerialNumber.Cmp(b3.CACert.SerialNumber) != 0 {
		t.Fatalf("CA serial changed unexpectedly")
	}
}

func TestMuxListenerServesHTTP2OverTLSAndPlainHTTPOnSamePort(t *testing.T) {
	dir := t.TempDir()
	bundle, err := Ensure(dir, nil)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	tlsCfg, err := ServerTLSConfig(bundle.CertPath, bundle.KeyPath)
	if err != nil {
		t.Fatalf("ServerTLSConfig: %v", err)
	}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	muxLn := NewMuxListener(rawLn, tlsCfg)
	defer muxLn.Close()

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)

	srv := &http.Server{
		Protocols: protocols,
		Handler: RedirectBrowserToHTTPS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "proto=%s tls=%v path=%s", r.Proto, r.TLS != nil, r.URL.Path)
		})),
	}
	go func() { _ = srv.Serve(muxLn) }()
	defer srv.Close()

	addr := rawLn.Addr().String()

	// 1. HTTPS client trusting the local CA must negotiate HTTP/2 (ProtoMajor == 2)
	//    and multiplex 12 concurrent requests cleanly over the same port.
	tlsClient := HTTPClient(bundle.CAPath, 5*time.Second)
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := range 12 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, err := tlsClient.Get(fmt.Sprintf("https://%s/req-%d", addr, idx))
			if err != nil {
				errs <- fmt.Errorf("https req %d: %w", idx, err)
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.ProtoMajor != 2 {
				errs <- fmt.Errorf("https req %d negotiated HTTP/%d.%d, want HTTP/2", idx, resp.ProtoMajor, resp.ProtoMinor)
				return
			}
			if !strings.Contains(string(body), "tls=true") {
				errs <- fmt.Errorf("https req %d body = %q, want tls=true", idx, string(body))
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// 2. Plain HTTP API/health request on the SAME port must succeed without redirect.
	plainClient := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := plainClient.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("plain /healthz: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plain /healthz status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "tls=false") {
		t.Fatalf("plain /healthz body = %q, want tls=false", string(body))
	}

	// 3. Plain HTTP browser navigation (Accept: text/html) on "/" redirects 307 to https://.
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/projects?tab=1", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp2, err := plainClient.Do(req)
	if err != nil {
		t.Fatalf("plain browser GET: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("plain browser GET status = %d, want 307", resp2.StatusCode)
	}
	wantLoc := "https://" + addr + "/projects?tab=1"
	if got := resp2.Header.Get("Location"); got != wantLoc {
		t.Fatalf("Location = %q, want %q", got, wantLoc)
	}
}

func TestRedirectBrowserToHTTPSRules(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := RedirectBrowserToHTTPS(inner)

	cases := []struct {
		name     string
		method   string
		path     string
		accept   string
		xfp      string
		wantCode int
	}{
		{"browser GET / redirects", http.MethodGet, "/", "text/html,*/*", "", http.StatusTemporaryRedirect},
		{"browser GET /ask-orchicon redirects", http.MethodGet, "/ask-orchicon", "text/html", "", http.StatusTemporaryRedirect},
		{"already behind HTTPS proxy passes", http.MethodGet, "/", "text/html", "https", http.StatusOK},
		{"curl JSON GET / passes", http.MethodGet, "/", "application/json", "", http.StatusOK},
		{"browser GET /healthz passes", http.MethodGet, "/healthz", "text/html", "", http.StatusOK},
		{"browser GET /auth/callback passes", http.MethodGet, "/auth/callback", "text/html", "", http.StatusOK},
		{"browser GET /authorize passes", http.MethodGet, "/authorize", "text/html", "", http.StatusOK},
		{"POST Connect RPC passes", http.MethodPost, "/orchicon.api.v1.ProjectService/ListProjects", "text/html", "", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://localhost:8080"+tc.path, nil)
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}
			if tc.xfp != "" {
				req.Header.Set("X-Forwarded-Proto", tc.xfp)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d", rr.Code, tc.wantCode)
			}
		})
	}
}
