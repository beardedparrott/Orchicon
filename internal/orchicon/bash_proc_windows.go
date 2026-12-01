//go:build windows

package orchicon

import (
	"os/exec"
	"time"
)

// bashWaitDelay bounds how long exec.Cmd.Wait waits for stdout/stderr pipe I/O to drain after the
// child exits or is killed on context cancellation.
var bashWaitDelay = 5 * time.Second

// configureBashProcessGroup applies WaitDelay on Windows without altering procwin.Quiet's
// CREATE_NO_WINDOW SysProcAttr.
func configureBashProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.WaitDelay = bashWaitDelay
}
