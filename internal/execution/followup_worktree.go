package execution

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/procwin"
)

// ensureFollowUpWorktree makes sure a follow-up has the run's worktree to work in.
//
// WHY. The worktree reconciler reaps a TERMINAL run's worktree, but the run's branch (and any unpushed
// commits on it) survives. A follow-up to a finished execution — "now open the PR" — would otherwise resume
// in the operator's own checkout, where workers are forbidden to run git, so it can answer but not act.
// Re-attaching the surviving branch at the recorded path is exactly the platform's own convention
// (`git worktree add <path> <branch>`; no -b, the branch exists).
//
// It returns the path to use. An empty recorded path means the run never had a worktree and nothing is
// done. A missing branch (deleted, or the run was ephemeral) is an ERROR, not a silent fall-back to the
// shared checkout.
func ensureFollowUpWorktree(ctx context.Context, projectDir, path, branch string) (string, error) {
	if path == "" {
		return "", nil
	}
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		return path, nil
	}
	if projectDir == "" || branch == "" {
		return "", fmt.Errorf("the run's worktree %s is gone and cannot be restored (project dir %q, branch %q)", path, projectDir, branch)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	git := func(args ...string) (string, error) {
		out, err := procwin.CommandContext(ctx, "git", append([]string{"-C", projectDir}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	// Drop registrations whose directory no longer exists, or `worktree add` refuses the branch as "already
	// checked out" at the dead path.
	_, _ = git("worktree", "prune")
	if out, err := git("rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return "", fmt.Errorf("the run's worktree %s is gone and its branch %q no longer exists (%s)", path, branch, out)
	}
	if out, err := git("worktree", "add", path, branch); err != nil {
		return "", fmt.Errorf("could not restore the run's worktree %s on branch %q: %s", path, branch, out)
	}
	return path, nil
}
