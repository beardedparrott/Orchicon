//go:build darwin

package localtls

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/beardedparrott/orchicon/internal/procwin"
)

func macLoginKeychain() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	db := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	if _, err := os.Stat(db); err == nil {
		return db
	}
	return filepath.Join(home, "Library", "Keychains", "login.keychain")
}

func macCertTrusted(caPath, keychain string) bool {
	cert, err := LoadCertificate(caPath)
	if err != nil {
		return false
	}
	sum := sha1.Sum(cert.Raw)
	want := strings.ToUpper(hex.EncodeToString(sum[:]))
	args := []string{"find-certificate", "-a", "-c", CACommonName, "-Z"}
	if keychain != "" {
		args = append(args, keychain)
	}
	out, err := procwin.Command("security", args...).CombinedOutput()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToUpper(string(out)), want)
}

func installTrustPlatform(res TrustResult) TrustResult {
	kc := macLoginKeychain()
	entry := TrustStoreEntry{Name: "macOS Login Keychain", Location: kc}
	if macCertTrusted(res.CAPath, kc) {
		entry.Trusted = true
		res.Trusted = true
		res.SystemTrusted = true
		res.Stores = append(res.Stores, entry)
		return res
	}
	args := []string{"add-trusted-cert", "-r", "trustRoot"}
	if kc != "" {
		args = append(args, "-k", kc)
	}
	args = append(args, res.CAPath)
	if out, err := procwin.Command("security", args...).CombinedOutput(); err != nil {
		entry.Error = strings.TrimSpace(string(out))
		if entry.Error == "" {
			entry.Error = err.Error()
		}
		res.Hints = append(res.Hints,
			fmt.Sprintf("trust manually in Keychain Access or run: security add-trusted-cert -r trustRoot -k %q %q", kc, res.CAPath))
	} else {
		entry.Trusted = true
		entry.Changed = true
		res.Trusted = true
		res.SystemTrusted = true
	}
	res.Stores = append(res.Stores, entry)
	return res
}

func uninstallTrustPlatform(res TrustResult) TrustResult {
	kc := macLoginKeychain()
	entry := TrustStoreEntry{Name: "macOS Login Keychain", Location: kc}
	if out, err := procwin.Command("security", "remove-trusted-cert", res.CAPath).CombinedOutput(); err != nil {
		entry.Error = strings.TrimSpace(string(out))
		if entry.Error == "" {
			entry.Error = err.Error()
		}
	} else {
		entry.Changed = true
	}
	res.Stores = append(res.Stores, entry)
	return res
}

func trustStatusPlatform(res TrustResult) TrustResult {
	kc := macLoginKeychain()
	trusted := macCertTrusted(res.CAPath, kc)
	res.Stores = append(res.Stores, TrustStoreEntry{
		Name:     "macOS Login Keychain",
		Location: kc,
		Trusted:  trusted,
	})
	if trusted {
		res.Trusted = true
		res.SystemTrusted = true
	}
	return res
}
