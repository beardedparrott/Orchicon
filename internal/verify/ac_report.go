package verify

// ac_report.go — PARSING the AC REPORT block.

import (
	"fmt"
	"regexp"
	"strings"
)

// ACAck is the verdict word a worker puts on a criterion.
type ACVerdict string

const (
	ACPass        ACVerdict = "pass"
	ACFail        ACVerdict = "fail"
	ACNotVerified ACVerdict = "not_verified"
	// ACPreExisting is a criterion that fails identically on the base commit, WITHOUT the change. It is
	// not held against the change, but only when its evidence names the base it was reproduced on —
	// otherwise it is indistinguishable from an excuse, and counts as not verified.
	ACPreExisting ACVerdict = "pre_existing"
	ACMalformed   ACVerdict = "malformed"
)

// ACAnswer is one criterion's reported outcome.
type ACAnswer struct {
	Number int
	// Verdict is what the worker claimed.
	Verdict ACVerdict
	// Evidence is the text after the verdict, which is supposed to name what demonstrates it.
	Evidence string
	// Evidenced reports whether Evidence looks like something checkable. See looksLikeEvidence.
	Evidenced bool
}

// ACReport is the parsed block.
type ACReport struct {
	Answers []ACAnswer
	// Present reports whether an AC REPORT block was found at all.
	Present bool
}

// Unverified returns the answers that are FAIL, NOT VERIFIED, malformed, or PASS-without-evidence —
// i.e. every criterion the operator should look at before trusting the step.
func (r ACReport) Unverified() []ACAnswer {
	var out []ACAnswer
	for _, a := range r.Answers {
		switch {
		case a.Verdict == ACFail, a.Verdict == ACNotVerified, a.Verdict == ACMalformed:
			out = append(out, a)
		case (a.Verdict == ACPass || a.Verdict == ACPreExisting) && !a.Evidenced:
			out = append(out, a)
		}
	}
	return out
}

// PreExisting returns the evidenced PRE-EXISTING answers: failures the worker reproduced on the base
// commit, which do not count against the change but must stay visible to the operator.
func (r ACReport) PreExisting() []ACAnswer {
	var out []ACAnswer
	for _, a := range r.Answers {
		if a.Verdict == ACPreExisting && a.Evidenced {
			out = append(out, a)
		}
	}
	return out
}

// Summary renders the block for an acceptance review or a notice.
func (r ACReport) Summary() string {
	if !r.Present {
		return ""
	}
	pass, evidenced := 0, 0
	for _, a := range r.Answers {
		if a.Verdict == ACPass {
			pass++
			if a.Evidenced {
				evidenced++
			}
		}
	}
	s := fmt.Sprintf("%d criterion/criteria reported: %d pass (%d with evidence), %d need attention",
		len(r.Answers), pass, evidenced, len(r.Unverified()))
	if pre := r.PreExisting(); len(pre) > 0 {
		nums := make([]string, len(pre))
		for i, a := range pre {
			nums[i] = fmt.Sprintf("AC%d", a.Number)
		}
		s += fmt.Sprintf(", %d pre-existing on base (%s)", len(pre), strings.Join(nums, ", "))
	}
	return s
}

// acLineRe matches "AC1: PASS — evidence" with either hyphen style and optional leading bullet.
var acLineRe = regexp.MustCompile(`(?i)^[\s\-*•]*(AC\d+)\s*[:.\-–—]\s*(PASS|FAIL|NOT\s+VERIFIED|UNVERIFIED|PRE[\s\-]?EXISTING)\b[\s—:\-–—]*(.*)$`)

// evidenceHintRe recognises the KINDS of support a reviewer can actually re-check: a path, a
// command, a file:line reference, or an explicit observed value.
var evidenceHintRe = regexp.MustCompile(
	`(?i)(` +
		`[\w./-]+\.(go|ts|tsx|js|jsx|py|sql|md|json|yaml|yml|png|jpg|sh)` + // a file path
		`|:\d+` + // file:line
		`|\b(go test|make|npm|bun|pnpm|yarn|pytest|cargo|dotnet|mvn|gradle|gh|git|curl)\b` + // a command
		`|→|->` + // an observed transition
		`|\bPASS\b|\bFAIL\b` + // a runner result
		`)`)

// looksLikeEvidence reports whether a criterion's support names something checkable.
func looksLikeEvidence(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 4 {
		return false
	}
	// A bare adjective is not evidence, however emphatically phrased.
	switch strings.ToLower(strings.Trim(s, ". ")) {
	case "satisfied", "done", "verified", "yes", "works", "correct", "implemented", "complete", "completed", "ok":
		return false
	}
	return evidenceHintRe.MatchString(s)
}

// baseRefRe recognises a PRE-EXISTING answer's claim about WHERE it was reproduced: the word "base"
// (base commit, on base, origin/develop as base) or a commit sha.
var baseRefRe = regexp.MustCompile(`(?i)\bbase\b|\b[0-9a-f]{7,40}\b`)

// looksLikeBaseEvidence reports whether a PRE-EXISTING answer names checkable evidence AND the base
// it was reproduced on. Both are required: "pre-existing" alone is the excuse this verdict replaces.
func looksLikeBaseEvidence(s string) bool {
	return looksLikeEvidence(s) && baseRefRe.MatchString(s)
}

// ciUnavailableRe matches a merging worker's "CI-UNAVAILABLE: <job> run <id> sha <sha>" line: a CI
// job that never ran (no hosted runner), after which the worker merged on every other check passing.
var ciUnavailableRe = regexp.MustCompile(`(?i)^[\s\-*•` + "`" + `]*CI[\s\-_]?UNAVAILABLE\s*:\s*(.+?)[\s` + "`" + `]*$`)

// ParseCIUnavailable returns the detail of every CI-UNAVAILABLE line in a worker's output, deduplicated
// in order. Each is a CI job the change was merged WITHOUT — unverified on that platform, not failed.
func ParseCIUnavailable(output string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		m := ciUnavailableRe.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		d := strings.TrimSpace(m[1])
		// The prompt's own template is not a report.
		if d == "" || strings.Contains(d, "<job name>") || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

// ParseACReport extracts the AC REPORT block from a worker's output.
func ParseACReport(output string) ACReport {
	var rep ACReport
	for _, line := range strings.Split(output, "\n") {
		m := acLineRe.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		rep.Present = true
		num := 0
		_, _ = fmt.Sscanf(strings.ToUpper(m[1]), "AC%d", &num)
		evidence := strings.TrimSpace(m[3])
		verdict := ACPass
		switch strings.ToUpper(strings.Join(strings.Fields(m[2]), " ")) {
		case "PASS":
			verdict = ACPass
		case "FAIL":
			verdict = ACFail
		case "NOT VERIFIED", "UNVERIFIED":
			verdict = ACNotVerified
		case "PRE-EXISTING", "PREEXISTING", "PRE EXISTING":
			verdict = ACPreExisting
		default:
			verdict = ACMalformed
		}
		evidenced := looksLikeEvidence(evidence)
		if verdict == ACPreExisting {
			evidenced = looksLikeBaseEvidence(evidence)
		}
		rep.Answers = append(rep.Answers, ACAnswer{
			Number:    num,
			Verdict:   verdict,
			Evidence:  evidence,
			Evidenced: evidenced,
		})
	}
	return rep
}
