// Package secretenv merges the tenant secrets a work item attached into a child process's environment.
//
// ONE implementation for every adapter that hosts a LOCAL-mode worker (native bash, claude, antigravity,
// opencode serve). Without a single seam each adapter would grow its own merge, and they would disagree
// about the two things that matter: which names a secret may NOT override, and what is logged.
package secretenv

import (
	"sort"
	"strings"
)

// reserved reports whether a secret of this name must NOT be allowed to override the child's own
// environment. A secret is named by the operator (^[A-Z][A-Z0-9_]+$), so PATH, HOME or GIT_DIR are all
// legal secret names — and a secret called PATH silently redirecting every command the worker runs, or a
// GIT_DIR pointing a worker's git at the operator's checkout (a documented past incident, see
// sandboxedBashEnviron), is exactly the surprise this guard prevents. Refusing is loud (the name is
// returned to the caller, which logs it); silently dropping would look like the secret never arrived.
func reserved(name string) bool {
	switch name {
	case "PATH", "HOME", "USER", "LOGNAME", "SHELL", "PWD", "TMPDIR",
		"LD_PRELOAD", "LD_LIBRARY_PATH", "XDG_DATA_HOME", "XDG_RUNTIME_DIR":
		return true
	}
	return strings.HasPrefix(name, "GIT_") ||
		strings.HasPrefix(name, "ORCHICON_") ||
		strings.HasPrefix(name, "LD_")
}

// Merge returns base with every non-reserved secret applied as NAME=value (an existing NAME in base is
// replaced, so a secret deliberately wins over an inherited variable of the same name). The result is
// deterministic: secrets are applied in sorted-name order. Names refused by the reserved list are
// returned, sorted, in skipped — NEVER their values.
//
// base is not modified.
func Merge(base []string, secrets map[string]string) (env []string, skipped []string) {
	if len(secrets) == 0 {
		return base, nil
	}
	names := make([]string, 0, len(secrets))
	for name := range secrets {
		names = append(names, name)
	}
	sort.Strings(names)

	apply := make(map[string]string, len(names))
	for _, name := range names {
		if name == "" || strings.ContainsAny(name, "=\x00") || strings.ContainsRune(secrets[name], 0) {
			skipped = append(skipped, name)
			continue
		}
		if reserved(name) {
			skipped = append(skipped, name)
			continue
		}
		apply[name] = secrets[name]
	}

	env = make([]string, 0, len(base)+len(apply))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if _, replaced := apply[key]; replaced {
			continue
		}
		env = append(env, kv)
	}
	for _, name := range names {
		if v, ok := apply[name]; ok {
			env = append(env, name+"="+v)
		}
	}
	return env, skipped
}

// Digest is a stable, non-reversible identity of a secret set, for use in a cache or pool KEY (never
// logged as a credential, never used to recover one). It hashes names AND values, so a rotated value
// changes the digest — the same reason the opencode serve pool already keys on resolved MCP credentials.
// An empty set has the empty digest, so "no secrets" keys exactly like it did before secrets existed.
func Digest(secrets map[string]string) string {
	if len(secrets) == 0 {
		return ""
	}
	names := make([]string, 0, len(secrets))
	for name := range secrets {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		b.WriteString(name)
		b.WriteByte(0)
		b.WriteString(secrets[name])
		b.WriteByte(0)
	}
	return sha256Hex(b.String())
}
