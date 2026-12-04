//go:build !windows

package orchicon

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// bashWaitDelay bounds how long exec.Cmd.Wait waits for stdout/stderr pipe I/O to drain after the
// direct child process exits (or after Cancel kills the process group). Without it, any child or
// setsid-daemonized grandchild that inherited stdout/stderr keeps cmd.Output() blocked forever
// past the bash timeout and past the session stall window.
var bashWaitDelay = 5 * time.Second

// configureBashProcessGroup isolates one bash tool invocation into its own process group so
// timeout/cancel kills the whole pipeline and any backgrounded children, and caps pipe-drain
// wait via WaitDelay so a detached grandchild holding an inherited pipe FD cannot wedge the tool.
func configureBashProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.WaitDelay = bashWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
