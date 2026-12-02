package runtime

import (
	"os"
	"testing"
)

// TestMain clears the ambient XDG_DATA_HOME for the whole test binary.
//
// Credential lookup falls through to $XDG_DATA_HOME/opencode, and the platform exports
// XDG_DATA_HOME=<sandbox>/xdg for every run. Left in place, "no store on this host" cases instead find a
// real store, and the sqlite fixtures open a real opencode.db ("file is not a database (26)"). Clearing
// it here keeps the package hermetic on any host; cases that model a store still set their own.
func TestMain(m *testing.M) {
	os.Unsetenv("XDG_DATA_HOME")
	os.Exit(m.Run())
}
