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
		"A FAIL is your next task, not your verdict",
		"PRE-EXISTING lines do NOT by themselves make it `failure`",
		"A PRE-EXISTING line without base evidence is treated as NOT VERIFIED",
	} {
		if !strings.Contains(prefix, want) {
			t.Errorf("the worker prompt must carry %q", want)
		}
	}
}

// TestVerdictContractsAgreeOnPreExisting: every canned worker that ends in a success/failure verdict on
// the gate must say that a base-reproduced failure is reported PRE-EXISTING, not as `failure` — the
// SSE, the PR Reviewer and the QA Engineer. One worker left on the old wording re-creates the loop.
func TestVerdictContractsAgreeOnPreExisting(t *testing.T) {
	want := map[string]bool{"w_se_senior_software_engineer": false, "w_se_pr_reviewer": false, "w_se_qa_engineer": false}
	for i := range cannedWorkers {
		w := &cannedWorkers[i]
		if _, ok := want[w.ID]; !ok {
			continue
		}
		want[w.ID] = true
		if !strings.Contains(seedAgentsMD(*w), "`PRE-EXISTING`") {
			t.Errorf("%s: verdict contract must name `PRE-EXISTING`", w.ID)
		}
	}
	for id, seen := range want {
		if !seen {
			t.Errorf("canned worker %s not found — the totality this test asserts has changed", id)
		}
	}
}
