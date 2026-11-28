package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/localtls"
)

// runTLS implements `orchicon tls [install|uninstall|status|path]`: manages
// Orchicon's per-user local Root CA, localhost leaf certificate, and OS/browser
// trust store registration so browsers negotiate HTTP/2 (ALPN "h2") over TLS
// locally on Linux, macOS, and Windows.
func runTLS(args []string, out io.Writer) error {
	if len(args) == 0 {
		return tlsStatus(out)
	}
	switch args[0] {
	case "install", "trust":
		return tlsInstall(args[1:], out)
	case "uninstall", "untrust", "remove":
		return tlsUninstall(out)
	case "status":
		return tlsStatus(out)
	case "path":
		fmt.Fprintln(out, localtls.DefaultDir())
		return nil
	case "--help", "-h", "help":
		printTLSHelp(out)
		return nil
	default:
		printTLSHelp(out)
		return fmt.Errorf("unknown tls action %q (expected install, uninstall, status, or path)", args[0])
	}
}

func printTLSHelp(out io.Writer) {
	fmt.Fprintln(out, "Usage: orchicon tls <install|uninstall|status|path>")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "  install [--hosts h1,h2]  Generate/renew local CA + localhost cert and register CA in OS/browser trust stores")
	fmt.Fprintln(out, "  uninstall                Remove the Orchicon local CA from OS/browser trust stores")
	fmt.Fprintln(out, "  status                   Show certificate paths, expiry, SANs, and trust store status")
	fmt.Fprintln(out, "  path                     Print the TLS certificate directory")
}

func parseTLSHostsFlag(args []string) []string {
	var hosts []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		var val string
		if strings.HasPrefix(a, "--hosts=") {
			val = strings.TrimPrefix(a, "--hosts=")
		} else if a == "--hosts" && i+1 < len(args) {
			i++
			val = args[i]
		}
		for _, part := range strings.Split(val, ",") {
			if p := strings.TrimSpace(part); p != "" {
				hosts = append(hosts, p)
			}
		}
	}
	if raw := strings.TrimSpace(os.Getenv("ORCHICON_TLS_EXTRA_HOSTS")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				hosts = append(hosts, p)
			}
		}
	}
	return hosts
}

func tlsInstall(args []string, out io.Writer) error {
	dir := localtls.DefaultDir()
	bundle, err := localtls.Ensure(dir, parseTLSHostsFlag(args))
	if err != nil {
		return err
	}
	if bundle.CreatedCA {
		fmt.Fprintf(out, "Generated local Root CA: %s\n", bundle.CAPath)
	} else {
		fmt.Fprintf(out, "Using existing local Root CA: %s\n", bundle.CAPath)
	}
	if bundle.CreatedLeaf {
		fmt.Fprintf(out, "Generated localhost cert: %s (expires %s)\n", bundle.CertPath, bundle.LeafCert.NotAfter.Format(time.DateOnly))
	} else {
		fmt.Fprintf(out, "Using existing localhost cert: %s (expires %s)\n", bundle.CertPath, bundle.LeafCert.NotAfter.Format(time.DateOnly))
	}
	res := localtls.InstallTrust(bundle.CAPath)
	fmt.Fprintln(out, res.Summary())
	return nil
}

func tlsUninstall(out io.Writer) error {
	res := localtls.UninstallTrust(localtls.DefaultCAPath())
	fmt.Fprintln(out, res.Summary())
	return nil
}

func tlsStatus(out io.Writer) error {
	dir := localtls.DefaultDir()
	caPath := localtls.DefaultCAPath()
	certPath := localtls.DefaultCertPath()
	fmt.Fprintf(out, "TLS directory: %s\n", dir)
	if ca, err := localtls.LoadCertificate(caPath); err == nil {
		fmt.Fprintf(out, "Root CA:       %s (expires %s)\n", caPath, ca.NotAfter.Format(time.DateOnly))
	} else {
		fmt.Fprintf(out, "Root CA:       missing (%s)\n", caPath)
	}
	if leaf, err := localtls.LoadCertificate(certPath); err == nil {
		var ips []string
		for _, ip := range leaf.IPAddresses {
			ips = append(ips, ip.String())
		}
		fmt.Fprintf(out, "Leaf cert:     %s (expires %s)\n", certPath, leaf.NotAfter.Format(time.DateOnly))
		fmt.Fprintf(out, "SAN DNS:       %s\n", strings.Join(leaf.DNSNames, ", "))
		fmt.Fprintf(out, "SAN IPs:       %s\n", strings.Join(ips, ", "))
	} else {
		fmt.Fprintf(out, "Leaf cert:     missing (%s)\n", certPath)
	}
	res := localtls.TrustStatus(caPath)
	fmt.Fprintln(out, res.Summary())
	return nil
}

// printInstallTLSSummary renders the final local-TLS / HTTP/2 trust status at
// the end of `orchicon install` so operators immediately see whether browsers
// and system tools (e.g. Linux WebKitGTK / curl) trust the local CA and, if
// not, the exact command to finish trust setup.
func printInstallTLSSummary(out io.Writer, controlPort string, tr localtls.TrustResult, disabled bool, setupErr error) {
	fmt.Fprintln(out)
	switch {
	case disabled:
		fmt.Fprintln(out, "  Local TLS (HTTP/2): disabled (ORCHICON_TLS_MODE=off — serving plain HTTP)")
	case setupErr != nil:
		fmt.Fprintf(out, "  Local TLS (HTTP/2): skipped (%v) — serving plain HTTP\n", setupErr)
	case tr.Trusted && tr.SystemTrusted:
		fmt.Fprintf(out, "  Local TLS (HTTP/2): trusted in OS and browser stores (https://localhost:%s)\n", controlPort)
	case tr.Trusted && !tr.SystemTrusted:
		fmt.Fprintf(out, "  Local TLS (HTTP/2): trusted in browsers (Chrome/Edge/Firefox) at https://localhost:%s\n", controlPort)
		fmt.Fprintln(out, "    System CA store was not modified (install runs non-root).")
		fmt.Fprintln(out, "    For orchicon-desktop (Linux WebKitGTK) and curl to also trust HTTPS locally, run once:")
		for _, h := range tr.Hints {
			fmt.Fprintf(out, "      %s\n", h)
		}
	default:
		fmt.Fprintf(out, "  Local TLS (HTTP/2): NOT yet trusted in OS/browser stores — browsers will show a certificate warning on https://localhost:%s\n", controlPort)
		for _, h := range tr.Hints {
			fmt.Fprintf(out, "    -> %s\n", h)
		}
		fmt.Fprintln(out, "    Run `orchicon tls status` to inspect trust stores or `orchicon tls install` after installing prerequisites.")
	}
}
