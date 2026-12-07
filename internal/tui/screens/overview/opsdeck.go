// opsdeck.go — the Ops Deck source on the Overview screen.
//
// Ops Deck renders the SAME snapshot the GUI's /ops-deck page renders (WorkflowService.GetOpsSnapshot),
// so the two clients cannot disagree about what is live, who is on it, or where it belongs. Everything
// expensive is delegated to the server (row order, the authored-order step collapse); this file maps
// OpsSnapshot → kit2 rows, detail panes, and confirm-gated mutations.
package overview

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
	"github.com/beardedparrott/orchicon/internal/tui/screens/screenkit"
	"github.com/beardedparrott/orchicon/internal/tui/stream"
	"github.com/beardedparrott/orchicon/internal/tui/theme"
)

// srcOpsDeck is the source name; nav + the /ops-deck slash command are generated from it (nav.go).
const srcOpsDeck = "ops-deck"

// lookaheads are the `w` window choices. The server treats 0 as "24h", but the deck always sends an
// explicit value so what the header says is what was asked for.
var lookaheads = []int64{21600, 86400, 604800}
var lookLabels = []string{"6h", "24h", "7d"}

// Group row ids (kit2 folder rows — see screenkit.GroupRowID).
const (
	grpNeeds    = "ops-needs"
	grpLive     = "ops-live"
	grpIncoming = "ops-incoming"
)

// crumbFloor is the narrowest breadcrumb worth drawing before a row's secondary fields (elapsed time,
// activity tail) are dropped instead. Below it the breadcrumb is elided to whatever is left.
const crumbFloor = 12

// pokeWait arms the next poke waiter for a stream, honouring the test seam when one is installed.
func (m *Model) pokeWait(name string) tea.Cmd {
	if m.ops.pokeFn != nil {
		return m.ops.pokeFn(name)
	}
	return m.reg.WaitEventPoke(name)
}

// opsRefreshCoalesced reports whether a poke should start a fetch, arming the coalescer. It is the
// single gate between the workflow-events stream and the snapshot RPC: a burst of pokes collapses to
// ONE fetch because only the first finds the flag clear, and the flag clears when that fetch returns.
func (m *Model) opsRefreshCoalesced() bool {
	m.ops.mu.Lock()
	defer m.ops.mu.Unlock()
	if m.ops.refreshArmed {
		return false
	}
	m.ops.refreshArmed = true
	return true
}

// opsProject is the project-filter entry (the `f` key cycles these).
type opsProject struct {
	ID   string
	Name string
}

// opsState is the Ops Deck's state, held on the Overview Model.
type opsState struct {
	mu        sync.Mutex
	snap      *apiv1.OpsSnapshot
	fetchedAt time.Time

	projectIdx int          // 0 = All; otherwise index into projects
	projects   []opsProject // lazily fetched on the first `f`
	lookIdx    int          // index into lookaheads

	tickGen   int  // bumped to cancel an outstanding 5s tick
	tickArmed bool // a tick is already in flight
	// refreshArmed coalesces a BURST of workflow-event pokes into one snapshot RPC: set when a poke
	// starts a fetch, cleared when that fetch returns. The registry's cap-1 channel already drops
	// pokes at the stream, but several can still arrive between two Updates.
	refreshArmed bool
	// tickFn arms the fallback tick. Injected so a test never blocks for the real 5s (a synchronous
	// drive() would sleep through it); nil disables the fallback entirely.
	tickFn func(gen int) tea.Cmd
	// pokeFn arms the next workflow-event poke waiter. Injected for the same reason as tickFn: the
	// real waiter blocks on the registry channel, and a synchronous drive() in a test would park on it
	// forever. nil (production) means "use the registry".
	pokeFn func(name string) tea.Cmd

	notice string // one-line feedback (action result / refusal)

	// thunks (bound in New to the real clients; tests overwrite them)
	rpcSnapshot func(ctx context.Context, req *apiv1.GetOpsSnapshotRequest) (*apiv1.OpsSnapshot, error)
	rpcApprove  func(ctx context.Context, stepRunID string, approved bool, reason string) error
	rpcPause    func(ctx context.Context, runID string) error
	rpcResume   func(ctx context.Context, runID string) error
	rpcMessage  func(ctx context.Context, execID, msg string) error
	rpcRelease  func(ctx context.Context, projectID string) error
	rpcProjects func(ctx context.Context) ([]opsProject, error)

	now func() time.Time // time.Now; tests pin it

	// pulse holds the OpsPulse stream's latest activity per EXECUTION id — the deck's LIVE "doing now".
	// It is fed by subs.OpsPulse's callback (one stream for the whole deck, see subs.OpsPulse) and read
	// by laneLines, so a pulse repaints the row WITHOUT a snapshot refetch. Terminal pulses are removed
	// here: the run is over, and the snapshot is about to say so.
	pulse map[string]*apiv1.OpsPulse
	// pulseSub is the live feed. Held so Close() can release it; nil until the screen arms it.
	pulseSub *stream.Sub[*apiv1.StreamOpsPulseResponse]
	// pulseTerminal is set by the stream goroutine when a terminal pulse arrived, and consumed once on
	// the tea loop (which is the only place a tea.Cmd can be returned). Coalesced: N completions in one
	// turn cost ONE refetch, which is the same bargain the workflow-event pokes make.
	pulseTerminal bool
}

// opsTickMsg is the 5s fallback refresh while the Ops Deck source is focused. gen cancels a tick that
// was armed before the source changed.
type opsTickMsg struct{ gen int }

// opsActionDoneMsg is the result of a confirmed mutation.
type opsActionDoneMsg struct {
	label string
	err   error
}

// bindOpsThunks wires the real clients. Every thunk guards a nil client (tests construct screens with
// no plane) so a key press never panics.
func bindOpsThunks(m *Model) {
	m.ops.now = time.Now
	m.ops.tickFn = func(gen int) tea.Cmd {
		return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return opsTickMsg{gen: gen} })
	}
	m.ops.rpcSnapshot = func(ctx context.Context, req *apiv1.GetOpsSnapshotRequest) (*apiv1.OpsSnapshot, error) {
		if m.cl == nil || m.cl.Workflows == nil {
			return nil, errors.New("no workflow client — cannot read the ops snapshot")
		}
		resp, err := m.cl.Workflows.GetOpsSnapshot(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetSnapshot(), nil
	}
	m.ops.rpcApprove = func(ctx context.Context, stepRunID string, approved bool, reason string) error {
		if m.cl == nil || m.cl.Approvals == nil {
			return errors.New("no approval client — cannot answer the step approval")
		}
		_, err := m.cl.Approvals.ApproveStep(ctx, connect.NewRequest(&apiv1.ApproveStepRequest{
			StepRunId: stepRunID,
			Approved:  approved,
			Reason:    reason,
		}))
		return err
	}
	m.ops.rpcPause = func(ctx context.Context, runID string) error {
		if m.cl == nil || m.cl.Workflows == nil {
			return errors.New("no workflow client — cannot pause the run")
		}
		_, err := m.cl.Workflows.PauseWorkflowRun(ctx, connect.NewRequest(&apiv1.PauseWorkflowRunRequest{
			RunId:  runID,
			Reason: "paused from the TUI Ops Deck",
		}))
		return err
	}
	m.ops.rpcResume = func(ctx context.Context, runID string) error {
		if m.cl == nil || m.cl.Workflows == nil {
			return errors.New("no workflow client — cannot resume the run")
		}
		_, err := m.cl.Workflows.ResumeWorkflowRun(ctx, connect.NewRequest(&apiv1.ResumeWorkflowRunRequest{RunId: runID}))
		return err
	}
	m.ops.rpcMessage = func(ctx context.Context, execID, msg string) error {
		if m.cl == nil || m.cl.Executions == nil {
			return errors.New("no execution client — cannot message the worker")
		}
		_, err := m.cl.Executions.SendExecutionMessage(ctx, connect.NewRequest(&apiv1.SendExecutionMessageRequest{
			ExecutionId: execID,
			Message:     msg,
		}))
		return err
	}
	m.ops.rpcRelease = func(ctx context.Context, projectID string) error {
		if m.cl == nil || m.cl.Executions == nil {
			return errors.New("no execution client — cannot release stuck executions")
		}
		_, err := m.cl.Executions.ReleaseStuckExecutions(ctx, connect.NewRequest(&apiv1.ReleaseStuckExecutionsRequest{
			ProjectId: projectID,
			Reason:    "released from the TUI Ops Deck",
		}))
		return err
	}
	m.ops.rpcProjects = func(ctx context.Context) ([]opsProject, error) {
		if m.cl == nil || m.cl.Projects == nil {
			return nil, errors.New("no project client — cannot list projects for the filter")
		}
		resp, err := m.cl.Projects.ListProjects(ctx, connect.NewRequest(&apiv1.ListProjectsRequest{PageSize: 200}))
		if err != nil {
			return nil, err
		}
		out := make([]opsProject, 0, len(resp.Msg.GetProjects()))
		for _, p := range resp.Msg.GetProjects() {
			out = append(out, opsProject{ID: p.GetId(), Name: p.GetName()})
		}
		return out, nil
	}
}

// opsEmptyText names WHY the pane is empty, including the window that was actually asked for.
func opsEmptyText(window string) string {
	return "nothing in flight — no live runs, nothing queued or scheduled in the next " + window
}

// opsProjectID is the project filter as a request field ("" = every project).
func (m *Model) opsProjectID() string {
	if m.ops.projectIdx <= 0 || m.ops.projectIdx > len(m.ops.projects) {
		return ""
	}
	return m.ops.projects[m.ops.projectIdx-1].ID
}

// opsLookahead is the current window in seconds.
func (m *Model) opsLookahead() int64 { return lookaheads[m.ops.lookIdx%len(lookaheads)] }

// opsLookLabel is the current window's label.
func (m *Model) opsLookLabel() string { return lookLabels[m.ops.lookIdx%len(lookLabels)] }

// fetchOpsDeck is the source loader: one snapshot RPC, then the rows built from it.
func (m *Model) fetchOpsDeck(ctx context.Context, _ string) ([]kit2.Item, string, error) {
	snap, err := m.ops.rpcSnapshot(ctx, &apiv1.GetOpsSnapshotRequest{
		ProjectId:        m.opsProjectID(),
		LookaheadSeconds: m.opsLookahead(),
	})
	// The fetch is done either way, so the next poke may start another one.
	m.ops.mu.Lock()
	m.ops.refreshArmed = false
	if err != nil {
		m.ops.mu.Unlock()
		if connect.CodeOf(err) == connect.CodePermissionDenied {
			return nil, "", errors.New("Ops Deck needs workflow:read")
		}
		return nil, "", err
	}
	m.ops.snap = snap
	m.ops.fetchedAt = m.ops.now()
	m.ops.mu.Unlock()

	if snap == nil || (len(snap.GetLanes()) == 0 && len(snap.GetIncoming()) == 0 && len(snap.GetAttention()) == 0) {
		// No rows at all: Base renders the source's empty text, which names the window.
		return nil, "", nil
	}
	return m.opsItems(m.Base.ListPaneWidth()), "", nil
}

// LoadOpsSnapshotForTest seeds the model with a snapshot and its rows — the shell-package AC5 test
// needs this because it cannot reach unexported state.
func (m *Model) LoadOpsSnapshotForTest(snap *apiv1.OpsSnapshot) {
	m.ops.mu.Lock()
	m.ops.snap = snap
	m.ops.fetchedAt = m.ops.now()
	m.ops.mu.Unlock()
	m.Base.LoadItems(srcOpsDeck, m.opsItems(m.Base.ListPaneWidth()), "")
}

// ---- Rows -------------------------------------------------------------

// opsRowKey maps a rendered row id back to the entity it came from. A LIVE lane draws TWO rows
// (`lane:<runID>` and `lane:<runID>#2`) because kit2 rows are single-line; either line selects the
// same lane.
// opsRowKey strips the row-SUFFIX marker from a row id, leaving the logical key. Lanes draw THREE or
// more rows (breadcrumb, chain, then one per speed line), so this cuts at the first '#' rather than
// knowing how many rows a lane drew: "#2" and "#7" both resolve back to the lane's run id.
func opsRowKey(id string) string {
	if i := strings.IndexByte(id, '#'); i >= 0 {
		return id[:i]
	}
	return id
}

const (
	opsVitalsRow = "ops:vitals"
	lanePrefix   = "lane:"
	attPrefix    = "att:"
	incPrefix    = "inc:"
)

// opsItems maps the held snapshot to rows at a given list width. Pure apart from the snapshot read:
// rows are REBUILT from the snapshot on a resize so the elision budget tracks the real width.
func (m *Model) opsItems(w int) []kit2.Item {
	m.ops.mu.Lock()
	snap := m.ops.snap
	m.ops.mu.Unlock()
	if snap == nil {
		return nil
	}
	now := m.ops.now()
	items := []kit2.Item{{ID: opsVitalsRow, Title: vitalsLine(snap.GetVitals(), w)}}

	if atts := snap.GetAttention(); len(atts) > 0 {
		folder := screenkit.GroupRowID(grpNeeds)
		items = append(items, kit2.Item{ID: folder, Title: "NEEDS YOU", Meta: strconv.Itoa(len(atts)), HasChildren: true})
		for i, a := range atts {
			items = append(items, kit2.Item{
				ID:     attPrefix + strconv.Itoa(i),
				Title:  attentionRow(a, w),
				Depth:  1,
				Parent: folder,
			})
		}
	}

	if lanes := snap.GetLanes(); len(lanes) > 0 {
		folder := screenkit.GroupRowID(grpLive)
		items = append(items, kit2.Item{ID: folder, Title: "LIVE", Meta: strconv.Itoa(len(lanes)), HasChildren: true})
		for _, l := range lanes {
			l1, l2 := m.laneLines(l, m.projectColor(l.GetProjectId()), w, now)
			items = append(items,
				kit2.Item{ID: lanePrefix + l.GetRun().GetId(), Title: l1, Depth: 1, Parent: folder},
				kit2.Item{ID: lanePrefix + l.GetRun().GetId() + "#2", Title: l2, Depth: 1, Parent: folder},
			)
			// The speed row(s) follow the chain row, one item per wrapped line, so a narrow terminal
			// shows the figure over 2-3 lines instead of clipping it. Row ids carry #3, #4, … which
			// opsRowKey resolves back to the lane, so selecting a speed row still opens the lane.
			laneID := lanePrefix + l.GetRun().GetId()
			for i, ln := range laneSpeedLines(l, w-4) {
				items = append(items, kit2.Item{
					ID:     laneID + "#" + strconv.Itoa(3+i),
					Title:  ln,
					Depth:  1,
					Parent: folder,
				})
			}
		}
	}

	if inc := sortIncomingAsc(snap.GetIncoming(), now); len(inc) > 0 {
		folder := screenkit.GroupRowID(grpIncoming)
		items = append(items, kit2.Item{ID: folder, Title: "INCOMING", Meta: strconv.Itoa(len(inc)), HasChildren: true})
		for i, r := range inc {
			items = append(items, kit2.Item{
				ID:     incPrefix + strconv.Itoa(i),
				Title:  incomingRow(r, w, now),
				Depth:  1,
				Parent: folder,
			})
		}
	}
	return items
}

// opsLane resolves a row id to its lane from the held snapshot ("" for a lane/attention/incoming id
// that no longer exists — a poke may have landed since the row was drawn).
func (m *Model) opsLane(id string) (*apiv1.OpsLane, bool) {
	key := opsRowKey(id)
	if !strings.HasPrefix(key, lanePrefix) {
		return nil, false
	}
	runID := strings.TrimPrefix(key, lanePrefix)
	m.ops.mu.Lock()
	defer m.ops.mu.Unlock()
	for _, l := range m.ops.snap.GetLanes() {
		if l.GetRun().GetId() == runID {
			return l, true
		}
	}
	return nil, false
}

// opsAttention resolves an `att:<i>` row to its OpsAttention.
func (m *Model) opsAttention(id string) (*apiv1.OpsAttention, bool) {
	key := opsRowKey(id)
	if !strings.HasPrefix(key, attPrefix) {
		return nil, false
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(key, attPrefix))
	if err != nil {
		return nil, false
	}
	m.ops.mu.Lock()
	defer m.ops.mu.Unlock()
	atts := m.ops.snap.GetAttention()
	if idx < 0 || idx >= len(atts) {
		return nil, false
	}
	return atts[idx], true
}

// opsIncoming resolves an `inc:<i>` row to its OpsIncoming (index into the SORTED order, which is the
// order the rows were emitted in).
func (m *Model) opsIncoming(id string) (*apiv1.OpsIncoming, bool) {
	key := opsRowKey(id)
	if !strings.HasPrefix(key, incPrefix) {
		return nil, false
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(key, incPrefix))
	if err != nil {
		return nil, false
	}
	m.ops.mu.Lock()
	rows := sortIncomingAsc(m.ops.snap.GetIncoming(), m.ops.now())
	m.ops.mu.Unlock()
	if idx < 0 || idx >= len(rows) {
		return nil, false
	}
	return rows[idx], true
}

// projectColor is the lane bar's colour from the TUI's ONE project→palette mapping (projecttheme.go,
// reached through the shell because `overview` cannot import `tui`). Unbound → the active accent.
func (m *Model) projectColor(projectID string) lipgloss.Color {
	if sh, ok := m.Base.Shell().(interface {
		ProjectAccent(string) (lipgloss.Color, bool)
	}); ok {
		if c, ok := sh.ProjectAccent(projectID); ok {
			return c
		}
	}
	if t := theme.Active(); t != nil {
		return t.Accent
	}
	return ""
}

// attentionGlyphRow is the leading glyph+label of a NEEDS YOU row.
func attentionRow(a *apiv1.OpsAttention, w int) string {
	label := attentionLabel(a.GetKind())
	prefix := string(attentionGlyph(a.GetKind())) + " " + label + " · "
	detail := a.GetDetail()
	suffix := ""
	if detail != "" {
		suffix = " (" + detail + ")"
	}
	budget := w - 4 - fitWidth(prefix) - fitWidth(suffix)
	if budget < 8 {
		// Drop the parenthetical before crushing the breadcrumb (the detail survives in the pane).
		suffix, budget = "", w-4-fitWidth(prefix)
	}
	return prefix + elideCrumbs(a.GetBreadcrumb(), budget) + suffix
}

// laneSpeedLines is a live lane's speed, in BOTH scopes the deck already names on the GUI lane row:
// "now" (this execution) and "run" (the whole run). It returns one entry per WRAPPED line, so a narrow
// terminal shows the figure across 2-3 rows rather than clipping it.
//
// The figures come from the ONE shared formatter (FormatSpeed), the same call the GUI's SpeedFigure
// makes and the same one the execution page and Ask composer are checked against — so the number here
// cannot drift from the number anywhere else. Width is the lane's content budget (w-4, as laneLines
// computes): depth-1 indent plus the marker.
//
// The two scopes are separated by the formatter's own " · " separator rather than a bespoke one: the
// "now"/"run" labels already name the scope, and reusing the separator means a wrapped figure breaks
// exactly where the GUI's flex row would break.
func laneSpeedLines(l *apiv1.OpsLane, cw int) []string {
	var items []string
	// addScope appends one scope's SEGMENTS, not its joined string. This granularity IS the fix for
	// the mid-word split the real-terminal gate caught: WrapSegments treats every item as
	// indivisible, so a scope-level item ("now ~42 tok/s · avg 6.1s · prefill 1.8k tok/s · n=5") is
	// hard-wrapped rune by rune and breaks "prefill" into "pre"/"ll". Handing it the segments lets a
	// wrap move a WHOLE segment to the next line, which is what "wrap, never clip" is supposed to mean.
	addScope := func(label string, s *apiv1.SpeedSummary) {
		segs := FormatSpeedSegments(s)
		if len(segs) == 0 {
			return
		}
		// The scope name rides the scope's FIRST segment, so the label can never end a line alone and
		// a wrap cannot separate "now" from its figure.
		items = append(items, label+" "+segs[0])
		items = append(items, segs[1:]...)
	}
	// THIS execution, and only when there IS one: a run with no active worker has no "now" figure to
	// show, and an empty scope would read as a broken label.
	if act := l.GetActive(); len(act) > 0 {
		addScope("now", act[0].GetSpeed())
	}
	// WHOLE run. An absent lane Speed formats as "speed —" (never "0 tok/s"), which is the correct
	// answer for a run that has not produced a usage row yet.
	addScope("run", l.GetSpeed())
	if len(items) == 0 {
		return nil
	}
	return WrapSegments("  ⏱ ", items, cw)
}

// laneSpeedCells is the explicit three-cell breakdown for one summary: decode · prefill · avg
// completion. Each cell renders an em dash when that figure was not measured, which is how a partial
// adapter (claude: no prefill; antigravity: no decode) states what it cannot say instead of saying 0.
func laneSpeedCells(s *apiv1.SpeedSummary) string {
	return FmtRateCell(speedDecodeTps(s)) + " · " +
		FmtRateCell(speedPrefillTps(s)) + " · " +
		FmtAvgDurationCell(speedAvgDurationMs(s))
}

// laneLines renders a LIVE lane's two rows (breadcrumb/elapsed, then bead chain/worker/activity).
// Narrow terminals drop the right-aligned elapsed and the activity tail BEFORE the breadcrumb is
// elided (D-G).
func (m *Model) laneLines(l *apiv1.OpsLane, accent lipgloss.Color, w int, now time.Time) (string, string) {
	cw := w - 4 // depth-1 indent + marker

	bar := lipgloss.NewStyle().Foreground(accent).Render("┃")
	el := elapsed(l.GetRun().GetStartedAt(), now)
	budget := cw - fitWidth("┃ ") - fitWidth(el) - 1
	if budget < crumbFloor {
		// The elapsed time is the secondary field: drop it rather than crush the breadcrumb, which is
		// the one thing that says WHERE this run belongs.
		el, budget = "", cw-fitWidth("┃ ")
	}
	if budget < 0 {
		budget = 0
	}
	line1 := bar + " " + elideCrumbs(l.GetBreadcrumb(), budget)
	if el != "" {
		line1 += " " + noteStyle().Render(el)
	}

	chain := beadChain(l.GetSteps())
	worker := "⚙ —"
	if act := l.GetActive(); len(act) > 0 {
		a := act[0]
		name := a.GetWorkerName()
		if name == "" {
			name = a.GetWorkerId()
		}
		worker = "⚙ " + name + " v" + strconv.FormatInt(int64(a.GetWorkerVersion()), 10)
		if len(act) > 1 {
			worker += " +" + strconv.Itoa(len(act)-1)
		}
	}
	line2 := "  " + chain + "  " + worker
	// The activity tail is the LAST thing to claim space: it is only appended with room to spare.
	if la := m.lastActivity(l); la != "" {
		if room := cw - fitWidth(line2) - fitWidth("  › "); room >= 8 {
			line2 += "  › " + truncEllipsis(la, room)
		}
	}
	return line1, line2
}

// lastActivity is the LIVE "doing now" line for a lane, if the pulse feed has one for its active
// execution, otherwise the SNAPSHOT's last_activity.
//
// The order matters: a pulse is at most a second old and carries the latest complete text line, while
// last_activity is up to 5s old and only the last DURABLE block — so the pulse wins whenever it has text
// for this lane. The snapshot is the fallback (first paint, and any lane the feed has not touched yet).
func (m *Model) lastActivity(l *apiv1.OpsLane) string {
	for _, a := range l.GetActive() {
		p := m.pulseFor(a.GetExecutionId())
		if p == nil {
			continue
		}
		if s := pulseTail(p); s != "" {
			return s
		}
	}
	return snapshotActivity(l)
}

// pulseTail is the one-line tail for a pulse: the worker's last complete text line, prefixed with the
// tool it is in now ("▸ bash · reading the hub…"). `activity` alone is overwritten by every tool call, so a
// tool-heavy worker read "▸ bash" and nothing else — recent_text keeps what it last SAID. The tool goes
// first because it is short and the row truncates from the right. Falls back to `activity` for a pulse
// from a server that predates recent_text.
func pulseTail(p *apiv1.OpsPulse) string {
	rt := p.GetRecentText()
	if len(rt) == 0 {
		return strings.ReplaceAll(p.GetActivity(), "\n", " ")
	}
	last := strings.ReplaceAll(rt[len(rt)-1], "\n", " ")
	if tool := p.GetCurrentTool(); tool != "" {
		return "▸ " + tool + " · " + last
	}
	return last
}

// snapshotActivity is the snapshot's own last_activity — lastActivity's fallback, and the function the
// pre-pulse deck used, kept so the fallback path stays one obvious read.
func snapshotActivity(l *apiv1.OpsLane) string {
	for _, a := range l.GetActive() {
		if s := a.GetLastActivity(); s != "" {
			return strings.ReplaceAll(s, "\n", " ")
		}
	}
	return ""
}

// pulseFor reads the pulse map under its lock (the callback writes it from a stream goroutine).
func (m *Model) pulseFor(execID string) *apiv1.OpsPulse {
	if execID == "" {
		return nil
	}
	m.ops.mu.Lock()
	defer m.ops.mu.Unlock()
	return m.ops.pulse[execID]
}

// ingestOpsPulse folds one batched pulse response into the deck's map. Runs on the STREAM goroutine, so it
// takes the lock and does nothing else — no fetch, no Cmd, no model mutation beyond the map.
//
// It deliberately does NOT arm anything: the callback cannot return a tea.Cmd, and a terminal pulse is the
// only pulse worth an RPC. A terminal one is recorded in `pulseTerminal` for the screen's Update (on the
// tea loop) to act on exactly once.
func (m *Model) ingestOpsPulse(resp *apiv1.StreamOpsPulseResponse) {
	if resp == nil {
		return
	}
	m.ops.mu.Lock()
	defer m.ops.mu.Unlock()
	if m.ops.pulse == nil {
		m.ops.pulse = make(map[string]*apiv1.OpsPulse, len(resp.GetPulses()))
	}
	for _, p := range resp.GetPulses() {
		id := p.GetExecutionId()
		if id == "" {
			continue
		}
		if p.GetTerminal() {
			// The execution is over: drop its live text so the next paint falls back to the snapshot
			// (which is what will actually render) and mark one refetch.
			delete(m.ops.pulse, id)
			m.ops.pulseTerminal = true
			continue
		}
		m.ops.pulse[id] = p
	}
}

// pulseLaneActivity is the test/repaint seam: the activity string a lane's tail would show.
func (m *Model) pulseLaneActivity(l *apiv1.OpsLane) string { return m.lastActivity(l) }

// noteStyle dims secondary text without inventing a new palette.
func noteStyle() lipgloss.Style { return lipgloss.NewStyle().Faint(true) }

// incomingRow renders one INCOMING row: relative time, kind glyph, breadcrumb, and the wait reason
// for a queued item (dropped first when narrow).
func incomingRow(r *apiv1.OpsIncoming, w int, now time.Time) string {
	cw := w - 4
	prefix := relTime(incomingAt(r), now) + " " + string(incomingGlyph(r.GetKind())) + " "
	reason := ""
	if r.GetKind() == "queued" && r.GetWaitReason() != "" {
		reason = " — " + r.GetWaitReason()
	}
	budget := cw - fitWidth(prefix) - fitWidth(reason)
	if budget < 8 {
		reason, budget = "", cw-fitWidth(prefix)
	}
	out := prefix + elideCrumbs(r.GetBreadcrumb(), budget) + reason
	return ansi.Truncate(out, cw, "…")
}

// vitalsLine is the single dense vitals row: `◉ 7 live  ⚙ 9 workers  ⏳ 4 queued  ⚠ 2 need you
// $3.12/h <sparkline>`. Below 100 columns it uses the compact form so it survives the narrow pane.
func vitalsLine(v *apiv1.OpsVitals, w int) string {
	spark := sparkBraille(v.GetTokensPerBucket())
	if v == nil {
		return "◉ 0 live"
	}
	spend := fmt.Sprintf("%s/h", fmtCost(v.GetSpendUsdLastHour()))
	if w >= 100 {
		return fmt.Sprintf("◉ %d live  ⚙ %d workers  ⏳ %d queued  ⚠ %d need you  %s %s",
			v.GetLiveRuns(), v.GetExecutingWorkers(), v.GetQueued(), v.GetNeedsAttention(), spend, spark)
	}
	return fmt.Sprintf("◉%d ⚙%d ⏳%d ⚠%d %s %s",
		v.GetLiveRuns(), v.GetExecutingWorkers(), v.GetQueued(), v.GetNeedsAttention(), spend, spark)
}

// ---- Detail -----------------------------------------------------------

// opsDetail renders the Ops Deck detail pane from the HELD snapshot — no RPC, so the pane and the rows
// can never describe different snapshots.
func (m *Model) opsDetail(id string) (string, []kit2.Field, string, error) {
	key := opsRowKey(id)
	switch {
	case key == opsVitalsRow:
		return m.vitalsDetail()
	case strings.HasPrefix(key, lanePrefix):
		if l, ok := m.opsLane(key); ok {
			return m.laneDetail(l)
		}
	case strings.HasPrefix(key, attPrefix):
		if a, ok := m.opsAttention(key); ok {
			return m.attentionDetail(a)
		}
	case strings.HasPrefix(key, incPrefix):
		if r, ok := m.opsIncoming(key); ok {
			return m.incomingDetail(r)
		}
	}
	// A folder row (kit2 never asks for one) or a stale id: no pane.
	return "", nil, "", nil
}

func (m *Model) vitalsDetail() (string, []kit2.Field, string, error) {
	m.ops.mu.Lock()
	snap, at := m.ops.snap, m.ops.fetchedAt
	m.ops.mu.Unlock()
	v := snap.GetVitals()
	window := m.opsLookLabel()
	filter := "All projects"
	if m.ops.projectIdx > 0 && m.ops.projectIdx <= len(m.ops.projects) {
		filter = m.ops.projects[m.ops.projectIdx-1].Name
	}
	fields := []kit2.Field{
		{Key: "live runs", Value: strconv.Itoa(int(v.GetLiveRuns()))},
		{Key: "executing workers", Value: strconv.Itoa(int(v.GetExecutingWorkers()))},
		{Key: "queued", Value: strconv.Itoa(int(v.GetQueued()))},
		{Key: "need you", Value: strconv.Itoa(int(v.GetNeedsAttention()))},
		{Key: "spend (last hour)", Value: fmtCost(v.GetSpendUsdLastHour())},
		{Key: "tokens (last hour)", Value: fmtTokens(v.GetTokensLastHour())},
		{Key: "look-ahead", Value: window + " (w to change)"},
		{Key: "project", Value: filter + " (f to change)"},
		{Key: "generated", Value: screenkit.FmtTime(snap.GetGeneratedAt())},
	}
	if at.IsZero() == false {
		fields = append(fields, kit2.Field{Key: "fetched", Value: at.Format("15:04:05")})
	}
	if snap.GetTruncated() {
		fields = append(fields, kit2.Field{Key: "truncated", Value: "yes — the plane capped the rows"})
	}
	body := "tokens / 5min (oldest first)\n" + sparkBraille(v.GetTokensPerBucket())
	body += "\n\nf: project filter · w: look-ahead window · r: refresh"
	return "Vitals", fields, body, nil
}

func (m *Model) laneDetail(l *apiv1.OpsLane) (string, []kit2.Field, string, error) {
	run := l.GetRun()
	now := m.ops.now()
	title := l.GetWorkflowName()
	if title == "" {
		title = "Workflow run"
	}
	title += " · run " + run.GetId()

	fields := []kit2.Field{
		{Key: "breadcrumb", Value: fullBreadcrumb(l.GetBreadcrumb())},
		{Key: "ids", Value: crumbIDs(l.GetBreadcrumb())},
		{Key: "project", Value: l.GetProjectName() + " (" + l.GetProjectId() + ")"},
		{Key: "workflow", Value: l.GetWorkflowName()},
		{Key: "run", Value: run.GetId()},
		{Key: "status", Value: statusWord(run.GetStatus())},
		{Key: "started", Value: screenkit.FmtTime(run.GetStartedAt())},
		{Key: "elapsed", Value: elapsed(run.GetStartedAt(), now)},
		{Key: "cost", Value: fmtCost(l.GetCostUsd())},
		{Key: "tokens", Value: fmtTokens(l.GetTotalTokens())},
		// Speed, in the same two scopes the lane row names, through the ONE shared formatter. The cell
		// row is the explicit breakdown: an adapter that cannot measure prefill shows "—" there rather
		// than a zero, and a run with no usage rows shows "—" for all three.
		{Key: "speed (whole run)", Value: FormatSpeed(l.GetSpeed())},
		{Key: "decode / prefill / avg (run)", Value: laneSpeedCells(l.GetSpeed())},
	}
	if k := l.GetBlockageKind(); k != "" {
		fields = append(fields, kit2.Field{Key: "blocked", Value: k + ": " + l.GetBlockageDetail()})
	}

	var b strings.Builder
	b.WriteString("STEPS (queue order)\n")
	for _, st := range l.GetSteps() {
		line := fmt.Sprintf("%2d %c %-22s %s", st.GetQueueIndex(), beadGlyph(st.GetStatus()),
			truncEllipsis(st.GetName(), 22), stepStatusWord(st.GetStatus()))
		if o := st.GetLoopOutcome(); o != "" {
			line += " · " + o
		}
		b.WriteString(line + "\n")
	}
	if act := l.GetActive(); len(act) > 0 {
		b.WriteString("\nACTIVE WORKERS\n")
		for _, a := range act {
			name := a.GetWorkerName()
			if name == "" {
				name = a.GetWorkerId()
			}
			line := fmt.Sprintf("⚙ %s v%d  %s  started %s  exec %s",
				name, a.GetWorkerVersion(), a.GetStatus(), screenkit.FmtTime(a.GetStartedAt()), a.GetExecutionId())
			if sr := a.GetStepRunId(); sr != "" {
				line += "  step " + sr
			}
			b.WriteString(line + "\n")
			// THIS execution's speed, beside the activity line: the detail pane is where the operator
			// reads the figure for the one worker, not the whole run.
			b.WriteString("   ⏱ " + FormatSpeed(a.GetSpeed()) + "\n")
			if la := a.GetLastActivity(); la != "" {
				b.WriteString("   › " + la + "\n")
			}
		}
	}
	b.WriteString("\nenter: open run in Execution › Workflow Runs · p: pause/resume")
	if len(l.GetActive()) > 0 {
		b.WriteString(" · m: message worker")
	}
	if l.GetBlockageKind() != "" {
		b.WriteString(" · R: release stuck executions")
	}
	return title, fields, strings.TrimRight(b.String(), "\n"), nil
}

func (m *Model) attentionDetail(a *apiv1.OpsAttention) (string, []kit2.Field, string, error) {
	fields := []kit2.Field{
		{Key: "kind", Value: a.GetKind()},
		{Key: "severity", Value: strconv.Itoa(int(a.GetSeverity()))},
		{Key: "breadcrumb", Value: fullBreadcrumb(a.GetBreadcrumb())},
		{Key: "detail", Value: a.GetDetail()},
		{Key: "created", Value: screenkit.FmtTime(a.GetCreatedAt())},
		{Key: "project", Value: a.GetProjectId()},
		{Key: "run", Value: a.GetWorkflowRunId()},
		{Key: "step run", Value: a.GetStepRunId()},
		{Key: "execution", Value: a.GetExecutionId()},
		{Key: "clearable", Value: boolWord(a.GetClearable())},
	}
	var action string
	switch a.GetKind() {
	case "step_approval":
		action = "a: approve the step · x: reject the step (asks for a reason)"
	case "tool_approval":
		action = "tool approvals are answered in the Ask tab"
	case "blocked_run", "stalled_run", "unhealthy_worker":
		if a.GetClearable() && a.GetProjectId() != "" {
			action = "R: release stuck executions for this project"
		} else {
			action = "none from here — investigate the execution"
		}
	default:
		action = "none from here — investigate the execution"
	}
	return attentionLabel(a.GetKind()), fields, action, nil
}

func (m *Model) incomingDetail(r *apiv1.OpsIncoming) (string, []kit2.Field, string, error) {
	at := incomingAt(r)
	fields := []kit2.Field{
		{Key: "kind", Value: r.GetKind()},
		{Key: "item", Value: r.GetWorkItemId()},
		{Key: "breadcrumb", Value: fullBreadcrumb(r.GetBreadcrumb())},
		{Key: "workflow", Value: r.GetWorkflowName() + " (" + r.GetWorkflowId() + ")"},
		{Key: "project", Value: r.GetProjectId()},
		{Key: "at", Value: at.Format("2006-01-02 15:04:05 MST")},
		{Key: "when", Value: relTime(at, m.ops.now())},
	}
	if w := r.GetWaitReason(); w != "" {
		fields = append(fields, kit2.Field{Key: "waiting on", Value: w})
	}
	body := "Queued/scheduled work that has not started yet.\nNo action from here — it is waiting on the plane."
	return attentionLabel(r.GetKind()), fields, body, nil
}

// crumbIDs renders the breadcrumb's identity chain so the pane names real ids, not just titles.
func crumbIDs(crumbs []*apiv1.OpsCrumb) string {
	var parts []string
	for _, c := range crumbs {
		if c.GetId() == "" {
			continue
		}
		parts = append(parts, c.GetKind()+":"+c.GetId())
	}
	return strings.Join(parts, " › ")
}

func boolWord(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// ---- Keys & actions ---------------------------------------------------

// opsActiveKey reports whether an Ops Deck key binding should claim this key: the ops-deck source is
// focused and no dialog, form or filter is already taking input.
func (m *Model) opsActiveKey() bool {
	return m.Base.ActiveSourceName() == srcOpsDeck &&
		m.Base.Open == nil && !m.Base.EditingDetail() && !m.Base.Filtering()
}

// opsActivate handles `enter` on a LIVE row: open the run in Execution › Workflow Runs. Returns false so
// every other row falls through to Base's normal detail-focus behaviour.
func (m *Model) opsActivate(id string) bool {
	key := opsRowKey(id)
	if !strings.HasPrefix(key, lanePrefix) {
		return false
	}
	l, ok := m.opsLane(key)
	if !ok {
		return false
	}
	runID := l.GetRun().GetId()
	if sh, ok := m.Base.Shell().(interface{ JumpToRun(string) tea.Cmd }); ok {
		m.ops.notice = "opening run " + runID
		m.opsPendingJump = sh.JumpToRun(runID)
		return true
	}
	m.ops.notice = "no shell to jump with"
	return true
}

// opsKey dispatches the Ops Deck's own bindings. handled=false lets Base see the key (so r, j/k, tab,
// the filter and every filename-carrying gesture keep working).
func (m *Model) opsKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	switch msg.String() {
	case "a":
		return true, m.opsApproveKey(true)
	case "x":
		return true, m.opsApproveKey(false)
	case "p":
		return true, m.opsPauseKey()
	case "m":
		return true, m.opsMessageKey()
	case "R":
		return true, m.opsReleaseKey()
	case "f":
		return true, m.opsCycleProject()
	case "w":
		return true, m.opsCycleLookahead()
	}
	return false, nil
}

// opsApproveKey answers a step approval: `a` approves after a confirm, `x` rejects through a one-field
// reason form. Neither touches the plane until the operator confirms.
func (m *Model) opsApproveKey(approve bool) tea.Cmd {
	a, ok := m.opsSelectedAttention()
	if !ok {
		m.ops.notice = "select a NEEDS YOU row first (a: approve, x: reject)"
		return nil
	}
	if a.GetKind() != "step_approval" {
		m.ops.notice = attentionLabel(a.GetKind()) + " rows are not step approvals — " + opsOffRowHint(a.GetKind())
		return nil
	}
	stepRunID := a.GetStepRunId()
	if stepRunID == "" {
		m.ops.notice = "this approval row carries no step run id"
		return nil
	}
	if approve {
		return m.opsConfirm("Approve step", fullBreadcrumb(a.GetBreadcrumb())+"\n\nApprove this step and let the run continue?",
			"approve", func(ctx context.Context) error {
				return m.ops.rpcApprove(ctx, stepRunID, true, "")
			})
	}
	// Reject: the reason is required and the form's submit IS the confirmation.
	m.ops.notice = ""
	// Hold the *Form: finishDetailEdit nils Base.editForm BEFORE it fires OnEditDone, so DetailForm()
	// is already nil inside the callback. The Form's Values map outlives the session.
	form := m.opsReasonForm()
	m.Base.BeginDetailEdit("Reject step", form)
	m.Base.SetOnEditDone(func(submitted bool) {
		m.Base.SetOnEditDone(nil)
		if !submitted {
			m.ops.notice = "cancelled — nothing was rejected"
			return
		}
		reason := strings.TrimSpace(form.Values["reason"])
		if reason == "" {
			m.ops.notice = "a rejection needs a reason — nothing was rejected"
			return
		}
		m.opsPendingCmd = m.opsRun("Reject step", func(ctx context.Context) error {
			return m.ops.rpcApprove(ctx, stepRunID, false, reason)
		})
	})
	return nil
}

// opsReasonForm is the mandatory-reason form for a step rejection.
func (m *Model) opsReasonForm() *kit2.Form {
	return kit2.NewForm("Reject step", kit2.FieldSpec{
		Name:        "reason",
		Label:       "Reason",
		Kind:        kit2.KTextArea,
		Required:    true,
		Placeholder: "why is this step being rejected?",
	})
}

// opsPauseKey pauses a running lane or resumes a paused one, depending on the run's own status.
func (m *Model) opsPauseKey() tea.Cmd {
	l, ok := m.opsSelectedLane()
	if !ok {
		m.ops.notice = "select a LIVE row first (p: pause or resume its run)"
		return nil
	}
	run := l.GetRun()
	switch run.GetStatus() {
	case apiv1.WorkflowRunStatus_WORKFLOW_RUN_STATUS_PAUSED:
		return m.opsConfirm("Resume run", "Resume run "+run.GetId()+"?\nThe DAG continues from the current step; nothing is replayed.",
			"resume", func(ctx context.Context) error { return m.ops.rpcResume(ctx, run.GetId()) })
	case apiv1.WorkflowRunStatus_WORKFLOW_RUN_STATUS_RUNNING,
		apiv1.WorkflowRunStatus_WORKFLOW_RUN_STATUS_PENDING:
		return m.opsConfirm("Pause run", "Pause run "+run.GetId()+"?\nThe run stops at a resumable point, keeping its worktree, branch and succeeded steps.",
			"pause", func(ctx context.Context) error { return m.ops.rpcPause(ctx, run.GetId()) })
	}
	m.ops.notice = "run " + run.GetId() + " is " + statusWord(run.GetStatus()) + " — nothing to pause or resume"
	return nil
}

// opsMessageKey sends a message to the lane's active worker execution.
func (m *Model) opsMessageKey() tea.Cmd {
	l, ok := m.opsSelectedLane()
	if !ok {
		m.ops.notice = "select a LIVE row first (m: message its worker)"
		return nil
	}
	act := l.GetActive()
	if len(act) == 0 {
		m.ops.notice = "no active execution on this lane — there is no worker to message"
		return nil
	}
	execID := act[0].GetExecutionId()
	name := act[0].GetWorkerName()
	if name == "" {
		name = act[0].GetWorkerId()
	}
	m.ops.notice = ""
	// Hold the *Form: see opsApproveKey — DetailForm() is nil by the time the callback runs.
	form := kit2.NewForm("Message worker", kit2.FieldSpec{
		Name:        "message",
		Label:       "Message",
		Kind:        kit2.KTextArea,
		Required:    true,
		Placeholder: "what should " + name + " do next?",
	})
	m.Base.BeginDetailEdit("Message worker", form)
	m.Base.SetOnEditDone(func(submitted bool) {
		m.Base.SetOnEditDone(nil)
		if !submitted {
			m.ops.notice = "cancelled — nothing was sent"
			return
		}
		msg := strings.TrimSpace(form.Values["message"])
		if msg == "" {
			m.ops.notice = "an empty message — nothing was sent"
			return
		}
		m.opsPendingCmd = m.opsRun("Message worker", func(ctx context.Context) error {
			return m.ops.rpcMessage(ctx, execID, msg)
		})
	})
	return nil
}

// opsReleaseKey releases a project's stuck executions (a clearable blockage).
func (m *Model) opsReleaseKey() tea.Cmd {
	projectID, what := m.opsReleaseTarget()
	if projectID == "" {
		m.ops.notice = "nothing clearable on this row — select a blocked row marked clearable"
		return nil
	}
	return m.opsConfirm("Release stuck executions",
		"Release the stuck executions blocking "+what+"?\nTheir workers are terminated and the runs are re-enqueued. The runs and their history are kept.",
		"release", func(ctx context.Context) error { return m.ops.rpcRelease(ctx, projectID) })
}

// opsReleaseTarget resolves the selected row to (project id, human description) for `R`: a clearable
// attention row directly, or a blocked lane that has a matching clearable attention row.
func (m *Model) opsReleaseTarget() (string, string) {
	id, ok := m.opsSelectedID()
	if !ok {
		return "", ""
	}
	if a, ok := m.opsAttention(id); ok {
		if a.GetClearable() && a.GetProjectId() != "" {
			return a.GetProjectId(), fullBreadcrumb(a.GetBreadcrumb())
		}
		return "", ""
	}
	l, ok := m.opsLane(id)
	if !ok {
		return "", ""
	}
	m.ops.mu.Lock()
	atts := m.ops.snap.GetAttention()
	m.ops.mu.Unlock()
	for _, a := range atts {
		if !a.GetClearable() || a.GetProjectId() == "" {
			continue
		}
		if a.GetWorkflowRunId() != "" && a.GetWorkflowRunId() == l.GetRun().GetId() {
			return a.GetProjectId(), fullBreadcrumb(l.GetBreadcrumb())
		}
	}
	return "", ""
}

// opsCycleProject advances the project filter All → each project → All.
func (m *Model) opsCycleProject() tea.Cmd {
	if len(m.ops.projects) == 0 {
		if m.ops.rpcProjects != nil {
			if ps, err := m.ops.rpcProjects(context.Background()); err == nil {
				m.ops.projects = ps
			}
		}
		if len(m.ops.projects) == 0 {
			// Fall back to the projects seen in the last snapshot so `f` still narrows something.
			m.ops.projects = m.opsProjectsFromSnapshot()
		}
		if len(m.ops.projects) == 0 {
			m.ops.notice = "no projects to filter by"
			return nil
		}
	}
	m.ops.projectIdx = (m.ops.projectIdx + 1) % (len(m.ops.projects) + 1)
	label := "All projects"
	if m.ops.projectIdx > 0 {
		label = m.ops.projects[m.ops.projectIdx-1].Name
	}
	m.ops.notice = "project filter: " + label
	return m.Base.Refresh(srcOpsDeck)
}

// opsProjectsFromSnapshot derives the filter list from whatever the last snapshot showed.
func (m *Model) opsProjectsFromSnapshot() []opsProject {
	m.ops.mu.Lock()
	snap := m.ops.snap
	m.ops.mu.Unlock()
	seen := map[string]bool{}
	var out []opsProject
	add := func(id, name string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		if name == "" {
			name = id
		}
		out = append(out, opsProject{ID: id, Name: name})
	}
	for _, l := range snap.GetLanes() {
		add(l.GetProjectId(), l.GetProjectName())
	}
	for _, r := range snap.GetIncoming() {
		add(r.GetProjectId(), "")
	}
	return out
}

// opsCycleLookahead advances the window 6h → 24h → 7d and reloads (the empty text names the window).
func (m *Model) opsCycleLookahead() tea.Cmd {
	m.ops.lookIdx = (m.ops.lookIdx + 1) % len(lookaheads)
	m.Base.SetSourceEmpty(srcOpsDeck, opsEmptyText(m.opsLookLabel()))
	m.ops.notice = "look-ahead: " + m.opsLookLabel()
	return m.Base.Refresh(srcOpsDeck)
}

// opsOffRowHint names where a non-step-approval attention row IS answered.
func opsOffRowHint(kind string) string {
	if kind == "tool_approval" {
		return "tool approvals are answered in the Ask tab"
	}
	return "use R on a clearable blockage, or open the run with enter"
}

// opsConfirm opens a yes/no dialog and runs `do` ONLY when the operator picks the OK button.
// kit2's dialog answers "" for esc but the literal "cancel" when enter is pressed on the cancel
// button, so the check must be against the OK label, never against "".
func (m *Model) opsConfirm(title, body, okLabel string, do func(context.Context) error) tea.Cmd {
	m.Base.Open = kit2.Confirm(title, body, okLabel)
	m.Base.OnDialog = func(choice string) tea.Cmd {
		m.Base.OnDialog = nil
		m.Base.Open = nil
		if choice != okLabel {
			m.ops.notice = "cancelled — nothing was changed"
			return nil
		}
		return m.opsRun(title, do)
	}
	return nil
}

// opsRun executes a confirmed mutation in a thunk, so a test drives it without a plane.
func (m *Model) opsRun(label string, do func(context.Context) error) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return opsActionDoneMsg{label: label, err: do(ctx)}
	}
}

// opsSelectedID is the row id under the cursor ("" when the pane has no selection).
func (m *Model) opsSelectedID() (string, bool) {
	it, ok := m.Base.ActiveItem()
	if !ok {
		return "", false
	}
	return it.ID, true
}

// opsSelectedLane is the lane under the cursor, or the lane of a NEEDS YOU row that names a run.
func (m *Model) opsSelectedLane() (*apiv1.OpsLane, bool) {
	id, ok := m.opsSelectedID()
	if !ok {
		return nil, false
	}
	if l, ok := m.opsLane(id); ok {
		return l, true
	}
	if a, ok := m.opsAttention(id); ok && a.GetWorkflowRunId() != "" {
		m.ops.mu.Lock()
		defer m.ops.mu.Unlock()
		for _, l := range m.ops.snap.GetLanes() {
			if l.GetRun().GetId() == a.GetWorkflowRunId() {
				return l, true
			}
		}
	}
	return nil, false
}

// opsSelectedAttention is the NEEDS YOU row under the cursor.
func (m *Model) opsSelectedAttention() (*apiv1.OpsAttention, bool) {
	id, ok := m.opsSelectedID()
	if !ok {
		return nil, false
	}
	return m.opsAttention(id)
}

// takeOpsPulseTerminal consumes the "a terminal pulse arrived" flag exactly once, so the refetch it
// schedules happens on the tea loop (where a Cmd can be returned) and not on the stream goroutine (where
// it cannot).
func (m *Model) takeOpsPulseTerminal() bool {
	m.ops.mu.Lock()
	defer m.ops.mu.Unlock()
	if !m.ops.pulseTerminal {
		return false
	}
	m.ops.pulseTerminal = false
	return true
}

// opsGroupDetail describes a SECTION row (NEEDS YOU / LIVE / INCOMING) in the detail pane.
//
// WHY: kit2 loads nothing for a folder row, so landing the cursor on a section header left the PREVIOUS
// item's detail on screen — the operator read it as "this section" and reported the pane as not updating
// on the fly. The Ops Deck's folders are sections, not categories, so each one gets a summary of its rows
// from the held snapshot (no RPC, same rule as opsDetail).
func (m *Model) opsGroupDetail(src, groupID string) (string, []kit2.Field, string) {
	if src != srcOpsDeck {
		return "", nil, ""
	}
	m.ops.mu.Lock()
	snap := m.ops.snap
	m.ops.mu.Unlock()
	now := m.ops.now()
	var b strings.Builder
	switch groupID {
	case grpNeeds:
		atts := snap.GetAttention()
		byKind := map[string]int{}
		for _, a := range atts {
			byKind[attentionLabel(a.GetKind())]++
			fmt.Fprintf(&b, "%s %s · %s\n", string(attentionGlyph(a.GetKind())), attentionLabel(a.GetKind()), fullBreadcrumb(a.GetBreadcrumb()))
		}
		fields := []kit2.Field{{Key: "waiting on you", Value: strconv.Itoa(len(atts))}}
		for _, k := range sortedCountKeys(byKind) {
			fields = append(fields, kit2.Field{Key: k, Value: strconv.Itoa(byKind[k])})
		}
		b.WriteString("\nj/k onto a row for its detail · a/x approve/reject · R release stuck executions")
		return "Needs you", fields, b.String()
	case grpLive:
		lanes := snap.GetLanes()
		workers := map[string]bool{}
		var total float64
		for _, l := range lanes {
			total += l.GetCostUsd()
			worker := "no worker yet"
			if a := l.GetActive(); len(a) > 0 {
				workers[a[0].GetWorkerId()] = true
				worker = a[0].GetWorkerName()
				if v := a[0].GetWorkerVersion(); v > 0 {
					worker += " v" + strconv.Itoa(int(v))
				}
			}
			fmt.Fprintf(&b, "● %s · %s · %s\n", fullBreadcrumb(l.GetBreadcrumb()), worker, statusWord(l.GetRun().GetStatus()))
		}
		fields := []kit2.Field{
			{Key: "live runs", Value: strconv.Itoa(len(lanes))},
			{Key: "workers on them", Value: strconv.Itoa(len(workers))},
			{Key: "run totals (all time)", Value: fmtCost(total)},
		}
		b.WriteString("\nj/k onto a lane for its detail · enter opens the run · p pause/resume · m message")
		return "Live runs", fields, b.String()
	case grpIncoming:
		inc := sortIncomingAsc(snap.GetIncoming(), now)
		for _, r := range inc {
			fmt.Fprintf(&b, "%s %s · %s\n", relTime(incomingAt(r), now), string(incomingGlyph(r.GetKind())), fullBreadcrumb(r.GetBreadcrumb()))
		}
		fields := []kit2.Field{
			{Key: "incoming", Value: strconv.Itoa(len(inc))},
			{Key: "look-ahead", Value: m.opsLookLabel() + " (w to change)"},
		}
		b.WriteString("\nj/k onto a row for its detail")
		return "Incoming", fields, b.String()
	}
	return "", nil, ""
}

// sortedCountKeys returns a count map's keys in order, so the section summary reads the same on every
// repaint.
func sortedCountKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The three nil-safe figure reads the detail pane's cell row needs. The generated getters collapse an
// unmeasured figure to 0, and 0 must never reach a cell renderer (it would print "0" where the
// operator needs to see "—"), so these read the OPTIONAL fields directly and hand nil through.
func speedDecodeTps(s *apiv1.SpeedSummary) *float64 {
	if s == nil {
		return nil
	}
	return s.AvgDecodeTps
}
func speedPrefillTps(s *apiv1.SpeedSummary) *float64 {
	if s == nil {
		return nil
	}
	return s.AvgPrefillTps
}
func speedAvgDurationMs(s *apiv1.SpeedSummary) *float64 {
	if s == nil {
		return nil
	}
	return s.AvgDurationMs
}
