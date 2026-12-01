//go:build !windows

package orchicon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestExecBashTimeoutKillsProcessGroupAndReturnsPromptly pins the regression observed on execution
// 01M8MTCGAXJKVY67H35Q38ATNQ: a bash pipeline whose child spawns a background process holding
// stdout/stderr open used to wedge cmd.Output() forever even after the bash deadline expired,
// because Go's default CommandContext only kills the direct bash PID and waits indefinitely for
// pipe EOF.
func TestExecBashTimeoutKillsProcessGroupAndReturnsPromptly(t *testing.T) {
	origDelay := bashWaitDelay
	bashWaitDelay = 300 * time.Millisecond
	t.Cleanup(func() { bashWaitDelay = origDelay })

	dir := t.TempDir()
	ht := NewHostTools(dir, dir)

	pidFile := filepath.Join(dir, "bg.pid")
	args, _ := json.Marshal(map[string]any{
		// Background a long sleep holding stdout/stderr open, piped into tail — mirrors
		// `tools/unity-live.sh open 2>&1 | tail -30` where a child holds the pipe open.
		"command":         `(sleep 60 & echo $! > "` + pidFile + `"; wait) 2>&1 | tail -30`,
		"timeout_seconds": 1,
	})

	start := time.Now()
	_, err := ht.execBash(context.Background(), string(args))
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("execBash err = %v, want timeout error", err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("execBash took %s after 1s timeout — pipe FD likely wedged cmd.Output()", elapsed)
	}

	// Verify the backgrounded child in the process group was actually killed (no orphan sleep).
	if raw, rerr := os.ReadFile(pidFile); rerr == nil {
		if pid, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && pid > 0 {
			// Give kernel a brief moment to reap the SIGKILLed child.
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				if syscall.Kill(pid, 0) != nil {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("background child pid %d survived bash timeout — process group was not killed", pid)
		}
	}
}

// TestExecBashDetachedGrandchildHoldingPipeReturnsAfterWaitDelay pins the setsid daemon case:
// a script launches a daemon in a new session (outside the bash process group) that inherits
// stdout/stderr, then the script itself exits 0. Without WaitDelay, cmd.Output() waits forever
// for the daemon to close stdout/stderr.
func TestExecBashDetachedGrandchildHoldingPipeReturnsAfterWaitDelay(t *testing.T) {
	origDelay := bashWaitDelay
	bashWaitDelay = 250 * time.Millisecond
	t.Cleanup(func() { bashWaitDelay = origDelay })

	dir := t.TempDir()
	ht := NewHostTools(dir, dir)
	pidFile := filepath.Join(dir, "daemon.pid")
	t.Cleanup(func() {
		if raw, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})

	args, _ := json.Marshal(map[string]any{
		"command":         `setsid sh -c 'echo $$ > "` + pidFile + `"; sleep 60' & echo "launched-ok"`,
		"timeout_seconds": 10,
	})

	start := time.Now()
	out, err := ht.execBash(context.Background(), string(args))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("execBash err = %v, want clean return after WaitDelay", err)
	}
	if !strings.Contains(out, "launched-ok") {
		t.Fatalf("execBash output = %q, want launched-ok", out)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("execBash took %s, want prompt return after WaitDelay (%s)", elapsed, bashWaitDelay)
	}
}

// TestExecBashParentContextCancelKillsProcessGroup pins that cancelling the parent context
// (e.g. from the native tool_hang watchdog or session cancel) terminates the bash process group
// and returns a cancelled error promptly.
func TestExecBashParentContextCancelKillsProcessGroup(t *testing.T) {
	origDelay := bashWaitDelay
	bashWaitDelay = 250 * time.Millisecond
	t.Cleanup(func() { bashWaitDelay = origDelay })

	dir := t.TempDir()
	ht := NewHostTools(dir, dir)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()

	args, _ := json.Marshal(map[string]any{
		"command":         `(sleep 60 & wait) 2>&1 | cat`,
		"timeout_seconds": 30,
	})

	start := time.Now()
	_, err := ht.execBash(ctx, string(args))
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("execBash err = %v, want cancelled error", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("execBash took %s after parent cancel — process group not killed promptly", elapsed)
	}
}
