package orchicon

// progress.go is the NATIVE progress monitor — a direct port of the opencode adapter's stall
// detection (internal/opencode/progress.go) so both adapter engines run the SAME monitors.

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// stallWindows is the set of tunable stall thresholds (opencode parity).
type stallWindows struct {
	noProgress  time.Duration
	noFileDiff  time.Duration
	textLoop    time.Duration // pure text without meaningful action
	repetitionN int
	repetitionW time.Duration
	toolHang    time.Duration // in-flight tool call with zero events
}

func defaultStallWindows() stallWindows {
	return stallWindows{
		noProgress:  envDuration("ORCHICON_STALL_NO_PROGRESS_WINDOW", 600*time.Second),
		noFileDiff:  envDuration("ORCHICON_STALL_NO_FILE_DIFF_WINDOW", 1500*time.Second),
		textLoop:    envDuration("ORCHICON_STALL_TEXT_LOOP_WINDOW", 600*time.Second),
		repetitionN: envInt("ORCHICON_STALL_REPETITION_COUNT", 15),
		repetitionW: envDuration("ORCHICON_STALL_REPETITION_WINDOW", 300*time.Second),
		toolHang:    toolHangDefaultWindow(),
	}
}

// toolHangDefaultWindow resolves the tool-hang watchdog window (opencode parity).
func toolHangDefaultWindow() time.Duration {
	if v := os.Getenv("ORCHICON_STALL_TOOL_HANG_WINDOW"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	if v := os.Getenv("ORCHICON_TOOL_HANG_WINDOW"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	// RAISED FROM 180s → 600s → 900s: A LEGITIMATE COLD BUILD OR HEAVY TEST SUITE OUTLASTS SHORTER WINDOWS.
	return 900 * time.Second
}

// stallWindowsFromManifest builds stallWindows from ExecutionManifest settings (tenant settings),
// with env-var fallback and built-in defaults.
func stallWindowsFromManifest(noProgressSec, noFileDiffSec, textLoopSec *int64, repCount *int32, repWindowSec *int64, toolHangSec *int64) stallWindows {
	w := defaultStallWindows()
	if noProgressSec != nil && os.Getenv("ORCHICON_STALL_NO_PROGRESS_WINDOW") == "" {
		w.noProgress = time.Duration(*noProgressSec) * time.Second
	}
	if noFileDiffSec != nil && os.Getenv("ORCHICON_STALL_NO_FILE_DIFF_WINDOW") == "" {
		w.noFileDiff = time.Duration(*noFileDiffSec) * time.Second
	}
	if textLoopSec != nil && os.Getenv("ORCHICON_STALL_TEXT_LOOP_WINDOW") == "" {
		w.textLoop = time.Duration(*textLoopSec) * time.Second
	}
	if repCount != nil && os.Getenv("ORCHICON_STALL_REPETITION_COUNT") == "" {
		w.repetitionN = int(*repCount)
	}
	if repWindowSec != nil && os.Getenv("ORCHICON_STALL_REPETITION_WINDOW") == "" {
		w.repetitionW = time.Duration(*repWindowSec) * time.Second
	}
	if toolHangSec != nil && os.Getenv("ORCHICON_STALL_TOOL_HANG_WINDOW") == "" && os.Getenv("ORCHICON_TOOL_HANG_WINDOW") == "" {
		w.toolHang = time.Duration(*toolHangSec) * time.Second
	}
	return w
}

// progressMonitor tracks per-session progress signals and detects stalls.
type progressMonitor struct {
	mu sync.Mutex

	execID string
	w      stallWindows
	now    func() time.Time

	startedAt time.Time

	lastStepFinish       time.Time // step_finish = token progress
	lastFileDiff         time.Time // file write = file progress
	lastMeaningfulAction time.Time // tool_call / file write / step_finish
	lastTokenCt          int64     // cumulative tokens (no-NEW-token detection)

	// Tool-call signature history for repetition detection (two-tier, opencode D5 parity): - sigsErr:
	// ERROR-result tool calls only (result-aware, tier 1).
	sigsErr map[string][]time.Time
	sigsAll map[string][]time.Time

	// fired latches the FATAL stall (no_progress): fires once per session.
	fired bool

	// Tier A tool-hang tracking: the single in-flight tool call.
	toolHangName  string
	toolHangStart time.Time
	toolInFlight  bool
	toolHangFired bool

	// warned tracks an active ADVISORY no_file_progress stall (revivable).
	warned bool

	stop chan struct{}
}

func newProgressMonitor(execID string, w stallWindows) *progressMonitor {
	now := time.Now()
	return &progressMonitor{
		execID:               execID,
		w:                    w,
		now:                  time.Now,
		startedAt:            now,
		lastStepFinish:       now,
		lastFileDiff:         now,
		lastMeaningfulAction: now,
		sigsErr:              map[string][]time.Time{},
		sigsAll:              map[string][]time.Time{},
		stop:                 make(chan struct{}),
	}
}

// observeText feeds an assistant text/reasoning delta (counts as progress —
// reviewers produce text without step_finish for extended periods).
func (m *progressMonitor) observeText() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastStepFinish = m.now()
}

// observeStepFinish feeds a completed turn: token progress, resets the
// repetition history, tracks the cumulative token count.
func (m *progressMonitor) observeStepFinish(usage Usage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.lastStepFinish = now
	m.lastMeaningfulAction = now
	m.sigsErr = make(map[string][]time.Time)
	m.sigsAll = make(map[string][]time.Time)
	m.lastTokenCt += usage.InputTokens + usage.OutputTokens + usage.ReasoningTokens
}

// observeToolCall feeds one executed tool call with its result status.
func (m *progressMonitor) observeToolCall(name, argsJSON string, isError bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.lastMeaningfulAction = now
	// A RESOLVED TOOL IS PROGRESS ON THE NO-PROGRESS CLOCK, not just on the meaningful-action clock.
	// lastStepFinish is what no_progress measures, and it is otherwise only refreshed by model text —
	// so a tool that ran longer than the window would return to a clock that is ALREADY past its
	// deadline and fire FATAL on the very next tick. That is the trap that makes a bare "suppress while
	// in flight" rule useless: it only moves the abort one tick later. The loop is about to send a
	// fresh provider request, so the model is owed a full window from here.
	m.lastStepFinish = now
	// The in-flight slot is disarmed — the call resolved within the turn. Also clear toolHangFired
	// so a later tool call in a subsequent turn remains protected by the tool_hang watchdog.
	m.toolInFlight = false
	m.toolHangFired = false
	sig := toolCallSignature(name, argsJSON, isError)
	cutoff := now.Add(-m.w.repetitionW)
	if isError {
		m.sigsErr[sig] = appendInWindow(m.sigsErr[sig], now, cutoff)
	} else {
		m.sigsErr = make(map[string][]time.Time)
	}
	m.sigsAll[sig] = appendInWindow(m.sigsAll[sig], now, cutoff)
}

// observeToolStart arms the Tier A tool-hang slot (called when a tool call
// begins executing).
func (m *progressMonitor) observeToolStart(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != "" {
		m.toolHangName = name
	}
	m.toolHangStart = m.now()
	m.toolInFlight = true
}

// observeFileDiff feeds file progress (a write/edit landed) — resets the
// repetition history and the advisory no-file window.
func (m *progressMonitor) observeFileDiff() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.lastFileDiff = now
	m.lastMeaningfulAction = now
	m.sigsErr = make(map[string][]time.Time)
	m.sigsAll = make(map[string][]time.Time)
}

// progressPollFloor bounds the minimum tick cadence of progressMonitor.run (overridable in tests).
var progressPollFloor = 5 * time.Second

// run starts the background stall checker (opencode parity): ticks every poll interval and calls
// onStall with the first tripped reason.
func (m *progressMonitor) run(onStall func(execID, reason string), onRecovered func(execID, recovered string)) {
	// Shortest ENABLED window; disabled ones (<= 0) are skipped so a disabled
	// check can never become "check every tick".
	poll := 30 * time.Second
	if m.w.noProgress > 0 && m.w.noProgress < poll {
		poll = m.w.noProgress
	}
	if m.w.noFileDiff > 0 && m.w.noFileDiff < poll {
		poll = m.w.noFileDiff
	}
	if m.w.textLoop > 0 && m.w.textLoop < poll {
		poll = m.w.textLoop
	}
	if m.w.toolHang > 0 && m.w.toolHang < poll {
		poll = m.w.toolHang
	}
	if poll > 30*time.Second {
		poll = 30 * time.Second
	}
	if poll < progressPollFloor {
		poll = progressPollFloor
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			reason := m.check()
			if reason != "" {
				onStall(m.execID, reason)
				if isFatalStall(reason) {
					return
				}
				continue
			}
			if recovered := m.checkRevival(); recovered != "" {
				onRecovered(m.execID, recovered)
			}
		}
	}
}

// check returns a non-empty stall reason if any signal has tripped.
func (m *progressMonitor) check() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fired {
		return ""
	}
	now := m.now()
	// tool_hang: in-flight tool call with zero events for the whole
	// window. Advisory, latched once. Checked BEFORE no_progress.
	if m.w.toolHang > 0 && m.toolInFlight && !m.toolHangFired && now.Sub(m.toolHangStart) > m.w.toolHang {
		m.toolHangFired = true
		name := m.toolHangName
		if name == "" {
			name = "unknown"
		}
		return "stalled:tool_hang:" + name
	}
	// no_progress: no token progress within the window. FATAL — BUT ONLY WHILE THE MODEL IS THE ONE
	// SUPPOSED TO BE TALKING.
	//
	// TOOL TIME IS NOT MODEL SILENCE, and treating it as such killed correct work. This window is
	// measured from the last text/step event, and NO event of any kind can arrive while a tool call is
	// executing: the loop is blocked inside executeTools until it returns. So a worker running a
	// legitimate long tool — `go test ./...`, a docker build, booting a plane — goes silent by
	// definition for as long as the tool takes, and past the window this fired FATAL, aborted the
	// session, and threw away everything the tool was about to produce.
	//
	// Measured on run 01M8FE5CWEZ9WP7QXQREDJDM9D (workflow step-sse): three executions in a row died
	// with `stalled:no_progress`, each mid-way through a long build or test sweep ("Binary built from my
	// branch HEAD. Now booting the disposable plane."), 33.5M / 3.7M / 16.2M tokens spent. Nothing was
	// stuck; the model simply had nothing to say while its tool worked.
	//
	// THE HUNG-TOOL CASE IS STILL BOUNDED, and deliberately not by this signal: the tool_hang watchdog
	// above is the detector for an in-flight call that produces zero events, it is checked on every
	// tick, and the nudge reply-window escalates its latch to a fatal stall. So a genuinely wedged tool
	// dies on that path while a working one is left alone. Suppressing no_progress here does not remove
	// the ceiling — it stops two different failures from sharing one verdict.
	if m.w.noProgress > 0 && !m.toolInFlight && now.Sub(m.lastStepFinish) > m.w.noProgress {
		m.fired = true
		return "stalled:no_progress"
	}
	// no_file_diff: no file modifications within the window. ADVISORY
	// (revivable) — reviewers may never write files.
	if m.w.noFileDiff > 0 && now.Sub(m.lastFileDiff) > m.w.noFileDiff && !m.warned {
		m.warned = true
		return "stalled:no_file_progress"
	}
	// text_loop: talking without meaningful action. ADVISORY-first.
	if m.w.textLoop > 0 && now.Sub(m.lastMeaningfulAction) > m.w.textLoop {
		return "stalled:text_loop:You were talking in circles without making progress. On the next attempt, start fresh with a clear plan, make a concrete tool call or file edit within the first few turns."
	}
	// repetition: same signature repeated past the threshold within the window.
	if m.w.repetitionN > 0 {
		cutoff := now.Add(-m.w.repetitionW)
		for sig, ts := range m.sigsErr {
			kept := trimWindow(ts, cutoff)
			m.sigsErr[sig] = kept
			if len(kept) > m.w.repetitionN {
				return fmt.Sprintf("stalled:repetition:%s", sig)
			}
		}
		tier2N := m.w.repetitionN * 2
		if tier2N < m.w.repetitionN+3 {
			tier2N = m.w.repetitionN + 3
		}
		for sig, ts := range m.sigsAll {
			kept := trimWindow(ts, cutoff)
			m.sigsAll[sig] = kept
			if len(kept) > tier2N {
				return fmt.Sprintf("stalled:repetition:completed:%s", sig)
			}
		}
	}
	return ""
}

// checkRevival clears an active advisory stall when file progress resumed
// (opencode parity — the reconciler flips the execution back to healthy).
func (m *progressMonitor) checkRevival() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.warned {
		return ""
	}
	if m.w.noFileDiff > 0 && m.now().Sub(m.lastFileDiff) <= m.w.noFileDiff {
		m.warned = false
		return "recovered:no_file_progress"
	}
	return ""
}

// close stops the background checker.
func (m *progressMonitor) close() {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
}

func appendInWindow(hist []time.Time, now, cutoff time.Time) []time.Time {
	kept := hist[:0]
	for _, t := range hist {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	return append(kept, now)
}

func trimWindow(ts []time.Time, cutoff time.Time) []time.Time {
	kept := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	return kept
}

// toolCallSignature builds the repetition signature for a native tool call: tool name plus a stable
// canonical marshal of its (normalized) arguments.
func toolCallSignature(tool, argsJSON string, isError bool) string {
	var args any
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return tool + "|" + argsJSON
	}
	args = normalizeToolArgs(tool, args)
	b, err := json.Marshal(args)
	if err != nil {
		return tool + "|" + argsJSON
	}
	return tool + "|" + string(b)
}

// normalizeToolArgs strips volatile payloads from tool-call args so identical retries collapse to
// one signature while distinct calls stay distinct (opencode parity.
func normalizeToolArgs(tool string, args any) any {
	m, ok := args.(map[string]any)
	if !ok {
		return args
	}
	switch tool {
	case "write":
		path, _ := m["filePath"].(string)
		if path == "" {
			path, _ = m["path"].(string)
		}
		return map[string]any{"filePath": path}
	case "edit":
		path, _ := m["filePath"].(string)
		if path == "" {
			path, _ = m["path"].(string)
		}
		oldS, _ := m["oldString"].(string)
		newS, _ := m["newString"].(string)
		return map[string]any{
			"filePath":  path,
			"oldString": fingerprint(oldS),
			"newString": fingerprint(newS),
		}
	case "bash":
		cmd, _ := m["command"].(string)
		return map[string]any{"command": scrubCommand(cmd)}
	}
	return args
}

// fingerprint returns a stable short hash so identical content collapses
// while different content stays distinct.
func fingerprint(s string) string {
	if s == "" {
		return ""
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%x", h.Sum32())
}

// scrubCommand removes volatile tokens (long hex/digit runs, temp paths) from a bash command so
// retries collapse while distinct commands stay distinct (opencode parity).
func scrubCommand(cmd string) string {
	re := regexp.MustCompile(`(?:[0-9a-fA-F]{8,}|[0-9]{4,}|/tmp/[A-Za-z0-9._-]+)`)
	return re.ReplaceAllString(cmd, "<vol>")
}

// isFatalStall reports whether a stall reason terminates the session (opencode parity).
func isFatalStall(reason string) bool {
	return strings.HasPrefix(reason, "stalled:no_progress")
}

// envDuration parses a duration env var with a fallback (opencode parity
// helper).
func envDuration(key string, fallback time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}

// envInt parses an int env var with a fallback (opencode parity helper).
func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if _, err := fmt.Sscanf(v, "%d", new(int)); err == nil {
			var n int
			_, _ = fmt.Sscanf(v, "%d", &n)
			if n > 0 {
				return n
			}
		}
	}
	return fallback
}

// stallNudgeMessages are the escalating liveness/stall nudges injected into the live session
// (opencode parity.
var stallNudgeMessages = []string{
	"Are you still making progress? If you are stuck in a loop, change approach and move the task forward.",
	"You appear to be repeating the same actions without progress. Step back, pick a different approach, and deliver the work.",
	"This is the final check: break the pattern now. Complete the deliverable with the fewest possible remaining tool calls.",
}

// toolHangRedirectMessage builds the recovery message injected after the native session cancels an
// in-flight tool call that exceeded the tool-hang window (opencode parity).
func toolHangRedirectMessage(tool string, window time.Duration) string {
	return "Your tool call " + tool + " exceeded the " + window.String() +
		" tool-hang window with no events and was cancelled (cancelled: tool exceeded tool-hang window). " +
		"Re-harness it: kill or supersede the stuck call and retry with a timeout, " +
		"background-and-poll, or a bounded retry — then move on. Do not repeat the identical hung call."
}

// Nudge tuning (opencode parity): manifest (tenant settings) value first,
// env fallback, built-in defaults last.
const (
	defaultMaxNudges        = 4
	defaultNudgeReplyWindow = 300 * time.Second
	defaultNudgeCooldown    = 60 * time.Second
)

// nudgeMaxFromManifest resolves the nudge budget.
func nudgeMaxFromManifest(manifestMax *int32) int {
	if manifestMax != nil && os.Getenv("ORCHICON_STALL_NUDGE_MAX") == "" {
		return int(*manifestMax)
	}
	return envInt("ORCHICON_STALL_NUDGE_MAX", defaultMaxNudges)
}

// nudgeReplyWindowFromManifest resolves the nudge reply window.
func nudgeReplyWindowFromManifest(manifestSec *int64) time.Duration {
	if manifestSec != nil && os.Getenv("ORCHICON_STALL_NUDGE_REPLY_WINDOW") == "" {
		return time.Duration(*manifestSec) * time.Second
	}
	return envDuration("ORCHICON_STALL_NUDGE_REPLY_WINDOW", defaultNudgeReplyWindow)
}

// nudgeCooldownFromManifest resolves the nudge cooldown. nil = blank
// (env/code default); non-nil = explicit, and 0 means DISABLED (no cooldown).
func nudgeCooldownFromManifest(manifestSec *int64) time.Duration {
	if manifestSec != nil && os.Getenv("ORCHICON_STALL_NUDGE_COOLDOWN") == "" {
		return time.Duration(*manifestSec) * time.Second
	}
	return envDuration("ORCHICON_STALL_NUDGE_COOLDOWN", defaultNudgeCooldown)
}

// wallClockDeadline parses the merged budget JSON and returns the absolute deadline for the session
// (opencode parity).
func wallClockDeadline(budgets []byte) (time.Time, bool) {
	if v := os.Getenv("ORCHICON_STALL_WALL_CLOCK_SECONDS"); v != "" {
		if d, err := time.ParseDuration(v + "s"); err == nil && d > 0 {
			return time.Now().Add(d), true
		}
	}
	var spec struct {
		WallClockSeconds *float64 `json:"wall_clock_seconds"`
	}
	if len(budgets) > 0 {
		if err := json.Unmarshal(budgets, &spec); err != nil {
			// Unparseable → same as empty (mirrors the opencode default).
			spec.WallClockSeconds = nil
		}
	}
	// Absent field (or empty/unparseable budgets) → NO deadline: a hard stop is
	// a decision, not a default.
	if spec.WallClockSeconds == nil {
		return time.Time{}, false
	}
	// Explicit 0 (or negative) also means no deadline — the historical way to
	// opt out, still honoured so settings that already carry 0 keep working.
	if *spec.WallClockSeconds <= 0 {
		return time.Time{}, false
	}
	return time.Now().Add(time.Duration(*spec.WallClockSeconds * float64(time.Second))), true
}
