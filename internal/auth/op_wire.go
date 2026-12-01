package auth

import (
	"context"
	"net/http"
	"strings"

	authop "github.com/beardedparrott/orchicon/internal/auth/op"
	"github.com/beardedparrott/orchicon/internal/config"
)

// buildEmbeddedOP constructs the in-process OpenID Provider (zitadel/oidc v3 pkg/op) and wires it +
// its login bridge into the auth handler.
func (h *Handler) buildEmbeddedOP() error {
	prov, err := authop.NewProvider(authop.Config{
		SigningKey:    h.cfg.SigningKey,
		ClientID:      h.cfg.ClientID,
		RedirectURIs:  opRedirectURIs(h.cfg),
		OPIssuer:      h.cfg.OPIssuer,
		TenantID:      h.deploymentTenantID,
		AllowInsecure: h.mode == config.ModeLocal,
		Pool:          h.pool,
		Log:           h.log,
	})
	if err != nil {
		return err
	}
	h.op = prov
	return nil
}

// opRedirectURIs computes the built-in client's registered redirect URIs.
func opRedirectURIs(cfg config.AuthConfig) []string {
	if cfg.OPRedirectURIs != "" {
		parts := strings.Split(cfg.OPRedirectURIs, ",")
		uris := make([]string, 0, len(parts))
		for _, p := range parts {
			if u := strings.TrimSpace(p); u != "" {
				uris = append(uris, u)
			}
		}
		return uris
	}
	uris := []string{cfg.RedirectURL}
	// THE PLANE'S OWN ORIGIN, ALWAYS.
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" {
			return
		}
		for _, have := range uris {
			if have == u {
				return
			}
		}
		uris = append(uris, u)
	}
	if cfg.RedirectURL != "" {
		// When local TLS is active, the Vite dev server (and direct callers) may
		// use https:// on the same localhost port; register the sibling scheme so
		// OIDC login succeeds over both http:// and https://.
		if strings.HasPrefix(cfg.RedirectURL, "http://localhost:") || strings.HasPrefix(cfg.RedirectURL, "http://127.0.0.1:") {
			add("https://" + strings.TrimPrefix(cfg.RedirectURL, "http://"))
		} else if strings.HasPrefix(cfg.RedirectURL, "https://localhost:") || strings.HasPrefix(cfg.RedirectURL, "https://127.0.0.1:") {
			add("http://" + strings.TrimPrefix(cfg.RedirectURL, "https://"))
		}
	}
	if cfg.PlaneURL != "" {
		addOrigin := func(origin string) {
			base := strings.TrimSuffix(origin, "/")
			add(base + "/auth/callback")
			// localhost and 127.0.0.1 are DIFFERENT origins to a browser, and an operator may reach the
			// plane by either. Register both spellings of the same port.
			if strings.Contains(base, "://localhost:") {
				add(strings.Replace(base, "://localhost:", "://127.0.0.1:", 1) + "/auth/callback")
			} else if strings.Contains(base, "://127.0.0.1:") {
				add(strings.Replace(base, "://127.0.0.1:", "://localhost:", 1) + "/auth/callback")
			}
		}
		addOrigin(cfg.PlaneURL)
		// Register the sibling scheme (https:// alongside http:// and vice versa)
		// so the plane's single-port TLS+HTTP/2 listener works seamlessly with
		// the embedded OP under both schemes.
		if strings.HasPrefix(cfg.PlaneURL, "http://") {
			addOrigin("https://" + strings.TrimPrefix(cfg.PlaneURL, "http://"))
		} else if strings.HasPrefix(cfg.PlaneURL, "https://") {
			addOrigin("http://" + strings.TrimPrefix(cfg.PlaneURL, "https://"))
		}
	}
	if cfg.OPIssuer != "" {
		add(strings.TrimSuffix(cfg.OPIssuer, "/") + "/auth/callback")
	}
	return uris
}

// registerEmbeddedOP mounts the six OP endpoints + the login bridge on the
// plane mux. Only called when the provider is built.
func (h *Handler) registerEmbeddedOP(mux *http.ServeMux) {
	if h.op == nil {
		return
	}
	h.op.Register(mux)
	authop.RegisterLoginBridge(mux, h.op, func(r *http.Request) (string, string, bool) {
		raw := readRefreshToken(r)
		if raw == "" {
			return "", "", false
		}
		claims, err := h.issuer.VerifyRefresh(raw)
		if err != nil {
			return "", "", false
		}
		// Re-resolve the identity so a deleted identity cannot log in.
		if _, _, err := h.resolver.ResolveIdentity(context.Background(), claims.TenantID, claims.Subject); err != nil {
			return "", "", false
		}
		return claims.TenantID, claims.Subject, true
	})
}

// CloseEmbeddedOP stops the OP's storage sweeper (shutdown hook).
func (h *Handler) CloseEmbeddedOP() {
	if h.op != nil {
		h.op.Close()
	}
}
