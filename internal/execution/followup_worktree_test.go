package execution

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestEnsureFollowUpWorktreeRestoresAReapedWorktree(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "develop")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	path := filepath.Join(repo, ".orchicon-worktrees", "run1")
	gitIn(t, repo, "worktree", "add", "-q", path, "-b", "run-branch")
	gitIn(t, repo, "worktree", "remove", "--force", path) // what the reaper does to a terminal run

	got, err := ensureFollowUpWorktree(context.Background(), repo, path, "run-branch")
	if err != nil || got != path {
		t.Fatalf("restore = (%q, %v), want (%q, nil)", got, err, path)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatalf("restored worktree is not a git worktree: %v", err)
	}
	// Idempotent: a live worktree is left alone.
	if got, err := ensureFollowUpWorktree(context.Background(), repo, path, "run-branch"); err != nil || got != path {
		t.Fatalf("second call = (%q, %v)", got, err)
	}
}

func TestEnsureFollowUpWorktreeRefusesWhenTheBranchIsGone(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "develop")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	_, err := ensureFollowUpWorktree(context.Background(), repo, filepath.Join(repo, "nope"), "no-such-branch")
	if err == nil || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("err = %v, want a clear branch-gone refusal (never a silent fall-back to the shared checkout)", err)
	}
}

func TestEnsureFollowUpWorktreeNoopWithoutARecordedPath(t *testing.T) {
	if got, err := ensureFollowUpWorktree(context.Background(), "/x", "", ""); got != "" || err != nil {
		t.Fatalf("= (%q, %v), want empty, nil", got, err)
	}
}
