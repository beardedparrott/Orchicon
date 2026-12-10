package project

import (
	"os"
	"path/filepath"
	"testing"
)

// A REAL PATH SHAPE FROM THE FIELD: antigravity writes its plans into
// ~/.gemini/antigravity-cli/brain/<uuid>/*.md, and an operator clicking such a link in a
// transcript expects the Designer to open it. That directory is NOT protected plane state
// (protectedpath.StateRoots names only the orchicon dirs), so the absolute-file endpoint
// must accept it.
func TestResolveAbsolutePath_AcceptsAnAntigravityPlanUnderGemini(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	parent := filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	if _, err := os.Stat(parent); err != nil {
		t.Skip("no antigravity brain directory on this host")
	}

	// A real plan if there is one, otherwise a synthetic path in the same shape.
	entries, err := os.ReadDir(parent)
	if err == nil && len(entries) > 0 {
		target := filepath.Join(parent, entries[0].Name(), "implementation_plan.md")
		if _, statErr := os.Stat(target); statErr == nil {
			if _, err := resolveAbsolutePath(target); err != nil {
				t.Fatalf("a real antigravity plan must be allowed, got %v", err)
			}
			return
		}
	}
	target := filepath.Join(parent, "00000000-0000-0000-0000-000000000000", "implementation_plan.md")
	if _, err := resolveAbsolutePath(target); err != nil {
		t.Fatalf("an antigravity plan path must be allowed, got %v", err)
	}
}

// And the plane's OWN state under the same home stays refused — the distinction the whole
// rule rests on.
func TestResolveAbsolutePath_StillRefusesOrchiconStateBesideGemini(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	if _, err := resolveAbsolutePath(filepath.Join(home, ".orchicon", "orchicon.db")); err == nil {
		t.Fatal("plane state beside ~/.gemini must still be refused")
	}
}
