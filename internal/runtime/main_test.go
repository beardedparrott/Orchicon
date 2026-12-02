package runtime

// main_test.go — hermetic environment for this package's tests.
//
// THE HAZARD. internal/runtime resolves an opencode credential store by probing, in order,
// `$XDG_DATA_HOME/opencode` and then `$HOME/.local/share/opencode`. That order is CORRECT product
// behaviour — XDG genuinely outranks a bare $HOME on Linux — but it means the tests cannot pin the
// store by handing `openCodeAuthPath`/`openCodeDBPath` a `t.TempDir()` home: an XDG_DATA_HOME in the
// ambient environment silently wins, and the fixtures then READ AND WRITE the real store of whatever
// session spawned the test run.
//
// That is not hypothetical. Running this package from a worker session (which exports
// XDG_DATA_HOME=/tmp/orchicon/sessions/<id>/xdg) made `writeCredentialDB` overwrite the session's
// live opencode.db down to a 29-byte file, so `TestCredentialDBOverridesStaleAuthJSON` failed with
// "file is not a database (26)". The assertion was never wrong; the environment was.
//
// So scrub the variables the product reads, for the whole package, before any test runs. Every test
// here pins its own store through an explicit `home` argument, and none of them sets these variables
// itself, so clearing them can only remove a false input.

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	_ = os.Unsetenv("XDG_DATA_HOME")
	_ = os.Unsetenv("XDG_CONFIG_HOME")
	_ = os.Unsetenv("ORCHICON_DATA_DIR")
	os.Exit(m.Run())
}
