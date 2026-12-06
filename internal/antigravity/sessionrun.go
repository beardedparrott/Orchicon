package antigravity

// sessionrun.go — the session LIFECYCLE: spawn → handshake → open/resume → set model → turn loop → finish.
//
// Kept apart from session.go so the queue/abort/transcript logic reads as one thing and the launch
// sequence reads as another; the two have nothing to say to each other beyond the fields they share.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/db"
)

// run spawns the child and drives the session to a terminal turn.
func (s *session) run(ctx context.Context) error {
	// THE INVOCATION IS BUILT BEFORE ANYTHING IS SPAWNED, in exactly one place, so the auth method, the
	// telemetry policy and the (key-free) argv cannot be assembled twice and disagree.
	settings, apiKey, err := s.b.resolveSettings(ctx, s.tenantID)
	if err != nil {
		msg := fmt.Sprintf("antigravity: resolve tenant settings: %v", err)
		s.finish(ctx, false, msg, err)
		return err
	}
	bin, binErr := s.b.resolveBinary()
	if binErr != nil {
		s.finish(ctx, false, binErr.Error(), binErr)
		return binErr
	}
	baseEnv, envCleanup := s.b.childEnv(s.manifest)
	defer envCleanup()

	spec, err := BuildSpawnSpec(bin, settings, apiKey, baseEnv)
	if err != nil {
		msg := authMessage(err)
		s.recordError(msg)
		s.finish(ctx, false, msg, err)
		return err
	}
	s.spec = spec
	// The auth method decides the usage rows' BILLING REGIME (plan quota vs metered), and it is only
	// known here — the mapper is built with the session, before tenant settings are resolved.
	s.mapper.SetAuthMethod(spec.AuthMethod)
	// THE ARGV GUARD RUNS BEFORE THE SPAWN, NOT AFTER. A bypass flag would defeat the whole policy
	// silently, so a spec carrying one fails the execution instead of launching an ungated agent.
	if err := assertNoBypass(spec.Argv); err != nil {
		s.recordError(err.Error())
		s.finish(ctx, false, err.Error(), err)
		return err
	}
	s.b.log.Info("antigravity: launching agy", "execution", s.execID, "spec", loggableSpec(spec),
		"cwd", executionDir(s.manifest), "container", s.b.isContainer(s.manifest))

	// THE MODEL IS RESOLVED BEFORE THE SPAWN so an unusable model_ref fails the execution without paying
	// for a process, a handshake and a session.
	modelID, err := modelIDFor(s.manifest)
	if err != nil {
		s.recordError(err.Error())
		s.finish(ctx, false, err.Error(), err)
		return err
	}
	s.model = modelID

	procSpec := spec.ProcSpec()
	procSpec.ExecID = s.execID
	procSpec.Cwd = executionDir(s.manifest)
	procSpec.ProjectDir = s.manifest.ProjectDir
	procSpec.WorkflowRunID = s.manifest.RuntimeWorkflowID

	client, err := acp.Start(ctx, acp.Config{
		Factory:       s.b.spawnFactory(s.manifest),
		Launch:        acp.LaunchOptions{Binary: spec.Argv[0]},
		Spec:          procSpec,
		Handler:       s.policy,
		AuthMethod:    spec.AuthMethod,
		ClientName:    "orchicon",
		ClientVersion: clientVersion,
		Logger:        s.b.log,
	})
	if err != nil {
		msg := fmt.Sprintf("antigravity spawn failed: %v", authMessage(err))
		s.recordError(msg)
		s.finish(ctx, false, msg, err)
		return err
	}
	s.mu.Lock()
	s.client = client
	s.mu.Unlock()
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), acp.DefaultShutdownGrace+5*time.Second)
		defer cancel()
		_ = client.Close(closeCtx)
	}()

	s.cbs.OnStarted(ctx, s.execID)

	// --- handshake -------------------------------------------------------------------------------
	if _, err := client.Initialize(ctx); err != nil {
		msg := fmt.Sprintf("antigravity handshake failed: %v%s", authMessage(err), s.stderrTail())
		s.recordError(msg)
		s.finish(ctx, false, msg, err)
		return err
	}
	// AUTH IS EXPLICIT, not implied. agy's `initialize` and `session/new` succeed WITHOUT a credential
	// and defer the check to the first model call (docs §3.12), so "session created" must never be read as
	// "signed in". Authenticating here turns a signed-out host into one actionable message up front.
	if err := client.Authenticate(ctx, spec.AuthMethod); err != nil {
		msg := authMessage(err)
		s.recordError(msg)
		s.finish(ctx, false, msg, err)
		return err
	}

	// --- MCP -------------------------------------------------------------------------------------
	servers, mcpErr := s.b.renderACPMCPServers(ctx, s.tenantID, s.manifest, s.b.isContainer(s.manifest))
	if mcpErr != nil {
		s.b.log.Warn("antigravity: MCP resolution failed — the worker runs without its configured MCP servers",
			"execution", s.execID, "error", mcpErr)
	}

	// --- open or resume the conversation ---------------------------------------------------------
	// THE SYSTEM PROMPT TRAVELS HERE, not in the first prompt: `_meta.antigravity.systemPrompt.append` is
	// agy's own mechanism for it (docs §3.7) and it survives a resume, where a first-turn text preamble
	// would not.
	cwd := executionDir(s.manifest)
	addDirs := additionalDirectories(s.manifest)

	var (
		conv  *acp.Session
		state *acp.SessionState
	)
	if s.resumed != "" {
		// THE SINGLE-WRITER CHECK COMES FIRST: binding before the request means a second writer is refused
		// before a prompt can be written onto the same conversation.
		if !s.b.bindSessionID(s.resumed, s.execID) {
			msg := fmt.Sprintf("antigravity: agy session %s is already owned by another live execution — refusing to resume it",
				s.resumed)
			s.recordError(msg)
			s.finish(ctx, false, msg, errors.New(msg))
			return errors.New(msg)
		}
		s.mu.Lock()
		s.sessionID = s.resumed
		s.mu.Unlock()
		s.mapper.BindSessionID(ctx, s.resumed)

		conv, state, err = client.ResumeSession(ctx, s.resumed, acp.LoadParams{
			Cwd:                   cwd,
			MCPServers:            servers,
			AdditionalDirectories: addDirs,
			SystemPromptAppend:    s.systemPrompt(),
		})
		if err != nil {
			// `session/resume` is the PREFERRED call because it replays nothing. Older/!resume builds only
			// offer `session/load`, which replays the whole history as update notifications — the mapper
			// swallows the user chunks, and the agent chunks land in `out`, which is why the fallback is
			// allowed but logged.
			s.b.log.Warn("antigravity: session/resume failed — falling back to session/load (history will replay)",
				"execution", s.execID, "session", s.resumed, "error", authMessage(err))
			conv, state, err = client.LoadSession(ctx, s.resumed, acp.LoadParams{
				Cwd:                   cwd,
				MCPServers:            servers,
				AdditionalDirectories: addDirs,
				SystemPromptAppend:    s.systemPrompt(),
			})
		}
	} else {
		conv, state, err = client.NewSession(ctx, acp.NewSessionParams{
			Cwd:                   cwd,
			MCPServers:            servers,
			AdditionalDirectories: addDirs,
			SystemPromptAppend:    s.systemPrompt(),
		})
	}
	if err != nil {
		msg := fmt.Sprintf("antigravity session open failed: %v%s", authMessage(err), s.stderrTail())
		s.recordError(msg)
		s.finish(ctx, false, msg, err)
		return err
	}
	s.mu.Lock()
	s.conv = conv
	s.mu.Unlock()
	if s.resumed == "" {
		s.mapper.BindSessionID(ctx, conv.ID())
	}

	// --- mode ------------------------------------------------------------------------------------
	// PINNED BEFORE THE MODEL AND BEFORE THE FIRST PROMPT. agy's own default varies by OS (its `auto`
	// mode needs the terminal sandbox: macOS sandbox-exec, Linux user namespaces, Win11 24H2+), so an
	// unpinned session behaves DIFFERENTLY on each platform for the same tenant and the same prompt.
	// Pinning `default` means every gated tool call comes back as a permission request our policy
	// decides, which is the only way a run is the same everywhere. See modepin.go.
	if err := s.pinMode(ctx, conv, state); err != nil {
		msg := fmt.Sprintf("antigravity: could not pin agy's mode to %q: %v", agyPinnedMode, authMessage(err))
		s.recordError(msg)
		s.finish(ctx, false, msg, err)
		return err
	}

	// --- model -----------------------------------------------------------------------------------
	// AN UNKNOWN MODEL FAILS LOUD; IT NEVER FALLS BACK. The tenant chose it, and silently running a
	// different model is a claim about the run that is not true. agy itself refuses an unknown id with
	// -32602 (unknown_model.jsonl), so the message carries agy's own text plus the available ids.
	if id := strings.TrimSpace(s.model); id != "" {
		if err := s.checkModelAvailable(state, id); err != nil {
			msg := err.Error()
			s.recordError(msg)
			s.finish(ctx, false, msg, err)
			return err
		}
		if err := conv.SetModel(ctx, id); err != nil {
			msg := fmt.Sprintf("antigravity: the model %q was refused by agy: %v (available: %s)",
				id, authMessage(err), availableModels(state))
			s.recordError(msg)
			s.finish(ctx, false, msg, err)
			return err
		}
	}

	// --- the update pump -------------------------------------------------------------------------
	// A DEADLOCK GUARD, not an optimisation: the acp session queues updates unboundedly, but the mapper's
	// callbacks (a session store write, a ledger hook) are synchronous, so a pump that stops would hold the
	// events channel and eventually stall the wire once the channel's buffer fills.
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		for u := range conv.Events() {
			s.mapper.Handle(ctx, u)
			s.handled.Add(1)
		}
	}()

	// --- the turn loop ---------------------------------------------------------------------------
	// The goal is the FIRST turn. A resumed follow-up's goal is the follow-up message itself, so the same
	// composition works for both.
	first := queuedTurn{text: composeGoalPrompt(s.manifest), kind: "goal"}
	// THE WALL-CLOCK BUDGET IS ARMED HERE, as an absolute instant derived from wall_clock_seconds. Each
	// turn's prompt is then bounded by that same instant (s.promptContext) — agy honours a cancelled prompt
	// context with `session/cancel`, which is the only lever able to stop a single over-long turn.
	s.armWallClock()
	err = s.driveTurns(ctx, conv, first)

	// Closing the session ends the events channel, so the pump always terminates; wait for it so no update
	// is mapped after OnResult.
	closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = conv.Close(closeCtx)
	select {
	case <-pumpDone:
	case <-time.After(time.Second):
		s.b.log.Warn("antigravity: the update pump did not drain after the session closed", "execution", s.execID)
	}
	return err
}

// maxSummaryContinuations bounds how many times a primary worker execution is re-prompted on the SAME live
// agy session after an end_turn that carried no ORCHICON WORKER SUMMARY. A package var so tests can
// override it.
var maxSummaryContinuations = 2

// maxDenialSteerings bounds how many times Orchicon injects a policy-denial guidance turn when
// PolicyHandler rejected a tool call over ACP (which carries no refusal reason to the model).
var maxDenialSteerings = 6

// formatDenialSteeringPrompt turns one or more PolicyHandler refusal reasons into a constructive
// follow-up turn so the worker understands WHY its tool call was denied and adapts immediately.
func formatDenialSteeringPrompt(denials []string) string {
	var b strings.Builder
	b.WriteString("Your previous tool call was denied by Orchicon's worker boundary policy (ACP only reports a bare failure without the reason):\n")
	for _, d := range denials {
		b.WriteString("- ")
		b.WriteString(d)
		b.WriteString("\n")
	}
	b.WriteString("\nDo not repeat the blocked command or target — improvise a permitted alternative inside the worktree/project (or /tmp/orchicon) and continue completing your task.")
	return b.String()
}

// workerSummaryMarker is the platform's verdict marker (case-insensitive).
const workerSummaryMarker = "ORCHICON WORKER SUMMARY:"

// summaryContinuationPrompt is the follow-up turn sent when a worker ended its turn with no verdict.
const summaryContinuationPrompt = "Your previous turn ended without an ORCHICON WORKER SUMMARY verdict (Orchicon worker runs do not auto-wake after end_turn). " +
	"If you were waiting on background commands, check their status with manage_task now, finish running and verifying tests, " +
	"commit and ship your changes per the project's git strategy, and conclude with AC REPORT: and ORCHICON WORKER SUMMARY: success|failure."

// antigravityWorkerAddendum is appended to a WORKER execution's system prompt (never Ask, never a Q&A
// follow-up). It overrides agy's built-in "end your turn to wait for notifications" rule, which would
// terminate an Orchicon execution: the platform does not auto-wake a session after end_turn.
const antigravityWorkerAddendum = `## Antigravity worker run rules (Orchicon — these override any built-in guidance to "end your turn to wait for notifications")
- Orchicon ACP worker runs do NOT auto-wake after end_turn. Ending your turn terminates this execution immediately and kills every background process.
- NEVER end your turn while run_command background tasks are still running. Wait for and check them with manage_task until they have finished.
- Do not end your turn until tests have completed, your changes are committed, the project's git strategy (PR/merge or local commit) has been executed, and you have emitted "AC REPORT:" and "ORCHICON WORKER SUMMARY: success" or "ORCHICON WORKER SUMMARY: failure".
- Keep your live plan visible with the MCP todowrite / todoread tools (the orchicon-todos server; agy shows them as mcp_orchicon-todos_todowrite / mcp_orchicon-todos_todoread). todowrite replaces the FULL list each call.
- If a command or file operation is denied by Orchicon's worker boundary (for example deleting under ~/$HOME or outside the worktree and /tmp/orchicon), do not repeat the blocked call — adapt your approach inside the worktree or /tmp/orchicon and keep moving.`

// systemPrompt is the text sent as systemPrompt.append: the manifest's prompt plus, for a primary worker
// execution, the Antigravity worker addendum.
func (s *session) systemPrompt() string {
	if s.followUp {
		return s.manifest.SystemPrompt
	}
	if strings.TrimSpace(s.manifest.SystemPrompt) == "" {
		return antigravityWorkerAddendum
	}
	return strings.TrimRight(s.manifest.SystemPrompt, "\n") + "\n\n" + antigravityWorkerAddendum
}

// driveTurns runs the first turn, then every queued turn, until the queue is drained or the turn fails.
func (s *session) driveTurns(ctx context.Context, conv *acp.Session, first queuedTurn) error {
	turn := first
	continuations := 0
	denialSteerings := 0
	for {
		// AN ABORTED SESSION DOES NOT RUN ANOTHER TURN: the queue's contents were queued for a run that a
		// human has since stopped.
		s.mu.Lock()
		aborted := s.aborted
		s.mu.Unlock()
		if aborted {
			s.finishCancelled(ctx)
			return nil
		}

		// EVERY TURN'S PROMPT IS BOUNDED BY THE ONE WALL-CLOCK DEADLINE, derived fresh here so turn N is
		// bounded by the same instant as turn 1 rather than by a deadline that resets each turn.
		// SPEED: the request start is the instant the prompt is handed to agy — stamped BEFORE the call so
		// queueing and prefill are inside the measurement rather than excluded by starting at the first
		// chunk. Cut over per turn: every turn writes its own usage row.
		if s.mapper != nil {
			s.mapper.noteBegin(time.Now())
		}
		promptCtx, cancelPrompt := s.promptContext(ctx)
		res, err := conv.Prompt(promptCtx, []acp.ContentBlock{acp.TextBlock(turn.text)})
		// CAPTURE THE EXPIRY BEFORE RELEASING THE CONTEXT: cancelPrompt() sets context.Canceled, which erases
		// the DeadlineExceeded evidence, and a budget expiry reported as a plain cancellation is exactly the
		// failure mode this whole path exists to avoid.
		wallExpired := s.wallClockExpired(promptCtx)
		cancelPrompt()
		// THE TURN IS ONLY OVER ONCE THE STREAM IS. `session/prompt` returning means agy answered; the
		// updates for that turn travelled AHEAD of the answer on the wire, but the acp client delivers them
		// through a queue pump and this session maps them on its own goroutine. Recording the turn before
		// those are mapped would flush the coalesced parts with nothing in them and lose the assistant text
		// from OnResult — a real, observed failure, not a theoretical one.
		s.settle(conv)
		// The turn is closed either way: usage, coalesced parts and the health signal.
		s.mapper.RecordTurn(ctx, res)

		if err != nil {
			// A WALL-CLOCK EXPIRY IS CHECKED FIRST, from the value captured while the prompt context was still live.
			// Reading only ctx here would report every budget expiry as a plain cancellation
			// (ctx is still live), hiding the fact that the platform's own wall clock ended the run.
			if wallExpired || ctx.Err() != nil {
				reason := s.endReason(ctx, wallExpired)
				s.finish(ctx, false, reason, promptErr(ctx, err))
				return promptErr(ctx, err)
			}
			if s.isAborted() {
				s.finishCancelled(ctx)
				return nil
			}
			msg := fmt.Sprintf("antigravity turn failed: %v%s", authMessage(err), s.stderrTail())
			s.recordError(msg)
			s.finish(ctx, false, msg, err)
			return err
		}

		// A STOP REASON THAT IS NOT end_turn IS A VERDICT ON THE RUN, not a note: "cancelled" from an abort
		// or a policy escape ends the execution as a failure, and any other non-end_turn reason (max_tokens,
		// refusal) ends it with that reason named.
		if res != nil && res.StopReason != "" && res.StopReason != acp.StopReasonEndTurn {
			if res.StopReason == acp.StopReasonCancelled {
				s.finishCancelled(ctx)
				return nil
			}
			msg := stopReasonMessage(res.StopReason)
			s.recordError(msg)
			s.finish(ctx, false, msg, errors.New(msg))
			return errors.New(msg)
		}

		// A POST-HOC POLICY ESCAPE ENDS THE RUN even though the turn itself completed cleanly: the tool the
		// policy would have refused has already run, and continuing would be acting as if it had not.
		if n, why := s.mapper.Violations(); n > 0 {
			msg := fmt.Sprintf("antigravity: the session made a tool call outside the worker policy — %s", why)
			s.recordError(msg)
			s.finish(ctx, false, msg, errors.New(msg))
			return errors.New(msg)
		}

		// THE TURN BOUNDARY IS WHERE THE LADDER IS EVALUATED, and it is the only place it CAN be: agy
		// reports a turn's billed usage together with its stopReason, so before this point no token or cost
		// figure exists. observeTurnBudget folds that usage into the shared accumulator and walks all four
		// dimensions; an abort is terminal, while a warning or a compaction has already been queued into
		// s.turns and is therefore delivered by the popTurn below.
		if reason := s.observeTurnBudget(ctx); reason != "" {
			s.recordError(reason)
			s.finish(ctx, false, reason, errors.New(reason))
			return errors.New(reason)
		}

		// THE TURN BOUNDARY IS WHERE AN INJECTED MESSAGE LANDS: agy defines no way to add one to a running
		// turn, so the queue is read exactly here. Nothing queued means the execution is done.
		next, ok := s.popTurn()
		if !ok {
			if due := s.wallClockDue(); due || ctx.Err() != nil {
				reason := s.endReason(ctx, due)
				s.finish(ctx, false, reason, promptErr(ctx, nil))
				return promptErr(ctx, nil)
			}
			if s.isAborted() {
				s.finishCancelled(ctx)
				return nil
			}
			if s.isFinished() {
				return nil
			}
			// If PolicyHandler rejected one or more tool calls during this turn and the worker ended
			// without concluding, tell it WHY the call was denied (ACP has no reason field on
			// request_permission responses) so it can improvise and continue instead of guessing blind.
			if denials := s.drainPendingDenials(); len(denials) > 0 && !s.followUp &&
				res != nil && res.StopReason == acp.StopReasonEndTurn &&
				denialSteerings < maxDenialSteerings &&
				!strings.Contains(strings.ToUpper(s.mapper.Output()), workerSummaryMarker) {
				denialSteerings++
				steering := formatDenialSteeringPrompt(denials)
				s.b.log.Info("antigravity: steering worker after policy denial",
					"execution", s.execID, "denials", len(denials), "steering", denialSteerings, "max", maxDenialSteerings)
				s.recordPart(ctx, db.SessionPartUserMessage, map[string]any{"text": steering, "source": "policy_denial_guidance"})
				turn = queuedTurn{text: steering, kind: "policy_denial_guidance"}
				continue
			}
			// A PRIMARY WORKER THAT ENDED ITS TURN WITHOUT A VERDICT IS RE-PROMPTED ON THE SAME LIVE
			// SESSION (so backgrounded run_command processes survive and their notifications land in the
			// next turn) — bounded, so a worker that never concludes still terminates.
			if !s.followUp && res != nil && res.StopReason == acp.StopReasonEndTurn &&
				continuations < maxSummaryContinuations &&
				!strings.Contains(strings.ToUpper(s.mapper.Output()), workerSummaryMarker) {
				continuations++
				s.b.log.Info("antigravity: turn ended without a worker summary — continuing on the same session",
					"execution", s.execID, "continuation", continuations, "max", maxSummaryContinuations)
				turn = queuedTurn{text: summaryContinuationPrompt, kind: "summary_continuation"}
				continue
			}
			s.finish(ctx, true, "", nil)
			return nil
		}
		turn = next
	}
}

// isAborted reports whether an abort has been requested.
func (s *session) isAborted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.aborted
}

// finishCancelled reports the terminal result for a cancelled run, naming the reason an abort carried.
func (s *session) finishCancelled(ctx context.Context) {
	reason := s.abortReason()
	if strings.TrimSpace(reason) == "" {
		reason = "execution cancelled"
	}
	s.recordError(reason)
	s.finish(ctx, false, reason, errors.New(reason))
}

// checkModelAvailable pre-validates the model against agy's advertised catalogue.
//
// IT IS A CHEAPER CHECK FIRST, NOT A REPLACEMENT FOR SetModel: the catalogue agy returns lists the
// thinking-level variants (`gemini-3.8-flash-low`), and a tenant's ref names one of those, so a match here
// means the SetModel below will succeed. When the catalogue is EMPTY (a build that does not advertise
// models) the check is skipped and SetModel is the authority.
func (s *session) checkModelAvailable(state *acp.SessionState, id string) error {
	if state == nil || len(state.Models) == 0 {
		return nil
	}
	for _, m := range state.Models {
		if strings.EqualFold(m.ModelID, id) {
			return nil
		}
	}
	// AN EXACT MATCH IS REQUIRED. A case-insensitive one above is the tolerance; a fuzzy or prefix match
	// would silently run a different thinking level than the tenant asked for.
	return fmt.Errorf("antigravity: the model %q is not offered by agy for this account (available: %s)",
		id, availableModels(state))
}

// availableModels renders agy's catalogue for a failure message, bounded so the message stays readable.
func availableModels(state *acp.SessionState) string {
	if state == nil || len(state.Models) == 0 {
		return "agy advertised no model list"
	}
	const max = 10
	ids := make([]string, 0, max)
	for i, m := range state.Models {
		if i >= max {
			ids = append(ids, fmt.Sprintf("… (%d more)", len(state.Models)-max))
			break
		}
		ids = append(ids, m.ModelID)
	}
	return strings.Join(ids, ", ")
}

// promptErr picks the error to report for a turn that ended early: the caller's context error when it has
// one, and otherwise whatever the prompt itself returned.
//
// The prompt's own context is deliberately NOT consulted here — it was released the moment the prompt
// returned, so its error is always context.Canceled and would mask the real cause. The budget's wall-clock
// expiry is tracked separately (wallClockExpired/wallClockDue) since it is the only thing that needs naming.
func promptErr(ctx context.Context, fallback error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fallback
}

// settleUpdateQuiesce is how long an idle stream must stay idle before the turn is treated as fully mapped.
// It is a comparison window, not a timeout: the loop below returns the moment two consecutive samples agree,
// so a normal turn costs one window and a slow disk write costs only as long as the write takes.
var settleUpdateQuiesce = 20 * time.Millisecond

// settleUpdateMax bounds the wait so a wedged pump cannot hang a turn forever.
var settleUpdateMax = 5 * time.Second

// settle waits until every update agy sent BEFORE its prompt answer has been mapped.
//
// WHY A BARRIER IS NEEDED AT ALL, since it is the kind of thing that looks unnecessary until it bites: the
// ACP client hands updates to a per-session queue drained by a pump, and this session maps them on its own
// goroutine (the alternative — mapping inside the prompt call — would block the wire behind a session-store
// write). So `Prompt` can return while an update agy sent earlier is still sitting in that queue. Without this
// wait the turn's coalesced text part flushes empty and `OnResult` reports no output, which is what the tests
// caught.
//
// The two conditions together are what make it correct rather than merely slow:
//
//   - the events channel is empty (nothing is waiting to be taken), AND
//   - the mapper's handled counter has stopped advancing (nothing is mid-Handle).
//
// Both are sampled, and a quiesce window separates "idle for an instant" from "idle". The bound keeps a broken
// client from hanging the run.
func (s *session) settle(conv *acp.Session) {
	if conv == nil {
		return
	}
	deadline := time.Now().Add(settleUpdateMax)
	prev := s.handled.Load()
	stable := 0
	for time.Now().Before(deadline) {
		if len(conv.Events()) == 0 {
			time.Sleep(settleUpdateQuiesce)
			cur := s.handled.Load()
			if cur == prev && len(conv.Events()) == 0 {
				stable++
				if stable >= 1 {
					return
				}
			}
			prev = cur
			stable = 0
			continue
		}
		prev = s.handled.Load()
		stable = 0
		time.Sleep(2 * time.Millisecond)
	}
	s.b.log.Warn("antigravity: the update stream did not settle before the turn closed",
		"execution", s.execID, "handled", s.handled.Load())
}
