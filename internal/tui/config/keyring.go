package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zalando/go-keyring"
)

const (
	// EnvKeyring controls CLI credential storage:
	//   - "" or "auto" (default): store tokens in the OS keyring and fall back to the 0600 config file
	//     if no OS keyring daemon is available (e.g., headless Linux / SSH / containers).
	//   - "keyring": require OS keyring storage; fail Save instead of falling back to plaintext.
	//   - "file": bypass the OS keyring and store tokens in the 0600 config file.
	EnvKeyring = "ORCHICON_KEYRING"

	// TokenStorageKeyring is written to token_storage in ~/.orchicon/config when a profile's
	// credentials are stored in the OS keyring rather than inline in the TOML file.
	TokenStorageKeyring = "keyring"

	keyringService = "orchicon-cli"
)

// ErrSecretNotFound reports that no credential exists for the requested service/account.
var ErrSecretNotFound = errors.New("config: secret not found")

// SecretStore is the minimal credential-store interface backed by the OS keyring in production
// and an in-memory store in tests.
type SecretStore interface {
	Get(service, account string) (string, error)
	Set(service, account, value string) error
	Delete(service, account string) error
}

// osKeyringStore delegates to the host OS keyring (Secret Service on Linux, Keychain on macOS,
// Credential Manager on Windows).
type osKeyringStore struct{}

func (osKeyringStore) Get(service, account string) (string, error) {
	v, err := keyring.Get(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrSecretNotFound
	}
	return v, err
}

func (osKeyringStore) Set(service, account, value string) error {
	return keyring.Set(service, account, value)
}

func (osKeyringStore) Delete(service, account string) error {
	err := keyring.Delete(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// MemorySecretStore is a thread-safe in-memory SecretStore used by tests so `go test` never
// touches the operator's real host OS keyring.
type MemorySecretStore struct {
	mu   sync.Mutex
	data map[string]string
	// SetErr, when non-nil, forces Set to fail (simulates a headless host with no keyring daemon).
	SetErr error
	// GetErr, when non-nil, forces Get to fail.
	GetErr error
}

// NewMemorySecretStore returns an empty in-memory SecretStore.
func NewMemorySecretStore() *MemorySecretStore {
	return &MemorySecretStore{data: map[string]string{}}
}

func (m *MemorySecretStore) Get(service, account string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.GetErr != nil {
		return "", m.GetErr
	}
	v, ok := m.data[service+"\x00"+account]
	if !ok {
		return "", ErrSecretNotFound
	}
	return v, nil
}

func (m *MemorySecretStore) Set(service, account, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.SetErr != nil {
		return m.SetErr
	}
	if m.data == nil {
		m.data = map[string]string{}
	}
	m.data[service+"\x00"+account] = value
	return nil
}

func (m *MemorySecretStore) Delete(service, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, service+"\x00"+account)
	return nil
}

var (
	secretStoreMu       sync.RWMutex
	secretStoreOverride SecretStore
	testDefaultStore    = NewMemorySecretStore()
)

// SetSecretStoreForTest installs a custom SecretStore for the duration of a test and restores
// the previous store automatically on cleanup.
func SetSecretStoreForTest(t *testing.T, store SecretStore) {
	t.Helper()
	secretStoreMu.Lock()
	prev := secretStoreOverride
	secretStoreOverride = store
	secretStoreMu.Unlock()
	t.Cleanup(func() {
		secretStoreMu.Lock()
		secretStoreOverride = prev
		secretStoreMu.Unlock()
	})
}

func activeSecretStore() SecretStore {
	secretStoreMu.RLock()
	ov := secretStoreOverride
	secretStoreMu.RUnlock()
	if ov != nil {
		return ov
	}
	if testing.Testing() {
		return testDefaultStore
	}
	return osKeyringStore{}
}

func keyringMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvKeyring))) {
	case "file":
		return "file"
	case "keyring":
		return "keyring"
	default:
		return "auto"
	}
}

// secretAccountPrefix namespaces keyring accounts so the default ~/.orchicon/config uses clean,
// human-readable keys ("profile:<name>:token") while alternate config paths (ORCHICON_CONFIG_DIR
// or temp test dirs) never collide with the operator's real profiles.
func secretAccountPrefix(configPath, profileName string) string {
	clean := filepath.Clean(configPath)
	if def, err := DefaultPath(); err == nil && filepath.Clean(def) == clean {
		return "profile:" + profileName
	}
	sum := sha256.Sum256([]byte(clean))
	return "cfg:" + hex.EncodeToString(sum[:4]) + ":profile:" + profileName
}

func tokenAccount(configPath, profileName string) string {
	return secretAccountPrefix(configPath, profileName) + ":token"
}

func refreshTokenAccount(configPath, profileName string) string {
	return secretAccountPrefix(configPath, profileName) + ":refresh_token"
}

// storeProfileSecrets persists each profile's Token and RefreshToken into the OS keyring (when
// enabled and available) and returns the set of profile names whose credentials were stored in
// the keyring so renderWithKeyring omits plaintext secrets for them.
func storeProfileSecrets(path string, cfg *Config) (map[string]bool, error) {
	mode := keyringMode()
	if mode == "file" || cfg == nil || len(cfg.Profiles) == 0 {
		return nil, nil
	}
	store := activeSecretStore()
	inKeyring := make(map[string]bool, len(cfg.Profiles))
	for name, p := range cfg.Profiles {
		if p == nil {
			continue
		}
		tokAcc := tokenAccount(path, name)
		refAcc := refreshTokenAccount(path, name)
		if p.Token == "" && p.RefreshToken == "" {
			_ = store.Delete(keyringService, tokAcc)
			_ = store.Delete(keyringService, refAcc)
			continue
		}
		stored := true
		if p.Token != "" {
			if err := store.Set(keyringService, tokAcc, p.Token); err != nil {
				if mode == "keyring" {
					return nil, fmt.Errorf("store token for profile %q in OS keyring: %w", name, err)
				}
				stored = false
			}
		} else {
			_ = store.Delete(keyringService, tokAcc)
		}
		if stored {
			if p.RefreshToken != "" {
				if err := store.Set(keyringService, refAcc, p.RefreshToken); err != nil {
					if mode == "keyring" {
						return nil, fmt.Errorf("store refresh token for profile %q in OS keyring: %w", name, err)
					}
					stored = false
				}
			} else {
				_ = store.Delete(keyringService, refAcc)
			}
		}
		if stored {
			inKeyring[name] = true
			p.TokenStorage = TokenStorageKeyring
		} else {
			p.TokenStorage = ""
		}
	}
	return inKeyring, nil
}

// hydrateProfileSecrets populates empty Token / RefreshToken fields from the OS keyring on Load.
// Legacy plaintext tokens in ~/.orchicon/config still load transparently and migrate to the
// keyring on the next Save.
func hydrateProfileSecrets(path string, cfg *Config) {
	if cfg == nil || len(cfg.Profiles) == 0 || keyringMode() == "file" {
		return
	}
	store := activeSecretStore()
	for name, p := range cfg.Profiles {
		if p == nil {
			continue
		}
		if p.Token == "" {
			if v, err := store.Get(keyringService, tokenAccount(path, name)); err == nil && v != "" {
				p.Token = v
				p.TokenStorage = TokenStorageKeyring
			}
		}
		if p.RefreshToken == "" {
			if v, err := store.Get(keyringService, refreshTokenAccount(path, name)); err == nil && v != "" {
				p.RefreshToken = v
			}
		}
	}
}
