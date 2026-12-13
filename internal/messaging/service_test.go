package messaging

import (
	"testing"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/secrets"
)

// TestSecretNameValidForAllKinds pins the secret-name derivation: every kind/key pair must produce
// a name that passes secrets.ValidateName (AC4's credential storage depends on it).
func TestSecretNameValidForAllKinds(t *testing.T) {
	kinds := []string{channels.KindSlack, channels.KindDiscord, channels.KindTelegram}
	for _, kind := range kinds {
		for _, key := range allowedCredentialKeys[kind] {
			name := secretName(kind, "conn_01J5TESTCONNID1234567", key)
			if err := secrets.ValidateName(name); err != nil {
				t.Errorf("secretName(%s, %s) = %q: %v", kind, key, name, err)
			}
		}
	}
	// A short connection id must still produce a valid name.
	if name := secretName("slack", "abc", "bot_token"); name == "" {
		t.Error("empty secret name")
	} else if err := secrets.ValidateName(name); err != nil {
		t.Errorf("short-id name %q: %v", name, err)
	}
}

// TestAllowedCredentialKeys pins the per-kind allow lists.
func TestAllowedCredentialKeys(t *testing.T) {
	if !credentialKeyAllowed("slack", "bot_token") || !credentialKeyAllowed("slack", "app_token") ||
		!credentialKeyAllowed("slack", "test_user_token") {
		t.Error("slack must accept bot_token, app_token, test_user_token")
	}
	if credentialKeyAllowed("slack", "webhook_url") {
		t.Error("slack must not accept unknown keys")
	}
	if !credentialKeyAllowed("discord", "bot_token") || credentialKeyAllowed("discord", "app_token") {
		t.Error("discord must accept only bot_token")
	}
	if !credentialKeyAllowed("telegram", "bot_token") {
		t.Error("telegram must accept bot_token")
	}
}
