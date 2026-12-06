package orchicon

import (
	"context"
	"strings"
	"testing"
)

func runBash(t *testing.T, h *HostTools, command string) string {
	t.Helper()
	out, err := h.Execute(context.Background(), "bash", `{"command":`+jsonString(command)+`}`)
	if err != nil {
		t.Fatalf("bash: %v", err)
	}
	return strings.TrimSpace(out)
}

// THE REGRESSION THIS EXISTS FOR: a work item attached DEV_PLANE_KEY and the worker's bash never saw it,
// so every live check failed with no obvious cause. Prove the value reaches a REAL bash process.
func TestAttachedSecretReachesWorkerBash(t *testing.T) {
	h := NewHostTools(t.TempDir(), t.TempDir())
	if skipped := h.SetSecretEnv(map[string]string{"DEV_PLANE_KEY": "s3cret-value"}); len(skipped) != 0 {
		t.Fatalf("nothing should be refused: %v", skipped)
	}
	if got := runBash(t, h, `printf %s "$DEV_PLANE_KEY"`); got != "s3cret-value" {
		t.Fatalf("bash saw %q, want the attached secret", got)
	}
}

// A secret that was NOT attached must not appear: the attachment is the allow-list.
func TestUnattachedSecretIsAbsentFromWorkerBash(t *testing.T) {
	t.Setenv("DEV_PLANE_KEY", "")
	h := NewHostTools(t.TempDir(), t.TempDir())
	h.SetSecretEnv(map[string]string{"SOME_OTHER": "x"})
	if got := runBash(t, h, `printf %s "${DEV_PLANE_KEY:-unset}"`); got != "unset" {
		t.Fatalf("an unattached secret leaked into bash: %q", got)
	}
	// And a suite that was never given any (the Ask path builds one this way) has none either.
	ask := NewHostToolsUnrestricted(t.TempDir())
	if got := runBash(t, ask, `printf %s "${SOME_OTHER:-unset}"`); got != "unset" {
		t.Fatalf("the Ask suite received secrets it was never given: %q", got)
	}
}

// The plane-state scrub runs FIRST and the secrets are applied after it, so the scrub can never strip a
// credential the operator attached, while the scrub itself still holds.
func TestSecretsSurviveTheScrubAndTheScrubStillHolds(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/home/operator/.local/share")
	h := NewHostTools(t.TempDir(), t.TempDir())
	h.SetSecretEnv(map[string]string{"DEV_PLANE_KEY": "v"})
	joined := strings.Join(h.bashEnviron(), "\n")
	if !strings.Contains(joined, "DEV_PLANE_KEY=v") {
		t.Fatalf("the attached secret did not survive:\n%s", joined)
	}
	if strings.Contains(joined, "/home/operator/.local/share") {
		t.Fatalf("the plane-state scrub no longer holds:\n%s", joined)
	}
}

// A secret named like a critical variable is refused (and reported by NAME), never applied.
func TestSecretCannotOverrideCriticalEnvironment(t *testing.T) {
	h := NewHostTools(t.TempDir(), t.TempDir())
	skipped := h.SetSecretEnv(map[string]string{"PATH": "/evil", "GIT_DIR": "/evil", "OK_SECRET": "fine"})
	if strings.Join(skipped, ",") != "GIT_DIR,PATH" {
		t.Fatalf("skipped = %v, want [GIT_DIR PATH]", skipped)
	}
	joined := strings.Join(h.bashEnviron(), "\n")
	if strings.Contains(joined, "PATH=/evil") || strings.Contains(joined, "GIT_DIR=/evil") {
		t.Fatalf("a reserved secret was applied:\n%s", joined)
	}
	if !strings.Contains(joined, "OK_SECRET=fine") {
		t.Fatalf("the ordinary secret was lost:\n%s", joined)
	}
}
