package main

// operational_endpoints_passthrough_test.go — EVERY exact-path API handler must be in the SPA
// passthrough list, or the browser silently receives index.html instead of JSON.

import (
	"regexp"
	"strings"
	"testing"
)

// exactPathMounts pulls every literal exact-path handler out of internal/api/api.go.
func exactPathMounts(t *testing.T, src string) []string {
	t.Helper()
	// mux.HandleFunc("/healthz", …)  and  mux.Handle("/enginez", …)
	re := regexp.MustCompile(`mux\.Handle(?:Func)?\("(/[a-zA-Z0-9_./-]+)"`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		p := m[1]
		if strings.Contains(p, "orchicon.api.v1") {
			continue // a service prefix, matched by prefix in the passthrough
		}
		out = append(out, p)
	}
	return out
}

func TestEveryExactPathAPIRouteIsPassthroughFromTheSPA(t *testing.T) {
	apiSrc := readFile(t, "../../internal/api/api.go")
	serveSrc := readFile(t, "serve_state.go")

	// The passthrough set, as written in withFrontend.
	i := strings.Index(serveSrc, "func withFrontend(")
	if i < 0 {
		t.Fatal("withFrontend is gone")
	}
	body := serveSrc[i:]
	if j := strings.Index(body, "\nfunc "); j > 0 {
		body = body[:j]
	}

	mounts := exactPathMounts(t, apiSrc)
	if len(mounts) == 0 {
		t.Fatal("found no exact-path handlers in internal/api/api.go — the extraction pattern is " +
			"stale, so this test would pass while proving nothing")
	}
	prefixes := passthroughPrefixes(serveSrc)
	if len(prefixes) == 0 {
		t.Fatal("found no passthrough prefixes in withFrontend — the extraction pattern is stale")
	}
	for _, p := range mounts {
		if passthroughCoversPath(body, prefixes, p) {
			continue
		}
		t.Errorf("internal/api mounts %q but withFrontend's passthrough list does not cover it.\n"+
			"  The SPA fallback at the bottom of withFrontend answers anything not listed here, so\n"+
			"  the browser receives index.html with status 200 for %s — the fetch succeeds, the JSON\n"+
			"  parse fails, and the UI reports the plane as not answering. That is the reported\n"+
			"  'Container availability unknown — the plane did not answer /enginez'.", p, p)
	}
}

// passthroughPrefixes pulls the HasPrefix(...) tests out of withFrontend.
//
// WHY PREFIXES COUNT: the invariant this file protects is "a request to this path must NOT
// reach the SPA fallback". A mount under an already-passthrough prefix satisfies that
// invariant exactly as well as a literal entry does — `/api/v1/files/absolute` is answered by
// the API because `/api/v1/` is passed through. Demanding a redundant literal entry flagged a
// route that was in fact correctly covered, so the check now evaluates the rule that matters
// rather than the spelling of it.
func passthroughPrefixes(serveSrc string) []string {
	re := regexp.MustCompile(`strings\.HasPrefix\(path, "([^"]+)"\)`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(serveSrc, -1) {
		out = append(out, m[1])
	}
	return out
}

// passthroughCoversPath — is this path passed through, by a literal entry or a prefix?
func passthroughCoversPath(body string, prefixes []string, p string) bool {
	if strings.Contains(body, `"`+p+`"`) {
		return true
	}
	for _, pre := range prefixes {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

// TestEnginezReturnsJSONNotTheSPA pins the reported endpoint by name, because it is the one that was
// actually broken and a regression should say so in the message an operator would search for.
func TestEnginezReturnsJSONNotTheSPA(t *testing.T) {
	serveSrc := readFile(t, "serve_state.go")
	if !strings.Contains(serveSrc, `path == "/enginez"`) {
		t.Error(`withFrontend no longer passes /enginez through to the API. The project page's runtime ` +
			`section will go back to reporting "Container availability unknown" while the endpoint ` +
			`answers 200 with HTML.`)
	}
	// And the handler itself still exists and still writes JSON.
	apiSrc := readFile(t, "../../internal/api/engine_status.go")
	if !strings.Contains(apiSrc, "application/json") {
		t.Error("the /enginez handler no longer sets an application/json content type")
	}
}
