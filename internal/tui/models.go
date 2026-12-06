// models.go — the /models command, the model picker it opens, and the composer's session stat strip
// (context / tokens / cache / cost).
package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	tea "github.com/charmbracelet/bubbletea"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tui/modelpick"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
	"github.com/beardedparrott/orchicon/internal/tui/screens/overview"
)

// sessionMetrics is the OPEN conversation's usage roll-up — the numbers the
// composer's bottom-right stat strip shows.
type sessionMetrics struct {
	have      bool
	model     string
	ctxUsed   int64 // input tokens on the LATEST turn (context occupancy)
	ctxWindow int64 // the model's window (0 = unknown)
	tokens    int64 // session total (all turns)
	cacheRead int64
	prompt    int64
	costUSD   float64
	// The billing parity with the cost explorer (and the web strip): the session's record count
	// and how many of them are plan-quota. The cost segment renders "Included in plan" (never
	// "$0.0000") when every record is plan-quota — counting here is load-bearing, because a bare
	// costUSD of 0 cannot tell "the plan paid" from "metered and free".
	recordCount      int
	planQuotaRecords int

	// speed is the open conversation's recent speed, for the figures ABOVE the stat strip.
	// SpeedSegs is already formatted by the SHARED formatter
	// (internal/tui/screens/overview/speed_format.go — the same one the GUI's
	// frontend/src/lib/speed-format.ts is checked against), so the two clients cannot print different
	// strings for the same session. SpeedThin says the average rests on fewer than
	// overview.LowSampleThreshold measured turns.
	speed       *apiv1.SpeedSummary
	speedSegs   []string
	speedThin   bool
	speedLoaded bool
}

// metricsMsg carries a finished metrics read.
type metricsMsg struct {
	convID string
	m      sessionMetrics
	err    error
}

// --- /models ----------------------------------------------------------------

// openModelsPicker opens the three-tier model picker seeded from the CURRENT conversation's
// model_ref (the operator's ask: "/models ...
func (m *App) openModelsPicker() tea.Cmd {
	subject := "new conversation"
	if m.chatConvID != "" {
		subject = m.chatConvID
	}
	mp := kit2.NewModelPicker("Ask model — " + subject)
	mp.PreferredAdapter = modelpick.NativeAdapterKind
	mp.SetScreen(m.width, m.height)
	mp.LoadAdapters = m.loadModelKinds
	mp.LoadProviders = m.loadModelProviders
	mp.LoadModels = m.loadModelModels
	m.modelPicker = mp
	// No Commit/Cancel callbacks: the shell closes the modal itself once the picker reports Done
	// (finishAskModelPicker, called from the picker's key and mouse handling in router.go).
	kind, provider, model := modelpick.SplitRef(m.currentAskModel())
	return mp.Open(kind, provider, model)
}

// finishAskModelPicker closes the /models modal when the picker reports it is DONE, applying the
// choice.
func (m *App) finishAskModelPicker() tea.Cmd {
	if m.modelPicker == nil || !m.modelPicker.Done() {
		return nil
	}
	ref, committed := m.modelPicker.Ref(), m.modelPicker.Committed()
	m.modelPicker = nil
	if !committed {
		return nil
	}
	return m.commitAskModel(ref)
}

// commitAskModel writes the chosen ref.
func (m *App) commitAskModel(ref string) tea.Cmd {
	if m.chatConvID != "" {
		m.dock.SetError("")
		m.dock.SetNotice("ask model → " + ref + " (applies from the next message)")
		return m.chat.SetConversationModel(m.chatConvID, ref)
	}
	m.chat.SetPendingModel(ref)
	m.dock.SetNotice("ask model → " + ref + " (applies to the next new conversation)")
	return nil
}

// currentAskModel is the ref the composer reports and the picker seeds from, following the GUI's
// chain: the open conversation's model_ref, else the pending selection for a new chat.
func (m *App) currentAskModel() string {
	// THE OPEN CONVERSATION'S ROW IS READ FROM THE SHELL'S OWN LIST, not the chat controller's:
	// chat.Controller.Conversations() returns a slice nothing ever writes.
	if m.chatConvID != "" {
		if c, ok := m.conversationByID(m.chatConvID); ok && c.ModelRef != "" {
			return c.ModelRef
		}
	}
	if m.chat == nil {
		return m.askDefaultModel
	}
	if pending := m.chat.PendingModel(); pending != "" {
		return pending
	}
	return m.askDefaultModel
}

// fullsendOn reports whether the OPEN conversation is in FULLSEND.
func (m *App) fullsendOn() bool {
	if m.chatConvID == "" {
		return false
	}
	for _, c := range m.conversations {
		if c.ID == m.chatConvID {
			return c.Fullsend
		}
	}
	return false
}

// fullsendBadge is the composer indicator's text — EMPTY when the mode is off, because the mode is
// the absence of asking and there is nothing to show while the gate is doing its job.
func (m *App) fullsendBadge() string {
	if !m.fullsendOn() {
		return ""
	}
	return "FULLSEND"
}

// currentModeLabel is the mode's display name for the composer's pill and the `/mode` report.
func (m *App) currentModeLabel() string {
	if m.chat == nil {
		return ""
	}
	// THE SHELL'S OWN LIST, not the controller's.
	mode := m.chat.PendingMode()
	if m.chatConvID != "" {
		for _, c := range m.conversations {
			if c.ID == m.chatConvID {
				mode = c.Mode
			}
		}
	}
	switch mode {
	case apiv1.ConversationMode_CONVERSATION_MODE_BRAINSTORM:
		return "brainstorm"
	case apiv1.ConversationMode_CONVERSATION_MODE_ITERATION:
		return "iteration"
	case apiv1.ConversationMode_CONVERSATION_MODE_QUICK_WORK:
		return "quick work"
	case apiv1.ConversationMode_CONVERSATION_MODE_UNSPECIFIED:
		return "brainstorm" // the server default
	default:
		return strings.ToLower(mode.String())
	}
}

// modeSwitchLabel names a mode for the `/mode` confirmation, from the ENUM rather than from the
// operator's argument.
func (m *App) modeSwitchLabel(mode apiv1.ConversationMode) string {
	switch mode {
	case apiv1.ConversationMode_CONVERSATION_MODE_ITERATION:
		return "iteration"
	case apiv1.ConversationMode_CONVERSATION_MODE_QUICK_WORK:
		return "quick work"
	default:
		return "brainstorm"
	}
}

// --- picker loads (shared cascade) ------------------------------------------

func (m *App) loadModelKinds() tea.Cmd {
	cl := m.clients
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		kinds, ask, err := modelpick.FetchKinds(ctx, cl)
		return modelpick.KindsMsg{Kinds: kinds, AskCapable: ask, Err: err}
	}
}

func (m *App) loadModelProviders(kind string) tea.Cmd {
	cl := m.clients
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		opts, err := modelpick.FetchProviders(ctx, cl, kind)
		return modelpick.ProvidersMsg{Adapter: kind, Opts: opts, Err: err}
	}
}

func (m *App) loadModelModels(kind, provider string) tea.Cmd {
	cl := m.clients
	return func() tea.Msg {
		// CLI discovery shells out, so it gets a longer budget than a read.
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		opts, degraded, err := modelpick.FetchModels(ctx, cl, kind, provider)
		return modelpick.ModelsMsg{Adapter: kind, Provider: provider, Opts: opts, Degraded: degraded, Err: err}
	}
}

func (m *App) applyModelKinds(msg modelpick.KindsMsg) tea.Cmd {
	if m.modelPicker == nil {
		return nil // a late load must never resurrect a closed picker
	}
	if msg.Err != nil {
		m.modelPicker.SetLoadErr(modelpick.FriendlyErr(msg.Err))
		return nil
	}
	m.modelPicker.SetAdapters(msg.Kinds, msg.AskCapable)
	return m.modelPicker.Sync()
}

func (m *App) applyModelProviders(msg modelpick.ProvidersMsg) tea.Cmd {
	if m.modelPicker == nil {
		return nil
	}
	if msg.Err != nil {
		m.modelPicker.SetLoadErr(modelpick.FriendlyErr(msg.Err))
		return nil
	}
	m.modelPicker.SetProviders(msg.Adapter, msg.Opts)
	return m.modelPicker.Sync()
}

func (m *App) applyModelModels(msg modelpick.ModelsMsg) tea.Cmd {
	if m.modelPicker == nil {
		return nil
	}
	if msg.Err != nil {
		m.modelPicker.SetLoadErr(modelpick.FriendlyErr(msg.Err))
		return nil
	}
	m.modelPicker.SetModels(msg.Adapter, msg.Provider, msg.Opts, msg.Degraded)
	return nil
}

// --- session metrics --------------------------------------------------------

// refreshMetrics re-reads the open conversation's usage roll-up: the session totals, cache counters
// and cost come from GetUsage scoped by session_id (the read-back path added for exactly this).
func (m *App) refreshMetrics() tea.Cmd {
	convID := m.chatConvID
	if convID == "" {
		m.metrics = sessionMetrics{}
		m.syncComposerStats()
		return nil
	}
	// The figures belong to a conversation: opening a new one clears the previous conversation's
	// numbers rather than leaving them on screen until the read lands.
	m.metrics.speedSegs = nil
	m.metrics.speedLoaded = false
	m.syncComposerStats()
	cl := m.clients
	model := m.currentAskModel()
	cachedWindow := int64(0)
	needWindow := false
	if model != "" {
		// Only a NON-ZERO window counts as resolved.
		if m.ctxWindowFor == model && m.ctxWindow > 0 {
			cachedWindow = m.ctxWindow
		} else {
			needWindow = true
		}
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		out := sessionMetrics{have: true, model: model, ctxWindow: cachedWindow}
		if cl != nil && cl.AIGateway != nil {
			resp, err := cl.AIGateway.GetUsage(ctx, connect.NewRequest(&apiv1.GetUsageRequest{
				SessionId: convID,
				PageSize:  200,
			}))
			if err != nil {
				return metricsMsg{convID: convID, err: err}
			}
			out = foldUsageRecords(out, resp.Msg.GetRecords())
		}
		if needWindow && model != "" {
			if w, err := modelpick.ContextWindow(ctx, cl, model); err == nil {
				out.ctxWindow = w
			}
		}
		if cl != nil && cl.AIGateway != nil {
			// Same scope as the read above (the conversation) and the same model ref, grouped by
			// adapter × model: "this conversation's model ON ITS ADAPTER". The server splits the ref
			// exactly as the usage recorder wrote it, so the rows matched are the rows described.
			var groups []*apiv1.SpeedSummary
			if sp, err := cl.AIGateway.GetSpeedSummary(ctx, connect.NewRequest(&apiv1.GetSpeedSummaryRequest{
				SessionId: convID,
				ModelRef:  model,
				GroupBy:   apiv1.SpeedGroupBy_SPEED_GROUP_BY_ADAPTER_MODEL,
			})); err == nil {
				groups = sp.Msg.GetGroups()
			}
			// A failed read or an empty group list both land in the UNSET row, never in silence: the
			// composer answers "nothing measured here" with `speed —`, which is the em dash the GUI's
			// AskSpeedStats prints for the same summary. It never fails the whole metrics read either —
			// tokens and cost are still worth showing.
			segs, thin := speedFromGroups(groups)
			out.speedSegs = segs
			out.speedThin = thin
			out.speedLoaded = true
		}
		return metricsMsg{convID: convID, m: out}
	}
}

// speedFromGroups picks the open conversation's speed group and renders it through the SHARED
// formatter (internal/tui/screens/overview/speed_format.go — the same code the GUI's
// frontend/src/lib/speed-format.ts is checked against, so the two clients cannot print different
// strings for the same session).
//
// NO GROUPS IS NOT NO ROW. An empty list — nothing measured for this model on this adapter, or a read
// that failed — passes nil to the formatter, whose nil case IS the unset row: `speed —`. Leaving the
// segments empty instead would drop the row entirely, and a composer that says nothing about speed is
// indistinguishable from a composer whose speed figures were never implemented. Silence and
// "nothing measured" are different claims; only the em dash states the second one.
func speedFromGroups(groups []*apiv1.SpeedSummary) (segs []string, thin bool) {
	var g *apiv1.SpeedSummary
	if len(groups) > 0 {
		g = groups[0]
	}
	return overview.FormatSpeedSegments(g), overview.IsThinSpeed(g)
}

// foldUsageRecords rolls a conversation's usage records (NEWEST FIRST) into the strip's numbers.
//
// Context occupancy comes from the NEWEST record: the sum across turns is not the context size. That
// record's occupancy is the ADAPTER'S OWN report (ContextTokens) when it gave one, else its input side
// (prompt + cache reads + cache writes). The preference is load-bearing: an adapter that runs a whole
// turn behind one usage row (agy) stores the turn's CUMULATIVE spend in the token columns, so deriving
// occupancy from them rendered "ctx 6.0M/1.0M". It mirrors summarizeAskMetrics in the web client
// (frontend/src/lib/ask-metrics-format.ts) — the two must agree.
func foldUsageRecords(out sessionMetrics, records []*apiv1.UsageRecord) sessionMetrics {
	for i, r := range records {
		out.tokens += r.GetTotalTokens()
		out.cacheRead += r.GetCacheReadTokens()
		out.prompt += r.GetPromptTokens()
		out.costUSD += r.GetCostUsd()
		out.recordCount++
		// Billing parity: a plan-quota turn is "the plan paid", not "$0.0000".
		if r.GetBilling() == db.BillingPlanQuota {
			out.planQuotaRecords++
		}
		if i == 0 {
			if reported := r.GetContextTokens(); reported > 0 {
				out.ctxUsed = reported
			} else {
				out.ctxUsed = r.GetPromptTokens() + r.GetCacheReadTokens() + r.GetCacheWriteTokens()
			}
		}
	}
	return out
}

// applyMetrics installs a finished read, dropping a result that belongs to a
// conversation the operator has already left.
func (m *App) applyMetrics(msg metricsMsg) tea.Cmd {
	if msg.convID != m.chatConvID {
		return nil // stale: the operator moved on
	}
	if msg.err != nil {
		// Keep the last good numbers rather than blanking the strip — a
		// transient usage-read failure must not erase the operator's context.
		return nil
	}
	m.metrics = msg.m
	if msg.m.ctxWindow > 0 {
		m.ctxWindowFor, m.ctxWindow = msg.m.model, msg.m.ctxWindow
	} else {
		// 0 means UNRESOLVED, not "no window": leave it un-cached so the next refresh retries (the provider
		// list may still be loading) instead of freezing a missing context limit onto the strip.
		m.ctxWindowFor = ""
	}
	m.syncComposerStats()
	return nil
}

// syncComposerStats pushes the stat strip and the mode pill into the composer.
func (m *App) syncComposerStats() {
	// The MODEL goes in its own field (rendered left) rather than being prefixed to the stats: a long
	// ref pushed the right-aligned numbers past the pane edge and clipped the cost.
	m.dock.Model = m.metricsModel()
	m.dock.Stats = m.metricsStats()
	// The speed figures sit ABOVE the stat strip as their own wrapped rows (the dock counts them in
	// Lines() and in maxInputRows, so nothing is pushed off-screen at narrow widths).
	m.dock.Speed = m.metrics.speedSegs
	m.dock.SpeedThin = m.metrics.speedThin
	m.dock.Mode = m.currentModeLabel()
	// The FULLSEND badge, pushed from the SAME list the mode pill reads (the comment above applies to
	// it too: any site that reloads the conversation list must re-push the strip.
	m.dock.Fullsend = m.fullsendBadge()
}

// composerModelDiverged reports whether the open conversation's rail row now names a model
// different from the one the current metrics describe.
func (m *App) composerModelDiverged() bool {
	if m.chatConvID == "" || m.metrics.model == "" {
		return false
	}
	c, ok := m.conversationByID(m.chatConvID)
	if !ok || c.ModelRef == "" {
		return false
	}
	return c.ModelRef != m.metrics.model
}

// metricsModel is the ask model ref for the strip's left side ("" when unknown).
func (m *App) metricsModel() string {
	if m.chatConvID == "" {
		return ""
	}
	return m.currentAskModel()
}

// metricsStats is the NUMERIC half of the strip (no model) — the right side.
func (m *App) metricsStats() string {
	if m.chatConvID == "" {
		return ""
	}
	mx := m.metrics
	if !mx.have {
		return ""
	}
	segs := make([]string, 0, 4)
	segs = append(segs, "ctx "+fmtCtx(mx.ctxUsed, mx.ctxWindow))
	segs = append(segs, modelpick.FmtTokens(mx.tokens)+" tok")
	if ratio, ok := cacheHitRatio(mx.cacheRead, mx.prompt); ok {
		segs = append(segs, "cache "+ratio+" ("+modelpick.FmtTokens(mx.cacheRead)+")")
	}
	segs = append(segs, fmtAskCost(mx.costUSD, mx.planQuotaRecords, mx.recordCount))
	return strings.Join(segs, " · ")
}

// metricsLine renders the composer's bottom-right stat strip: the ask model, the context occupancy
// against the model's window, the session token total.
func (m *App) metricsLine() string {
	if m.chatConvID == "" {
		return ""
	}
	mx := m.metrics
	segs := make([]string, 0, 5)
	if mx.model != "" {
		segs = append(segs, mx.model)
	}
	if !mx.have {
		return strings.Join(segs, " · ")
	}
	segs = append(segs, "ctx "+fmtCtx(mx.ctxUsed, mx.ctxWindow))
	segs = append(segs, modelpick.FmtTokens(mx.tokens)+" tok")
	if ratio, ok := cacheHitRatio(mx.cacheRead, mx.prompt); ok {
		segs = append(segs, "cache "+ratio+" ("+modelpick.FmtTokens(mx.cacheRead)+")")
	}
	segs = append(segs, fmtAskCost(mx.costUSD, mx.planQuotaRecords, mx.recordCount))
	return strings.Join(segs, " · ")
}

// cacheHitRatio is the share of INPUT tokens served from the prompt cache: cache_read / (cache_read
// + uncached input).
func cacheHitRatio(cacheRead, prompt int64) (string, bool) {
	denom := cacheRead + prompt
	if denom <= 0 {
		return "", false
	}
	pct := float64(cacheRead) / float64(denom) * 100
	return fmt.Sprintf("%.0f%%", pct), true
}

// fmtCtx renders context occupancy against the window, degrading to the bare
// occupancy when the window is unknown (never a fabricated denominator).
func fmtCtx(used, window int64) string {
	if window > 0 {
		return modelpick.FmtTokens(used) + "/" + modelpick.FmtTokens(window)
	}
	return modelpick.FmtTokens(used)
}

// fmtCost renders the session cost at the precision the usage records carry.
func fmtCost(usd float64) string {
	return fmt.Sprintf("$%.4f", usd)
}

// planQuotaLabel is what the strip shows in place of a dollar amount when a session's cost is
// covered by a subscription plan. It mirrors the backend's "zero is not free" language
// (orchicon.BillingDisclaimer, internal/orchicon/catalog_data.go): a plan-quota run costs $0
// because the operator's plan already paid for it, which is a DIFFERENT claim from "free".
const planQuotaLabel = "Included in plan"

// fmtAskCost renders the strip's cost segment with the SAME three cases the web strip and the cost
// explorer use:
//
//   - every record is plan-quota  → "Included in plan" (never "$0.0000")
//   - a mix of plan-quota and metered → "$1.2345 + 2 plan-quota turns"
//   - no plan-quota records → "$1.2345", exactly as before
//
// planQuotaRecords counts the session's plan-quota records and recordCount the session's total, so
// the two together say whether the session is wholly, partly or not at all plan-covered.
func fmtAskCost(usd float64, planQuotaRecords, recordCount int) string {
	if planQuotaRecords <= 0 {
		return fmtCost(usd)
	}
	if recordCount > 0 && planQuotaRecords >= recordCount {
		return planQuotaLabel
	}
	turns := "turns"
	if planQuotaRecords == 1 {
		turns = "turn"
	}
	return fmt.Sprintf("%s + %d plan-quota %s", fmtCost(usd), planQuotaRecords, turns)
}
