// Package overview implements the Overview screen on the kit2 primitives: the plane's aggregate
// state in three GUI-parity sources — Dashboard (executions/work items by status.
package overview

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	tea "github.com/charmbracelet/bubbletea"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/client"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
	"github.com/beardedparrott/orchicon/internal/tui/screens/screenkit"
	"github.com/beardedparrott/orchicon/internal/tui/stream"
	"github.com/beardedparrott/orchicon/internal/tui/subs"
	"github.com/beardedparrott/orchicon/internal/tui/theme"
)

// Model is the Overview screen.
type Model struct {
	kit2.Base
	cl       *client.Clients
	reg      *subs.Registry
	tenantID string // "" lets the plane resolve it from the credential
	sub      *stream.Sub[*apiv1.StreamTelemetryResponse]
	// wfSub is the tenant-wide workflow-event stream: the Ops Deck's live feed (D3 — one stream for the
	// whole board, never a per-row stream).
	wfSub       *stream.Sub[*apiv1.StreamWorkflowEventsResponse]
	reconnected bool

	// ops is the Ops Deck source's own state (snapshot, filters, thunks).
	ops opsState
	// w is the last window width; rows are laid out against it (narrow terminals elide sooner).
	w int
	// opsPendingJump/opsPendingCmd carry a Cmd produced by a callback that had no way to return one
	// (OnActivate, OnEditDone); Update drains them.
	opsPendingJump tea.Cmd
	opsPendingCmd  tea.Cmd
}

// New builds the screen.
func New(cl *client.Clients, reg *subs.Registry, tenantID string) *Model {
	m := &Model{cl: cl, reg: reg, tenantID: tenantID}
	m.NameStr = "overview"
	m.AddSource("dashboard", "Dashboard", m.fetchDashboard)
	// Ops Deck sits SECOND (after Dashboard, so existing muscle memory still lands on Dashboard); nav
	// and the /ops-deck slash command are generated from Sources(), so nothing else needs touching.
	m.AddSource("ops-deck", "Ops Deck", m.fetchOpsDeck)
	m.AddSource("telemetry", "Telemetry", m.fetchTelemetry)
	m.AddSource("cost-explorer", "Cost Explorer", m.fetchCost)
	m.AddSource("usage", "Usage Records", m.fetchUsage)
	m.SetDetail(m.detail)
	// Section headers on the Ops Deck describe their section instead of leaving the last item on screen.
	m.SetGroupDetail(m.opsGroupDetail)
	// Empty states name WHY the pane is empty (never a bare "nothing here").
	m.Base.SetSourceEmpty("dashboard", "no plane data to aggregate — the plane returned no executions, work items, workers, or runtime images")
	m.Base.SetSourceEmpty("ops-deck", opsEmptyText("6h"))
	m.Base.SetSourceEmpty("telemetry", "no traces in the window — the telemetry backend returned no spans (it may not be configured/reachable)")
	m.Base.SetSourceEmpty("cost-explorer", "no usage records — the AI gateway recorded no LLM usage/cost in this window")
	m.Base.SetSourceEmpty("usage", "no usage records — the AI gateway recorded no LLM calls in this window")
	m.Base.SetStatuses([]kit2.StatusMsg{
		{Name: "telemetry", Status: "idle"},
		{Name: "workflow-events", Status: "idle"},
		{Name: "ops-pulse", Status: "idle"},
	})
	bindOpsThunks(m)
	m.OnActivate = func() (bool, tea.Cmd) {
		it, ok := m.Base.ActiveItem()
		if !ok || !m.opsActiveKey() {
			return false, nil
		}
		if !m.opsActivate(it.ID) {
			return false, nil
		}
		return true, m.drainOpsPending()
	}
	return m
}

func (m *Model) Name() string { return "overview" }

// EnsureSubscriptions starts the telemetry live stream once (idempotent;
// the shell calls it on every switch to this tab).
func (m *Model) EnsureSubscriptions() {
	if m.sub == nil {
		m.sub = m.reg.Telemetry(m.cl, m.tenantID)
	}
	if m.wfSub == nil {
		// The same tenant-wide stream the Execution screen opens; a different subscription NAME, so the
		// shared registry keeps them apart.
		m.wfSub = m.reg.WorkflowEvents(m.cl, m.tenantID)
	}
	if m.ops.pulseSub == nil {
		// The deck's LIVE "doing now" feed (feature D4). ONE stream for the whole deck — it carries a
		// coalesced pulse per execution per second, so there is nothing to gain from one per row and
		// everything to lose (that is the Heads-Up grid failure). Its own subscription name, "ops-pulse",
		// so its pokes reach this screen's waiter and not the Execution screen's.
		//
		// The callback runs on the STREAM goroutine: it folds the batch into the deck's map and flags a
		// terminal batch, and nothing else — no fetch, no Cmd. Update consumes the flag on the tea loop,
		// which is the only place a Cmd can be returned.
		m.ops.pulseSub = m.reg.OpsPulse(m.cl, m.tenantID, m.opsProjectID(), m.ingestOpsPulse)
	}
}

// Close unsubscribes (tab switch = unsubscribe).
func (m *Model) Close() {
	m.reg.CloseAll()
	m.sub, m.wfSub = nil, nil
	m.ops.pulseSub = nil
	// Cancel an outstanding fallback tick: its generation no longer matches, so it is dropped.
	m.ops.tickGen++
	m.ops.tickArmed = false
}

func (m *Model) SetSize(w, h int) {
	m.Base.SetSize(w, h)
	prevW := m.w
	m.w = w
	// Rows are laid out against the width, so a resize re-seeds them from the held snapshot (the
	// selection survives: Table.SetItems restores the previous cursor item).
	if prevW != w && m.opsHeld() {
		m.Base.LoadItems(srcOpsDeck, m.opsItems(m.Base.ListPaneWidth()), "")
	}
}

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.Load(),
		m.reg.WaitStatus("telemetry"), m.reg.WaitEventPoke("telemetry"),
		m.reg.WaitStatus("workflow-events"), m.reg.WaitEventPoke("workflow-events"),
		m.reg.WaitStatus("ops-pulse"), m.reg.WaitEventPoke("ops-pulse"),
	}
	if m.Base.ActiveSourceName() == srcOpsDeck {
		if c := m.armOpsTick(); c != nil {
			cmds = append(cmds, c)
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) Update(msg tea.Msg) (screenkit.Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.SetSize(msg.Width, msg.Height)
		return m, nil

	case subs.EventPokeMsg:
		// Pokes are overflow-dropping per subscription name (cap-1), so a burst of N events collapses to
		// ONE refetch. Re-arm the waiter for the stream that poked — never for a fixed name, or a second
		// stream would spawn a duplicate waiter for the first.
		switch msg.Name {
		case "telemetry":
			// A live telemetry event landed: refresh the panes that consume usage/trace data.
			cmds := []tea.Cmd{m.reg.WaitEventPoke("telemetry")}
			for _, src := range []string{"telemetry", "cost-explorer", "usage"} {
				if c := m.Base.Refresh(src); c != nil {
					cmds = append(cmds, c)
				}
			}
			return m, tea.Batch(cmds...)
		case "ops-pulse":
			// A pulse batch landed. Re-arm the waiter ALWAYS. The DATA is already in the deck's map (the
			// stream callback put it there), so the repaint needs no RPC — that is the whole point of the
			// feed: the LIVE row's activity tail moves without a GetOpsSnapshot. Only a TERMINAL pulse is
			// worth a refetch (the lane is about to change shape), and it coalesces through the same gate
			// as the workflow-event pokes so a wave of completions costs one RPC.
			cmd := m.pokeWait("ops-pulse")
			if !m.takeOpsPulseTerminal() {
				// Rebuilding the rows from the HELD snapshot re-renders the new activity text. This is
				// local: opsItems reads m.ops.snap, no fetch.
				if m.opsHeld() {
					m.Base.LoadItems(srcOpsDeck, m.opsItems(m.Base.ListPaneWidth()), "")
				}
				return m, cmd
			}
			if !m.opsRefreshCoalesced() {
				return m, cmd
			}
			if c := m.Base.Refresh(srcOpsDeck); c != nil {
				return m, tea.Batch(cmd, c)
			}
			m.ops.mu.Lock()
			m.ops.refreshArmed = false
			m.ops.mu.Unlock()
			return m, cmd

		case "workflow-events":
			// A workflow event landed: the Ops Deck's lanes/steps/vitals may all have moved. Re-arm the
			// waiter ALWAYS (the stream keeps flowing) but refetch only when no fetch is already in
			// flight, so a burst of N pokes costs one snapshot RPC rather than N (D3).
			cmd := m.pokeWait("workflow-events")
			if !m.opsRefreshCoalesced() {
				return m, cmd
			}
			if c := m.Base.Refresh(srcOpsDeck); c != nil {
				return m, tea.Batch(cmd, c)
			}
			// No ops-deck source to refresh: release the flag so a later poke is not swallowed.
			m.ops.mu.Lock()
			m.ops.refreshArmed = false
			m.ops.mu.Unlock()
			return m, cmd
		default:
			return m, nil
		}

	case subs.StatusMsg:
		m.Base.SetStatus(msg.Name, string(msg.Status))
		cmd := m.reg.WaitStatus(msg.Name)
		if msg.Status == "open" && m.reconnected {
			// reconnect gap: refetch everything (invalidate-on-reconnect) — covers the Ops Deck too.
			return m, tea.Batch(cmd, m.Load())
		}
		if msg.Status != "open" {
			m.reconnected = true
		}
		return m, cmd

	case opsTickMsg:
		// The 5s fallback. A stale generation or an unfocused source means the tick was cancelled —
		// dropping it here (rather than trying to stop a timer) is the cancellation.
		if msg.gen != m.ops.tickGen || m.Base.ActiveSourceName() != srcOpsDeck {
			return m, nil
		}
		m.ops.tickArmed = false
		cmds := []tea.Cmd{}
		if c := m.armOpsTick(); c != nil {
			cmds = append(cmds, c)
		}
		if c := m.Base.Refresh(srcOpsDeck); c != nil {
			cmds = append(cmds, c)
		}
		return m, tea.Batch(cmds...)

	case opsActionDoneMsg:
		if msg.err != nil {
			m.ops.notice = msg.label + " failed: " + msg.err.Error()
		} else {
			m.ops.notice = msg.label + " ✓"
		}
		if c := m.Base.Refresh(srcOpsDeck); c != nil {
			return m, c
		}
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "r" {
			return m, m.Load()
		}
		if m.opsActiveKey() {
			if handled, cmd := m.opsKey(msg); handled {
				return m, tea.Batch(cmd, m.drainOpsPending())
			}
		}
	}

	before := m.Base.ActiveSourceName()
	if handled, cmd := m.Base.Update(msg); handled {
		// Base may have closed a form/dialog whose callback produced a Cmd (drained here, because the
		// callback has no way to return one).
		cmds := []tea.Cmd{}
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
		if c := m.drainOpsPending(); c != nil {
			cmds = append(cmds, c)
		}
		if after := m.Base.ActiveSourceName(); after == srcOpsDeck && before != srcOpsDeck {
			if c := m.armOpsTick(); c != nil {
				cmds = append(cmds, c)
			}
		}
		return m, tea.Batch(cmds...)
	}
	if after := m.Base.ActiveSourceName(); after == srcOpsDeck && before != srcOpsDeck {
		return m, m.armOpsTick()
	}
	return m, nil
}

func (m *Model) View() string {
	var b strings.Builder
	b.WriteString(m.Base.View())
	b.WriteString("\n")
	hint := "enter: detail focus · ←/→ or h/l: pane · r: refresh · live telemetry stream feeds cost/usage"
	if m.Base.ActiveSourceName() == srcOpsDeck {
		proj := "All"
		if m.ops.projectIdx > 0 && m.ops.projectIdx <= len(m.ops.projects) {
			proj = m.ops.projects[m.ops.projectIdx-1].Name
		}
		hint = "enter: open run · a/x: approve/reject · p: pause/resume · m: message · R: release · " +
			"f: project (" + proj + ") · w: window (" + m.opsLookLabel() + ") · r: refresh"
	}
	// Pad to the window width: the hint must never be the line that overflows a narrow terminal.
	if m.w > 0 {
		hint = kit2.Pad(hint, m.w)
	}
	b.WriteString(theme.HintText.Render(hint))
	return m.Base.Frame(b.String())
}

// ---- Dashboard --------------------------------------------------------

// dashOrder fixes the dashboard row order (deterministic nav + tests).
var dashOrder = []string{"executions", "work-items", "workers", "images", "activity"}

// section is one dashboard aggregate row (list item + detail pane).
type section struct {
	title  string
	meta   string
	fields []kit2.Field
	body   string
}

// fetchDashboard aggregates the plane's state from the four read RPCs the
// dashboard consumes (executions, work items, workers, runtime images).
func (m *Model) fetchDashboard(ctx context.Context, _ string) ([]kit2.Item, string, error) {
	d, anyData, err := m.dashboard(ctx)
	if err != nil {
		return nil, "", err
	}
	if !anyData {
		// No plane data at all: surface the pane's empty state (which names
		// why) instead of five all-zero rows.
		return nil, "", nil
	}
	items := make([]kit2.Item, 0, len(dashOrder))
	for _, id := range dashOrder {
		sec, ok := d[id]
		if !ok {
			continue
		}
		items = append(items, kit2.Item{ID: id, Title: sec.title, Meta: sec.meta})
	}
	return items, "", nil
}

func (m *Model) dashboard(ctx context.Context) (map[string]section, bool, error) {
	exResp, err := m.cl.Executions.ListExecutions(ctx, connect.NewRequest(&apiv1.ListExecutionsRequest{
		TenantId: m.tenantID, PageSize: 200,
	}))
	if err != nil {
		return nil, false, err
	}
	wiResp, err := m.cl.WorkItems.ListWorkItems(ctx, connect.NewRequest(&apiv1.ListWorkItemsRequest{
		TenantId: m.tenantID, PageSize: 200,
	}))
	if err != nil {
		return nil, false, err
	}
	wResp, err := m.cl.Workers.ListWorkers(ctx, connect.NewRequest(&apiv1.ListWorkersRequest{PageSize: 200}))
	if err != nil {
		return nil, false, err
	}
	imResp, err := m.cl.Images.ListRuntimeImages(ctx, connect.NewRequest(&apiv1.ListRuntimeImagesRequest{PageSize: 200}))
	if err != nil {
		return nil, false, err
	}

	exBy := map[string]int{}
	for _, e := range exResp.Msg.GetExecutions() {
		exBy[enumWord(e.GetStatus())]++
	}
	wiBy := map[string]int{}
	for _, w := range wiResp.Msg.GetWorkItems() {
		wiBy[enumWord(w.GetStatus())]++
	}
	wBy := map[string]int{}
	for _, w := range wResp.Msg.GetWorkers() {
		wBy[enumWord(w.GetStatus())]++
	}
	imBy := map[string]int{}
	for _, im := range imResp.Msg.GetRuntimeImages() {
		imBy[enumWord(im.GetStatus())]++
	}

	out := map[string]section{}
	out["executions"] = countSection("Executions by status", exBy, len(exResp.Msg.GetExecutions()))
	out["work-items"] = countSection("Work Items by status", wiBy, len(wiResp.Msg.GetWorkItems()))

	workers := countSection("Workers", wBy, len(wResp.Msg.GetWorkers()))
	workers.fields = append(workers.fields, kit2.Field{
		Key:   "health",
		Value: fmt.Sprintf("%d published (active) · %d not published", wBy["published"], len(wResp.Msg.GetWorkers())-wBy["published"]),
	})
	out["workers"] = workers

	images := countSection("Runtime Images", imBy, len(imResp.Msg.GetRuntimeImages()))
	images.fields = append(images.fields, kit2.Field{
		Key:   "health",
		Value: fmt.Sprintf("%d ready (usable) · %d failed", imBy["ready"], imBy["failed"]),
	})
	out["images"] = images

	var recent strings.Builder
	for i, e := range exResp.Msg.GetExecutions() {
		if i >= 5 {
			break
		}
		recent.WriteString(enumWord(e.GetStatus()) + "  " + e.GetId() + "  " + screenkit.FmtTime(e.GetStartedAt()) + "\n")
	}
	out["activity"] = section{
		title: "Recent activity",
		meta:  fmt.Sprintf("%d execution(s) · newest first", len(exResp.Msg.GetExecutions())),
		fields: []kit2.Field{
			{Key: "executions", Value: screenkit.FmtInt(len(exResp.Msg.GetExecutions()))},
			{Key: "work items", Value: screenkit.FmtInt(len(wiResp.Msg.GetWorkItems()))},
			{Key: "workers", Value: screenkit.FmtInt(len(wResp.Msg.GetWorkers()))},
			{Key: "runtime images", Value: screenkit.FmtInt(len(imResp.Msg.GetRuntimeImages()))},
		},
		body: strings.TrimRight(recent.String(), "\n"),
	}
	anyData := len(exResp.Msg.GetExecutions())+len(wiResp.Msg.GetWorkItems())+
		len(wResp.Msg.GetWorkers())+len(imResp.Msg.GetRuntimeImages()) > 0
	return out, anyData, nil
}

// countSection renders a status histogram (sorted, deterministic).
func countSection(title string, by map[string]int, total int) section {
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fields := []kit2.Field{{Key: "total", Value: screenkit.FmtInt(total)}}
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		fields = append(fields, kit2.Field{Key: k, Value: screenkit.FmtInt(by[k])})
		parts = append(parts, k+" "+strconv.Itoa(by[k]))
	}
	meta := strconv.Itoa(total) + " total"
	if len(parts) > 0 {
		meta += " · " + strings.Join(parts, " · ")
	}
	return section{title: title, meta: meta, fields: fields}
}

// ---- Telemetry --------------------------------------------------------

// fetchTelemetry (telemetry.go) builds the traces/metrics/logs sections.

// traceDetail renders one trace: root fields + the span tree as body text.
func (m *Model) traceDetail(ctx context.Context, id string) (string, []kit2.Field, string, error) {
	// The summary row reports the aggregate the pane is really asking about.
	if id == "summary" {
		resp, err := m.cl.Telemetry.QueryTraces(ctx, connect.NewRequest(&apiv1.QueryTracesRequest{
			Query: &apiv1.TelemetryQuery{Limit: 100},
		}))
		if err != nil {
			return "", nil, "", err
		}
		traces := resp.Msg.GetTraces()
		totalSpans, errSpans := 0, 0
		var slowest *apiv1.Trace
		for _, tr := range traces {
			totalSpans += int(tr.GetSpanCount())
			for _, sp := range tr.GetSpans() {
				if sp.GetStatusCode() == 2 {
					errSpans++
				}
			}
			if slowest == nil || tr.GetDurationUs() > slowest.GetDurationUs() {
				slowest = tr
			}
		}
		fields := []kit2.Field{
			{Key: "traces", Value: screenkit.FmtInt(len(traces))},
			{Key: "spans", Value: screenkit.FmtInt(totalSpans)},
			{Key: "errored spans", Value: screenkit.FmtInt(errSpans)},
			{Key: "degraded", Value: screenkit.FmtBool(resp.Msg.GetDegraded())},
		}
		if slowest != nil {
			fields = append(fields,
				kit2.Field{Key: "slowest trace", Value: slowest.GetRootSpanName()},
				kit2.Field{Key: "slowest", Value: fmtDuration(slowest.GetDurationUs())},
			)
		}
		return "Telemetry — summary", fields, "Select a trace to see its spans.", nil
	}

	resp, err := m.cl.Telemetry.QueryTraces(ctx, connect.NewRequest(&apiv1.QueryTracesRequest{
		Query: &apiv1.TelemetryQuery{TraceId: id, Limit: 1},
	}))
	if err != nil {
		return "", nil, "", err
	}
	var tr *apiv1.Trace
	for _, t := range resp.Msg.GetTraces() {
		if t.GetTraceId() == id {
			tr = t
			break
		}
	}
	if tr == nil && len(resp.Msg.GetTraces()) > 0 {
		tr = resp.Msg.GetTraces()[0]
	}
	if tr == nil {
		return "Trace " + id, []kit2.Field{
			{Key: "trace", Value: id},
			{Key: "note", Value: "trace not returned by the telemetry backend"},
		}, "", nil
	}
	fields := []kit2.Field{
		{Key: "trace", Value: tr.GetTraceId()},
		{Key: "root span", Value: tr.GetRootSpanName()},
		{Key: "duration", Value: fmtDuration(tr.GetDurationUs())},
		{Key: "spans", Value: screenkit.FmtInt(int(tr.GetSpanCount()))},
		{Key: "started", Value: screenkit.FmtTime(tr.GetStartTime())},
	}
	var b strings.Builder
	b.WriteString("spans\n")
	for _, sp := range tr.GetSpans() {
		line := fmt.Sprintf("  %s  %-10s %-28s %s", sp.GetSpanId(), sp.GetService(), sp.GetName(), fmtDuration(sp.GetDurationUs()))
		if sp.GetStatusCode() == 2 {
			line += "  [error: " + sp.GetStatusMessage() + "]"
		}
		b.WriteString(line + "\n")
	}
	return "Trace " + tr.GetRootSpanName(), fields, strings.TrimRight(b.String(), "\n"), nil
}

// ---- Cost Explorer + Usage -------------------------------------------

// tsOf is the protobuf timestamp for a time (the query windows).
func tsOf(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

// costWindow is the lookback the Cost Explorer reports over.
const costWindow = 30 * 24 * time.Hour

// fetchCost rolls the usage up SERVER-SIDE at the GUI's drill-down levels.
func (m *Model) fetchCost(ctx context.Context, _ string) ([]kit2.Item, string, error) {
	var items []kit2.Item

	total, err := m.getCostTotal(ctx)
	if err != nil {
		return nil, "", err
	}
	if total != nil {
		items = append(items, kit2.Item{
			ID:    "total",
			Title: "TOTAL",
			Meta: fmtCostWithPlanQuota(total.GetCostUsd(), total.GetPlanQuotaRecords(), total.GetRecordCount()) +
				" · " + fmtTokens(total.GetTotalTokens()) + " tok · " +
				screenkit.FmtInt(int(total.GetExecutionCount())) + " exec",
		})
	}

	for _, lvl := range []struct {
		rollup apiv1.UsageRollup
		label  string
		noun   string
	}{
		{apiv1.UsageRollup_USAGE_ROLLUP_MODEL, "model", "Models"},
		{apiv1.UsageRollup_USAGE_ROLLUP_PROJECT, "project", "Projects"},
		{apiv1.UsageRollup_USAGE_ROLLUP_TASK, "task", "Tasks"},
	} {
		sums, err := m.getCostSummaries(ctx, lvl.rollup)
		if err != nil {
			return nil, "", err
		}
		if len(sums) == 0 {
			continue
		}
		// GetCost returns the groups; the costliest come first, then we cap.
		sort.SliceStable(sums, func(i, j int) bool { return sums[i].GetCostUsd() > sums[j].GetCostUsd() })
		items = append(items, sectionHeader(lvl.noun, len(sums)))
		for i, s := range sums {
			if i >= signalTopN {
				break
			}
			name := s.GetDisplayName()
			if name == "" {
				name = s.GetGroupKey()
			}
			items = append(items, kit2.Item{
				ID:    lvl.label + ":" + s.GetGroupKey(),
				Title: name,
				Meta: fmtCostWithPlanQuota(s.GetCostUsd(), s.GetPlanQuotaRecords(), s.GetRecordCount()) + " · " +
					fmtTokens(s.GetTotalTokens()) + " tok · " +
					screenkit.FmtInt(int(s.GetExecutionCount())) + " exec",
			})
		}
	}

	// Per-workflow cost (one row per template, aggregating every run).
	if wfs, err := m.getWorkflowCosts(ctx); err == nil && len(wfs) > 0 {
		sort.SliceStable(wfs, func(i, j int) bool { return wfs[i].GetTotalCostUsd() > wfs[j].GetTotalCostUsd() })
		items = append(items, sectionHeader("Workflows", len(wfs)))
		for i, w := range wfs {
			if i >= signalTopN {
				break
			}
			items = append(items, kit2.Item{
				ID:    "workflow:" + w.GetWorkflowId(),
				Title: w.GetWorkflowName(),
				Meta: fmtCost(w.GetTotalCostUsd()) + " · " +
					screenkit.FmtInt(int(w.GetRunCount())) + " runs · " +
					fmtTokens(w.GetTotalTokens()) + " tok",
			})
		}
	}
	return items, "", nil
}

// costWindows is the reporting window (start, end).
func (m *Model) costWindows() (time.Time, time.Time) {
	now := time.Now()
	return now.Add(-costWindow), now
}

// getCostSummaries returns the roll-up at one drill-down level.
func (m *Model) getCostSummaries(ctx context.Context, lvl apiv1.UsageRollup) ([]*apiv1.CostSummary, error) {
	start, end := m.costWindows()
	resp, err := m.cl.AIGateway.GetCost(ctx, connect.NewRequest(&apiv1.GetCostRequest{
		TenantId: m.tenantID,
		Rollup:   lvl,
		Start:    timestamppb.New(start),
		End:      timestamppb.New(end),
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetSummaries(), nil
}

// getCostTotal returns the grand total for the window.
func (m *Model) getCostTotal(ctx context.Context) (*apiv1.CostSummary, error) {
	start, end := m.costWindows()
	resp, err := m.cl.AIGateway.GetCost(ctx, connect.NewRequest(&apiv1.GetCostRequest{
		TenantId: m.tenantID,
		Rollup:   apiv1.UsageRollup_USAGE_ROLLUP_TENANT,
		Start:    timestamppb.New(start),
		End:      timestamppb.New(end),
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetTotal(), nil
}

// getWorkflowCosts returns per-workflow aggregates for the window.
func (m *Model) getWorkflowCosts(ctx context.Context) ([]*apiv1.WorkflowCostAggregate, error) {
	start, end := m.costWindows()
	resp, err := m.cl.AIGateway.GetWorkflowCosts(ctx, connect.NewRequest(&apiv1.GetWorkflowCostsRequest{
		Start: timestamppb.New(start),
		End:   timestamppb.New(end),
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetWorkflows(), nil
}

// costSummaryFields renders a roll-up's numbers — the GUI's cost breakdown
// (cost, token split, cache buckets, executions, records, window).
func costSummaryFields(s *apiv1.CostSummary, label string) []kit2.Field {
	if s == nil {
		return []kit2.Field{{Key: label, Value: "no usage in the window"}}
	}
	return []kit2.Field{
		{Key: label + " key", Value: s.GetGroupKey()},
		{Key: "cost", Value: fmtCost(s.GetCostUsd())},
		{Key: "total tokens", Value: screenkit.FmtInt64(s.GetTotalTokens())},
		{Key: "prompt tokens", Value: screenkit.FmtInt64(s.GetPromptTokens())},
		{Key: "completion tokens", Value: screenkit.FmtInt64(s.GetCompletionTokens())},
		{Key: "cache read", Value: screenkit.FmtInt64(s.GetCacheReadTokens())},
		{Key: "cache write", Value: screenkit.FmtInt64(s.GetCacheWriteTokens())},
		{Key: "executions", Value: screenkit.FmtInt(int(s.GetExecutionCount()))},
		{Key: "records", Value: screenkit.FmtInt(int(s.GetRecordCount()))},
		{Key: "window", Value: screenkit.FmtTime(s.GetWindowStart()) + " → " + screenkit.FmtTime(s.GetWindowEnd())},
	}
}

// costChildrenBody lists the next drill-down level the backend attached.
func costChildrenBody(s *apiv1.CostSummary) string {
	if s == nil || len(s.GetChildren()) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(theme.ListTitle.Render("BREAKDOWN") + "\n")
	for _, c := range s.GetChildren() {
		name := c.GetDisplayName()
		if name == "" {
			name = c.GetGroupKey()
		}
		b.WriteString(fmt.Sprintf("  %-28s %10s  %10s tok  %d exec\n",
			truncateName(name, 28), fmtCost(c.GetCostUsd()), fmtTokens(c.GetTotalTokens()), c.GetExecutionCount()))
	}
	return strings.TrimRight(b.String(), "\n")
}

// costWorkflowLines lists per-workflow cost under the total.
func (m *Model) costWorkflowLines(ctx context.Context) string {
	wfs, err := m.getWorkflowCosts(ctx)
	if err != nil || len(wfs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n" + theme.ListTitle.Render("BY WORKFLOW") + "\n")
	for _, w := range wfs {
		b.WriteString(fmt.Sprintf("  %-28s %10s  %d runs\n",
			truncateName(w.GetWorkflowName(), 28), fmtCost(w.GetTotalCostUsd()), w.GetRunCount()))
	}
	return strings.TrimRight(b.String(), "\n")
}

// truncateName clips a display name to n runes.
func truncateName(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 2 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

// costDetail renders one roll-up row: the full CostSummary breakdown plus the
// next drill-down level the backend attached.
func (m *Model) costDetail(ctx context.Context, id string) (string, []kit2.Field, string, error) {
	switch {
	case id == "total":
		t, err := m.getCostTotal(ctx)
		if err != nil {
			return "", nil, "", err
		}
		return "Cost — total", costSummaryFields(t, "total"),
			joinBody(costChildrenBody(t), m.costWorkflowLines(ctx)), nil

	case strings.HasPrefix(id, "model:"), strings.HasPrefix(id, "project:"), strings.HasPrefix(id, "task:"):
		lvlName, key, _ := strings.Cut(id, ":")
		lvl := apiv1.UsageRollup_USAGE_ROLLUP_MODEL
		switch lvlName {
		case "project":
			lvl = apiv1.UsageRollup_USAGE_ROLLUP_PROJECT
		case "task":
			lvl = apiv1.UsageRollup_USAGE_ROLLUP_TASK
		}
		sums, err := m.getCostSummaries(ctx, lvl)
		if err != nil {
			return "", nil, "", err
		}
		for _, s := range sums {
			if s.GetGroupKey() != key {
				continue
			}
			return "Cost — " + lvlName + " " + key, costSummaryFields(s, lvlName), costChildrenBody(s), nil
		}
		return "Cost — " + lvlName + " " + key, []kit2.Field{{Key: lvlName, Value: key}}, "", nil

	case strings.HasPrefix(id, "workflow:"):
		wid := strings.TrimPrefix(id, "workflow:")
		wfs, err := m.getWorkflowCosts(ctx)
		if err != nil {
			return "", nil, "", err
		}
		for _, w := range wfs {
			if w.GetWorkflowId() != wid {
				continue
			}
			fields := []kit2.Field{
				{Key: "workflow", Value: w.GetWorkflowName()},
				{Key: "workflow id", Value: w.GetWorkflowId()},
				{Key: "total cost", Value: fmtCost(w.GetTotalCostUsd())},
				{Key: "total tokens", Value: screenkit.FmtInt64(w.GetTotalTokens())},
				{Key: "runs", Value: screenkit.FmtInt(int(w.GetRunCount()))},
				{Key: "executions", Value: screenkit.FmtInt(int(w.GetExecutionCount()))},
			}
			return "Cost — workflow " + w.GetWorkflowName(), fields, "", nil
		}
		return "Cost — workflow", []kit2.Field{{Key: "workflow id", Value: wid}}, "", nil
	}
	return "", nil, "", nil
}

// joinBody joins non-empty body sections with a blank line between them.
func joinBody(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n\n")
}

func (m *Model) fetchUsage(ctx context.Context, pageToken string) ([]kit2.Item, string, error) {
	resp, err := m.cl.AIGateway.GetUsage(ctx, connect.NewRequest(&apiv1.GetUsageRequest{
		TenantId: m.tenantID, PageSize: 200, PageToken: pageToken,
	}))
	if err != nil {
		return nil, "", err
	}
	items := make([]kit2.Item, 0, len(resp.Msg.GetRecords()))
	for _, r := range resp.Msg.GetRecords() {
		title := r.GetWorkerName()
		if title == "" {
			title = r.GetTaskTitle()
		}
		if title == "" {
			title = r.GetProvider() + "/" + r.GetModel()
		}
		items = append(items, kit2.Item{
			ID:    r.GetId(),
			Title: title,
			Meta:  fmt.Sprintf("%s/%s · %s tok · %s", r.GetProvider(), r.GetModel(), fmtTokens(r.GetTotalTokens()), fmtCost(r.GetCostUsd())),
		})
	}
	return items, resp.Msg.GetNextPageToken(), nil
}

// usageDetail renders one raw usage record (`/usage`).

func (m *Model) usageDetail(ctx context.Context, id string) (string, []kit2.Field, string, error) {
	resp, err := m.cl.AIGateway.GetUsage(ctx, connect.NewRequest(&apiv1.GetUsageRequest{
		TenantId: m.tenantID, PageSize: 500,
	}))
	if err != nil {
		return "", nil, "", err
	}
	for _, r := range resp.Msg.GetRecords() {
		if r.GetId() != id {
			continue
		}
		fields := []kit2.Field{
			{Key: "id", Value: r.GetId()},
			{Key: "provider", Value: r.GetProvider()},
			{Key: "model", Value: r.GetModel()},
			{Key: "worker", Value: r.GetWorkerName()},
			{Key: "task", Value: r.GetTaskTitle()},
			{Key: "execution", Value: r.GetExecutionId()},
			{Key: "prompt tokens", Value: screenkit.FmtInt64(r.GetPromptTokens())},
			{Key: "completion tokens", Value: screenkit.FmtInt64(r.GetCompletionTokens())},
			{Key: "total tokens", Value: screenkit.FmtInt64(r.GetTotalTokens())},
			{Key: "cost", Value: fmtCost(r.GetCostUsd())},
			{Key: "occurred", Value: screenkit.FmtTime(r.GetOccurredAt())},
		}
		return "Usage record", fields, "", nil
	}
	return "Usage record", []kit2.Field{{Key: "id", Value: id}}, "", nil
}

// ---- detail dispatch --------------------------------------------------

func (m *Model) detail(ctx context.Context, src, id string) (string, []kit2.Field, string, error) {
	switch src {
	case "dashboard":
		d, _, err := m.dashboard(ctx)
		if err != nil {
			return "", nil, "", err
		}
		if sec, ok := d[id]; ok {
			return sec.title, sec.fields, sec.body, nil
		}
		return "Dashboard", []kit2.Field{{Key: "id", Value: id}}, "", nil
	case "telemetry":
		// Row IDs carry the signal: summary | <trace id> | metric:<name> | log:<n>.
		switch {
		case strings.HasPrefix(id, "metric:"):
			return m.metricDetail(ctx, strings.TrimPrefix(id, "metric:"))
		case strings.HasPrefix(id, "log:"):
			return m.logDetail(ctx, id)
		}
		return m.traceDetail(ctx, id)
	case "cost-explorer":
		return m.costDetail(ctx, id)
	case "usage":
		return m.usageDetail(ctx, id)
	case srcOpsDeck:
		return m.opsDetail(id)
	}
	return "", nil, "", nil
}

// SelectSource focuses the named source (slash nav command support).
func (m *Model) SelectSource(name string) bool { return m.Base.SelectSource(name) }

// SelectItem selects the item by ID in the named source (slash arg jumps).
func (m *Model) SelectItem(src, id string) bool { return m.Base.SelectItem(src, id) }

// RequestDetail loads the detail view for (src, id) directly.
func (m *Model) RequestDetail(src, id string) tea.Cmd { return m.Base.RequestDetail(src, id) }

// ActiveSourceName / ActiveItem expose the Base focus state to the shell's
// context engine.
func (m *Model) ActiveSourceName() string      { return m.Base.ActiveSourceName() }
func (m *Model) ActiveItem() (kit2.Item, bool) { return m.Base.ActiveItem() }

// ---- helpers ----------------------------------------------------------

// enumWord renders a proto enum to its bare lowercase word
// (EXECUTION_STATUS_RUNNING → "running") so aggregate labels read naturally.
func enumWord(e interface{ String() string }) string {
	s := strings.ToLower(e.String())
	for _, pre := range []string{"execution_status_", "work_item_status_", "worker_status_", "runtime_image_status_"} {
		s = strings.TrimPrefix(s, pre)
	}
	return s
}

func fmtCost(usd float64) string { return fmt.Sprintf("$%.2f", usd) }

// planQuotaLabel is what the Cost Explorer shows in place of a dollar amount for a
// group whose cost is covered by a subscription plan. It mirrors the web app's
// PlanQuotaLabel (frontend/src/components/cost-explorer/utils.ts) and the backend's
// "zero is not free" language (orchicon.BillingDisclaimer): a plan-quota run costs $0
// because the operator's plan already paid for it, which is a DIFFERENT claim from
// "free" — and "$0.00" reads as the latter.
const planQuotaLabel = "Included in plan"

// fmtCostWithPlanQuota renders one cost figure, honouring the plan-quota marker the
// server now reports alongside it (CostSummary.plan_quota_records / record_count).
//
// The three cases are the same three the web app renders, so the TUI and the SPA do
// not tell an operator two different things about the same number.
func fmtCostWithPlanQuota(usd float64, planQuotaRecords int64, recordCount int32) string {
	if planQuotaRecords <= 0 {
		return fmtCost(usd)
	}
	if recordCount > 0 && planQuotaRecords >= int64(recordCount) {
		return planQuotaLabel
	}
	turns := "turns"
	if planQuotaRecords == 1 {
		turns = "turn"
	}
	return fmt.Sprintf("%s + %d plan-quota %s", fmtCost(usd), planQuotaRecords, turns)
}

func fmtTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func fmtDuration(us int64) string {
	if us <= 0 {
		return "—"
	}
	return time.Duration(us * int64(time.Microsecond)).String()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
