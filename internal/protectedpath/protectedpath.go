package protectedpath

// Package protectedpath declares the paths a DESTRUCTIVE operation must never be allowed to equal or
// contain — the path analogue of internal/neverallow's binary class, and enforced at every layer for
// the same reason: "two lists that agree today" agree only until someone edits one.
//
// WHY THIS IS NOT A DENY ENTRY, which is what it looks like it should be. The permission policy's
// deny list matches PATTERNS against the target, so protecting `/home` that way would mean writing
// down the ancestors of the work scope by hand — `/home`, `/home/<user>`, `/home/<user>/projects`,
// … — and those differ on every machine and change whenever the operator opens a different project.
// The author of a policy cannot know them.
//
// And it cannot be expressed as a pattern even in principle: `rm -rf ~/projects` is catastrophic when
// the project is `~/projects/Orchicon` and perfectly reasonable when it is `~/projects/tmp`, so the
// DANGER is not a property of the path. It is a property of the RELATIONSHIP between the path and
// what the session works in. That relationship is computable and a glob is not.
//
// WHAT IT PROTECTS, in two lists, because the two need different rules:
//
//	rm -rf /              equals the filesystem root
//	rm -rf /home          equals the home directory
//	rm -rf ~/projects     contains the project (whatever it is called)
//	rm -rf ~/.local/share/orchicon   equals the plane's own state
//
// THE ONE CASE IT DELIBERATELY DOES NOT REACH: a target that is INSIDE a root but contains nothing
// protected — `rm -rf /tmp/whatever`, or a file in the project. Those are ordinary destructive
// operations, and the consent layer's job is to ask about them.
//
// IT IS NOT WAIVABLE, and that is the point. It sits above FULLSEND at both enforcement layers, in
// the same position as the deny list, because it is the same category of rule: a decision that no
// permission request can turn into an approval. Measured before this existed: with FULLSEND on,
// `rm -rf /home` from a project ran — the sanctioned-set tests are skipped by design, and an
// ancestor of the project is not in any set to begin with, so nothing refused it.

import (
	"os"
	"path/filepath"
	"strings"
)

// Roots returns the MACHINE-LEVEL protected roots for a session or execution: the paths whose
// destruction or re-permissioning can never be what anyone wants, whatever the work is.
func Roots(home string) []string {
	if strings.TrimSpace(home) == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if p == "" || p == "." {
			return
		}
		for _, seen := range out {
			if seen == p {
				return
			}
		}
		out = append(out, p)
	}

	// THE FILESYSTEM ROOT FIRST: `rm -rf /` is refused by equality, and it is the one target that
	// contains everything, so it belongs at the head of the list for a reader.
	add(string(filepath.Separator))
	add(home)
	for _, r := range StateRoots(home) {
		add(r)
	}
	return out
}

// StateRoots returns the plane's own state directories (`$XDG_DATA_HOME/orchicon` or
// `~/.local/share/orchicon`, and `~/.orchicon`). It never includes `/` or `$HOME`, so read
// containment checks against StateRoots do not block normal projects under `$HOME` or repo-local
// `<project>/.orchicon` state. Returns nil when home cannot be resolved.
func StateRoots(home string) []string {
	if strings.TrimSpace(home) == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	if strings.TrimSpace(home) == "" {
		return nil
	}
	data := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	if data == "" {
		data = filepath.Join(home, ".local", "share")
	}
	return []string{
		filepath.Clean(filepath.Join(data, "orchicon")),
		filepath.Clean(filepath.Join(home, ".orchicon")),
	}
}

// ScopeRoots returns the WORK SCOPE: the project the session operates in and each session-granted
// directory.
func ScopeRoots(projectDir string, grants []string) []string {
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if p == "" || p == "." {
			return
		}
		for _, seen := range out {
			if seen == p {
				return
			}
		}
		out = append(out, p)
	}
	add(projectDir)
	for _, g := range grants {
		add(g)
	}
	return out
}

// DestroyedBy reports the root that target would destroy, and "" when the target is safe.
//
//	machineRoots — refused on EQUALS or CONTAINS
//	scopeRoots   — refused on CONTAINS only (a proper ancestor)
//
// It returns the ROOT rather than a bool so a refusal can NAME what would have been destroyed: the
// operator's next move after reading one is to decide whether the rule is right, and a message that
// says only "blocked" cannot be checked.
func DestroyedBy(target string, machineRoots, scopeRoots []string) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return ""
	}
	t = filepath.Clean(t)
	if t == "" || t == "." || t == ".." {
		return ""
	}
	// The prefix a descendant must carry.
	prefix := t + string(filepath.Separator)
	if t == string(filepath.Separator) {
		prefix = string(filepath.Separator)
	}
	for _, r := range machineRoots {
		if r == "" {
			continue
		}
		// EQUALS, or CONTAINS. The separator matters: a bare prefix test would make /home2 look like
		// it contains /home — the same off-by-a-separator bug the grant store documents.
		if t == r || strings.HasPrefix(r, prefix) {
			return r
		}
	}
	for _, r := range scopeRoots {
		if r == "" {
			continue
		}
		// CONTAINS ONLY: `t == r` is the scope itself and is left to the consent chain.
		if strings.HasPrefix(r, prefix) {
			return r
		}
	}
	return ""
}

// WithinAny reports the first root in roots that target equals or is a descendant of, and ""
// otherwise. This is the READ-side relation (target is a root or inside one), NOT DestroyedBy —
// DestroyedBy is the DELETE-side relation (target equals or CONTAINS a root) and returns "" for a
// file inside ~/.orchicon.
func WithinAny(target string, roots []string) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return ""
	}
	t = filepath.Clean(t)
	if t == "" || t == "." || t == ".." {
		return ""
	}
	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		r = filepath.Clean(r)
		if r == "" || r == "." {
			continue
		}
		if t == r {
			return r
		}
		prefix := r + string(filepath.Separator)
		if r == string(filepath.Separator) {
			prefix = string(filepath.Separator)
		}
		if strings.HasPrefix(t, prefix) {
			return r
		}
	}
	return ""
}

// Refusal words the refusal for a target that would destroy root, naming both paths.
func Refusal(target, root string) string {
	return "refused: " + target + " contains " + root + ", which this session works in or depends on — " +
		"deleting it would take that with it. This is never allowed: not by a session grant, not by " +
		"an accept entry, and not by FULLSEND. Choose a target inside the project instead."
}
