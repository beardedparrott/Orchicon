package protectedpath

import (
	"os"
	"testing"
)

// TestMain clears the ambient XDG_DATA_HOME for the whole test binary.
//
// protectedpath.Roots consults XDG_DATA_HOME DELIBERATELY in production, but the platform exports
// XDG_DATA_HOME=<sandbox>/xdg for every run. Left in place, the machine-root ladder is built from the
// sandbox home instead of the fake home each case pins, and the equality/containment cases fail — a
// failure in the environment, not in the code under test. Clearing it here (rather than at every call
// site) keeps the package hermetic on any host. Tests that need an XDG_DATA_HOME still set their own.
func TestMain(m *testing.M) {
	os.Unsetenv("XDG_DATA_HOME")
	os.Exit(m.Run())
}
