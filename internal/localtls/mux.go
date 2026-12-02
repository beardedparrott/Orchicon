package localtls

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// tlsRecordHandshake is the first byte of every TLS ClientHello record.
	tlsRecordHandshake = 0x16
	// peekTimeout bounds how long a newly accepted TCP socket may stay idle
	// before sending its first byte so idle probes cannot stall goroutines.
	peekTimeout = 5 * time.Second
)

// MuxListener wraps a TCP net.Listener and serves both TLS (with HTTP/2 ALPN)
// and plain HTTP/h2c connections on the same port by peeking the first byte of
// each accepted connection.
//
// Why single-port multiplexing:
//   - Browsers connecting via https://localhost:<port> send 0x16 (TLS ClientHello)
//     and get TLS 1.2/1.3 + HTTP/2 (h2), eliminating the HTTP/1.1 6-socket cap.
//   - Runtime containers (Docker/Podman), legacy bookmarks, and local health
//     probes dialing http://<bridge|localhost>:<port> keep working on the exact
//     same port without requiring CA installation inside third-party images.
type MuxListener struct {
	inner  net.Listener
	tlsCfg *tls.Config

	conns  chan net.Conn
	errs   chan error
	done   chan struct{}
	once   sync.Once
}

// NewMuxListener creates a single-port TLS + plain HTTP listener over inner.
func NewMuxListener(inner net.Listener, tlsCfg *tls.Config) *MuxListener {
	cfg := tlsCfg.Clone()
	m := &MuxListener{
		inner:  inner,
		tlsCfg: cfg,
		conns:  make(chan net.Conn, 128),
		errs:   make(chan error, 1),
		done:   make(chan struct{}),
	}
	go m.acceptLoop()
	return m
}

func (m *MuxListener) acceptLoop() {
	for {
		c, err := m.inner.Accept()
		if err != nil {
			select {
			case m.errs <- err:
			case <-m.done:
			}
			return
		}
		go m.dispatch(c)
	}
}

func (m *MuxListener) dispatch(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(peekTimeout))
	var first [1]byte
	n, err := io.ReadFull(c, first[:])
	_ = c.SetReadDeadline(time.Time{})
	if err != nil || n == 0 {
		_ = c.Close()
		return
	}
	wrapped := &peekConn{Conn: c, first: first[0], unread: true}
	var out net.Conn = wrapped
	if first[0] == tlsRecordHandshake {
		out = tls.Server(wrapped, m.tlsCfg)
	}
	select {
	case m.conns <- out:
	case <-m.done:
		_ = out.Close()
	}
}

// Accept returns the next classified connection (either *tls.Conn or plain net.Conn).
func (m *MuxListener) Accept() (net.Conn, error) {
	select {
	case c := <-m.conns:
		return c, nil
	case err := <-m.errs:
		return nil, err
	case <-m.done:
		return nil, net.ErrClosed
	}
}

// Close closes the underlying listener and releases the accept loop.
func (m *MuxListener) Close() error {
	var err error
	m.once.Do(func() {
		close(m.done)
		err = m.inner.Close()
		// Drain any queued connections that were never handed to Accept.
		for {
			select {
			case c := <-m.conns:
				_ = c.Close()
			default:
				return
			}
		}
	})
	return err
}

// Addr returns the underlying listener's network address.
func (m *MuxListener) Addr() net.Addr { return m.inner.Addr() }

// peekConn replays a single already-read byte before delegating to Conn.Read.
type peekConn struct {
	net.Conn
	first  byte
	unread bool
}

func (p *peekConn) Read(b []byte) (int, error) {
	if p.unread && len(b) > 0 {
		b[0] = p.first
		p.unread = false
		return 1, nil
	}
	return p.Conn.Read(b)
}

// noRedirectPrefixes are operational, RPC, and OIDC paths that must never be
// HTML-redirected when reached over plain HTTP (e.g. container MCP calls,
// health checks, or curl probes).
var noRedirectPrefixes = []string{
	"/healthz",
	"/versionz",
	"/enginez",
	"/metrics",
	"/orchicon.api.v1",
	"/auth/",
	"/.well-known/",
	"/authorize",
	"/token",
	"/userinfo",
	"/jwks",
}

// RedirectBrowserToHTTPS redirects plain-HTTP browser document navigations
// (GET/HEAD with Accept: text/html on non-API paths) to the same host and URI
// over https:// using 307 Temporary Redirect so operators typing
// http://localhost:<port> automatically upgrade to HTTP/2 over TLS without
// breaking API calls, health probes, or container bridge traffic.
func RedirectBrowserToHTTPS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil &&
			(r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			r.Host != "" &&
			!strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") &&
			strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html") &&
			!isNoRedirectPath(r.URL.Path) {
			target := "https://" + r.Host + r.URL.RequestURI()
			http.Redirect(w, r, target, http.StatusTemporaryRedirect)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isNoRedirectPath(p string) bool {
	for _, prefix := range noRedirectPrefixes {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}
