package antigravity

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/scheduler"
)

func TestChildEnvCarriesAttachedSecrets(t *testing.T) {
	t.Setenv("DEV_PLANE_KEY", "")
	b := &Bridge{log: slog.New(slog.DiscardHandler)}
	env, cleanup := b.childEnv(scheduler.ExecutionManifest{
		ExecutionID: "e1",
		Secrets:     map[string]string{"DEV_PLANE_KEY": "s3cret", "HOME": "/evil"},
	})
	defer cleanup()
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "DEV_PLANE_KEY=s3cret") {
		t.Fatalf("the attached secret did not reach the antigravity child env")
	}
	if strings.Contains(joined, "HOME=/evil") {
		t.Fatalf("a secret named HOME overrode the child's HOME")
	}

	env2, cleanup2 := b.childEnv(scheduler.ExecutionManifest{ExecutionID: "e2"})
	defer cleanup2()
	if strings.Contains(strings.Join(env2, "\n"), "DEV_PLANE_KEY=s3cret") {
		t.Fatalf("a child for an item with no secrets received another item's secret")
	}
}

func TestFollowUpManifestCarriesSecrets(t *testing.T) {
	b := &Bridge{}
	m := b.followUpManifest(scheduler.ContinueSessionOpts{ExecutionID: "e1", Secrets: map[string]string{"K": "v"}})
	if m.Secrets["K"] != "v" {
		t.Fatal("an antigravity follow-up lost the work item's attached secrets")
	}
}
