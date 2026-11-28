package localtls

import (
	"fmt"
	"strings"
)

// TrustStoreEntry records the state or action taken on one OS/browser trust store.
type TrustStoreEntry struct {
	Name     string // e.g. "Windows CurrentUser Root", "macOS Login Keychain", "NSS (~/.pki/nssdb)"
	Location string // path or store identifier
	Trusted  bool   // whether the CA is currently trusted in this store
	Changed  bool   // whether install/uninstall modified this store
	Error    string // non-empty when the store check/update failed
}

// TrustResult summarises cross-platform trust store status for a local Root CA.
type TrustResult struct {
	CAPath        string
	Fingerprint   string
	Trusted       bool // true when at least one browser/OS trust store trusts the CA
	SystemTrusted bool // true when the OS/webview system trust store trusts the CA
	Stores        []TrustStoreEntry
	Hints         []string // optional actionable commands when a store requires manual/elevated setup
}

// AnyChanged reports whether InstallTrust or UninstallTrust modified at least
// one trust store entry.
func (r TrustResult) AnyChanged() bool {
	for _, st := range r.Stores {
		if st.Changed {
			return true
		}
	}
	return false
}

// Summary formats TrustResult into a concise multi-line human-readable block.
func (r TrustResult) Summary() string {
	var b strings.Builder
	if r.Trusted {
		fmt.Fprintf(&b, "Local CA trusted (%s)\n", r.CAPath)
	} else {
		fmt.Fprintf(&b, "Local CA NOT yet trusted in OS/browser stores (%s)\n", r.CAPath)
	}
	for _, st := range r.Stores {
		state := "not trusted"
		if st.Trusted {
			state = "trusted"
		}
		if st.Error != "" {
			fmt.Fprintf(&b, "  - %s: %s (%s)\n", st.Name, state, st.Error)
		} else {
			fmt.Fprintf(&b, "  - %s: %s\n", st.Name, state)
		}
	}
	for _, h := range r.Hints {
		fmt.Fprintf(&b, "  hint: %s\n", h)
	}
	return strings.TrimRight(b.String(), "\n")
}

// InstallTrust registers caPath in the current platform's user-accessible trust
// stores (no sudo/UAC required for browsers; system store installed directly
// when already elevated, with an exact copy-paste hint otherwise).
func InstallTrust(caPath string) TrustResult {
	res := baseTrustResult(caPath)
	if res.Fingerprint == "" {
		return res
	}
	return installTrustPlatform(res)
}

// UninstallTrust removes the Orchicon local Root CA from the current platform's
// trust stores.
func UninstallTrust(caPath string) TrustResult {
	res := baseTrustResult(caPath)
	return uninstallTrustPlatform(res)
}

// TrustStatus inspects whether caPath is currently trusted in the platform's
// OS and browser trust stores without modifying anything.
func TrustStatus(caPath string) TrustResult {
	res := baseTrustResult(caPath)
	if res.Fingerprint == "" {
		return res
	}
	return trustStatusPlatform(res)
}

func baseTrustResult(caPath string) TrustResult {
	if strings.TrimSpace(caPath) == "" {
		caPath = DefaultCAPath()
	}
	fp, err := CertFingerprintSHA256(caPath)
	res := TrustResult{CAPath: caPath, Fingerprint: fp}
	if err != nil {
		res.Hints = append(res.Hints, fmt.Sprintf("CA certificate not found at %s (run `orchicon tls install` to generate it)", caPath))
	}
	return res
}
