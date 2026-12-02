package antigravity

// ask_turn_addendum_test.go — the ASK turn-lifecycle addendum and the three attach paths it must ride.
//
// THE DEFECT THIS PINS. agy's own system prompt tells the model to launch a subagent or a background task and
// then "simply stop calling tools and the system will notify you". Over ACP nothing notifies anybody: when
// the model yields, agy returns `end_turn`, `askSession.awaitTurn` publishes `idle` (ask_turn.go), and the
// operator's answer is dropped mid-research while the subagent is still running. `antigravityWorkerAddendum`
// (sessionrun.go) already solved this for WORKER executions; Ask conversations had no counterpart at all.
//
// WHAT IS ASSERTED:
//
//	session/new        — every Ask mode (brainstorm, iteration, quick_work) carries the addendum    (AC1, AC2)
//	session/resume     — a resumed conversation carries it too, so it survives a plane restart      (AC1, AC2)
//	session/load       — and so does the fallback on a build with no resume                        (AC1, AC2)
//	no worker leakage  — none of the worker-only directives appear in it                            (AC2)
//	no duplication     — it is on the SESSION, not repeated into every turn's prompt                (AC2)

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/askmode"
)

// systemPromptAppendOf decodes one recorded attach-params object and returns its
// `_meta.antigravity.systemPrompt.append`.
//
// IT DECODES RATHER THAN SUBSTRING-MATCHES THE RAW JSON, because the addendum contains quotes, backslashes
// and newlines that JSON escapes: a raw match would fail on perfectly correct params and pass on a
// differently-escaped payload. The field is what the assertion is about.
func systemPromptAppendOf(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var wire struct {
		Meta struct {
			Antigravity struct {
				SystemPrompt struct {
					Append string `json:"append"`
				} `json:"systemPrompt"`
			} `json:"antigravity"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("decode attach params: %v\n%s", err, raw)
	}
	return wire.Meta.Antigravity.SystemPrompt.Append
}

// assertAskAddendum is the single definition of "the Ask addendum is present and nothing worker-only leaked".
//
// IT ASSERTS BOTH HALVES IN ONE PLACE ON PURPOSE. A test that only checked the required phrases would go
// green if the worker addendum were pasted in instead — which is the exact mistake available here, since
// sessionrun.go sits right next to this code and solves a superficially identical problem.
func assertAskAddendum(t *testing.T, got string) {
	t.Helper()
	if strings.TrimSpace(got) == "" {
		t.Fatal("systemPrompt.append is empty: an Ask conversation got no turn-lifecycle rules, so a model " +
			"following agy's built-in \"end your turn to wait for notifications\" guidance closes the turn mid-research")
	}
	for _, want := range []string{
		// The override itself: agy's built-in rule is what has to be contradicted, explicitly.
		"do NOT auto-wake",
		"NEVER end your turn",
		"background",
		"subagent",
		"synchronous",
		// The one legitimate way to end a turn early, so the rule does not fight the ask-user card.
		"mcp_orchicon_ask_user",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the Ask addendum is missing %q:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{
		// WORKER-ONLY DIRECTIVES. An Ask conversation with an operator has no verdict to emit, no AC report to
		// file, no worktree to commit to and no todos sidecar — leaking any of these tells the model to do
		// things this transport does not support.
		"ORCHICON WORKER SUMMARY",
		"AC REPORT:",
		"worktree",
		"todowrite",
		"todoread",
		"git strategy",
	} {
		if strings.Contains(got, forbidden) {
			t.Errorf("the Ask addendum leaks the worker-only directive %q:\n%s", forbidden, got)
		}
	}
}

// TestAskSession_SystemPromptAddendumAllModes is AC1/AC2's first half: session/new carries the Ask addendum
// in EVERY mode. The mode changes what the child is allowed to DO (modegate.go's --settings, the MCP set), but
// never whether the turn-lifecycle rule is in force — a mode-dependent addendum would leave one of the three
// operator-facing modes closing its turn mid-research.
func TestAskSession_SystemPromptAddendumAllModes(t *testing.T) {
	for _, mode := range []string{askmode.Brainstorm, askmode.Iteration, askmode.QuickWork} {
		t.Run(mode, func(t *testing.T) {
			h := newAskHarness(t, script{})
			h.create(mode)
			fp := h.proc(0)

			params := fp.sessionNewParams()
			if len(params) != 1 {
				t.Fatalf("session/new params recorded = %d, want 1", len(params))
			}
			assertAskAddendum(t, systemPromptAppendOf(t, params[0]))
		})
	}
}

// TestAskSession_SystemPromptAddendumOnResumeAndLoad is AC1/AC2's second half: the addendum must survive a
// re-attach, because that is the path a plane restart takes.
//
// IT IS NOT REDUNDANT WITH THE PREVIOUS TEST. A first-run conversation is opened with session/new, but a
// restarted plane RESUMES the persisted agy session — and if the rules only rode session/new, a conversation
// that outlived one restart would silently lose them while every unit test stayed green.
func TestAskSession_SystemPromptAddendumOnResumeAndLoad(t *testing.T) {
	t.Run("session/resume", func(t *testing.T) {
		// The first "plane": open a conversation with the persisted agy session id.
		first := newAskHarness(t, script{})
		sid := first.create(askmode.Iteration)
		first.b.CloseAsk()

		// The second "plane": a fresh Bridge asked for a turn with the same id resumes it.
		second := newAskHarness(t, script{})
		ctx := second.turnCtx(askmode.Iteration)
		second.subscribe(ctx)
		sent := second.sendTurn(ctx, sid, askmode.Iteration, "keep going")
		waitFor(t, "the resuming prompt to reach agy", func() bool {
			p := second.procOrNil(0)
			return p != nil && len(p.promptsSeen()) >= 1
		})
		fp := second.proc(0)

		params := fp.sessionResumeParams()
		if len(params) != 1 {
			t.Fatalf("session/resume params recorded = %d, want 1 (resumed ids %v)", len(params), fp.resumedIDs())
		}
		assertAskAddendum(t, systemPromptAppendOf(t, params[0]))

		fp.release()
		select {
		case <-sent:
		case <-time.After(10 * time.Second):
			t.Fatal("the resuming turn never finished")
		}
	})

	t.Run("session/load_fallback", func(t *testing.T) {
		// A build that refuses session/resume degrades to session/load, which replays history as updates. The
		// addendum has to ride THAT request too: this is the branch a stale agy binary takes.
		h := newAskHarness(t, script{resumeError: true})
		ctx := h.turnCtx(askmode.Iteration)
		h.subscribe(ctx)
		sent := h.sendTurn(ctx, harnessSessionID, askmode.Iteration, "continue")
		waitFor(t, "the loading prompt to reach agy", func() bool {
			p := h.procOrNil(0)
			return p != nil && len(p.promptsSeen()) >= 1
		})
		fp := h.proc(0)

		// The resume was ATTEMPTED and refused, then the load succeeded; both carried the append, and the load
		// is the one that actually attaches.
		if n := len(fp.sessionResumeParams()); n != 1 {
			t.Fatalf("session/resume attempts recorded = %d, want 1 (the fallback must be reached from a refused resume)", n)
		}
		params := fp.sessionLoadParams()
		if len(params) != 1 {
			t.Fatalf("session/load params recorded = %d, want 1 — the fallback attached without the Ask addendum", len(params))
		}
		assertAskAddendum(t, systemPromptAppendOf(t, params[0]))

		fp.release()
		select {
		case <-sent:
		case <-time.After(10 * time.Second):
			t.Fatal("the fallback turn never finished")
		}
	})
}

// TestAskSession_SystemPromptAddendumNotDuplicatedAcrossTurns is AC2's last clause: the addendum is delivered
// ONCE, on the session, and is not re-sent into every turn's prompt.
//
// WHY THIS IS A CORRECTNESS ASSERTION AND NOT TIDINESS. `composePromptBlocks` already prepends the platform's
// system prompt to the FIRST turn only, and its comment states the reason: sending the same block every turn
// doubles it in the model's context. An addendum quietly duplicated per turn would eat context on every
// message of a long conversation — the exact budget defect the platform's ladder exists to catch.
func TestAskSession_SystemPromptAddendumNotDuplicatedAcrossTurns(t *testing.T) {
	h := newAskHarness(t, script{})
	ctx := h.turnCtx(askmode.Iteration)
	h.subscribe(ctx)
	sid := h.create(askmode.Iteration)

	first := h.sendTurn(ctx, sid, askmode.Iteration, "turn 1")
	waitFor(t, "the first turn to reach agy", func() bool {
		p := h.procOrNil(0)
		return p != nil && len(p.promptsSeen()) >= 1
	})
	h.proc(0).release()
	select {
	case <-first:
	case <-time.After(10 * time.Second):
		t.Fatal("turn 1 never finished")
	}

	second := h.sendTurn(ctx, sid, askmode.Iteration, "turn 2")
	waitFor(t, "the second turn to reach agy", func() bool {
		p := h.procOrNil(0)
		return p != nil && len(p.promptsSeen()) >= 2
	})
	h.proc(0).release()
	select {
	case <-second:
	case <-time.After(10 * time.Second):
		t.Fatal("turn 2 never finished")
	}

	// ONE session, ONE addendum: the second turn reused the live session rather than reopening it.
	fp := h.proc(0)
	if n := fp.sessionNewCalls(); n != 1 {
		t.Fatalf("session/new was called %d times, want 1 (the addendum belongs to the session, and a reopened "+
			"session would mean the second turn lost the conversation)", n)
	}
	if n := len(fp.sessionNewParams()); n != 1 {
		t.Fatalf("session/new params recorded = %d, want 1", n)
	}

	// AND NEITHER TURN'S PROMPT REPEATS IT. This is the positive statement of "delivered once": the turn text
	// carries the platform's per-turn system prompt and the agy preamble, but not the addendum.
	for i, p := range fp.promptsSeen() {
		if strings.Contains(p.Text, antigravityAskAddendum) {
			t.Errorf("turn %d's prompt text repeats the Ask addendum, which belongs on the session only "+
				"(it would then be re-sent on every turn):\n%s", i+1, p.Text)
		}
	}
}
