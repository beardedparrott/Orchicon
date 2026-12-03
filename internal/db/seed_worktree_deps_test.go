package db

import (
	"strings"
	"testing"
)

func TestCannedWorkersCarryWorktreeDependencySymlinkGuidance(t *testing.T) {
	const want = "Gitignored local dependencies in worktrees"
	if !strings.Contains(gitHygieneBlock, want) {
		t.Fatalf("gitHygieneBlock missing %q", want)
	}
	if !strings.Contains(gitHygieneBlock, "symlink them from `<project_dir>` into your worktree") {
		t.Fatalf("gitHygieneBlock missing symlink guidance")
	}
	if !strings.Contains(gitHygieneBlock, "install locally inside your worktree rather than mutating `<project_dir>`") {
		t.Fatalf("gitHygieneBlock missing mutation guard for dependency changes")
	}
	if seedSafetyMarker != "orchicon.safety=v29" {
		t.Fatalf("seedSafetyMarker = %q, want orchicon.safety=v29", seedSafetyMarker)
	}
	// Verify every code-working canned worker that carries gitHygieneBlock gets the guidance.
	checked := 0
	for _, w := range CannedWorkers() {
		md := SeedAgentsMD(&w)
		if strings.Contains(md, "## Git hygiene — the commands") {
			checked++
			if !strings.Contains(md, want) {
				t.Errorf("canned worker %s (%s) missing worktree dependency symlink guidance", w.ID, w.Name)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no canned workers carried gitHygieneBlock")
	}
}
