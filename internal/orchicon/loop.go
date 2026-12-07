package orchicon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beardedparrott/orchicon/internal/checkpoint"
	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// Loop tuning constants (env-tunable, matching the opencode parity
// surface; defaults below).
const (
	// toolParallelism bounds the tool execution worker pool.
	toolParallelismDefault = 4
	// textStreamingChunkSize / Delay match opencode's emitTextChunked
	// pacing so the runtime session pane renders identically.
	textStreamingChunkSize  = 40
	textStreamingChunkDelay = 60 * time.Millisecond
	// maxToolOutputBytes caps one tool result before it re-enters history
	// (parity with the opencode adapter's context-amplifier guard).
	maxToolOutputBytesDefault = 128 * 1024 // 128 KiB ≈ ~30k tokens
	// toolOutputTruncatedMarker marks a capped tool result.
	toolOutputTruncatedMarker = "\n…[output truncated by Orchicon — use a targeted read/grep on the host or project disk for the full tail]\n"
	// toolResultGrace is the bounded grace for finishing an in-flight tool
	// call on cancellation (no new provider call after it).
	toolResultGrace = 5 * time.Second
)

// lengthContinuationMaxTurns bounds the StopLength continuation budget: two continuation turns (the
// same budget shape as the completion probe in completion.go).
const lengthContinuationMaxTurns = 2

// loopEnv reads an env-tunable integer with a default.
func loopEnvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func toolParallelism() int {
	return loopEnvInt("ORCHICON_SESSION_TOOL_PARALLELISM", toolParallelismDefault)
}

// countToolUse records one emitted tool call for the budget ladder's tool_call_count dimension.
func (s *Session) countToolUse() {
	s.noteMu.Lock()
	s.toolUses++
	s.noteMu.Unlock()
}

// maxOutputTokensEnv / defaultMaxOutputTokens tune the per-turn output cap (the `length`
// stop-reason ceiling).
const defaultMaxOutputTokens = 32768

func maxOutputTokens() int64 {
	if v := os.Getenv("ORCHICON_SESSION_MAX_OUTPUT_TOKENS"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return defaultMaxOutputTokens
}

// turnMaxTokens resolves the per-turn output cap: the model's KNOWN max output (live
// ModelInfo.MaxOutput) when resolved, bounded above by the env-tunable ceiling.
func (s *Session) turnMaxTokens(ctx context.Context) int64 {
	cap := maxOutputTokens()
	if m, _ := s.resolveModelInfo(ctx); m != nil && m.MaxOutput > 0 && m.MaxOutput < cap {
		return m.MaxOutput
	}
	return cap
}

// Run executes the agent turn loop for the session and streams lifecycle callbacks (OnStarted /
// OnText / OnToolCall / OnWrittenFiles / OnResult) with full parity to the opencode adapter.
func (s *Session) Run(ctx context.Context, callbacks scheduler.ExecutionCallbacks) (err error) {
	if callbacks == nil {
		return fmt.Errorf("session: nil callbacks")
	}
	// Per-run lifecycle reset (resume parity): Run is safe to call again on the same session, so each
	// invocation gets a fresh terminal gate, a live done channel, and a clear probe latch.
	s.terminalMu.Lock()
	s.terminalFired = false
	s.terminalMu.Unlock()
	s.noteMu.Lock()
	s.nudgePending = false
	s.nudgeFinished = false
	s.noteMu.Unlock()
	s.doneCh = make(chan struct{})
	// Open (or reopen) the crash-safe transcript FIRST so the panic boundary below can mark the
	// transcript failed while it is still open.
	if s.transcript == nil {
		t, err := s.OpenTranscript()
		if err != nil {
			return fmt.Errorf("session: open transcript: %w", err)
		}
		s.transcript = t
		defer func() {
			if err != nil && s.transcript != nil {
				_ = s.transcript.Append(TransState, map[string]any{"state": "failed"})
			}
			_ = s.transcript.Close()
		}()
	}
	// Panic containment at the session boundary (AC: panic in the loop fails ONLY this execution —
	// never the plane or siblings).
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprintf("session panic recovered: %v\n%s", r, debug.Stack())
			s.log.Error("session panic contained", "execution", s.id, "panic", r)
			_ = s.markState(ctx, "failed")
			if s.transcript != nil {
				_ = s.transcript.Append(TransError, map[string]any{"error": msg})
			}
			s.fireTerminalOnce(callbacks, s.id, false, "panic: "+fmt.Sprint(r))
			err = fmt.Errorf("%w: %v", ErrPanic, r)
		}
	}()
	// Sequence continuation (opt-in, default off): seed the prior session's transcript into this one so
	// the new file is self-contained and replay produces the full prior conversation.
	if s.continuationPath != "" && s.transcript.Seq() == 0 {
		if err := s.transcript.Append(TransSession, map[string]any{"identity": s.identity}); err != nil {
			return fmt.Errorf("session: header: %w", err)
		}
		if err := s.transcript.SeedFrom(s.continuationPath); err != nil {
			s.log.Warn("session: continuation seed failed — starting fresh", "execution", s.id, "error", err)
			// The header is already appended; drop the seeded path so the
			// fresh session proceeds normally.
		} else {
			s.continued = true
		}
		s.continuationPath = "" // seed once — a resume must not re-seed
	}

	// Replay the transcript into history on resume (idempotent: replays
	// only the durable lines; the loop appends fresh events after them).
	if len(s.history) == 0 {
		if evs, lerr := Load(s.TranscriptPath()); lerr == nil && len(evs) > 0 {
			s.replay(evs)
		}
	}

	// Header (first run) or resume marker.
	if s.transcript.Seq() == 0 {
		if err := s.transcript.Append(TransSession, map[string]any{"identity": s.identity}); err != nil {
			return fmt.Errorf("session: header: %w", err)
		}
	}
	callbacks.OnStarted(ctx, s.id)

	// Follow-up mode (ContinueSession): the prior transcript was replayed into history above; append
	// the follow-up question as the user message and run.
	if s.followUp {
		if s.followUpQuestion != "" {
			s.appendUser(TransUserMessage, s.followUpQuestion, "follow_up")
			if err := s.transcript.Append(TransUserMessage, map[string]any{"text": s.followUpQuestion, "source": "follow_up"}); err != nil {
				return err
			}
		}
	} else if s.transcript.Seq() == 1 || s.continued {
		s.appendUser(TransUserMessage, s.identity.Goal, "goal")
		if err := s.transcript.Append(TransUserMessage, map[string]any{"text": s.identity.Goal, "source": "goal"}); err != nil {
			return err
		}
	}

	// Progress monitor (opencode parity): started for the session's lifetime; the monitor's
	// stall/recovered callbacks route advisory signals into nudge interjections and fatal signals.
	go s.pm.run(
		func(execID, reason string) {
			s.handleStallSignal(callbacks, execID, reason)
		},
		func(execID, recovered string) {
			callbacks.OnRecovered(ctx, execID, recovered)
		},
	)
	defer s.pm.close()
	// Session-end latches for the nudge reply watchdog: registered here so EVERY exit path (terminal
	// verdict, transcript-error return, panic, cancellation) stops the watchdog.
	defer s.markNudgeFinished()
	defer s.closeDoneCh()

	// Turn loop — deliberately uncapped (no terminal turn cap; see NOTE
	// below for why the old max_steps guillotine is gone).
	steps := 0
	var lastUsage Usage
	_ = lastUsage // token-growth telemetry (monitor feeds via observeStepFinish)
	for {
		select {
		case <-ctx.Done():
			// Cancellation — OR the wall-clock deadline — leaves the run resumable and makes no further
			// provider call. THE TWO ARE NOT THE SAME REASON and must not share a label: a deadline that
			// reports "cancelled" is indistinguishable from a human stopping the run, which is how a 3600s
			// gate looked like a mysterious cancellation three runs in a row.
			s.recordUndeliveredNudges()
			_ = s.markState(ctx, "cancelled")
			s.markNudgeFinished()
			s.checkpointOnAbort(contextEndReason(ctx))
			s.fireTerminalOnce(callbacks, s.id, false, contextEndReason(ctx))
			s.closeDoneCh()
			return nil
		case <-s.stallCh:
			// Fatal monitor stall (no_progress / liveness timeout): the monitor handler already fired the
			// terminal OnResult and the reconciler's OnStall marked the execution unhealthy.
			s.checkpointOnAbort("stalled")
			_ = s.markState(ctx, "failed")
			s.markNudgeFinished()
			s.closeDoneCh()
			return nil
		default:
		}

		steps++
		// NOTE: there is deliberately NO terminal turn cap here.

		// Build the turn request.
		req := TurnRequest{
			Model:     s.identity.Model,
			System:    s.AssembleSystem(),
			Messages:  s.AssembleMessages(),
			MaxTokens: s.turnMaxTokens(ctx),
			// Stable per-execution session id for OpenCode Zen/Go (D1): the provider requires
			// x-opencode-session per conversation; the session id == execution id.
			SessionID: s.id,
		}
		// Context-window realization (D5, ollama parity): when the live hint resolved (or the work item
		// declared a window), ride it as options.num_ctx on the native /api/chat transport so the server.
		if hint := s.resolveContextWindow(ctx); hint.Ok && hint.Tokens > 0 {
			req.OllamaNumCtx = hint.Tokens
		}
		if s.tools != nil {
			req.Tools = s.tools.Defs()
		}
		// The native memory-note tool is registered by the loop itself (session-scoped, never the MCP
		// registry) — deduped in case a registry already surfaces the same name.
		if !hasToolNamed(req.Tools, memoryNoteToolDef().Name) {
			req.Tools = append(req.Tools, memoryNoteToolDef())
		}
		if s.memStore != nil && s.mp.Enabled {
			for _, d := range memoryToolDefs() {
				if !hasToolNamed(req.Tools, d.Name) {
					req.Tools = append(req.Tools, d)
				}
			}
		}

		// Defense-in-depth (no-tools wire): a provider that reports no tool capability can never drive a
		// session — the loop IS tool calls.
		if len(req.Tools) > 0 && !s.provider.Capabilities().Tools {
			msg := fmt.Sprintf(
				"provider %q (model %q) reports no tool-call capability, but Orchicon sessions are tool-driven — refusing to send a tool-less request (the model would improvise tool calls as plain text). Enable tool support for this provider in Settings → Adapters → Providers, or pick a tool-capable model.",
				s.identity.ProviderID, s.identity.Model)
			_ = s.transcript.Append(TransError, map[string]any{"error": msg})
			_ = s.markState(ctx, "failed")
			s.fireTerminalOnce(callbacks, s.id, false, msg)
			s.markNudgeFinished()
			s.closeDoneCh()
			return nil
		}

		// SPEED: the clock for THIS turn's provider call. It is stamped HERE, at the instant the request is
		// handed to the provider, so queueing and prefill are inside the measurement rather than excluded
		// by starting the clock at the first delta. One turn is one model request, so the clock is a
		// per-turn local and needs no lock — only this goroutine streams the turn.
		var clk speed.Clock
		clk.Begin(time.Now())
		stream, err := s.provider.StreamTurn(ctx, req)
		if err != nil {
			// Pre-stream failure → execution fails (error surfaced).
			msg := fmt.Sprintf("provider stream failed: %v", err)
			_ = s.transcript.Append(TransError, map[string]any{"error": msg})
			_ = s.markState(ctx, "failed")
			s.fireTerminalOnce(callbacks, s.id, false, msg)
			s.markNudgeFinished()
			s.closeDoneCh()
			return nil
		}

		s.noteMu.Lock()
		awaitingProbeBeforeTurn := s.completionProbeAwaiting
		s.noteMu.Unlock()

		text, reasoning, finish, toolCalls, usage, streamErr := s.drain(ctx, callbacks, stream, &clk)
		_ = stream.Close()
		s.pm.observeStepFinish(usage)
		// Classify the isolated turn text for WORKING before falling into StopStop so concatenated
		// prior turns in s.output ("...WORKING" + "WORKING" = "...WORKINGWORKING") can never break
		// the word-boundary check.
		answeredWorking := false
		if awaitingProbeBeforeTurn && len(toolCalls) == 0 {
			if kind, idx := completionProbeReply(text); kind == probeReplyWorking && idx >= 0 {
				answeredWorking = true
				s.noteMu.Lock()
				s.completionProbeAwaiting = false
				s.completionProbeSawReply = false
				s.completionProbeDeferrals = 0
				s.completionProbesSent = 0
				s.noteMu.Unlock()
			}
		}
		// A completed turn is reply evidence ONLY when it carried content: an EMPTY turn (zero deltas —
		// deltas already fired nudgeObserved in drain) proves nothing.
		if len(text) > 0 || len(toolCalls) > 0 || usage.OutputTokens > 0 {
			// A non-empty turn that did NOT answer the outstanding probe (a bare status line) marks SawReply so
			// the gate spends the budget slot instead of deferring forever (probe-loop fix).
			s.noteMu.Lock()
			if s.completionProbeAwaiting {
				s.completionProbeSawReply = true
			}
			s.noteMu.Unlock()
			s.nudgeObserved() // a completed turn is reply evidence (parity: resolveProbe)
		}
		if streamErr != nil {
			msg := fmt.Sprintf("stream error: %v", streamErr)
			s.recordUndeliveredNudges()
			_ = s.transcript.Append(TransError, map[string]any{"error": msg})
			_ = s.markState(ctx, "failed")
			s.fireTerminalOnce(callbacks, s.id, false, msg)
			s.markNudgeFinished()
			s.closeDoneCh()
			return nil
		}
		// Per-turn cache metrics: classify the turn (hit /
		// miss-write / none) and accumulate cached tokens.
		s.recordTurnUsage(usage)
		// Price this turn's LIVE usage for the budget cost gate through the session model's resolved
		// catalog/probe pricing (shared pipeline.
		usage.CostUSD = s.priceUsage(ctx, usage)
		// Prompt size of this request, for the context-editing trigger (same measure compaction uses).
		s.ces.occupancy = usage.InputTokens + usage.CacheReadTokens
		// Per-turn usage emission (D2, opencode step_finish parity).
		if s.usageSink != nil {
			s.usageSink(ctx, usage)
		}

		// Guarded compaction at the quiet turn boundary (D1): fires only on true context-window pressure
		// (live hint), the budget gate, or the turn-count hygiene gate (compact_max_turns.
		if res := s.maybeCompact(ctx, steps, usage); strings.HasPrefix(res, "budget_abort:") {
			s.recordUndeliveredNudges()
			_ = s.transcript.Append(TransError, map[string]any{"error": res})
			_ = s.markState(ctx, "failed")
			s.fireTerminalOnce(callbacks, s.id, false, res)
			s.markNudgeFinished()
			s.closeDoneCh()
			return nil
		}

		// No-progress guard: the time-based progressMonitor (progress.go) owns repetition/no-progress
		// detection with opencode parity — windowed history, reset-on-progress, nudge-first escalation.
		lastUsage = usage

		// The loop dispatches + persists + feeds back tool results ONLY on StopToolUse — under StopStop the
		// calls were counted toward the tool_call_count budget at emission (drain) but never executed.
		if len(toolCalls) > 0 && finish == StopStop {
			s.log.Info("stop reason promoted StopStop → StopToolUse — pending tool calls must execute",
				"execution", s.id, "tool_calls", len(toolCalls))
			finish = StopToolUse
		}

		switch finish {
		case StopToolUse:
			// History parity (BUG-1): the assistant's tool_use message must PRECEDE the tool results in
			// history.
			if len(toolCalls) > 0 {
				// The reasoning goes into the TRANSCRIPT too, not only into the live history: a resumed session
				// rebuilds history from these parts.
				if err := s.transcript.Append(TransToolCall, map[string]any{
					"text": text, "tool_calls": toolCalls, "reasoning": reasoning,
				}); err != nil {
					return err
				}
				s.appendAssistantToolUse(text, toolCalls, reasoning)
				// First executed tool call = the session has demonstrably begun its work, and any pending
				// completion probe / WORKING streak is resolved by real tool progress.
				s.noteMu.Lock()
				s.probeWorkStarted = true
				s.completionProbeAwaiting = false
				s.completionProbeSawReply = false
				s.completionProbeDeferrals = 0
				s.completionProbesSent = 0
				s.consecutiveWorkingReplies = 0
				s.noteMu.Unlock()
				// Execute pending tool calls (parallel where independent),
				// append results to history, drain injection queue, loop.
				// Register the per-round cancel BEFORE observeToolStart so an immediate tool_hang
				// or fatal-stall signal can always interrupt the in-flight tool call.
				toolCtx, toolCancel := context.WithCancel(ctx)
				s.setToolCancel(toolCancel)
				for _, tc := range toolCalls {
					s.pm.observeToolStart(tc.Name)
				}
				results := s.executeToolsWithCtx(ctx, toolCtx, callbacks, toolCalls)
				s.clearToolCancel(toolCancel)
				// Monitor feed (opencode parity): every executed call is observed with its result status; a
				// file-writing call is file progress (resets the advisory windows + repetition history).
				for _, r := range results {
					s.pm.observeToolCall(r.ToolCall.Name, r.ToolCall.ArgsJSON, r.Err != "")
					if r.Err == "" && isFileWritingTool(r.ToolCall.Name) {
						s.pm.observeFileDiff()
					}
				}
				for _, r := range results {
					if err := s.transcript.Append(TransToolResult, r); err != nil {
						return err
					}
				}
				s.appendToolResults(results)
			}
			// KEEP THE LAST N TOOL RESULTS VERBATIM, STUB THE REST.
			//
			// This runs at the TOOL-ROUND boundary rather than on a context-pressure check because the knob
			// is a tool-call count, not a token budget: "keep the last 20 calls" is answerable from the
			// settings and has a steady state, where "clear at 50% of the window" left a large-window model
			// re-sending 100k tokens a turn and never clearing. Placing it here means the window holds a
			// bounded number of payloads, and each round replaces at most the calls that just aged out.
			s.clearConsumedToolResults(ctx)

			// Injection drain between tool rounds: a queued user turn becomes the next user message; the reply
			// streams back into the same session.
			if msgs := s.drainInjectedAll(ctx); len(msgs) > 0 {
				if err := s.appendInjected(msgs); err != nil {
					return err
				}
			}
			continue

		case StopStop:
			// Injection drain at EVERY turn boundary (not just tool rounds): a queued human nudge must be
			// delivered even when the model just produced a text-only turn.
			if msgs := s.drainInjectedAll(ctx); len(msgs) > 0 {
				if onlyBudgetWarnings(msgs) && !s.followUp && s.decisionMarkerPresent() {
					// The worker already signed off: an ADVISORY budget warning must not re-open a finished
					// turn (it would burn budget answering a warning about budget). Drop it and settle.
					s.log.Info("budget warning(s) discarded — worker already signed off",
						"execution", s.id, "count", len(msgs))
				} else {
					if err := s.appendInjected(msgs); err != nil {
						return err
					}
					continue
				}
			}
			// We still fire the terminal OnResult to the follow-up callbacks so the bridge's reply/empty checks
			// work — but this is a no-op callback that NEVER re-terminals the execution row (the execution.
			if s.followUp {
				_ = s.markState(ctx, "done")
				_ = s.transcript.Append(TransFinish, map[string]any{"stop_reason": string(finish)})
				s.fireTerminalOnce(callbacks, s.id, true, "")
				s.markNudgeFinished()
				s.closeDoneCh()
				return nil
			}
			// Success gate (opencode parity — decision-signal guard): a session that ends WITHOUT a real
			// ORCHICON WORKER SUMMARY is not a completed worker.
			if !s.decisionMarkerPresent() {
				// Record the assistant's text turn before appending a continuation/probe user turn so
				// history stays alternating (assistant → user) and the model sees its own reply.
				if text != "" || strings.TrimSpace(reasoning) != "" {
					s.appendAssistantToolUse(text, nil, reasoning)
				}
				if answeredWorking {
					if !s.handleWorkingProbeReply(ctx, callbacks) {
						return nil // repeated WORKING without tool calls — OnResult already fired
					}
					continue
				}
				s.noteMu.Lock()
				started := s.probeWorkStarted
				s.noteMu.Unlock()
				if !started {
					// No work yet (no tool call executed): do NOT probe — the model has not begun, so it cannot be "cut
					// off mid-summary".
					s.log.Info("markerless settle before any tool work — startup guard, continuing without a probe",
						"execution", s.id)
					continue
				}
				if !s.runCompletionProbe(ctx, callbacks) {
					return nil // probe failed the execution — OnResult already fired
				}
				continue
			}
			_ = s.markState(ctx, "done")
			_ = s.transcript.Append(TransFinish, map[string]any{"stop_reason": string(finish)})
			s.fireTerminalOnce(callbacks, s.id, true, "")
			s.markNudgeFinished()
			s.closeDoneCh()
			return nil

		case StopLength:
			// Output-cap continuation (opencode parity — a truncated turn is a RECOVERABLE condition, not a
			// terminal failure): the model hit the per-turn output cap mid-generation.
			if !s.runLengthContinuation(ctx, callbacks) {
				return nil // continuation budget spent — OnResult already fired
			}
			continue

		case StopOther, StopError, StopContentFilter:
			fallthrough
		default:
			// A turn that ended WITHOUT the provider's end-of-response signal is a truncated/aborted response,
			// not a completed one.
			msg := fmt.Sprintf("model terminated with stop reason %q", finish)
			s.recordUndeliveredNudges()
			_ = s.transcript.Append(TransError, map[string]any{"error": msg})
			_ = s.markState(ctx, "failed")
			s.fireTerminalOnce(callbacks, s.id, false, msg)
			s.markNudgeFinished()
			s.closeDoneCh()
			return nil
		}
	}
}

// checkNoProgress was REMOVED (opencode parity): the time-based progressMonitor (progress.go) owns
// repetition/no-progress detection with windowed history, reset-on-progress.

func (s *Session) setToolCancel(fn context.CancelFunc) {
	s.toolCancelMu.Lock()
	s.toolCancel = fn
	s.toolHangCancelled = false
	s.toolCancelMu.Unlock()
}

func (s *Session) clearToolCancel(fn context.CancelFunc) {
	if fn != nil {
		fn()
	}
	s.toolCancelMu.Lock()
	s.toolCancel = nil
	s.toolHangCancelled = false
	s.toolCancelMu.Unlock()
}

func (s *Session) cancelInFlightTools(fromToolHang bool) bool {
	s.toolCancelMu.Lock()
	fn := s.toolCancel
	if fromToolHang && fn != nil {
		s.toolHangCancelled = true
	}
	s.toolCancelMu.Unlock()
	if fn != nil {
		fn()
		return true
	}
	return false
}

func (s *Session) wasToolHangCancelled() bool {
	s.toolCancelMu.Lock()
	v := s.toolHangCancelled
	s.toolCancelMu.Unlock()
	return v
}

// handleStallSignal is the monitor's onStall callback (opencode parity, nudge-first routing): a
// FATAL stall (no_progress) surfaces the stall, cancels any in-flight tool, and fires the terminal
// OnResult(false). A tool_hang advisory cancels the hung tool call's context immediately so
// executeTools unblocks and the session receives the cancelled tool result + redirect nudge.
func (s *Session) handleStallSignal(callbacks scheduler.ExecutionCallbacks, execID, reason string) {
	if isFatalStall(reason) {
		callbacks.OnStall(context.Background(), execID, reason, true)
		// Terminal verdict (opencode finish(false, reason) parity): the reconciler's OnStall already
		// flipped the execution unhealthy. Enqueue stallCh BEFORE cancelling in-flight tools so the
		// turn loop immediately observes <-s.stallCh the instant executeTools unblocks.
		if s.fireTerminalOnce(callbacks, execID, false, reason) {
			select {
			case s.stallCh <- reason:
			default:
			}
		}
		s.cancelInFlightTools(false)
		return
	}
	toolName, isToolHang := strings.CutPrefix(reason, "stalled:tool_hang:")
	// Advisory: surface the notice, then nudge-first.
	callbacks.OnStall(context.Background(), execID, reason, false)
	now := time.Now()
	s.noteMu.Lock()
	budgetSpent := s.nudgesSent >= s.nudgeMaxVal
	inCooldown := !isToolHang && now.Sub(s.lastNudgeAt) < s.nudgeCooldownVal
	s.noteMu.Unlock()
	if budgetSpent || inCooldown {
		if budgetSpent {
			// Nudge budget spent and the pattern persists — escalate to a fatal stall (opencode parity: "the
			// worker has had its nudges and has not broken the pattern").
			esc := reason + ":nudge_budget_spent"
			s.log.Warn("native session: advisory stall escalated after nudge budget spent",
				"execution", execID, "reason", reason, "nudges", s.nudgesSent, "max", s.nudgeMaxVal)
			callbacks.OnStall(context.Background(), execID, esc, true)
			if s.fireTerminalOnce(callbacks, execID, false, esc) {
				select {
				case s.stallCh <- esc:
				default:
				}
			}
			s.cancelInFlightTools(false)
		}
		return
	}
	s.noteMu.Lock()
	s.nudgesSent++
	s.lastNudgeAt = now
	idx := s.nudgesSent - 1
	s.noteMu.Unlock()
	if idx >= len(stallNudgeMessages) {
		idx = len(stallNudgeMessages) - 1
	}
	msg := stallNudgeMessages[idx]
	source := "nudge"
	if isToolHang {
		msg = toolHangRedirectMessage(toolName, s.pm.w.toolHang)
		source = "tool_hang_redirect"
	}
	s.log.Info("native session: advisory stall — nudging live session",
		"execution", execID, "reason", reason, "nudge", s.nudgesSent, "max", s.nudgeMaxVal)
	s.queueInjectedRecorded(msg, injectSourceNudge)
	s.noteMu.Lock()
	s.nudgePending = true
	s.noteMu.Unlock()
	_ = s.transcript.Append(TransUserMessage, map[string]any{"text": msg, "source": source})
	if isToolHang {
		// Interrupt the hung tool call AFTER queueing the redirect so the turn loop sees the
		// redirect deterministically on drainInjectedAll the moment executeTools returns.
		s.cancelInFlightTools(true)
	}
	// Nudge reply-window enforcement (opencode parity — the probe deadline): a nudged session must
	// ANSWER within the window.
	if s.nudgeReplyWindowVal <= 0 {
		return
	}
	window := s.nudgeReplyWindowVal
	go func() {
		timer := time.NewTimer(window)
		defer timer.Stop()
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-timer.C:
				s.noteMu.Lock()
				// Session end always wins over the watchdog: a finished
				// session never escalates through the reply window.
				pending := s.nudgePending && !s.nudgeFinished
				s.noteMu.Unlock()
				if pending {
					s.log.Warn("native session: nudge reply window elapsed with no response — escalating fatal",
						"execution", execID, "window", window)
					s.cancelInFlightTools(false)
					esc := "stalled:no_file_progress:liveness_probe_no_response"
					callbacks.OnStall(context.Background(), execID, esc, true)
					if s.fireTerminalOnce(callbacks, execID, false, esc) {
						select {
						case s.stallCh <- esc:
						default:
						}
					}
				}
				return
			case <-tick.C:
				s.noteMu.Lock()
				pending := s.nudgePending
				finished := s.nudgeFinished
				s.noteMu.Unlock()
				if finished || !pending {
					return // the nudged turn replied — probe cleared
				}
			case <-s.doneCh:
				return
			}
		}
	}()
}

// fireTerminalOnce delivers the terminal OnResult exactly once per session (the monitor goroutine
// and the turn loop both own terminal paths — opencode parity: finish() is first-arrival-wins).
func (s *Session) fireTerminalOnce(callbacks scheduler.ExecutionCallbacks, execID string, succeeded bool, reason string) bool {
	s.terminalMu.Lock()
	if s.terminalFired {
		s.terminalMu.Unlock()
		return false
	}
	s.terminalFired = true
	s.terminalMu.Unlock()
	callbacks.OnResult(context.Background(), execID, succeeded, s.output.String(), reason)
	return true
}

// Now: - completionProbeAwaiting clears only when the reply carries the decision marker or the
// WORKING token (completionProbeReply).
func (s *Session) nudgeObserved() {
	s.noteMu.Lock()
	s.nudgePending = false
	// A completed turn is reply evidence only when it ANSWERS the probe: the marker (the sign-off) or
	// the WORKING token (an explicit continue).
	if s.completionProbeAwaiting {
		if kind, idx := completionProbeReply(s.output.String()); kind != probeReplyNone && idx >= 0 {
			s.completionProbeAwaiting = false
			s.completionProbeSawReply = false
			s.completionProbeDeferrals = 0
			if kind == probeReplyWorking {
				// WORKING: the model is mid-task and was told it will be left alone.
				s.completionProbesSent = 0
			}
		}
	}
	s.noteMu.Unlock()
}

// markNudgeFinished latches session end so the reply watchdog stops.
func (s *Session) markNudgeFinished() {
	s.noteMu.Lock()
	s.nudgeFinished = true
	s.noteMu.Unlock()
}

// closeDoneCh closes the done channel (idempotent) so the nudge reply
// watchdog exits instead of leaking past session end.
func (s *Session) closeDoneCh() {
	if s.doneCh == nil {
		return
	}
	select {
	case <-s.doneCh:
	default:
		close(s.doneCh)
	}
}

// runLengthContinuation interjects ONE continuation turn when the model hit the output cap
// mid-generation (StopLength), up to a bounded budget.
func (s *Session) runLengthContinuation(ctx context.Context, callbacks scheduler.ExecutionCallbacks) bool {
	if s.lengthContinuationsSent >= lengthContinuationMaxTurns {
		msg := fmt.Sprintf("model terminated with stop reason \"length\" — output-cap continuation budget of %d spent", lengthContinuationMaxTurns)
		_ = s.transcript.Append(TransError, map[string]any{"error": msg})
		_ = s.markState(ctx, "failed")
		s.fireTerminalOnce(callbacks, s.id, false, msg)
		s.markNudgeFinished()
		s.closeDoneCh()
		return false
	}
	s.lengthContinuationsSent++
	msg := "Your previous response was cut off by the output limit. Continue EXACTLY where you stopped — do not restart, do not repeat what you already wrote. If you were mid-thought, continue it; if the turn is effectively done, deliver the final ORCHICON WORKER SUMMARY now."
	s.appendUser(TransUserMessage, msg, "length_continuation")
	if err := s.transcript.Append(TransUserMessage, map[string]any{"text": msg, "source": "length_continuation"}); err != nil {
		msg := fmt.Sprintf("length continuation transcript append failed: %v", err)
		_ = s.markState(ctx, "failed")
		s.fireTerminalOnce(callbacks, s.id, false, msg)
		s.markNudgeFinished()
		s.closeDoneCh()
		return false
	}
	s.log.Info("native session: StopLength — sending continuation turn",
		"execution", s.id, "continuation", s.lengthContinuationsSent, "max", lengthContinuationMaxTurns)
	return true
}

// drain reads the turn stream until Finish, mapping every event type onto callbacks (no silent gaps).
//
// `clk` receives the instants observed while draining — the request start is already stamped by the
// caller — so the returned Usage carries how FAST the turn was as well as what it cost.
// clockNow reads the session's notion of "now", honouring the test seam.
func (s *Session) clockNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Session) drain(ctx context.Context, callbacks scheduler.ExecutionCallbacks, stream TurnStream, clk *speed.Clock) (string, string, StopReason, []ToolCall, Usage, error) {
	var text strings.Builder
	var reasoning strings.Builder
	var finish StopReason
	var usage Usage
	var calls []ToolCall
	inflight := map[int]*ToolCall{} // index → in-flight call

	for {
		ev, ok, err := stream.Next(ctx)
		if err != nil {
			return text.String(), reasoning.String(), finish, calls, usage, err
		}
		if !ok {
			break
		}
		switch e := ev.(type) {
		case TextDelta:
			text.WriteString(e.Text)
			s.output.WriteString(e.Text)
			s.pm.observeText()
			clk.Token(s.clockNow()) // generated output: the first one is time-to-first-token
			// Only REAL content is reply evidence: an empty-text delta (providers emit these as keep-alives /
			// turn boundaries) proves nothing.
			if e.Text != "" {
				s.nudgeObserved() // continued output = the nudged turn replied
			}
			s.emitTextChunked(ctx, callbacks, e.Text)
			_ = s.transcript.Append(TransText, map[string]any{"text": e.Text})
		case ReasoningDelta:
			reasoning.WriteString(e.Text)
			// Parity: reasoning is emitted via a {"kind":"reasoning"} JSON wrapper for display, AND accumulated
			// into the assistant message (appendAssistantToolUse) so a provider that demands it back receives.
			s.pm.observeText()
			s.nudgeObserved()
			// Reasoning is generated output too: a model that thinks before it speaks still produced its first
			// token here, and measuring TTFT from the first VISIBLE text would overstate prefill.
			clk.Token(s.clockNow())
			payload := map[string]any{"kind": "reasoning", "text": e.Text}
			callbacks.OnText(ctx, s.id, mustJSON(payload))
			_ = s.transcript.Append(TransReasoning, map[string]any{"text": e.Text})
		case ToolCallStart:
			inflight[e.Index] = &ToolCall{Index: e.Index, ToolCallID: e.ToolCallID, Name: e.Name}
		case ToolCallDelta:
			if tc, ok := inflight[e.Index]; ok {
				tc.ArgsJSON += e.ArgsJSONDelta
				clk.Token(s.clockNow()) // streamed tool-call arguments are generated output
			}
		case ToolCallEnd:
			// Complete: promoted to the turn's pending set and counted toward the tool_call_count budget
			// dimension AT EMISSION (opencode evtToolUse parity).
			if tc, ok := inflight[e.Index]; ok {
				calls = append(calls, *tc)
				s.countToolUse()
				delete(inflight, e.Index)
			}
		case ToolCall:
			// Already-complete tool call event.
			calls = append(calls, e)
			s.countToolUse()
			clk.Token(s.clockNow()) // a tool call issued is generated output
		case StreamError:
			return text.String(), reasoning.String(), finish, calls, usage, e.Err
		case Finish:
			finish = e.StopReason
			usage = e.Usage
		}
	}
	// The stream ended: stamp the completion instant. When nothing was ever streamed FirstToken stays
	// zero, so the clock records a completion time and NULL speed columns instead of a fabricated zero.
	usage.Timing = applyServerTiming(clk.Done(s.clockNow()), usage)
	return text.String(), reasoning.String(), finish, calls, usage, nil
}

// applyServerTiming overlays provider-reported prefill/decode durations onto client-observed
// marks when available, anchored at m.Start.
func applyServerTiming(m speed.Marks, u Usage) speed.Marks {
	if m.Start.IsZero() || (u.ServerPrefill <= 0 && u.ServerDecode <= 0) {
		return m
	}
	if u.ServerPrefill > 0 {
		m.FirstToken = m.Start.Add(u.ServerPrefill)
	}
	if u.ServerDecode > 0 {
		m.Streaming = u.ServerDecode
		if m.FirstToken.IsZero() {
			// Server reported decode without prefill (e.g. full prompt cache hit): anchor
			// FirstToken before LastToken so speed.Measure still computes DecodeMs.
			if !m.LastToken.IsZero() && m.LastToken.Sub(m.Start) >= u.ServerDecode {
				m.FirstToken = m.LastToken.Add(-u.ServerDecode)
			} else {
				m.FirstToken = m.Start
			}
		}
		if m.LastToken.IsZero() || m.LastToken.Before(m.FirstToken.Add(u.ServerDecode)) {
			m.LastToken = m.FirstToken.Add(u.ServerDecode)
		}
	}
	return m
}

// hasToolNamed reports whether a tool definition list already carries a name (used to dedupe the
// loop-registered native tools against the MCP registry surface).
func hasToolNamed(defs []ToolDef, name string) bool {
	for _, d := range defs {
		if d.Name == name {
			return true
		}
	}
	return false
}

// nativeToolName reports whether a call targets a loop-registered session-scoped tool (handled
// here, never routed to the registry).
func nativeToolName(name string) bool {
	return name == "todowrite" || name == memoryNoteToolDef().Name || isMemoryTool(name)
}

// stashMutableToolCall folds a turn's tool calls into the session's mutable zone state
// D2): the latest todowrite payload is stashed for the todo digest.
func (s *Session) stashMutableToolCall(calls []ToolCall) {
	for _, c := range calls {
		switch c.Name {
		case "todowrite":
			var probe todoDigestArgs
			if err := json.Unmarshal([]byte(c.ArgsJSON), &probe); err != nil || probe.Todos == nil {
				continue
			}
			s.noteMu.Lock()
			s.latestTodos = append([]byte(nil), c.ArgsJSON...)
			s.noteMu.Unlock()
		case "orchicon_memory_note":
			var a struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal([]byte(c.ArgsJSON), &a); err == nil {
				s.AddMemoryNote(a.Text)
			}
		}
	}
}

// executeTools runs the turn's tool calls (parallel where independent — same-turn calls are
// independent by construction) with a bounded worker pool.
func (s *Session) executeTools(ctx context.Context, callbacks scheduler.ExecutionCallbacks, calls []ToolCall) []toolResult {
	return s.executeToolsWithCtx(ctx, ctx, callbacks, calls)
}

// executeToolsWithCtx runs the turn's tool calls with a separate per-round toolCtx so the
// tool_hang watchdog can cancel a hung tool call without cancelling the session ctx.
func (s *Session) executeToolsWithCtx(ctx, toolCtx context.Context, callbacks scheduler.ExecutionCallbacks, calls []ToolCall) []toolResult {
	results := make([]toolResult, len(calls))
	// Mutable-zone state capture: the latest todowrite payload and memory notes are
	// folded into the session BEFORE the calls execute.
	s.stashMutableToolCall(calls)
	var pending []int // indices routed to the registry
	for i, c := range calls {
		if nativeToolName(c.Name) {
			var out string
			var execErr error
			if isMemoryTool(c.Name) {
				out, execErr = s.execMemoryTool(toolCtx, c.Name, c.ArgsJSON)
			}
			if execErr != nil {
				results[i] = toolResult{ToolCall: c, Err: execErr.Error()}
			} else {
				if out == "" {
					out = `{"ok":true}`
				}
				results[i] = toolResult{ToolCall: c, Output: out}
			}
			callbacks.OnToolCall(ctx, s.id, c.Name, []byte(c.ArgsJSON), []byte(out))
			continue
		}
		pending = append(pending, i)
	}
	if s.tools == nil {
		for _, i := range pending {
			results[i] = toolResult{ToolCall: calls[i], Err: "tool registry not configured"}
		}
		return results
	}
	par := toolParallelism()
	if par < 1 {
		par = 1
	}
	sem := make(chan struct{}, par)
	var wg sync.WaitGroup
	for _, i := range pending {
		c := calls[i]
		wg.Add(1)
		go func(i int, c ToolCall) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			// Per-call panic containment (tool-suite tests inject panics).
			defer func() {
				if r := recover(); r != nil {
					results[i] = toolResult{ToolCall: c, Err: fmt.Sprintf("tool %q panicked: %v", c.Name, r)}
				}
			}()
			out, err := s.tools.Execute(toolCtx, c.Name, c.ArgsJSON)
			if err != nil {
				errText := err.Error()
				if toolCtx.Err() != nil && ctx.Err() == nil && s.wasToolHangCancelled() {
					errText = fmt.Sprintf("cancelled: tool %q exceeded tool-hang window — aborting this tool call and continuing the session", c.Name)
					callbacks.OnToolCall(ctx, s.id, c.Name, []byte(c.ArgsJSON), []byte(errText))
				}
				results[i] = toolResult{ToolCall: c, Err: errText}
				return
			}
			// Diff-pipeline ledger hook (native-loop file-edit gap): fired once per COMPLETED registry result
			// with the PRE-cap output (the cap may splice the file_edits payload tail out of a huge.
			if s.fileEdits != nil {
				var inputMap map[string]any
				if err := json.Unmarshal([]byte(c.ArgsJSON), &inputMap); err != nil || inputMap == nil {
					inputMap = map[string]any{}
				}
				s.fileEdits(ctx, s.id, s.identity.TenantID, s.execDir, c.Name, inputMap, out)
			}
			capped := capToolOutput(out, s.execDir, s.id, c.ToolCallID, s.maxToolOutputBytes())
			results[i] = toolResult{ToolCall: c, Output: capped}
			// OnToolCall parity (output capped).
			callbacks.OnToolCall(ctx, s.id, c.Name, []byte(c.ArgsJSON), []byte(capped))
			// Artifact parity for write/write_artifact tools.
			if isWriteTool(c.Name) {
				path, content, ok := parseArtifactInput(c.Name, c.ArgsJSON)
				if ok {
					callbacks.OnArtifact(ctx, s.id, path, artifactTypeFromPath(path), content)
				}
			}
			if isFileWritingTool(c.Name) {
				if path, ok := filePathFromArgs(c.ArgsJSON); ok {
					s.markWritten(path)
				}
			}
		}(i, c)
	}
	wg.Wait()
	if len(s.writtenList()) > 0 {
		callbacks.OnWrittenFiles(ctx, s.id, s.writtenList())
	}
	return results
}

// toolResult is one tool execution outcome.
type toolResult struct {
	ToolCall ToolCall `json:"tool_call"`
	Output   string   `json:"output"`
	Err      string   `json:"error,omitempty"` // "" on success
}

// This is the assistant tool_use message that MUST precede the tool results in history (BUG-1 —
// provider parity).
func (s *Session) appendAssistantToolUse(text string, calls []ToolCall, reasoning string) {
	msg := Message{Role: RoleAssistant}
	if text != "" {
		msg.Content = append(msg.Content, Content{Text: &text})
	}
	for _, c := range calls {
		use := &ContentToolUse{ToolCallID: c.ToolCallID, Name: c.Name, ArgsJSON: c.ArgsJSON}
		msg.Content = append(msg.Content, Content{ToolUse: use})
	}
	// THE REASONING MUST RIDE THE ASSISTANT MESSAGE, and omitting it is a hard provider failure.
	if strings.TrimSpace(reasoning) != "" {
		if len(msg.Content) == 0 {
			// A round that produced ONLY reasoning still has to exist as a message for the provider to
			// receive that reasoning back.
			msg.Content = append(msg.Content, Content{Text: strPtrEmpty()})
		}
		r := reasoning
		msg.Content[0].Reasoning = &r
	}
	s.history = append(s.history, msg)
}

// appendToolResults appends tool results to history as RoleTool messages, merging consecutive tool
// messages (parity with the Anthropic client's tool-role merge).
func (s *Session) appendToolResults(results []toolResult) {
	merged := Message{Role: RoleTool}
	for _, r := range results {
		content := r.Output
		isErr := r.Err != ""
		if isErr {
			content = r.Err
		}
		merged.Content = append(merged.Content, Content{
			ToolResult: &ContentToolResult{ToolCallID: r.ToolCall.ToolCallID, Content: content, IsError: isErr},
		})
	}
	s.history = append(s.history, merged)
}

// appendUser appends a user message to history.
func (s *Session) appendUser(kind, text, source string) {
	s.history = append(s.history, Message{Role: RoleUser, Content: []Content{{Text: &text}}})
}

// emitTextChunked streams text to OnText in 40-char/60ms chunks (parity
// with opencode's emitTextChunked), honoring cancellation.
func (s *Session) emitTextChunked(ctx context.Context, callbacks scheduler.ExecutionCallbacks, text string) {
	if text == "" {
		return
	}
	for i := 0; i < len(text); i += textStreamingChunkSize {
		select {
		case <-ctx.Done():
			return
		default:
		}
		end := i + textStreamingChunkSize
		if end > len(text) {
			end = len(text)
		}
		callbacks.OnText(ctx, s.id, text[i:end])
		if end < len(text) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(textStreamingChunkDelay):
			}
		}
	}
}

// markState writes a lifecycle state marker (fsync'd).
func (s *Session) markState(ctx context.Context, state string) error {
	return s.transcript.Append(TransState, map[string]any{"state": state})
}

// replay rebuilds history from the durable transcript (resume path).
func (s *Session) replay(evs []replayEvent) {
	for _, e := range evs {
		switch e.Type {
		case TransUserMessage:
			var d struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Data, &d)
			if d.Text != "" {
				s.appendUser(TransUserMessage, d.Text, "replay")
			}
		case TransText:
			var d struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Data, &d)
			// Reassembled from chunks; the output buffer holds the full text.
			s.output.WriteString(d.Text)
		case TransToolCall:
			// Rebuild the assistant's tool_use turn (BUG-1 parity): the accumulated text + one ToolUse block
			// per call. This message MUST precede the following TransToolResult lines in history.
			var d struct {
				Text      string     `json:"text"`
				ToolCalls []ToolCall `json:"tool_calls"`
				// Reasoning is replayed too.
				Reasoning string `json:"reasoning,omitempty"`
			}
			_ = json.Unmarshal(e.Data, &d)
			if d.Text != "" {
				s.output.WriteString(d.Text)
			}
			s.appendAssistantToolUse(d.Text, d.ToolCalls, d.Reasoning)
		case TransToolResult:
			var d struct {
				ToolCall ToolCall `json:"tool_call"`
				Output   string   `json:"output"`
				Err      string   `json:"error,omitempty"`
			}
			_ = json.Unmarshal(e.Data, &d)
			merged := Message{Role: RoleTool}
			merged.Content = append(merged.Content, Content{
				ToolResult: &ContentToolResult{
					ToolCallID: d.ToolCall.ToolCallID,
					// Replay-time cap (2026-09-09 follow-up bloat fix, exec 01M23KR5AAR2GQXS42XSZBZ5QX): a tool result
					// is capped at LIVE-time (capToolOutput.
					Content: capReplayToolOutput(d.Output), IsError: d.Err != "",
				},
			})
			s.history = append(s.history, merged)
		}
	}
}

// --- injection queue -----------------------------------------------------

// Injection sources. Every queued mid-run user turn carries the origin it is mirrored with into the
// transcript (and, through sessionPartsRecorder, into db.SessionPartUserMessage): the clients render
// "budget_warning" the same way the opencode adapter's parts do.
const (
	injectSourceHuman         = "human"
	injectSourceBudgetWarning = "budget_warning"
	injectSourceNudge         = "nudge"
)

// injectedMsg is one queued mid-run user turn.
//
// recorded=true means the transcript part was already written at QUEUE time (the stall nudge, which
// operators must see immediately): the drain then appends to history only and never writes a second
// part. Budget warnings are recorded=false so their TransUserMessage lands at DRAIN time — after
// appendToolResults — which keeps both live history and the resumed replay at
// assistant(tool_use) → tool(tool_result) → user(budget_warning).
type injectedMsg struct {
	text, source string
	recorded     bool
}

// injected holds queued mid-run user turns (SendExecutionMessage + budget warnings + stall nudges).
type injected struct {
	mu   sync.Mutex
	msgs []injectedMsg
}

// queueInjected queues a mid-run human message (SendExecutionMessage).
func (s *Session) queueInjected(msg string) {
	s.enqueueInjected(injectedMsg{text: msg, source: injectSourceHuman})
}

// queueInjectedWithSource queues a message to be recorded in the transcript with the given source at
// drain time.
func (s *Session) queueInjectedWithSource(msg, source string) {
	s.enqueueInjected(injectedMsg{text: msg, source: source})
}

// queueInjectedRecorded queues a message whose transcript part was ALREADY written at queue time.
func (s *Session) queueInjectedRecorded(msg, source string) {
	s.enqueueInjected(injectedMsg{text: msg, source: source, recorded: true})
}

func (s *Session) enqueueInjected(m injectedMsg) {
	if s.inj == nil {
		s.inj = &injected{}
	}
	s.inj.mu.Lock()
	s.inj.msgs = append(s.inj.msgs, m)
	s.inj.mu.Unlock()
}

// drainInjectedAll pops ALL queued injected messages in order (called at every turn boundary and
// terminal path — a burst is delivered together, never one per round).
func (s *Session) drainInjectedAll(ctx context.Context) []injectedMsg {
	if s.inj == nil {
		return nil
	}
	s.inj.mu.Lock()
	defer s.inj.mu.Unlock()
	if len(s.inj.msgs) == 0 {
		return nil
	}
	msgs := s.inj.msgs
	s.inj.msgs = nil
	return msgs
}

// appendInjected appends each queued message to history AND (unless its part was already written at
// queue time) to the transcript, carrying its own source.
func (s *Session) appendInjected(msgs []injectedMsg) error {
	for _, m := range msgs {
		s.appendUser(TransUserMessage, m.text, m.source)
		if m.recorded {
			continue // the transcript part was written when the message was queued
		}
		if err := s.transcript.Append(TransUserMessage, map[string]any{"text": m.text, "source": m.source}); err != nil {
			return err
		}
	}
	return nil
}

// onlyBudgetWarnings reports whether every queued entry is an advisory budget warning (and there is
// at least one). Used on StopStop to decide whether a finished worker must be re-opened.
func onlyBudgetWarnings(msgs []injectedMsg) bool {
	for _, m := range msgs {
		if m.source != injectSourceBudgetWarning {
			return false
		}
	}
	return len(msgs) > 0
}

// recordUndeliveredNudges drains any still-queued nudges on a terminal exit path and records a
// VISIBLE error transcript part naming the dropped message(s).
//
// Budget warnings are filtered out: a warning queued on the turn that ended the session is advisory,
// and reporting it as a dropped nudge would tell the operator something false.
func (s *Session) recordUndeliveredNudges() []string {
	drained := s.drainInjectedAll(context.Background())
	msgs := make([]string, 0, len(drained))
	for _, m := range drained {
		if m.source == injectSourceBudgetWarning {
			continue
		}
		msgs = append(msgs, m.text)
	}
	if len(msgs) == 0 {
		return nil
	}
	errMsg := fmt.Sprintf("queued nudge(s) not delivered — execution ended before it could be answered (%d dropped: %q)", len(msgs), strings.Join(msgs, "; "))
	_ = s.transcript.Append(TransError, map[string]any{"error": errMsg})
	s.log.Warn("native session: dropped queued nudges at terminal exit", "execution", s.id, "dropped", len(msgs))
	return msgs
}

// --- written-files tracking ----------------------------------------------

// markWritten records a written file path (deduped).
func (s *Session) markWritten(path string) {
	s.writtenMu.Lock()
	defer s.writtenMu.Unlock()
	if s.writtenSet == nil {
		s.writtenSet = map[string]bool{}
	}
	if !s.writtenSet[path] {
		s.writtenSet[path] = true
		s.writtenPaths = append(s.writtenPaths, path)
	}
}

// writtenList returns the deduped written paths (sorted for determinism).
func (s *Session) writtenList() []string {
	s.writtenMu.Lock()
	defer s.writtenMu.Unlock()
	out := append([]string(nil), s.writtenPaths...)
	return out
}

// --- helpers -------------------------------------------------------------

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// toolOutputHeadTailMarker is the head+tail truncation marker (opencode parity).
const toolOutputHeadTailMarker = "\n…[output truncated by Orchicon — head+tail shown, full payload on disk]\n"

// toolOutputOffloadRatio is the head:tail split of the cap (opencode parity): the decision part
// outweighs the error tail.
const toolOutputOffloadRatio = 2

// maxToolOutputBytes resolves the per-tool-result cap, in precedence order:
//
//  1. the OPERATOR'S SETTING (tenant settings → ExecutionManifest.MaxToolOutputBytes), delivered per
//     execution in the manifest;
//  2. the ORCHICON_MAX_TOOL_OUTPUT_BYTES env var (dev / air-gapped override);
//  3. the built-in default.
//
// The manifest comes FIRST so the Settings value and the adapters cannot disagree — both engines resolve
// from the same field. This is the single largest lever on per-turn context: every byte kept here is
// re-sent on EVERY subsequent turn.
func (s *Session) maxToolOutputBytes() int {
	if s != nil && s.maxToolOutputVal > 0 {
		return s.maxToolOutputVal
	}
	return maxToolOutputBytesFromEnv()
}

// maxToolOutputBytesFromEnv is the env/default half, used when no manifest value was resolved.
func maxToolOutputBytesFromEnv() int {
	if v := os.Getenv("ORCHICON_MAX_TOOL_OUTPUT_BYTES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return maxToolOutputBytesDefault
}

// maxToolOutputBytes is the package-level fallback (no session in scope).
func maxToolOutputBytes() int { return maxToolOutputBytesFromEnv() }

// capToolOutput truncates one tool result, keeping the HEAD (the decision/summary part) AND the TAIL
// (the error/stack part), and offloading the full payload to disk.
//
// WHY TAIL PLUS AN OFFLOAD, where this used to keep the head only and DISCARD the rest. A worker whose
// evidence sat at the END of a command's output - a stack trace, a trailing test failure, the last lines
// of a log - could not see it, so it re-ran the command. That paid for the whole output a second time AND
// left both attempts in the context. Offloading to .orchicon/outputs/<execution>/ hands the worker a
// cheap targeted handle instead of a re-run, at zero context cost.
func capToolOutput(s, projectDir, execID, callID string, limit int) string {
	if limit <= 0 {
		limit = maxToolOutputBytesFromEnv()
	}
	if limit < 1 || len(s) <= limit {
		return s
	}
	offloadRef := offloadToolOutput(projectDir, execID, callID, s)
	avail := limit - len(toolOutputHeadTailMarker)
	if avail < 4 {
		avail = 4
	}
	head := avail * toolOutputOffloadRatio / (toolOutputOffloadRatio + 1)
	tail := avail - head
	if head < 1 {
		head = 1
	}
	if tail < 1 {
		tail = 1
	}
	for len(toolOutputHeadTailMarker)+len(offloadRef)+head+tail > limit {
		if head > 1 {
			head--
		} else if tail > 1 {
			tail--
		} else {
			break
		}
	}
	return s[:head] + toolOutputHeadTailMarker + offloadRef + s[len(s)-tail:]
}

// offloadToolOutput writes the full oversized payload to
// <project_dir>/.orchicon/outputs/<execution_id>/ and returns a short reference the transcript carries
// in its place.
func offloadToolOutput(projectDir, execID, callID, full string) string {
	if projectDir == "" || execID == "" {
		return ""
	}
	dir := filepath.Join(projectDir, ".orchicon", "outputs", execID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	name := callID
	if name == "" {
		name = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	// A callID can carry path separators from a provider; keep the file inside dir.
	name = strings.ReplaceAll(strings.ReplaceAll(name, "/", "_"), "\\", "_")
	p := filepath.Join(dir, name+".out")
	if err := os.WriteFile(p, []byte(full), 0o644); err != nil {
		return ""
	}
	rel, err := filepath.Rel(projectDir, p)
	if err != nil {
		rel = p
	}
	return fmt.Sprintf(" (full output offloaded to %s)", rel)
}

// replayToolOutputCap is the per-tool-result cap applied when a prior session's transcript is
// REPLAYED into a follow-up (bounded-replay fix, 2026-09-09).
const replayToolOutputCap = 6 * 1024

// capReplayToolOutput truncates a prior tool result for follow-up replay.
func capReplayToolOutput(s string) string { return capToolOutputAt(s, replayToolOutputCap) }

// capToolOutputAt truncates s to cap bytes keeping the head + marker.
func capToolOutputAt(s string, cap int) string {
	if cap < 1 || len(s) <= cap {
		return s
	}
	head := cap - len(toolOutputTruncatedMarker)
	if head < 1 {
		head = 1
	}
	return s[:head] + toolOutputTruncatedMarker
}

// isWriteTool reports whether the tool is an artifact-writing tool.
func isWriteTool(name string) bool {
	switch name {
	case "write", "write_artifact":
		return true
	}
	return false
}

// isFileWritingTool reports whether the tool writes files (OnWrittenFiles
// parity).
func isFileWritingTool(name string) bool {
	switch name {
	case "write", "write_artifact", "edit", "batch_write":
		return true
	}
	return false
}

// filePathFromArgs extracts a "path" field from tool args JSON.
func filePathFromArgs(argsJSON string) (string, bool) {
	var d struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &d); err != nil || d.Path == "" {
		return "", false
	}
	return d.Path, true
}

// parseArtifactInput extracts (path, content) from a write tool's args.
func parseArtifactInput(name, argsJSON string) (string, string, bool) {
	var d struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &d); err != nil || d.Path == "" {
		return "", "", false
	}
	return d.Path, d.Content, true
}

// artifactTypeFromPath maps a file path to an artifact type hint (parity).
func artifactTypeFromPath(path string) string {
	switch {
	case strings.HasSuffix(path, ".md"), strings.HasSuffix(path, ".markdown"):
		return "markdown"
	case strings.HasSuffix(path, ".json"):
		return "json"
	case strings.HasSuffix(path, ".yaml"), strings.HasSuffix(path, ".yml"):
		return "yaml"
	case strings.HasSuffix(path, ".html"), strings.HasSuffix(path, ".htm"):
		return "html"
	case strings.HasSuffix(path, ".csv"):
		return "csv"
	case strings.HasSuffix(path, ".xml"):
		return "xml"
	case strings.HasSuffix(path, ".svg"):
		return "svg"
	default:
		return "text"
	}
}

var (
	_ = errors.Is
	_ = slog.LevelInfo
)

// checkpointOnAbort commits the worktree when a session ends WITHOUT a success verdict, so the work
// survives. BEST-EFFORT AND NEVER FATAL: the caller is already failing the execution and the reason it
// reports must stay the real cause, so every outcome here is logged and nothing is returned.
//
// A NO-OP when the run has no worktree of its own (a local, in-place run): committing into the
// operator's checkout on a failure is not ours to do. The opencode adapter has done this on a stall
// since #1015; this gives the native path the same durability instead of leaving the edits for the
// worktree reconciler to `git stash` away.
func (s *Session) checkpointOnAbort(reason string) {
	if s == nil || s.worktreePath == "" {
		return
	}
	res, err := checkpoint.CheckpointWorktree(context.Background(), s.worktreePath, s.projectDir, reason)
	if err != nil {
		s.log.Warn("checkpoint on abort: could not preserve the worktree",
			"execution", s.id, "reason", reason, "worktree", s.worktreePath, "error", err)
		return
	}
	switch {
	case res.Committed:
		s.log.Warn("checkpoint on abort: committed the worker's in-progress work so it survives",
			"execution", s.id, "reason", reason)
	case res.Skipped != "":
		s.log.Info("checkpoint on abort: nothing to preserve",
			"execution", s.id, "reason", reason, "why", res.Skipped)
	}
}

// contextEndReason names WHY the session context ended. A deadline and a cancellation both land on
// ctx.Done(), but they mean opposite things to the operator reading the execution: one is "the
// platform ran out of the time it allowed you", the other is "somebody stopped this". Reporting the
// deadline as "cancelled" hid a wall-clock gate that was killing runs mid-deliverable.
func contextEndReason(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "wall_clock_timeout"
	}
	return "cancelled"
}
