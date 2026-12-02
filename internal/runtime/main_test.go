package runtime

import (
	"os"
	"testing"
)

// These tests model a host with (or without) an opencode credential store by pointing the code at a
// temp HOME and XDG_DATA_HOME. That only holds if the PROCESS has no ambient XDG_DATA_HOME: when the
// running host exports one (a sandboxed execution, a container runtime, a per-run session dir) the
// credential lookup falls through to the real store and the tests read the operator's live
// credentials — so `TestTheMostRecentlyRotatedCredentialWins` saw a real key instead of its fixture and
// the DB-backed cases opened the real opencode.db as a fixture sqlite file ("file is not a database").
//
// Clearing it package-wide keeps every case hermetic: each test sets the store it means to exercise.
func TestMain(m *testing.M) {
	xdg, had := os.LookupEnv("XDG_DATA_HOME")
	if err := os.Unsetenv("XDG_DATA_HOME"); err != nil {
		panic("runtime tests: cannot clear XDG_DATA_HOME: " + err.Error())
	}
	code := m.Run()
	if had {
		_ = os.Setenv("XDG_DATA_HOME", xdg)
	}
	os.Exit(code)
}
