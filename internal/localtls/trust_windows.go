//go:build windows

package localtls

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/beardedparrott/orchicon/internal/procwin"
)

func winThumbprint(caPath string) (string, error) {
	cert, err := LoadCertificate(caPath)
	if err != nil {
		return "", err
	}
	sum := sha1.Sum(cert.Raw)
	return strings.ToLower(hex.EncodeToString(sum[:])), nil
}

func winCertTrusted(caPath string) bool {
	tp, err := winThumbprint(caPath)
	if err != nil {
		return false
	}
	out, err := procwin.Command("certutil.exe", "-user", "-verifystore", "Root", tp).CombinedOutput()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(out)), tp)
}

func installTrustPlatform(res TrustResult) TrustResult {
	entry := TrustStoreEntry{Name: "Windows CurrentUser Root Store", Location: `Cert:\CurrentUser\Root`}
	if winCertTrusted(res.CAPath) {
		entry.Trusted = true
		res.Trusted = true
		res.SystemTrusted = true
		res.Stores = append(res.Stores, entry)
		return res
	}
	// CurrentUser\Root requires no UAC elevation and is trusted by Chrome, Edge,
	// WebView2, and Go on Windows.
	out, err := procwin.Command("certutil.exe", "-user", "-addstore", "Root", res.CAPath).CombinedOutput()
	if err != nil {
		entry.Error = strings.TrimSpace(string(out))
		if entry.Error == "" {
			entry.Error = err.Error()
		}
		res.Hints = append(res.Hints,
			fmt.Sprintf("run in PowerShell: certutil -user -addstore Root %q", res.CAPath))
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
	entry := TrustStoreEntry{Name: "Windows CurrentUser Root Store", Location: `Cert:\CurrentUser\Root`}
	tp, err := winThumbprint(res.CAPath)
	if err != nil {
		entry.Error = err.Error()
		res.Stores = append(res.Stores, entry)
		return res
	}
	out, err := procwin.Command("certutil.exe", "-user", "-delstore", "Root", tp).CombinedOutput()
	if err != nil {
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
	trusted := winCertTrusted(res.CAPath)
	res.Stores = append(res.Stores, TrustStoreEntry{
		Name:     "Windows CurrentUser Root Store",
		Location: `Cert:\CurrentUser\Root`,
		Trusted:  trusted,
	})
	if trusted {
		res.Trusted = true
		res.SystemTrusted = true
	}
	return res
}
