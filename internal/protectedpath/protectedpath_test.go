package protectedpath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func homedir() (string, error) { return os.UserHomeDir() }

// The rule at its boundaries.
func TestMachineRootsRefuseEqualityAndContainment(t *testing.T) {
	home := "/home/ops"
	roots := Roots(home)

	for _, target := range []string{
		"/",     // the filesystem root, by equality
		"/home", // == the home dir, the reported case
		home,    // `rm -rf ~`
		home + "/.local/share/orchicon",
		home + "/.orchicon",
	} {
		if got := DestroyedBy(target, roots, nil); got == "" {
			t.Errorf("DestroyedBy(%q) = \"\" — a machine root must be refused on EQUALITY too", target)
		}
	}

	// CONTAINMENT: an ancestor of the home directory.
	if got := DestroyedBy("/home", Roots("/home/ops/deeper"), nil); got == "" {
		t.Error("an ancestor of the home directory must be refused")
	}

	// Inside the home directory is ordinary work, not a machine root.
	if got := DestroyedBy(home+"/projects/Orchicon/file.txt", roots, nil); got != "" {
		t.Errorf("a target INSIDE home was refused by %q — that is ordinary work", got)
	}
}

// A PREFIX IS NOT CONTAINMENT. /home2 must not be treated as containing /home.
func TestDestroyedByIsNotFooledByAPrefix(t *testing.T) {
	roots := Roots("/home/ops")
	for _, sibling := range []string{"/home/ops2", "/home/ops-other", "/home/operations", "/home"} {
		// /home is a legitimate ancestor of /home/ops, so it is expected to be refused; the three
		// siblings are not.
		if sibling == "/home" {
			continue
		}
		if got := DestroyedBy(sibling, roots, nil); got != "" {
			t.Errorf("DestroyedBy(%q) = %q — a sibling sharing a prefix must not be refused", sibling, got)
		}
	}
}

// THE WORK SCOPE IS DIFFERENT: equality is allowed, containment is not.
func TestScopeRootsRefuseContainmentButNotEquality(t *testing.T) {
	proj := "/home/ops/projects/Orchicon"
	scope := ScopeRoots(proj, []string{"/tmp/work"})

	// EQUALITY: allowed. Acting ON the scope root is ordinary work.
	if got := DestroyedBy(proj, nil, scope); got != "" {
		t.Errorf("DestroyedBy(%q) = %q — the scope root itself must NOT be refused; chmod -R 755 "+
			"<project> and rm -rf <project>/dist are ordinary operations", proj, got)
	}
	if got := DestroyedBy("/tmp/work", nil, scope); got != "" {
		t.Errorf("a granted dir's own root must not be refused, got %q", got)
	}

	// CONTAINMENT: refused, every level up.
	for _, ancestor := range []string{
		"/home/ops/projects",
		"/home/ops",
		"/home",
		"/",
	} {
		if got := DestroyedBy(ancestor, nil, scope); got == "" {
			t.Errorf("DestroyedBy(%q) = \"\" — an ancestor of the project must be refused", ancestor)
		}
	}

	// INSIDE the project: ordinary work.
	if got := DestroyedBy(proj+"/dist", nil, scope); got != "" {
		t.Errorf("a target INSIDE the project was refused by %q", got)
	}

	// A GRANT MUST NOT DISSOLVE THE RULE: a granted directory's ancestors are refused just as the
	// project's are, or granting /tmp would license `rm -rf /tmp/..`.
	if got := DestroyedBy("/tmp", nil, scope); got == "" {
		t.Error("an ancestor of a GRANTED directory must be refused — a grant widens what may be " +
			"written, not what may be destroyed")
	}
}

// An EMPTY value must never become a root: filepath.Clean("") is ".", and every relative target is
// "inside" it — which would refuse all relative work in an unassigned conversation.
func TestEmptyValuesNeverBecomeRoots(t *testing.T) {
	for _, r := range append(Roots(""), ScopeRoots("", []string{"", "  "})...) {
		if r == "" || r == "." {
			t.Fatalf("an empty value became a root: %q", r)
		}
	}
	if got := DestroyedBy("some/relative/file.txt", Roots(""), ScopeRoots("", nil)); got != "" {
		t.Errorf("a relative target was refused by %q", got)
	}
	// The relative spellings are skipped outright rather than resolved against the cwd.
	for _, t2 := range []string{".", "..", "", "   "} {
		if got := DestroyedBy(t2, Roots("/home/ops"), ScopeRoots("/home/ops/p", nil)); got != "" {
			t.Errorf("DestroyedBy(%q) = %q — a relative/short form must not resolve into a root", t2, got)
		}
	}
}

// Roots derives from the machine so `rm -rf ~` is refused with no configuration at all.
func TestRootsDerivesTheMachineRoots(t *testing.T) {
	roots := Roots("")
	joined := strings.Join(roots, " ")
	if !strings.Contains(joined, string(filepath.Separator)) {
		t.Errorf("the filesystem root is missing from %v", roots)
	}
	if h, err := homedir(); err == nil && h != "" && !strings.Contains(joined, h) {
		t.Errorf("the home directory (%q) is missing from %v", h, roots)
	}
}

// The refusal names both paths and says it cannot be waived — the operator's next move is to decide
// whether the rule is right, and a message that says only "blocked" cannot be checked.
func TestRefusalNamesBothPathsAndTheNonWaivability(t *testing.T) {
	got := Refusal("/home", "/home")
	for _, want := range []string{"/home", "FULLSEND", "never allowed"} {
		if !strings.Contains(got, want) {
			t.Errorf("the refusal must contain %q: %q", want, got)
		}
	}
}

func TestStateRootsExcludeMachineRoots(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "")
	got := StateRoots("/home/u")
	if len(got) != 2 || got[0] != "/home/u/.local/share/orchicon" || got[1] != "/home/u/.orchicon" {
		t.Fatalf("StateRoots(\"/home/u\") = %v, want [/home/u/.local/share/orchicon /home/u/.orchicon]", got)
	}
	for _, r := range got {
		if r == "/" || r == "/home/u" {
			t.Errorf("StateRoots must not include machine root %q", r)
		}
	}
}

func TestStateRootsHonourXDGDataHome(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/x/data")
	got := StateRoots("/home/u")
	if len(got) != 2 || got[0] != "/x/data/orchicon" || got[1] != "/home/u/.orchicon" {
		t.Fatalf("StateRoots(\"/home/u\") with XDG_DATA_HOME = %v", got)
	}
}

func TestWithinAnyContainsDescendantsOnly(t *testing.T) {
	roots := []string{"/home/u/.local/share/orchicon", "/home/u/.orchicon"}
	tests := []struct {
		target string
		roots  []string
		want   string
	}{
		{"/home/u/.orchicon", roots, "/home/u/.orchicon"},
		{"/home/u/.orchicon/a/b", roots, "/home/u/.orchicon"},
		{"/home/u/.local/share/orchicon/backups/x.sql", roots, "/home/u/.local/share/orchicon"},
		{"/home/u/.orchicon2/x", roots, ""},
		{"/home/u/projects/p/.orchicon/verify", roots, ""},
		{"", roots, ""},
		{"/home/u/.orchicon/a", nil, ""},
	}
	for _, tt := range tests {
		if got := WithinAny(tt.target, tt.roots); got != tt.want {
			t.Errorf("WithinAny(%q, %v) = %q, want %q", tt.target, tt.roots, got, tt.want)
		}
	}
}

func TestRootsStillIncludesStateRoots(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "")
	home := "/home/u"
	roots := Roots(home)
	for _, sr := range StateRoots(home) {
		found := false
		for _, r := range roots {
			if r == sr {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Roots(%q) missing StateRoots entry %q: %v", home, sr, roots)
		}
	}
}
