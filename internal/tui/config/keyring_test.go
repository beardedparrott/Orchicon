package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveStoresTokensInKeyringNotPlaintextFile(t *testing.T) {
	store := NewMemorySecretStore()
	SetSecretStoreForTest(t, store)
	t.Setenv(EnvKeyring, "")

	path := filepath.Join(t.TempDir(), DirName, FileName)
	cfg := &Config{
		Active: "prod",
		Profiles: map[string]*Profile{
			"prod": {
				Name:         "prod",
				URL:          "https://127.0.0.1:8091",
				AuthMethod:   AuthAPIKey,
				Token:        "oc_super_secret_prod_key",
				RefreshToken: "ref_super_secret_token",
			},
		},
	}
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	content := string(raw)
	if strings.Contains(content, "oc_super_secret_prod_key") {
		t.Fatalf("plaintext access/API token leaked into %s:\n%s", path, content)
	}
	if strings.Contains(content, "ref_super_secret_token") {
		t.Fatalf("plaintext refresh token leaked into %s:\n%s", path, content)
	}
	if !strings.Contains(content, `token_storage = "keyring"`) {
		t.Fatalf("expected token_storage = \"keyring\" in config file:\n%s", content)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	p := got.Profiles["prod"]
	if p == nil {
		t.Fatalf("missing prod profile after Load")
	}
	if p.Token != "oc_super_secret_prod_key" {
		t.Fatalf("Token = %q, want oc_super_secret_prod_key", p.Token)
	}
	if p.RefreshToken != "ref_super_secret_token" {
		t.Fatalf("RefreshToken = %q, want ref_super_secret_token", p.RefreshToken)
	}
	if p.TokenStorage != TokenStorageKeyring {
		t.Fatalf("TokenStorage = %q, want %q", p.TokenStorage, TokenStorageKeyring)
	}
}

func TestLegacyPlaintextFileMigratesToKeyringOnSave(t *testing.T) {
	store := NewMemorySecretStore()
	SetSecretStoreForTest(t, store)
	t.Setenv(EnvKeyring, "")

	path := filepath.Join(t.TempDir(), FileName)
	legacy := "active = \"prod\"\n\n[profiles.prod]\nurl = \"https://127.0.0.1:8091\"\nauth_method = \"apikey\"\ntoken = \"oc_legacy_plaintext\"\n"
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Load reads the legacy plaintext token seamlessly.
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load legacy: %v", err)
	}
	if loaded.Profiles["prod"].Token != "oc_legacy_plaintext" {
		t.Fatalf("legacy Token = %q, want oc_legacy_plaintext", loaded.Profiles["prod"].Token)
	}

	// Next Save migrates the token into the keyring and scrubs plaintext from disk.
	if err := Save(path, loaded); err != nil {
		t.Fatalf("Save migrated: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(raw), "oc_legacy_plaintext") {
		t.Fatalf("legacy plaintext token was not scrubbed after Save:\n%s", string(raw))
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load after migration: %v", err)
	}
	if reloaded.Profiles["prod"].Token != "oc_legacy_plaintext" {
		t.Fatalf("migrated Token = %q, want oc_legacy_plaintext", reloaded.Profiles["prod"].Token)
	}
}

func TestKeyringUnavailableFallsBackInAutoAndFailsInStrictMode(t *testing.T) {
	store := NewMemorySecretStore()
	store.SetErr = errors.New("dbus: no secret service available")
	SetSecretStoreForTest(t, store)

	path := filepath.Join(t.TempDir(), FileName)
	cfg := &Config{
		Active: "prod",
		Profiles: map[string]*Profile{
			"prod": {Name: "prod", URL: "https://127.0.0.1:8091", AuthMethod: AuthAPIKey, Token: "oc_fallback"},
		},
	}

	// Strict mode ("keyring") refuses to fall back to plaintext.
	t.Setenv(EnvKeyring, "keyring")
	if err := Save(path, cfg); err == nil {
		t.Fatal("expected Save error in strict ORCHICON_KEYRING=keyring mode when keyring is unavailable")
	}

	// Auto mode (default) falls back gracefully to the 0600 file.
	t.Setenv(EnvKeyring, "auto")
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save in auto fallback mode: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(raw), "oc_fallback") {
		t.Fatalf("expected fallback token in 0600 file when keyring is unavailable:\n%s", string(raw))
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load fallback: %v", err)
	}
	if got.Profiles["prod"].Token != "oc_fallback" {
		t.Fatalf("fallback Token = %q, want oc_fallback", got.Profiles["prod"].Token)
	}
}

func TestKeyringEnvFileModeBypassesKeyring(t *testing.T) {
	store := NewMemorySecretStore()
	SetSecretStoreForTest(t, store)
	t.Setenv(EnvKeyring, "file")

	path := filepath.Join(t.TempDir(), FileName)
	cfg := &Config{
		Active: "prod",
		Profiles: map[string]*Profile{
			"prod": {Name: "prod", URL: "https://127.0.0.1:8091", AuthMethod: AuthAPIKey, Token: "oc_inline"},
		},
	}
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save in file mode: %v", err)
	}
	if _, err := store.Get(keyringService, tokenAccount(path, "prod")); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("expected keyring untouched in file mode, got err=%v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(raw), "oc_inline") {
		t.Fatalf("expected inline token in file mode:\n%s", string(raw))
	}
}

func TestClearingRefreshTokenDeletesStaleKeyringEntry(t *testing.T) {
	store := NewMemorySecretStore()
	SetSecretStoreForTest(t, store)
	t.Setenv(EnvKeyring, "")

	path := filepath.Join(t.TempDir(), FileName)
	cfg := &Config{
		Active: "prod",
		Profiles: map[string]*Profile{
			"prod": {Name: "prod", URL: "https://127.0.0.1:8091", AuthMethod: AuthPassword, Token: "jwt1", RefreshToken: "ref1"},
		},
	}
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save password profile: %v", err)
	}

	// Switch to API key mode (no refresh token).
	cfg.Profiles["prod"].AuthMethod = AuthAPIKey
	cfg.Profiles["prod"].Token = "oc_key"
	cfg.Profiles["prod"].RefreshToken = ""
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save apikey profile: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Profiles["prod"].Token != "oc_key" {
		t.Fatalf("Token = %q, want oc_key", got.Profiles["prod"].Token)
	}
	if got.Profiles["prod"].RefreshToken != "" {
		t.Fatalf("stale RefreshToken survived switch to apikey: %q", got.Profiles["prod"].RefreshToken)
	}
}
