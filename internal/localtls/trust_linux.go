//go:build linux

package localtls

import (
	"bytes"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/beardedparrott/orchicon/internal/procwin"
)

type linuxSystemStore struct {
	name       string
	destPath   string
	updateCmd  []string
	detectPath string
}

func detectLinuxSystemStore() *linuxSystemStore {
	candidates := []linuxSystemStore{
		{
			name:       "System CA store (Debian/Ubuntu)",
			destPath:   "/usr/local/share/ca-certificates/orchicon-local-ca.crt",
			updateCmd:  []string{"update-ca-certificates"},
			detectPath: "/usr/local/share/ca-certificates",
		},
		{
			name:       "System CA store (Fedora/RHEL)",
			destPath:   "/etc/pki/ca-trust/source/anchors/orchicon-local-ca.crt",
			updateCmd:  []string{"update-ca-trust", "extract"},
			detectPath: "/etc/pki/ca-trust/source/anchors",
		},
		{
			name:       "System CA store (Arch)",
			destPath:   "/etc/ca-certificates/trust-source/anchors/orchicon-local-ca.crt",
			updateCmd:  []string{"trust", "extract-compat"},
			detectPath: "/etc/ca-certificates/trust-source/anchors",
		},
		{
			name:       "System CA store (openSUSE)",
			destPath:   "/etc/pki/trust/anchors/orchicon-local-ca.crt",
			updateCmd:  []string{"update-ca-certificates"},
			detectPath: "/etc/pki/trust/anchors",
		},
	}
	for _, c := range candidates {
		if st, err := os.Stat(c.detectPath); err == nil && st.IsDir() {
			cp := c
			return &cp
		}
	}
	return nil
}

// discoverNSSDBs returns Chromium/Chrome/Edge (~/.pki/nssdb) and Firefox
// profile directories containing NSS SQLite cert stores (cert9.db).
func discoverNSSDBs(createChromium bool) []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	seen := map[string]struct{}{}
	var dbs []string
	add := func(dir string) {
		if _, ok := seen[dir]; ok {
			return
		}
		seen[dir] = struct{}{}
		dbs = append(dbs, dir)
	}

	chromiumDB := filepath.Join(home, ".pki", "nssdb")
	if _, err := os.Stat(filepath.Join(chromiumDB, "cert9.db")); err == nil {
		add(chromiumDB)
	} else if createChromium {
		if _, err := exec.LookPath("certutil"); err == nil {
			if err := os.MkdirAll(chromiumDB, 0o700); err == nil {
				cmd := procwin.Command("certutil", "-d", "sql:"+chromiumDB, "-N", "--empty-password")
				if err := cmd.Run(); err == nil {
					add(chromiumDB)
				}
			}
		}
	}

	// Standard, Snap, and Flatpak Firefox profiles.
	globs := []string{
		filepath.Join(home, ".mozilla", "firefox", "*", "cert9.db"),
		filepath.Join(home, "snap", "firefox", "common", ".mozilla", "firefox", "*", "cert9.db"),
		filepath.Join(home, ".var", "app", "org.mozilla.firefox", ".mozilla", "firefox", "*", "cert9.db"),
	}
	for _, g := range globs {
		matches, _ := filepath.Glob(g)
		for _, m := range matches {
			add(filepath.Dir(m))
		}
	}
	return dbs
}

func nssHasCA(dbDir string) bool {
	cmd := procwin.Command("certutil", "-d", "sql:"+dbDir, "-L", "-n", CACommonName)
	return cmd.Run() == nil
}

// nssMatchesCA reports whether dbDir already contains the exact Root CA cert
// at caPath (comparing decoded DER bytes so unchanged rebuilds do zero writes
// while a rotated CA still triggers replacement).
func nssMatchesCA(certutilBin, dbDir, caPath string) bool {
	wantCert, err := LoadCertificate(caPath)
	if err != nil {
		return false
	}
	out, err := procwin.Command(certutilBin, "-d", "sql:"+dbDir, "-L", "-n", CACommonName, "-a").Output()
	if err != nil {
		return false
	}
	block, _ := pem.Decode(out)
	if block == nil || block.Type != "CERTIFICATE" {
		return false
	}
	return bytes.Equal(block.Bytes, wantCert.Raw)
}

func systemStoreMatches(destPath, caPath string) bool {
	a, err1 := os.ReadFile(destPath)
	b, err2 := os.ReadFile(caPath)
	return err1 == nil && err2 == nil && bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
}

func installTrustPlatform(res TrustResult) TrustResult {
	certutilBin, hasCertutil := exec.LookPath("certutil")
	if hasCertutil == nil && certutilBin != "" {
		for _, dbDir := range discoverNSSDBs(true) {
			entry := TrustStoreEntry{Name: "NSS browser DB (" + dbDir + ")", Location: dbDir}
			if nssMatchesCA(certutilBin, dbDir, res.CAPath) {
				entry.Trusted = true
				res.Trusted = true
				res.Stores = append(res.Stores, entry)
				continue
			}
			// Replace any prior entry with the same nickname cleanly.
			_ = procwin.Command(certutilBin, "-d", "sql:"+dbDir, "-D", "-n", CACommonName).Run()
			cmd := procwin.Command(certutilBin, "-d", "sql:"+dbDir, "-A", "-t", "C,,", "-n", CACommonName, "-i", res.CAPath)
			if out, err := cmd.CombinedOutput(); err != nil {
				entry.Error = strings.TrimSpace(string(out))
				if entry.Error == "" {
					entry.Error = err.Error()
				}
			} else {
				entry.Trusted = true
				entry.Changed = true
				res.Trusted = true
			}
			res.Stores = append(res.Stores, entry)
		}
	} else {
		res.Hints = append(res.Hints,
			"install `libnss3-tools` (Debian/Ubuntu) or `nss-tools` (Fedora) and re-run `orchicon tls install` so Chrome/Edge/Firefox trust the local CA without sudo")
	}

	if sys := detectLinuxSystemStore(); sys != nil {
		entry := TrustStoreEntry{Name: sys.name, Location: sys.destPath}
		if systemStoreMatches(sys.destPath, res.CAPath) {
			entry.Trusted = true
			res.SystemTrusted = true
			res.Trusted = true
		} else if os.Geteuid() == 0 {
			if data, err := os.ReadFile(res.CAPath); err != nil {
				entry.Error = err.Error()
			} else if err := os.WriteFile(sys.destPath, data, 0o644); err != nil {
				entry.Error = err.Error()
			} else if out, err := procwin.Command(sys.updateCmd[0], sys.updateCmd[1:]...).CombinedOutput(); err != nil {
				entry.Error = strings.TrimSpace(string(out))
				if entry.Error == "" {
					entry.Error = err.Error()
				}
			} else {
				entry.Trusted = true
				entry.Changed = true
				res.SystemTrusted = true
				res.Trusted = true
			}
		} else {
			res.Hints = append(res.Hints,
				fmt.Sprintf("for system tools (curl/WebKitGTK), run: sudo cp %q %q && sudo %s",
					res.CAPath, sys.destPath, strings.Join(sys.updateCmd, " ")))
		}
		res.Stores = append(res.Stores, entry)
	}
	return res
}

func uninstallTrustPlatform(res TrustResult) TrustResult {
	if certutilBin, err := exec.LookPath("certutil"); err == nil && certutilBin != "" {
		for _, dbDir := range discoverNSSDBs(false) {
			entry := TrustStoreEntry{Name: "NSS browser DB (" + dbDir + ")", Location: dbDir}
			if nssHasCA(dbDir) {
				if out, err := procwin.Command(certutilBin, "-d", "sql:"+dbDir, "-D", "-n", CACommonName).CombinedOutput(); err != nil {
					entry.Error = strings.TrimSpace(string(out))
					entry.Trusted = true
				} else {
					entry.Changed = true
				}
			}
			res.Stores = append(res.Stores, entry)
		}
	}
	if sys := detectLinuxSystemStore(); sys != nil {
		entry := TrustStoreEntry{Name: sys.name, Location: sys.destPath}
		if _, err := os.Stat(sys.destPath); err == nil {
			if os.Geteuid() == 0 {
				if err := os.Remove(sys.destPath); err != nil {
					entry.Error = err.Error()
					entry.Trusted = true
				} else {
					_ = procwin.Command(sys.updateCmd[0], sys.updateCmd[1:]...).Run()
					entry.Changed = true
				}
			} else {
				entry.Trusted = true
				res.Hints = append(res.Hints,
					fmt.Sprintf("to remove from system store, run: sudo rm -f %q && sudo %s",
						sys.destPath, strings.Join(sys.updateCmd, " ")))
			}
		}
		res.Stores = append(res.Stores, entry)
	}
	return res
}

func trustStatusPlatform(res TrustResult) TrustResult {
	if certutilBin, err := exec.LookPath("certutil"); err == nil && certutilBin != "" {
		for _, dbDir := range discoverNSSDBs(false) {
			trusted := nssMatchesCA(certutilBin, dbDir, res.CAPath)
			res.Stores = append(res.Stores, TrustStoreEntry{
				Name:     "NSS browser DB (" + dbDir + ")",
				Location: dbDir,
				Trusted:  trusted,
			})
			if trusted {
				res.Trusted = true
			}
		}
	} else {
		res.Hints = append(res.Hints,
			"install `libnss3-tools` (Debian/Ubuntu) or `nss-tools` (Fedora) and re-run `orchicon tls install` so Chrome/Edge/Firefox trust the local CA without sudo")
	}
	if sys := detectLinuxSystemStore(); sys != nil {
		trusted := systemStoreMatches(sys.destPath, res.CAPath)
		res.Stores = append(res.Stores, TrustStoreEntry{
			Name:     sys.name,
			Location: sys.destPath,
			Trusted:  trusted,
		})
		if trusted {
			res.SystemTrusted = true
			res.Trusted = true
		} else {
			res.Hints = append(res.Hints,
				fmt.Sprintf("for system tools (curl/WebKitGTK), run: sudo cp %q %q && sudo %s",
					res.CAPath, sys.destPath, strings.Join(sys.updateCmd, " ")))
		}
	}
	return res
}
