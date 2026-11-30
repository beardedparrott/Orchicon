// Package workerrestrict is the ONE copy of the rule set that sandboxes an Orchicon worker: the
// command patterns a worker's bash tool may never run.
package workerrestrict

import (
	"path/filepath"
	"strings"

	"github.com/beardedparrott/orchicon/internal/neverallow"
	"github.com/beardedparrott/orchicon/internal/protectedpath"
)

// ScratchDir is the single directory workers may use outside the project for ephemeral scratch
// (screenshots, logs, downloaded files).
const ScratchDir = "/tmp/orchicon"

// RunDirPattern is the carve-out for Orchicon's own run metadata (`.orchicon/<run>/` under the
// project root, and any `.orchicon/worker.recovery` / run summary files).
const RunDirPattern = "**/.orchicon/**"

// RunDirSegment is the path SEGMENT RunDirPattern keys on.
const RunDirSegment = ".orchicon"

// TaskToolDeny is the built-in SUBAGENT tool a worker may never use, denied in every profile.
const TaskToolDeny = "task"

// SubagentToolNames lists every spelling of the built-in subagent tool the two adapters expose, so
// a deny cannot be evaded by the CLI naming its subagent surface differently.
var SubagentToolNames = []string{"Task", "Agent"}

// IsSubagentTool reports whether a tool name is the built-in subagent tool whose
// opencode spelling is TaskToolDeny.
func IsSubagentTool(toolName string) bool {
	for _, n := range SubagentToolNames {
		if toolName == n {
			return true
		}
	}
	return toolName == TaskToolDeny
}

// ProjectBoundaryDenyPatterns is the worker's own project-boundary deny list: the destructive `rm`
// targets (absolute system paths, /, ~, $HOME, --no-preserve-root, current-dir wipes.
func ProjectBoundaryDenyPatterns() []string {
	return []string{
		// rm family — target-scoped.
		"rm -rf /", "rm -r /", "rm -R /", "rm -f /", "rm -fr /", "rm -Rf /",
		"rm -rf /*", "rm -fr /*", "rm -r /*", "rm -R /*", "rm -f /*",
		"rm -rf /home/*", "rm -rf /root/*", "rm -rf /etc/*", "rm -rf /usr/*",
		"rm -rf /var/*", "rm -rf /bin/*", "rm -rf /boot/*",
		"rm -rf ~", "rm -rf ~/*", "rm -rf $HOME", "rm -rf $HOME/*",
		"rm -rf ${HOME}/*", "rm -rf ${HOME}*",
		"rm --no-preserve-root *", "rm -rf --no-preserve-root *",
		"/bin/rm *", "/usr/bin/rm *", "/bin/rm -rf *", "/usr/bin/rm -rf *",
		"rm -rf . /", "rm -rf . ..",
		// Target-scoped compound rm globs: allow benign chained in-project cleanup like
		// `git checkout -- x && rm -rf build/` while keeping chained root/system/home wipes
		// blocked in both Go-side MatchCommand and static glob consumers (opencode.json).
		"* rm -rf /", "* rm -r /", "* rm -R /", "* rm -f /", "* rm -fr /", "* rm -Rf /",
		"* rm -rf /*", "* rm -fr /*", "* rm -r /*", "* rm -R /*", "* rm -f /*",
		"* rm -rf ~", "* rm -rf ~ *", "* rm -rf ~/*",
		"* rm -rf $HOME", "* rm -rf $HOME *", "* rm -rf $HOME/*",
		"* rm -rf ${HOME}/*", "* rm -rf ${HOME}*",
		"* rm --no-preserve-root *", "* rm -rf --no-preserve-root *",
		"* /bin/rm *", "* /usr/bin/rm *",
		"* rm -rf . /", "* rm -rf . ..",
		"* > /dev/sd*", "* >> /dev/sd*", ": > /dev/sd*",
		"echo * > /dev/sd*", "echo * >> /dev/sd*",
		"cat * > /dev/sd*", "cat * >> /dev/sd*", "cp * /dev/sd*",
		"mv * /dev/null", "cp -r * /dev/null", "cp -a * /dev/null",
		// root-wide permission changes.
		"chmod -R 777 /*", "chmod -R 777 /", "chmod -R 000 /*", "chmod -R 000 /",
		"chown -R * /*", "chown -R * /", "chmod -R 777 * /",
		// download-and-execute (arbitrary remote code).
		"curl * | sh", "curl * | bash", "curl * | sh -", "curl * | bash -",
		"curl * | zsh", "wget * | sh", "wget * | bash", "wget * | zsh",
	}
}

// WorkerDenyPatterns is the FULL worker bash deny list, in evaluation order: the shared never-allow
// binary class first, then the project-boundary rules.
func WorkerDenyPatterns() []string {
	return append(neverallow.DenyRules(), ProjectBoundaryDenyPatterns()...)
}

// MatchCommand reports the first rule in WorkerDenyPatterns that matches cmd, and whether any
// matched. It checks the full command first (for pipe/compound rules like `curl * | sh` and
// `* && sudo *`), then splits compound shell commands (`&&`, `||`, `;`, `|`, `&`, subshells) and
// checks each segment so subshell/chained smuggling like `(rm -rf /etc)` is still caught without
// blanket-banning benign in-project `&& rm -rf build/`.
func MatchCommand(cmd string) (rule string, denied bool) {
	rules := WorkerDenyPatterns()
	if r, ok := MatchCommandAgainst(rules, cmd); ok {
		return r, true
	}
	for _, seg := range splitShellSegments(cmd) {
		if seg == "" || seg == cmd {
			continue
		}
		if r, ok := MatchCommandAgainst(rules, seg); ok {
			return r, true
		}
	}
	return "", false
}

// CommandRefusalReason formats an actionable, improvisation-friendly explanation for a command
// denied by MatchCommand so workers know WHY it was blocked and how to adapt without retrying the
// same blocked pattern.
func CommandRefusalReason(rule string) string {
	if strings.Contains(rule, "rm ") || strings.HasSuffix(rule, "rm") {
		return "refused by worker boundary rule \"" + rule + "\": deleting files outside the worktree/project " +
			"(such as /, system directories, or ~/$HOME) is not permitted. Adapt and continue: delete only " +
			"relative paths inside the worktree or " + ScratchDir + ", leave external user-profile/system " +
			"state alone (or redirect test output into the worktree or " + ScratchDir + "), and proceed with your task."
	}
	return "refused by worker boundary rule \"" + rule + "\". Do not repeat the blocked command — " +
		"improvise a permitted alternative inside the worktree/project (or " + ScratchDir + ") and continue your task."
}

// splitShellSegments splits a shell command on unquoted compound separators (`&&`, `||`, `;`, `|`,
// `&`, newline) and unwraps outer subshell/group braces `( ... )` / `{ ... }` on each segment.
func splitShellSegments(cmd string) []string {
	var parts []string
	var cur strings.Builder
	var inSingle, inDouble, escaped bool
	flush := func() {
		s := strings.TrimSpace(cur.String())
		cur.Reset()
		if s == "" {
			return
		}
		// Unwrap nested subshell / brace groups like `(rm -rf /)` or `{ rm -rf ~/*; }`.
		for {
			trimmed := strings.TrimSpace(s)
			trimmed = strings.TrimLeft(trimmed, "({")
			trimmed = strings.TrimRight(trimmed, ")}")
			trimmed = strings.TrimSpace(trimmed)
			if trimmed == s {
				break
			}
			s = trimmed
		}
		if s != "" {
			parts = append(parts, s)
		}
	}
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == ';' || ch == '\n' {
				flush()
				continue
			}
			if (ch == '&' || ch == '|') && i+1 < len(cmd) && cmd[i+1] == ch {
				flush()
				i++ // consume second char of && or ||
				continue
			}
			if ch == '|' || ch == '&' {
				flush()
				continue
			}
		}
		cur.WriteByte(ch)
	}
	flush()
	return parts
}

// MatchCommandAgainst reports whether any of the supplied rules matches cmd and which one — the
// seam a caller with a DIFFERENT copy of the rules (a test.
func MatchCommandAgainst(rules []string, cmd string) (rule string, denied bool) {
	for _, p := range rules {
		if matchGlob(p, cmd) {
			return p, true
		}
	}
	return "", false
}

// matchGlob is the wildcard matcher (`*` = any run). Iterative backtracking, so
// it is linear in practice and has no recursion depth limit on a long command.
func matchGlob(pattern, s string) bool {
	pi, si := 0, 0
	star, mark := -1, 0
	for si < len(s) {
		if pi < len(pattern) && pattern[pi] == '*' {
			star = pi
			mark = si
			pi++
			continue
		}
		if pi < len(pattern) && pattern[pi] == s[si] {
			pi++
			si++
			continue
		}
		if star >= 0 {
			pi = star + 1
			mark++
			si = mark
			continue
		}
		return false
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

// OutsideProject reports whether a path target escapes the worker's project boundary, and the rule
// that refuses it.
func OutsideProject(target, projectDir string) (allowed bool, rule string) {
	t := strings.TrimSpace(target)
	if t == "" {
		// No path at all: nothing to bound (the caller's tool does not name a
		// path). Not an external access.
		return true, ""
	}
	// A glob-style tool input carries a trailing wildcard, not a literal path.
	t = strings.TrimSuffix(t, "/**")

	// A WINDOWS-SPELLED BOUNDARY TAKES THE WINDOWS ARM, ON ANY HOST. On a real Windows build the
	// filepath code below already does the right thing, but a Linux build given a `C:\repo` boundary
	// (a unit test, or a plane classifying a path reported by a remote Windows worker) would treat it
	// as a RELATIVE name and compare it byte-for-byte. winpath.go implements those rules without a
	// build tag so the answer is the same everywhere.
	if looksWindows(projectDir) {
		return outsideProjectWindows(t, projectDir)
	}

	p := t
	if !filepath.IsAbs(p) {
		if strings.TrimSpace(projectDir) == "" {
			// No project root known: a relative target cannot be PROVEN inside scope, and the guard's
			// empty-project arm treats every target as outside.
			return false, "*"
		}
		p = filepath.Join(projectDir, p)
	}
	p = filepath.Clean(p)
	if insideDir(p, projectDir) {
		return true, ""
	}
	if p == ScratchDir || insideDir(p, ScratchDir) {
		return true, ""
	}
	if hasRunDirSegment(p) {
		return true, ""
	}
	return false, "*"
}

// CarveOutDirs returns the two directory carve-outs, as absolute DIRECTORY paths (not globs): the
// scratch dir, and the run-metadata subtree under projectDir.
func CarveOutDirs(projectDir string) []string {
	out := []string{ScratchDir}
	if strings.TrimSpace(projectDir) != "" {
		out = append(out, filepath.Join(projectDir, RunDirSegment))
	}
	return out
}

// ProtectedRoots returns the two protected-path root lists the destructive-path rule uses, computed
// the SAME way for every adapter.
func ProtectedRoots(projectDir string, grants []string) (machine, scope []string) {
	return protectedpath.Roots(""), protectedpath.ScopeRoots(projectDir, grants)
}

// insideDir reports whether child is root itself or below it. The separator
// matters: without it /home2 would look like it is inside /home.
func insideDir(child, root string) bool {
	root = strings.TrimSpace(root)
	if root == "" {
		return false
	}
	root = filepath.Clean(root)
	child = filepath.Clean(child)
	// PER-PLATFORM COMPARISON.
	if pathEqual(child, root) {
		return true
	}
	return pathHasPrefix(child, root+string(filepath.Separator))
}

// hasRunDirSegment reports whether some component of p is `.orchicon` with at
// least one component after it — the literal-path form of `**/.orchicon/**`.
func hasRunDirSegment(p string) bool {
	segs := strings.Split(filepath.Clean(p), string(filepath.Separator))
	for i, s := range segs {
		if s == RunDirSegment && i < len(segs)-1 {
			return true
		}
	}
	return false
}
