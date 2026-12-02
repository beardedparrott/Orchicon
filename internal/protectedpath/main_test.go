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
	xdg, had := os.LookupEnv("XDG_DATA_HOME")
	if err := os.Unsetenv("XDG_DATA_HOME"); err != nil {
		panic("protectedpath tests: cannot clear XDG_DATA_HOME: " + err.Error())
	}
	code := m.Run()
	if had {
		_ = os.Setenv("XDG_DATA_HOME", xdg)
	}
	os.Exit(code)
}

// TestRootsHonourXDGDataHome pins the production contract the tests above must not break: a caller
// that sets XDG_DATA_HOME gets its orchicon data dir in the ladder, resolved against that value rather
// than the default under home. (This is also why the package needs the TestMain above — the variable
// genuinely participates in Roots(), so leaving it ambient makes the other cases host-dependent.)
func TestRootsHonourXDGDataHome(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/somewhere/else/entirely")
	want := "/somewhere/else/entirely/orchicon"
	for _, r := range Roots("/home/ops") {
		if r == want {
			return
		}
	}
	t.Fatalf("Roots() ignored XDG_DATA_HOME; want %q in the ladder", want)
}

// The default when the variable is unset: <home>/.local/share/orchicon.
func TestRootsDefaultDataDirWithoutXDGDataHome(t *testing.T) {
	os.Unsetenv("XDG_DATA_HOME")
	want := "/home/ops/.local/share/orchicon"
	for _, r := range Roots("/home/ops") {
		if r == want {
			return
		}
	}
	t.Fatalf("Roots() lost the default data dir; want %q in the ladder", want)
}
