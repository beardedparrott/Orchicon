//go:build !windows

package project

// readfile_unix_test.go — the POSIX-ONLY half of the ReadProjectFile suite,
// split out of the untagged readfile_test.go because syscall.Mkfifo does not
// exist on Windows and would break the cross-compile (GOOS=windows go vet) job.

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
)

// TestReadProjectFileFIFO proves a named pipe inside project_dir is refused as
// a non-regular file instead of blocking the read forever.
func TestReadProjectFileFIFO(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()

	fifoPath := filepath.Join(root, "pipe.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o644); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readProjectFile(root, "pipe.fifo")
		done <- err
	}()
	select {
	case err := <-done:
		assertCode(t, err, connect.CodeInvalidArgument)
	case <-time.After(5 * time.Second):
		t.Fatal("readProjectFile blocked on FIFO")
	}
}
