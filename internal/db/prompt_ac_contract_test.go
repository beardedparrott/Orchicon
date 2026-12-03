package db

// prompt_ac_contract_test.go — THE AC CONTRACT MUST TELL A WORKER TO FIX BEFORE IT FAILS, and must not
// turn a failure that exists without the change into a failed run.
//
// Run 01M8PWZSH4D98CRT03FG4S8EFC: every code criterion green, the standing PTY gate red on the
// untouched base. The old rule — "if any criterion is FAIL or NOT VERIFIED, your summary word is
// failure" — overrode the SSE's own remedy contract and the reviewer's "do NOT hold it against this
// change", and the run failed on a criterion no worker could pass.

import (
	"strings"
	"testing"
)

func TestACContractIsProactiveAndKnowsPreExisting(t *testing.T) {
	prefix := StablePromptPrefix("", "")
	for _, want := range []string{
		"PASS / FAIL / NOT VERIFIED / PRE-EXISTING",
		"a FAIL is your next task, not your verdict",
		"If your role reviews or verifies, a FAIL is your finding",
		"PRE-EXISTING lines do NOT by themselves make it `failure`",
		"A PRE-EXISTING line without base evidence is treated as NOT VERIFIED",
	} {
		if !strings.Contains(prefix, want) {
			t.Errorf("the worker prompt must carry %q", want)
		}
	}
}

// TestVerdictContractsSplitFixFromReject pins the division of labour: the SSE FIXES (pre-existing
// failures in the repository included), and the PR Reviewer and QA Engineer REJECT — a failing check is
// a `failure`, pre-existing or not, shaped as findings that route the run back to the engineer.
func TestVerdictContractsSplitFixFromReject(t *testing.T) {
	want := map[string][]string{
		"w_se_senior_software_engineer": {"IS the repository: a test that hard-codes a port", "OUTSIDE the repository"},
		"w_se_pr_reviewer":              {"anything does not pass, pre-existing or not", "routes the run back to the engineer", "FINDINGS:", "FACTS LEARNED:"},
		"w_se_qa_engineer":              {"anything does not pass, pre-existing or not", "routes the run back to the engineer", "FINDINGS:", "FACTS LEARNED:"},
	}
	seen := map[string]bool{}
	for i := range cannedWorkers {
		w := &cannedWorkers[i]
		frags, ok := want[w.ID]
		if !ok {
			continue
		}
		seen[w.ID] = true
		agents := seedAgentsMD(*w)
		for _, f := range frags {
			if !strings.Contains(agents, f) {
				t.Errorf("%s: agents_md must carry %q", w.ID, f)
			}
		}
		if w.ID != "w_se_senior_software_engineer" && strings.Contains(agents, "do NOT hold it against this change") {
			t.Errorf("%s: the old excuse — a pre-existing failure not held against the change — must be gone", w.ID)
		}
	}
	for id := range want {
		if !seen[id] {
			t.Errorf("canned worker %s not found — the totality this test asserts has changed", id)
		}
	}
}

// TestMergeGateSeparatesUnavailableFromFailed pins the CI-UNAVAILABLE rule on EVERY worker that merges.
// PR #1062: the macOS job was cancelled twice without ever acquiring a runner. Under the old gate a
// merging worker could only "fix the cause" of a check that never ran, and then report failure.
func TestMergeGateSeparatesUnavailableFromFailed(t *testing.T) {
	frags := []string{
		"A check that FAILED is not a check that was UNAVAILABLE",
		"0 steps run",
		"not acquired by Runner",
		"never** a reason to report `failure`",
		"gh run rerun <run-id> --job <job-id>",
		"at most **twice**",
		"every other check passed",
		"gh pr comment <PR>",
		"CI-UNAVAILABLE: <job name> run <run-id> sha <merged sha>",
		"memory_write",
		"UNAVAILABLE never excuses a FAILED check",
	}
	merging := 0
	for i := range cannedWorkers {
		agents := seedAgentsMD(cannedWorkers[i])
		if !strings.Contains(agents, mergeGateMarker) {
			continue
		}
		merging++
		for _, f := range frags {
			if !strings.Contains(agents, f) {
				t.Errorf("%s: merge gate must carry %q", cannedWorkers[i].ID, f)
			}
		}
	}
	if merging < 2 {
		t.Fatalf("expected the DevOps and Quick SE workers to carry the merge gate, found %d", merging)
	}
}
