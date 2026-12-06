package claude

import (
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// A work item's attached secrets must reach the claude child's environment (local mode), and a child for
// an item that attached none must not see them.
func TestChildEnvCarriesAttachedSecrets(t *testing.T) {
	t.Setenv("DEV_PLANE_KEY", "")
	s := &session{manifest: scheduler.ExecutionManifest{
		ExecutionID: "e1",
		Secrets:     map[string]string{"DEV_PLANE_KEY": "s3cret", "PATH": "/evil"},
	}}
	env, cleanup := s.childEnv()
	defer cleanup()
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "DEV_PLANE_KEY=s3cret") {
		t.Fatalf("the attached secret did not reach the claude child env")
	}
	if strings.Contains(joined, "PATH=/evil") {
		t.Fatalf("a secret named PATH overrode the child's PATH")
	}

	bare := &session{manifest: scheduler.ExecutionManifest{ExecutionID: "e2"}}
	env2, cleanup2 := bare.childEnv()
	defer cleanup2()
	if strings.Contains(strings.Join(env2, "\n"), "DEV_PLANE_KEY=s3cret") {
		t.Fatalf("a child for an item with no secrets received another item's secret")
	}
}

func TestFollowUpManifestCarriesSecrets(t *testing.T) {
	b := &Bridge{}
	m := b.followUpManifest(scheduler.ContinueSessionOpts{ExecutionID: "e1", Secrets: map[string]string{"K": "v"}})
	if m.Secrets["K"] != "v" {
		t.Fatal("a claude follow-up lost the work item's attached secrets")
	}
}
