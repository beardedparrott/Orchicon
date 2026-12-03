package auth

import (
	"slices"
	"testing"

	"github.com/beardedparrott/orchicon/internal/config"
)

func TestOPRedirectURIsIncludesHTTPSAndHTTPVariants(t *testing.T) {
	uris := opRedirectURIs(config.AuthConfig{
		RedirectURL: "http://localhost:5173/auth/callback",
		PlaneURL:    "http://localhost:8080",
	})
	want := []string{
		"http://localhost:5173/auth/callback",
		"https://localhost:5173/auth/callback",
		"http://localhost:8080/auth/callback",
		"http://127.0.0.1:8080/auth/callback",
		"https://localhost:8080/auth/callback",
		"https://127.0.0.1:8080/auth/callback",
	}
	for _, w := range want {
		if !slices.Contains(uris, w) {
			t.Errorf("opRedirectURIs missing %q (got %v)", w, uris)
		}
	}
}
