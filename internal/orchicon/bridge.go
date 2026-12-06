package orchicon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/beardedparrott/orchicon/internal/adapter"
	"github.com/beardedparrott/orchicon/internal/agentmemory"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/mcpclient"
	"github.com/beardedparrott/orchicon/internal/opencode"
	"github.com/beardedparrott/orchicon/internal/permpolicy"
	"github.com/beardedparrott/orchicon/internal/runtime"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// NativeBridge is the AdapterBridge for the native in-process session engine (adapter kind
// "orchicon").
type NativeBridge struct {
	mu sync.Mutex

	resolver   ProviderResolver // registry (nil → sessions must be given a pre-resolved provider via test hook)
	projectDir string           // daemon-level serve/guard boundary (manifest.ProjectDir)
	log        *slog.Logger

	// live tracks in-flight sessions (execID → cancel + session).
	live map[string]*liveSession

	// usage records per-execution usage at terminal (step_finish parity).
	usageRecorder scheduler.UsageRecorderFunc
	// now is the bridge's notion of "now"; a test seam, nil means time.Now.
	now func() time.Time
	// cacheSink drains the session's terminal prefix-cache rollup for OTel
	// metrics (D3 Nil → no cache metric is emitted.
	cacheSink func(ctx context.Context, exec db.ExecutionRow, stats CacheStats)
	// sessionStore persists transcript entries to the DB (best-effort).
	sessionStore scheduler.SessionStoreFunc
	// fileEditHook is the diff-pipeline ledger hook fanned out to every session built here (wired by
	// the server with the same constructor as the opencode adapter).
	fileEditHook opencode.FileEditHookFunc
	// askFileEditHook is the diff-pipeline ledger hook for the native Ask path (fired from
	// executeToolCalls, not from a Session).
	askFileEditHook opencode.FileEditHookFunc
	// rtClient routes native bash into the run's container when the run is container-backed
	// (always-container runtime mode).
	rtClient scheduler.RuntimeClient
	// mcpResolver resolves the session's MCP definitions by SCOPE (, owner-scoped union).
	mcpResolver mcpclient.ScopeResolver
	// mcpSecretResolver replaces ${SECRET_NAME} refs in resolved MCP server env/headers with stored
	// tenant-secret plaintext at session time.
	mcpSecretResolver MCPSecretResolver

	// chatHistory holds the in-memory Ask conversation history per session (sessionID → replayable
	// conversation).
	chatHistory map[string][]Message
	// askInjections holds operator messages that arrived WHILE A TURN WAS LIVE on that session
	// (sessionID → messages not yet shown to the model).
	askInjections map[string][]Message
	// askHistorySeen is a MULTISET of fingerprints for every message a session has ever held, so a
	// message that DISAPPEARS is reported instead of passing silently.
	askHistorySeen map[string]map[uint64]int
	// askHistoryReduceReason marks a session whose NEXT persistence is an INTENTIONAL reduction
	// (context reduction or compaction.
	askHistoryReduceReason map[string]string
	// chatTurns tracks in-flight Ask turns per session (sessionID → cancel), so
	// AbortConversationSession can context-cancel the running HTTP turn.
	chatTurns map[string]context.CancelFunc
	// chatBuses maps a conversation id to the SessionBus its current turn drains into (set by
	// Subscribe, fed by SendTurnMessage's drain goroutine).
	chatBuses map[string]*chatBus
	// chatTurnStopping marks a session whose live turn was ABORTED (Stop, stall, supersede) but whose
	// drain goroutine has not returned yet. Such a turn must never absorb a message: joining it returns
	// success and delivers nothing, which is a hang with no error in it.
	chatTurnStopping map[string]error
	// chatTurnTokens says which registration OWNS a session, so a turn that was replaced cannot clear
	// its successor's registration.
	chatTurnTokens map[string]uint64
	chatTurnSeq    uint64
	// permWaits holds the tool calls an Ask turn has PARKED on a consent decision, keyed by the ask id
	// the collector answers with.
	permMu    sync.Mutex
	permWaits map[string]*permWait
	permSeq   int
	// askTools is the injected Ask-time tool surface (askorchicon product tools, wired by the server
	// via SetAskTools).
	askTools AskToolProvider
	// askHistoryDir is the directory Ask session histories persist to as one JSON file per session
	// (SetAskHistoryDir, wired from the server instance data dir).
	askHistoryDir string
	// askPromptTokens is the newest MEASURED prompt size per Ask session (sessionID → input tokens from
	// the provider's own usage report).
	askPromptTokens map[string]int64
	// askWindowTokens caches the resolved context window per Ask session (sessionID → tokens, 0 =
	// resolved-but-unknown).
	askWindowTokens map[string]int64
	// askPricing caches the resolved PRICING for an Ask session's model (sessionID → rates; a nil VALUE
	// means "resolved, this model has none").
	askPricing map[string]*Pricing
	// askCompactNotice, when wired, records a completed compaction so the conversation's transcript can
	// carry a durable marker for it.
	askCompactNotice scheduler.AskCompactNoticeFunc
}

// liveSession is the bridge's handle on one running session.
type liveSession struct {
	session  *Session
	cancel   context.CancelFunc
	done     chan struct{}
	execRow  db.ExecutionRow
	manifest scheduler.ExecutionManifest
}

// NewBridge constructs the native adapter bridge.
func NewBridge(resolver ProviderResolver, projectDir string, log *slog.Logger) *NativeBridge {
	if log == nil {
		log = slog.Default()
	}
	return &NativeBridge{
		resolver:               resolver,
		projectDir:             projectDir,
		log:                    log,
		live:                   map[string]*liveSession{},
		chatHistory:            map[string][]Message{},
		askHistorySeen:         map[string]map[uint64]int{},
		askHistoryReduceReason: map[string]string{},
		chatTurns:              map[string]context.CancelFunc{},
		chatBuses:              map[string]*chatBus{},
		chatTurnStopping:       map[string]error{},
		chatTurnTokens:         map[string]uint64{},
		permWaits:              map[string]*permWait{},
	}
}

// Kind is the registered adapter kind ("orchicon").
func (b *NativeBridge) Kind() string { return "orchicon" }

// SessionOwnerKind implements scheduler.SessionOwnerKind: the native bridge owns its synthetic
// session ids.
func (b *NativeBridge) SessionOwnerKind() string { return "orchicon" }

// SetScopeResolver sets the MCP scope resolver for sessions.
// Absent → no MCP tools (sessions unaffected).
func (b *NativeBridge) SetScopeResolver(src mcpclient.ScopeResolver) {
	b.mcpResolver = src
}

// SetMCPSecretResolver sets the ${SECRET_NAME} → plaintext resolver used
// before MCP connections are established. Nil disables resolution.
func (b *NativeBridge) SetMCPSecretResolver(r MCPSecretResolver) {
	b.mcpSecretResolver = r
}

// ProviderResolverFunc adapts a function to ProviderResolver.
type ProviderResolverFunc func(ctx context.Context, tenantID, providerID string) (Provider, error)

// Get implements ProviderResolver.
func (f ProviderResolverFunc) Get(ctx context.Context, tenantID, providerID string) (Provider, error) {
	return f(ctx, tenantID, providerID)
}

// buildSession constructs a native worker Session for an execution: MCP tools (the scope-addressed
// union), host tools (worktree-scoped bash/file), memory store, and the provider-bound session.
func (b *NativeBridge) buildSession(ctx context.Context, exec db.ExecutionRow, manifest scheduler.ExecutionManifest, forFollowUp bool) (*Session, func(), error) {
	// The transcript lives under the execution's true project dir: manifest.ProjectDir is authoritative
	// (set from the project row at dispatch).
	pd := b.projectDir
	if manifest.ProjectDir != "" {
		pd = manifest.ProjectDir
	}
	if pd == "" {
		return nil, nil, fmt.Errorf("orchicon bridge: no project dir (manifest.ProjectDir and bridge projectDir are both empty)")
	}
	// MCP tool resolution: ONE scope-addressed union (project-owned ∪ the scope's own
	// definitions), no precedence chain.
	mt, terr := b.mcpResolveAndStart(ctx, exec, manifest)
	if terr != nil {
		return nil, nil, terr
	}
	// HOST tool suite: the core file/shell tools every native session needs
	// (read/write/edit/glob/grep/list/bash/batch_*/todoread).
	workingDir := pd
	if manifest.WorktreePath != "" {
		workingDir = manifest.WorktreePath
	}
	// A follow-up runs against a TERMINAL execution: its runtime container lease is gone and its
	// worktree may have been pruned.
	if forFollowUp {
		if fi, serr := os.Stat(workingDir); serr != nil || !fi.IsDir() {
			// Pruned worktree: fall back to the project dir so bash/file
			// tools still resolve.
			workingDir = pd
			b.log.Info("orchicon: follow-up worktree gone — using project dir", "execution", exec.ID, "worktree", manifest.WorktreePath)
		}
	}
	host := NewHostTools(workingDir, manifest.ProjectDir)
	var tools ToolRegistry = host
	b.mu.Lock()
	rtClient := b.rtClient
	b.mu.Unlock()
	// A follow-up NEVER routes to the container (the run is terminal).
	if !forFollowUp && nativeContainerRouteEnabled(rtClient != nil, manifest) {
		runID := manifest.RuntimeWorkflowID
		host = NewContainerHostTools(workingDir, manifest.ProjectDir,
			func(cctx context.Context, command string, env []string, cwd string) (string, string, int, error) {
				res, err := rtClient.Exec(cctx, runID, runtime.ExecRequest{
					Command:    command,
					Env:        env,
					Cwd:        cwd,
					ProjectDir: manifest.ProjectDir,
				})
				if err != nil {
					return "", "", 0, err
				}
				return res.Stdout, res.Stderr, res.ExitCode, nil
			})
		tools = host
	}
	// Parity with claude, opencode and antigravity: every worker execution consults the operator's
	// persistent permission policy (Settings → Permissions, ORCHICON_PERMISSION_POLICY) before any
	// host tool runs.
	host.SetPathPolicy(permpolicy.NewStore(permpolicy.DefaultPath()).HostSuiteGuard())
	// The secrets the operator attached to the work item reach this worker's bash (local mode; a
	// runtime-mode run gets them through its container env, so manifest.Secrets is empty there).
	if skipped := host.SetSecretEnv(manifest.Secrets); len(skipped) > 0 {
		b.log.Warn("orchicon: attached secrets refused — their names would override the worker's critical environment",
			"execution", exec.ID, "names", strings.Join(skipped, ","))
	}
	var cleanups []func()
	// THE EXECUTION'S SANDBOX SCRATCH ENDS WITH THE EXECUTION. Its bash had XDG_DATA_HOME redirected into a
	// private directory under /tmp/orchicon/sessions, and anything a worker built there (a podman image store
	// is tens of GB) used to live on, in RAM, for good. Removing it here is the per-execution cleanup; the
	// server's sweeper is the backstop for a crash that never reaches this line.
	cleanups = append(cleanups, func() {
		if err := host.CleanupScratch(); err != nil {
			b.log.Warn("orchicon: sandbox scratch not fully removed", "execution", exec.ID, "error", err)
		}
	})
	if mt != nil {
		tools = &combinedRegistry{primary: tools, secondary: mt}
		cleanups = append(cleanups, func() { _ = mt.Close() })
	}
	// Durable agent-memory store (D2): opened at the TRUE project dir so memory survives per-step
	// worktree pruning.
	var memStore *agentmemory.Store
	if ms, merr := agentmemory.Open(pd); merr != nil {
		b.log.Warn("orchicon: memory store unavailable — memory tools disabled", "execution", exec.ID, "error", merr)
	} else {
		memStore = ms
		cleanups = append(cleanups, func() { _ = ms.Close() })
	}
	sess, err := NewSession(SessionConfig{
		ExecRow:     exec,
		Manifest:    manifest,
		ProjectDir:  pd,
		Resolver:    b.resolver,
		Tools:       tools,
		Log:         b.log,
		MemoryStore: memStore,
	})
	if err != nil {
		for _, c := range cleanups {
			c()
		}
		return nil, nil, fmt.Errorf("orchicon bridge: %w", err)
	}
	sess.SetFileEditHook(b.fileEditHook)
	cleanup := func() {
		for _, c := range cleanups {
			c()
		}
	}
	return sess, cleanup, nil
}

// Start implements scheduler.AdapterBridge.
func (b *NativeBridge) Start(ctx context.Context, exec db.ExecutionRow, manifest scheduler.ExecutionManifest, callbacks scheduler.ExecutionCallbacks) error {
	if exec.ID == "" {
		return fmt.Errorf("orchicon bridge: empty execution id")
	}
	sess, cleanup, err := b.buildSession(ctx, exec, manifest, false)
	if err != nil {
		return err
	}
	defer cleanup()

	// Sequence continuation (opt-in, DEFAULT OFF): when the manifest names a prior session to continue
	// from, seed that session's transcript into this one.
	if manifest.SequenceContinue && manifest.ContinueFromSessionID != "" {
		priorPath := transcriptPath(manifest.ProjectDir, manifest.ContinueFromSessionID)
		if err := verifyContinuationIdentity(priorPath, exec); err != nil {
			b.log.Warn("orchicon: continuation refused, starting fresh",
				"execution", exec.ID, "prior", manifest.ContinueFromSessionID, "error", err)
		} else {
			sess.SetContinuation(priorPath)
			b.log.Info("orchicon: session continues prior transcript",
				"execution", exec.ID, "prior", manifest.ContinueFromSessionID)
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	// Wall-clock budget (opencode parity): the merged budget JSON's wall_clock_seconds (worker override
	// → tenant default → 3600s backstop) applies a hard deadline to the SESSION context.
	if deadline, ok := wallClockDeadline(manifest.Budgets); ok {
		runCtx, cancel = context.WithDeadline(runCtx, deadline)
		b.log.Info("orchicon: session wall-clock deadline armed", "execution", exec.ID, "deadline", deadline.Format(time.RFC3339))
	}
	ls := &liveSession{session: sess, cancel: cancel, execRow: exec, manifest: manifest, done: make(chan struct{})}
	b.mu.Lock()
	b.live[exec.ID] = ls
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.live, exec.ID)
		b.mu.Unlock()
		close(ls.done)
	}()

	// Wrap the callbacks so the terminal OnResult is observed.
	terminal := &terminalOnResult{ExecutionCallbacks: callbacks}
	// Durable transcript mirroring: the JSONL transcript is the crash-safe record.
	recorder := newSessionPartsRecorder(b.sessionStore, exec.ID, exec.TenantID)
	sess.SetTranscriptObserver(recorder.observe)
	recorder.start()
	defer recorder.Close()
	// Per-turn usage emission (D2, opencode step_finish parity): wire the live per-turn usage sink ONLY
	// when a usage recorder is configured.
	if b.usageRecorder != nil {
		sess.SetUsageSink(func(ctx context.Context, u Usage) { b.emitTurnUsage(ctx, exec, manifest, u) })
	}
	err = sess.Run(runCtx, terminal)
	// Terminal prefix-cache rollup (D3: log the session's per-turn cache stats and, when
	// a cache sink is wired (the server attaches the OTel prefix-cache metrics recorder).
	stats := sess.CacheStats()
	b.log.Info("orchicon: session cache stats",
		"execution", exec.ID,
		"turns", stats.Turns,
		"cache_hits", stats.Hits,
		"cache_miss_writes", stats.MissWrites,
		"cache_none_turns", stats.NoneTurns,
		"cache_read_tokens", stats.CacheReadTokens,
		"cache_write_tokens", stats.CacheWriteTokens,
		"prefix_fingerprint", stats.PrefixFingerprint)
	if b.cacheSink != nil {
		b.cacheSink(ctx, exec, stats)
	}
	// Best-effort DB session-part persistence for the live pane.
	if b.sessionStore != nil {
		b.persistSession(ctx, exec, manifest)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			// Cancellation already surfaced OnResult(false,"cancelled").
			return nil
		}
		if terminal.fired() {
			// The loop contained a panic (or a terminal-firing failure) and already delivered OnResult(false,
			// ...); the execution is failed.
			return nil
		}
		return err
	}
	return nil
}

// terminalOnResult wraps ExecutionCallbacks to observe the terminal OnResult.
type terminalOnResult struct {
	scheduler.ExecutionCallbacks
	mu   sync.Mutex
	done bool
}

// OnResult records the terminal and forwards to the underlying callbacks.
func (t *terminalOnResult) OnResult(ctx context.Context, execID string, succeeded bool, output, errorMessage string) {
	t.mu.Lock()
	t.done = true
	t.mu.Unlock()
	t.ExecutionCallbacks.OnResult(ctx, execID, succeeded, output, errorMessage)
}

func (t *terminalOnResult) fired() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.done
}

// SendExecutionMessage implements scheduler.MessageInjector: queue a
// mid-run human turn into the live session (drained between tool rounds).
func (b *NativeBridge) SendExecutionMessage(ctx context.Context, execID, message string) error {
	b.mu.Lock()
	ls, ok := b.live[execID]
	b.mu.Unlock()
	if !ok {
		return fmt.Errorf("orchicon bridge: no live session for execution %q (session finished or never started)", execID)
	}
	ls.session.queueInjected(message)
	b.log.Debug("orchicon: queued mid-run message", "execution", execID)
	return nil
}

// ContinueSession implements scheduler.SessionContinuer: run a one-shot follow-up question against
// a worker's session IN PLACE (no new execution/work item).
func (b *NativeBridge) ContinueSession(ctx context.Context, opts scheduler.ContinueSessionOpts) (string, error) {
	b.log.Info("orchicon: follow-up requested",
		"execution", opts.ExecutionID, "session", opts.SessionID,
		"model", opts.ModelRef, "project", opts.ProjectDir, "message", opts.Message)
	// Best-effort identity verification against the prior transcript file.
	if opts.AdapterKind != "" && opts.AdapterKind != adapter.KindOrchicon {
		b.log.Warn("orchicon: prior session belonged to another adapter — continuing from durable context",
			"execution", opts.ExecutionID, "adapter_kind", opts.AdapterKind)
	} else if opts.SessionID != "" {
		pd := b.projectDir
		if opts.ProjectDir != "" {
			pd = opts.ProjectDir
		}
		if evs, lerr := Load(transcriptPath(pd, opts.SessionID)); lerr != nil {
			b.log.Warn("orchicon: prior transcript unreachable — continuing from durable context",
				"execution", opts.ExecutionID, "session", opts.SessionID, "error", lerr)
		} else if prior := identityFromReplay(evs); prior.WorkerID == "" {
			b.log.Warn("orchicon: prior session has no identity block — continuing from durable context",
				"execution", opts.ExecutionID, "session", opts.SessionID)
		} else {
			if prior.TenantID != "" && opts.TenantID != "" && prior.TenantID != opts.TenantID {
				return "", fmt.Errorf("orchicon bridge: continuation refused — prior session belongs to a different tenant")
			}
			if prior.WorkerID != "" && opts.WorkerID != "" && prior.WorkerID != opts.WorkerID {
				return "", fmt.Errorf("orchicon bridge: continuation refused — prior session belongs to worker %q, this follow-up is worker %q (identity isolation)", prior.WorkerID, opts.WorkerID)
			}
		}
	} else {
		b.log.Warn("orchicon: follow-up has no prior session id — continuing from durable context",
			"execution", opts.ExecutionID)
	}

	// Build the FULL worker session for this execution — the same MCP + host tools, memory store,
	// provider, and context the original run used — so the follow-up is a true live session.
	exec := db.ExecutionRow{
		ID:         opts.ExecutionID,
		TenantID:   opts.TenantID,
		ProjectID:  opts.ProjectID,
		TaskID:     opts.TaskID,
		WorkerID:   opts.WorkerID,
		WorkerName: opts.WorkerName,
	}
	manifest := scheduler.ExecutionManifest{
		DisabledMCPServers: opts.DisabledMCPServers,
		Secrets:            opts.Secrets,
		ExecutionID:        opts.ExecutionID,
		TaskID:             opts.TaskID,
		ProjectID:          opts.ProjectID,
		WorkerID:           opts.WorkerID,
		SystemPrompt:       opts.SystemPrompt,
		ModelRef:           opts.ModelRef,
		ProjectDir:         opts.ProjectDir,
		WorktreePath:       opts.WorktreePath,
		RuntimeImage:       opts.RuntimeImage,
		RuntimeWorkflowID:  opts.RuntimeWorkflowID,
		ExecutionMode:      opts.ExecutionMode,
		Goal:               opts.Goal,
		AcceptanceCriteria: opts.AcceptanceCriteria,
		ContextWindow:      int(opts.ContextWindow),
	}
	sess, cleanup, err := b.buildSession(ctx, exec, manifest, true)
	if err != nil {
		b.log.Warn("orchicon: follow-up session build failed", "execution", opts.ExecutionID, "error", err)
		return "", fmt.Errorf("orchicon bridge: build follow-up session: %w", err)
	}
	defer cleanup()
	sess.SetFollowUp(opts.Message)
	b.log.Info("orchicon: follow-up session built", "execution", opts.ExecutionID, "transcript", sess.TranscriptPath())

	// Fire-and-forget the session run. The RPC NEVER fails after the session is built.
	go func() {
		detached := context.WithoutCancel(ctx)
		ctxT, cancel := context.WithTimeout(detached, followUpReplyWindow())
		defer cancel()
		// Durable transcript mirroring (opencode part-shape parity).
		recorder := newSessionPartsRecorder(b.sessionStore, opts.ExecutionID, opts.TenantID)
		recorder.logf = b.log.Info
		// A follow-up whose prior JSONL transcript is missing/empty starts fresh at event seq 1.
		if fi, serr := os.Stat(sess.TranscriptPath()); serr != nil || fi.Size() == 0 {
			recorder.baseSeq = opts.StartSeq >> 8
		}
		sess.SetTranscriptObserver(recorder.observe)
		recorder.start()
		defer recorder.Close()
		cb := &followUpCallbacks{}
		b.log.Info("orchicon: follow-up session running", "execution", opts.ExecutionID)
		_ = sess.Run(ctxT, cb)
		b.log.Info("orchicon: follow-up session done",
			"execution", opts.ExecutionID, "succeeded", cb.succeeded(),
			"text_chars", len(cb.textString()))
		// A session that SUCCEEDED but produced no text (a provider that ended without output) is written
		// back as an error so the UI never hangs.
		if cb.succeeded() && cb.textString() == "" {
			b.log.Warn("orchicon: follow-up reply was empty", "execution", opts.ExecutionID)
			recorder.observe(0, TransError, []byte(mustJSON(map[string]any{"error": "Follow-up returned no text — please retry"})))
		}
	}()

	return "", nil
}

// followUpCallbacks is the minimal ExecutionCallbacks for a follow-up session: it captures the live
// text (OnText) and the terminal verdict (OnResult).
type followUpCallbacks struct {
	mu     sync.Mutex
	text   strings.Builder
	ok     bool
	errMsg string
}

func (c *followUpCallbacks) OnStarted(context.Context, string) {}
func (c *followUpCallbacks) OnText(_ context.Context, _ string, text string) {
	c.mu.Lock()
	c.text.WriteString(text)
	c.mu.Unlock()
}
func (c *followUpCallbacks) OnToolCall(context.Context, string, string, []byte, []byte) {}
func (c *followUpCallbacks) OnWrittenFiles(context.Context, string, []string)           {}
func (c *followUpCallbacks) OnArtifact(context.Context, string, string, string, string) {}
func (c *followUpCallbacks) OnHealth(context.Context, string, string)                   {}
func (c *followUpCallbacks) OnStall(context.Context, string, string, bool)              {}
func (c *followUpCallbacks) OnRecovered(context.Context, string, string)                {}
func (c *followUpCallbacks) OnResult(_ context.Context, _ string, succeeded bool, _ string, errorMessage string) {
	c.mu.Lock()
	c.ok = succeeded
	c.errMsg = errorMessage
	c.mu.Unlock()
}

func (c *followUpCallbacks) textString() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.String()
}

func (c *followUpCallbacks) succeeded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ok
}

// AbortExecution implements scheduler.Aborter: cancel the session's run context.
func (b *NativeBridge) AbortExecution(ctx context.Context, execID, reason string) error {
	b.mu.Lock()
	ls, ok := b.live[execID]
	b.mu.Unlock()
	if !ok {
		return nil // safe no-op for unknown/finished executions
	}
	b.log.Info("orchicon: aborting execution", "execution", execID, "reason", reason)
	ls.cancel()
	return nil
}

// IsExecutionActive implements scheduler.LivenessReporter.
func (b *NativeBridge) IsExecutionActive(execID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.live[execID]
	return ok
}

// --- ConfigurableBridge setters ------------------------------------------

// SetUsageRecorder implements scheduler.ConfigurableBridge.
func (b *NativeBridge) SetUsageRecorder(fn scheduler.UsageRecorderFunc) {
	b.usageRecorder = fn
}

// clockNow reads the bridge's notion of "now", honouring the test seam.
func (b *NativeBridge) clockNow() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now()
}

// SetFileEditHook wires the diff-pipeline ledger hook for every session this bridge builds (one
// shared site in executeTools covers the whole native-loop family).
func (b *NativeBridge) SetFileEditHook(fn opencode.FileEditHookFunc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fileEditHook = fn
}

// SetDiffLedger implements scheduler.DiffLedgerSink, so the Dispatcher installs this bridge's
// ledger hooks when it REGISTERS.
func (b *NativeBridge) SetDiffLedger(execution, ask scheduler.DiffLedgerFunc) {
	// Explicit conversion: the two func types are structurally identical but DISTINCT named types, and
	// that separation is deliberate — scheduler must not import an adapter's hook type.
	b.SetFileEditHook(opencode.FileEditHookFunc(execution))
	b.SetAskFileEditHook(opencode.FileEditHookFunc(ask))
}

// SetAskFileEditHook wires the diff-pipeline ledger hook for the native Ask path.
func (b *NativeBridge) SetAskFileEditHook(fn opencode.FileEditHookFunc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.askFileEditHook = fn
}

// SetCacheSink wires the session-terminal prefix-cache rollup drain (D3
func (b *NativeBridge) SetCacheSink(fn func(ctx context.Context, exec db.ExecutionRow, stats CacheStats)) {
	b.cacheSink = fn
}

// SetSessionStore implements scheduler.ConfigurableBridge.
func (b *NativeBridge) SetSessionStore(fn scheduler.SessionStoreFunc) {
	b.sessionStore = fn
}

// SetRuntimeClient implements scheduler.ConfigurableBridge: the runtime daemon client routes native
// `bash` tool calls INTO the run's container (always-container).
func (b *NativeBridge) SetRuntimeClient(rt scheduler.RuntimeClient) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rtClient = rt
}

// nativeContainerRouteEnabled is the always-container routing gate: native `bash` dispatches into
// the run's container only when a daemon client is wired.
func nativeContainerRouteEnabled(hasClient bool, m scheduler.ExecutionManifest) bool {
	return hasClient && m.RuntimeWorkflowID != "" && m.ExecutionMode != db.ExecutionModeLocal
}

// --- internal ------------------------------------------------------------

// combinedRegistry serves the host suite plus a secondary registry (MCP).
type combinedRegistry struct {
	primary   ToolRegistry
	secondary ToolRegistry
}

func (c *combinedRegistry) Defs() []ToolDef {
	out := c.primary.Defs()
	seen := make(map[string]bool, len(out))
	for _, d := range out {
		seen[d.Name] = true
	}
	for _, d := range c.secondary.Defs() {
		if !seen[d.Name] {
			out = append(out, d)
			seen[d.Name] = true
		}
	}
	return out
}

func (c *combinedRegistry) Execute(ctx context.Context, name, argsJSON string) (string, error) {
	for _, d := range c.primary.Defs() {
		if d.Name == name {
			return c.primary.Execute(ctx, name, argsJSON)
		}
	}
	return c.secondary.Execute(ctx, name, argsJSON)
}

// mcpTools adapts the per-session MCP client manager to the loop's ToolRegistry.
type mcpTools struct {
	mgr   *mcpclient.Manager
	close func() error
}

// Close tears down the MCP manager (kills stdio children, closes HTTP).
func (m mcpTools) Close() error {
	if m.close != nil {
		return m.close()
	}
	return nil
}

// Defs implements ToolRegistry: the discovered MCP tool definitions.
func (m mcpTools) Defs() []ToolDef {
	src := m.mgr.Defs()
	out := make([]ToolDef, len(src))
	for i, d := range src {
		out[i] = ToolDef{Name: d.Name, Description: d.Description, ParamsJSON: d.ParamsJSON}
	}
	return out
}

// Execute implements ToolRegistry: route a call to the MCP server.
func (m mcpTools) Execute(ctx context.Context, name, argsJSON string) (string, error) {
	return m.mgr.Execute(ctx, name, argsJSON)
}

// emitTurnUsage emits ONE usage record for a provider turn (D2, opencode step_finish parity — per
// turn, not per session).
func (b *NativeBridge) emitTurnUsage(ctx context.Context, exec db.ExecutionRow, manifest scheduler.ExecutionManifest, u Usage) {
	provider, model, ok := adapter.SplitForServe(manifest.ModelRef)
	if !ok {
		provider, model = "unknown", "unknown"
	}
	if u.InputTokens == 0 && u.CacheReadTokens == 0 && u.CacheWriteTokens == 0 &&
		u.OutputTokens == 0 && u.ReasoningTokens == 0 && u.CostUSD == 0 {
		return // genuinely empty — no sample (a cache-only turn is kept)
	}
	_ = b.usageRecorder(ctx, scheduler.UsageRecord{
		TenantID:         exec.TenantID,
		ProjectID:        exec.ProjectID,
		TaskID:           exec.TaskID,
		ExecutionID:      exec.ID,
		WorkerID:         exec.WorkerID,
		Provider:         provider,
		Model:            model,
		PromptTokens:     u.InputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens,
		CompletionTokens: u.OutputTokens,
		ReasoningTokens:  u.ReasoningTokens,
		CostUSD:          u.CostUSD,
		// AdapterKind is set here so the record self-describes: the native in-process engine is the
		// "orchicon" kind.
		AdapterKind:   "orchicon",
		CorrelationID: exec.ID,
		WorkflowRunID: exec.WorkflowRunID,
		// SPEED: the instants the streaming loop observed for this turn. The single mapper reduces them
		// to nullable milliseconds, so a turn that streamed nothing lands as NULL rather than 0.
		Timing: u.Timing,
	})
}

// persistSession writes the transcript's DB session parts (best-effort).
func (b *NativeBridge) persistSession(ctx context.Context, exec db.ExecutionRow, manifest scheduler.ExecutionManifest) {
	_ = b.sessionStore(ctx, exec.ID, exec.TenantID, nil)
}

// sessionPartsRecorder mirrors a native session's JSONL transcript into the DB session-parts store
// in opencode part shapes (the frontend's transcriptItems parses exactly these).
type sessionPartsRecorder struct {
	mu      sync.Mutex
	store   scheduler.SessionStoreFunc
	execID  string
	tenant  string
	pending []db.SessionPart
	// baseSeq offsets the DB part seq so a follow-up session (whose transcript may start fresh at seq
	// 1) does not collide with the original run's already-stored parts (unique key (tenant,exec,seq).
	baseSeq int64
	// logf reports flush batches (diagnostics; nil-safe).
	logf func(string, ...any)
	// open holds in-flight tool_use parts by callID: the invocation part is stashed at TransToolCall
	// and flushed only when the matching TransToolResult arrives (with state.output merged in).
	open map[string]db.SessionPart
	// text/reason hold the in-flight coalesced streaming runs.
	text   coalesceRun
	reason coalesceRun
	stop   chan struct{}
	// stopped is closed by run() on shutdown.
	started chan struct{}
	stopped chan struct{}
}

func newSessionPartsRecorder(store scheduler.SessionStoreFunc, execID, tenant string) *sessionPartsRecorder {
	return &sessionPartsRecorder{
		store:   store,
		execID:  execID,
		tenant:  tenant,
		open:    map[string]db.SessionPart{},
		started: make(chan struct{}),
		stop:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
}

// start launches the flush pump (Start calls this once, before Run).
func (r *sessionPartsRecorder) start() {
	close(r.started)
	go r.run()
}

// observe implements the transcript observer contract: convert one JSONL entry into its opencode
// part shape and queue it.
func (r *sessionPartsRecorder) observe(seq int64, typ string, data []byte) {
	// A streaming run never spans a transcript boundary: seal every open run except the one this event
	// continues.
	r.sealStreams(typ)
	// sub pushes one derived part for the source event (subIndex < 256).
	sub := func(subIndex int64, kind string, payload map[string]any) {
		r.push(r.part(seq<<8|subIndex, kind, payload))
	}
	switch typ {
	case TransSession:
		// Identity block → the session_info part (pane header parity).
		var d struct {
			Identity Identity `json:"identity"`
		}
		if jsonUnmarshal(data, &d) != nil {
			return
		}
		// adapter_kind records that this execution's transport is the native in-process engine; there is
		// deliberately NO serve_url key.
		r.push(r.part(seq<<8, db.SessionPartSessionInfo, map[string]any{
			"session_id":   d.Identity.ExecutionID,
			"adapter_kind": adapter.KindOrchicon,
		}))
	case TransUserMessage:
		var d struct {
			Text   string `json:"text"`
			Source string `json:"source"`
		}
		if jsonUnmarshal(data, &d) != nil || d.Text == "" {
			return
		}
		sub(0, db.SessionPartUserMessage, map[string]any{"text": d.Text, "source": d.Source})
	case TransText:
		var d struct {
			Text string `json:"text"`
		}
		if jsonUnmarshal(data, &d) != nil || d.Text == "" {
			return
		}
		// Coalesce into the in-flight text run rather than one row per token.
		r.appendRun(&r.text, seq, db.SessionPartText, d.Text)
	case TransReasoning:
		var d struct {
			Text string `json:"text"`
		}
		if jsonUnmarshal(data, &d) != nil || d.Text == "" {
			return
		}
		// Reasoning streams per delta too, and dominates the row count —
		// coalesce it by the same rule as text.
		r.appendRun(&r.reason, seq, db.SessionPartReasoning, d.Text)
	case TransToolCall:
		// One turn's assistant tool_use.
		var d struct {
			Text      string     `json:"text"`
			ToolCalls []ToolCall `json:"tool_calls"`
		}
		if jsonUnmarshal(data, &d) != nil {
			return
		}
		sub(0, db.SessionPartStepFinish, map[string]any{})
		sub(1, db.SessionPartStepStart, map[string]any{})
		for i, c := range d.ToolCalls {
			callID := c.ToolCallID
			if callID == "" {
				callID = fmt.Sprintf("%d-%d", seq, i)
			}
			// Guard: an empty ArgsJSON cannot ride json.RawMessage (the
			// encoder rejects empty bytes and would blank the payload).
			args := c.ArgsJSON
			if args == "" {
				args = "{}"
			}
			partBody := map[string]any{
				"tool":   c.Name,
				"callID": callID,
				"state": map[string]any{
					"status": "completed",
					"input":  json.RawMessage(args),
				},
			}
			r.holdOpen(db.SessionPart{
				ExecutionID: r.execID,
				TenantID:    r.tenant,
				Seq:         seq<<8 | int64(2+i),
				Kind:        db.SessionPartToolUse,
				Payload:     db.MarshalPartPayload(map[string]any{"part": partBody}),
			}, callID)
		}
		return
	case TransToolResult:
		// The call's completion: merge state.output into the held invocation part and flush it (one
		// completed part per call).
		d, okData := toolResultFromTranscript(data)
		if !okData {
			return
		}
		callID := d.ToolCall.ToolCallID
		if callID == "" {
			return
		}
		state := map[string]any{"status": "completed", "output": d.Output}
		if d.Err != "" {
			state = map[string]any{"status": "error", "output": d.Err}
		}
		if r.releaseOpen(callID, func(p db.SessionPart) db.SessionPart {
			var pl map[string]any
			_ = jsonUnmarshal(p.Payload, &pl)
			inner, _ := pl["part"].(map[string]any)
			if inner == nil {
				inner = map[string]any{}
			}
			// Preserve the held call's state.input; ride the completion's
			// status/output (an error result flips status to error).
			prevState, _ := inner["state"].(map[string]any)
			prevInput, _ := prevState["input"]
			state["input"] = prevInput
			inner["state"] = state
			pl["part"] = inner
			return db.SessionPart{
				ExecutionID: p.ExecutionID,
				TenantID:    p.TenantID,
				Seq:         p.Seq,
				Kind:        p.Kind,
				Payload:     db.MarshalPartPayload(pl),
			}
		}) {
			return // merged into the held part
		}
		// Orphan completion (no matching held call) — record it standalone
		// so the pane still shows the call.
		sub(0, db.SessionPartToolUse, map[string]any{"part": map[string]any{
			"tool": d.ToolCall.Name, "callID": callID, "state": state,
		}})
	case TransCompaction:
		// The collapse the native engine performed, in the SAME part kind the opencode and claude adapters
		// write (db.SessionPartCompacted) — so one renderer serves all three.
		var d struct {
			Step              int     `json:"step"`
			Reason            string  `json:"reason"`
			MessagesBefore    int     `json:"messages_before"`
			MessagesAfter     int     `json:"messages_after"`
			ToolRoundsEvicted int     `json:"tool_rounds_evicted"`
			FreshTokens       int64   `json:"fresh_tokens"`
			CostUSD           float64 `json:"cost_usd"`
		}
		if jsonUnmarshal(data, &d) != nil {
			return
		}
		sub(0, db.SessionPartCompacted, map[string]any{
			"step": d.Step, "reason": d.Reason,
			"messages_before": d.MessagesBefore, "messages_after": d.MessagesAfter,
			"tool_rounds_evicted": d.ToolRoundsEvicted,
			"fresh_tokens":        d.FreshTokens, "cost_usd": d.CostUSD,
		})
	case TransFinish:
		sub(0, db.SessionPartStepFinish, map[string]any{})
	case TransError:
		var d struct {
			Error string `json:"error"`
		}
		if jsonUnmarshal(data, &d) != nil {
			return
		}
		sub(0, db.SessionPartError, map[string]any{"error": map[string]any{"message": d.Error}})
	default:
		return // state/written_files: no pane-facing shape
	}
}

// holdOpen stashes one tool_use part for callID under mu.
func (r *sessionPartsRecorder) holdOpen(p db.SessionPart, callID string) {
	r.mu.Lock()
	r.open[callID] = p
	r.mu.Unlock()
}

// toolResultFromTranscript decodes a TransToolResult entry tolerantly: the loop marshals ToolCall
// without JSON tags (Go field names — "ToolCallID").
func toolResultFromTranscript(data []byte) (toolResult, bool) {
	var strict toolResult
	if err := jsonUnmarshal(data, &strict); err == nil && strict.ToolCall.ToolCallID != "" {
		return strict, true
	}
	var tagged struct {
		ToolCall struct {
			ToolCallID string `json:"tool_call_id"`
			Name       string `json:"name"`
			ArgsJSON   string `json:"args_json"`
		} `json:"tool_call"`
		Output string `json:"output"`
		Err    string `json:"error"`
	}
	if err := jsonUnmarshal(data, &tagged); err == nil && tagged.ToolCall.ToolCallID != "" {
		return toolResult{
			ToolCall: ToolCall{ToolCallID: tagged.ToolCall.ToolCallID, Name: tagged.ToolCall.Name, ArgsJSON: tagged.ToolCall.ArgsJSON},
			Output:   tagged.Output,
			Err:      tagged.Err,
		}, true
	}
	return toolResult{}, false
}

// releaseOpen pops the held part for callID and, when present, applies merge (state.output
// ride-along) and queues it.
func (r *sessionPartsRecorder) releaseOpen(callID string, merge func(db.SessionPart) db.SessionPart) bool {
	r.mu.Lock()
	p, ok := r.open[callID]
	if ok {
		delete(r.open, callID)
		r.pending = append(r.pending, merge(p))
	}
	r.mu.Unlock()
	return ok
}

// coalesceRun is one in-flight streaming part run: the source event seq that anchors it (0 = none
// open), the chunk sub-index within that anchor, and the text accumulated so far.
type coalesceRun struct {
	seq int64
	sub int64
	buf strings.Builder
}

// maxCoalescedBytes bounds one coalesced part.
const maxCoalescedBytes = 32 * 1024

// appendRun extends a streaming run with one delta.
func (r *sessionPartsRecorder) appendRun(run *coalesceRun, seq int64, kind, text string) {
	if text == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if run.seq == 0 {
		run.seq, run.sub = seq, 0
	}
	rest := text
	for len(rest) > 0 {
		room := maxCoalescedBytes - run.buf.Len()
		if room <= 0 {
			r.sealRunLocked(run, kind)
			room = maxCoalescedBytes - run.buf.Len()
		}
		if len(rest) <= room {
			run.buf.WriteString(rest)
			return
		}
		run.buf.WriteString(rest[:room])
		rest = rest[room:]
		r.sealRunLocked(run, kind)
	}
}

// sealRunLocked queues the buffered run as ONE part (no-op when empty) and advances the run's
// sub-index.
func (r *sessionPartsRecorder) sealRunLocked(run *coalesceRun, kind string) {
	if run.buf.Len() == 0 {
		return
	}
	r.pending = append(r.pending, r.part(run.seq<<8|run.sub, kind,
		map[string]any{"part": map[string]any{"text": run.buf.String()}}))
	run.buf.Reset()
	run.sub++
}

// sealStreams seals every open streaming run except the one keepType continues (keepType == ""
// seals all).
func (r *sessionPartsRecorder) sealStreams(keepType string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if keepType != TransText {
		r.sealRunLocked(&r.text, db.SessionPartText)
		r.text.seq, r.text.sub = 0, 0
	}
	if keepType != TransReasoning {
		r.sealRunLocked(&r.reason, db.SessionPartReasoning)
		r.reason.seq, r.reason.sub = 0, 0
	}
}

// drainOpen seals any streaming run still open, then flushes any still-held invocation parts (a
// session ending without a result: crash/cancel mid-call).
func (r *sessionPartsRecorder) drainOpen() {
	r.sealStreams("")
	r.mu.Lock()
	for callID, p := range r.open {
		var pl map[string]any
		_ = jsonUnmarshal(p.Payload, &pl)
		inner, _ := pl["part"].(map[string]any)
		if inner == nil {
			inner = map[string]any{}
		}
		// Preserve the held input; mark it completed with an empty output
		// (session ended before the result arrived).
		prevState, _ := inner["state"].(map[string]any)
		prevInput, _ := prevState["input"]
		inner["state"] = map[string]any{"status": "completed", "input": prevInput, "output": ""}
		pl["part"] = inner
		p.Payload = db.MarshalPartPayload(pl)
		r.pending = append(r.pending, p)
		delete(r.open, callID)
	}
	r.mu.Unlock()
}

func (r *sessionPartsRecorder) part(seq int64, kind string, payload map[string]any) db.SessionPart {
	return db.SessionPart{
		ExecutionID: r.execID,
		TenantID:    r.tenant,
		// Offset by baseSeq<<8 so a follow-up session whose transcript starts fresh does not collide with
		// the original run's stored parts (unique key (tenant,exec,seq) ON CONFLICT DO NOTHING would drop.
		Seq:     seq + r.baseSeq<<8,
		Kind:    kind,
		Payload: db.MarshalPartPayload(payload),
	}
}

func (r *sessionPartsRecorder) push(p db.SessionPart) {
	r.mu.Lock()
	r.pending = append(r.pending, p)
	r.mu.Unlock()
}

// run flushes every 2s until Close.
func (r *sessionPartsRecorder) run() {
	defer close(r.stopped)
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.stop:
			r.flush()
			return
		case <-t.C:
			r.flush()
		}
	}
}

func (r *sessionPartsRecorder) flush() {
	r.mu.Lock()
	if len(r.pending) == 0 || r.store == nil {
		r.pending = nil
		r.mu.Unlock()
		return
	}
	batch := r.pending
	r.pending = nil
	r.mu.Unlock()
	if r.store != nil {
		if err := r.store(context.Background(), r.execID, r.tenant, batch); err != nil {
			if r.logf != nil {
				r.logf("orchicon: session-parts flush failed", "execution", r.execID, "parts", len(batch), "error", err)
			}
		} else if r.logf != nil {
			r.logf("orchicon: session-parts flushed", "execution", r.execID, "parts", len(batch))
		}
	}
}

// Close drains both pending parts and any still-held open tool calls, then stops the pump.
func (r *sessionPartsRecorder) Close() {
	r.drainOpen()
	r.flush()
	select {
	case <-r.stop:
		// already closed
	default:
		close(r.stop)
	}
	select {
	case <-r.started:
		// Pump was started: its exit-path flush covers everything queued up to close(r.stop).
		select {
		case <-r.stopped:
		case <-time.After(2 * time.Second):
		}
	default:
		// Pump never started — nothing to wait for.
	}
}

// transcriptPath returns the JSONL path for a session id.
func transcriptPath(projectDir, sessionID string) string {
	return fmt.Sprintf("%s/.orchicon/sessions/%s.jsonl", projectDir, sessionID)
}

// identityFromReplay extracts the identity block from a replayed
// transcript (the first `session` event).
func identityFromReplay(evs []replayEvent) Identity {
	for _, e := range evs {
		if e.Type != TransSession {
			continue
		}
		var d struct {
			Identity Identity `json:"identity"`
		}
		if err := jsonUnmarshal(e.Data, &d); err == nil {
			return d.Identity
		}
	}
	return Identity{}
}

// verifyContinuationIdentity loads the prior session's transcript and confirms it belongs to the
// SAME worker as the continuing execution (identity isolation by construction.
func verifyContinuationIdentity(priorPath string, exec db.ExecutionRow) error {
	evs, err := Load(priorPath)
	if err != nil {
		return fmt.Errorf("load prior transcript: %w", err)
	}
	prior := identityFromReplay(evs)
	if prior.WorkerID == "" {
		return fmt.Errorf("prior session has no identity block")
	}
	if exec.WorkerID != "" && prior.WorkerID != exec.WorkerID {
		return fmt.Errorf("prior session belongs to worker %q, execution is worker %q (identity isolation)", prior.WorkerID, exec.WorkerID)
	}
	return nil
}

// jsonUnmarshal is a tiny indirection for testability.
var jsonUnmarshal = func(b []byte, v any) error {
	return json.Unmarshal(b, v)
}

// tenantOf is a placeholder seam for tenant verification of a prior session; the transcript
// identity carries the tenant id directly, so this resolves it from the replay identity.
func tenantOf(sessionID string, id Identity) string {
	return id.TenantID
}

// followUpReplyWindow bounds how long a follow-up waits for the model's reply (opencode parity).
func followUpReplyWindow() time.Duration {
	return envDuration("ORCHICON_FOLLOWUP_REPLY_WINDOW", 30*time.Minute)
}

// followerDefaultPrompt is the belt-and-suspenders fallback when a caller does not supply a
// per-turn system prompt.
func followUpDefaultPrompt() string {
	return "You are answering a follow-up question from the user about the work you just completed. Be concise and directly address the question. If the requested change is substantial, describe the concrete plan before making it."
}
