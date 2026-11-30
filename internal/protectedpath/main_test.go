package protectedpath

// main_test.go — hermetic environment for this package's tests.
//
// THE HAZARD. `StateRoots(home)` derives the plane's state directories from `$XDG_DATA_HOME` when it
// is set, and only falls back to `<home>/.local/share/orchicon`. `Roots` includes those state roots.
// That is correct product behaviour, but it makes the assertions in
// TestMachineRootsRefuseEqualityAndContainment — which reason about a PINNED home, `/home/ops` —
// depend on the ambient environment: with an exported XDG_DATA_HOME, `Roots("/home/ops")` carries the
// ambient state root instead of `/home/ops/.local/share/orchicon`, and the equality case fails.
//
// A worker session exports XDG_DATA_HOME=/tmp/orchicon/sessions/<id>/xdg, so this package went red
// under the worker harness while passing in a bare shell. Scrub it for the package; the tests that
// care about XDG set it explicitly with t.Setenv, which restores by itself.

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	_ = os.Unsetenv("XDG_DATA_HOME")
	os.Exit(m.Run())
}
