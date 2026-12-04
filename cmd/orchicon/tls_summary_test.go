package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/localtls"
)

func TestPrintInstallTLSSummaryStates(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		var buf bytes.Buffer
		printInstallTLSSummary(&buf, "8080", localtls.TrustResult{}, true, nil)
		if !strings.Contains(buf.String(), "ORCHICON_TLS_MODE=off") {
			t.Fatalf("unexpected output:\n%s", buf.String())
		}
	})

	t.Run("setup error", func(t *testing.T) {
		var buf bytes.Buffer
		printInstallTLSSummary(&buf, "8080", localtls.TrustResult{}, false, errors.New("read-only fs"))
		if !strings.Contains(buf.String(), "read-only fs") {
			t.Fatalf("unexpected output:\n%s", buf.String())
		}
	})

	t.Run("fully trusted", func(t *testing.T) {
		var buf bytes.Buffer
		printInstallTLSSummary(&buf, "8080", localtls.TrustResult{Trusted: true, SystemTrusted: true}, false, nil)
		if !strings.Contains(buf.String(), "trusted in OS and browser stores") {
			t.Fatalf("unexpected output:\n%s", buf.String())
		}
	})

	t.Run("linux browsers trusted but system CA store not updated", func(t *testing.T) {
		var buf bytes.Buffer
		tr := localtls.TrustResult{
			Trusted:       true,
			SystemTrusted: false,
			Hints:         []string{`for system tools (curl/WebKitGTK), run: sudo cp "/home/user/.orchicon/tls/rootCA.pem" "/etc/ca-certificates/trust-source/anchors/orchicon-local-ca.crt" && sudo trust extract-compat`},
		}
		printInstallTLSSummary(&buf, "8080", tr, false, nil)
		got := buf.String()
		for _, want := range []string{
			"trusted in browsers",
			"System CA store was not modified",
			"orchicon-desktop (Linux WebKitGTK)",
			"sudo cp",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in output:\n%s", want, got)
			}
		}
	})

	t.Run("untrusted prints warning and hints", func(t *testing.T) {
		var buf bytes.Buffer
		tr := localtls.TrustResult{
			Trusted: false,
			Hints:   []string{"install `libnss3-tools`"},
		}
		printInstallTLSSummary(&buf, "8080", tr, false, nil)
		got := buf.String()
		for _, want := range []string{
			"NOT yet trusted",
			"certificate warning",
			"libnss3-tools",
			"orchicon tls status",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in output:\n%s", want, got)
			}
		}
	})
}
