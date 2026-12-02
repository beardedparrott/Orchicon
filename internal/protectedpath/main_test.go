package protectedpath

import (
	"os"
	"testing"
)

// Roots() derives the machine-root ladder from an explicit home PLUS the process's own
// XDG_DATA_HOME (production honours it on purpose — a container may relocate the data dir). On a host
// that exports XDG_DATA_HOME for unrelated reasons (this platform's per-run session dir) that ambient
// value leaked into every test here, so an assertion about a machine root was evaluated against a
// ladder built from the sandbox home and failed for a reason unrelated to the rule it guards.
//
// Clearing it package-wide makes each case depend only on the home it names.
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
