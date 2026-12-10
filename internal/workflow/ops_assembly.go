package workflow

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/speed"
	"github.com/beardedparrott/orchicon/internal/speed/speedpb"
)

// Ops Deck row caps. Beyond these the snapshot truncates and says so rather than growing without
// bound on a busy tenant.
const (
	opsLaneCap     = 200
	opsIncomingCap = 200
)

// Attention severities: 3 = a run that cannot move / an unhealthy execution, 2 = a decision waiting
// on a human, 1 = a stall.
const (
	opsSeverityBlocked   = 3
	opsSeverityApproval  = 2
	opsSeverityStalled   = 1
	opsExecutingStatuses = "('running')"
)

// opsInput is the resolved request an assembly run works from.
type opsInput struct {
	projectID string
	lookahead int64
	now       time.Time
	approvals []*apiv1.ApprovalRequest
	// perRequest resolves a usage row's adapter kind to "may its prefill rate be computed this way"
	// (adapter.PerRequestTiming, injected by api.go). nil answers false for every row, withholding
	// the prefill figure — the same safe answer an undeclared adapter kind gets.
	perRequest func(kind string) bool
}

// opsState carries everything the batch reads produced, so assembly below is pure.
type opsState struct {
	runs     []db.WorkflowRunRow
	stepRuns []db.WorkflowStepRunRow
	execs    map[string]db.ExecutionRow
	headers  map[string]db.WorkflowVersionHeader
	crumbs   map[string]db.WorkItemCrumbRow
	projects map[string]db.ProjectLite
	usage    map[string]db.ExecutionUsageTotals
	// speedRows is every usage row of every execution in this snapshot, bucketed by execution id.
	// Loaded beside `usage` in ONE query so a lane's speed costs nothing extra (constant query count).
	speedRows     map[string][]db.SpeedSampleRow
	texts         map[string][]db.SessionPart
	activeCount   map[string]int
	stuck         map[string][]db.ExecutionRow
	limits        map[string]int
	incoming      []db.WorkItemRow
	workflowNames map[string]string
	tokens        []int64
	costUSD       float64
}

// assembleOpsSnapshot builds the tenant-wide operations picture with a CONSTANT number of DB
// round-trips: every read below is batched over the whole live-run / work-item id set, so lane
// count never changes the query count.
func assembleOpsSnapshot(ctx context.Context, tx pgx.Tx, tenantID string, in opsInput) (*apiv1.OpsSnapshot, error) {
	if in.now.IsZero() {
		in.now = time.Now().UTC()
	}
	st := &opsState{}

	if err := opsLoadState(ctx, tx, tenantID, in, st); err != nil {
		return nil, err
	}

	snap := &apiv1.OpsSnapshot{
		GeneratedAt:      timestamppb.New(in.now),
		LookaheadSeconds: in.lookahead,
	}

	truncated := false
	runs := st.runs
	if len(runs) > opsLaneCap {
		runs = runs[:opsLaneCap]
		truncated = true
	}

	for _, run := range runs {
		lane := opsBuildLane(run, st, in.now, in.perRequest)
		snap.Lanes = append(snap.Lanes, lane)
	}

	snap.Attention = opsBuildAttention(st, runs, in)
	snap.Incoming = opsBuildIncoming(st, in, &truncated)
	snap.Vitals = opsBuildVitals(snap, st)

	// Lane order: needs-attention first, then started_at ascending. The lanes were loaded
	// started_at-ascending already, so a stable partition preserves that within each group.
	attentionRuns := make(map[string]bool, len(snap.Attention))
	for _, a := range snap.Attention {
		if a.WorkflowRunId != "" {
			attentionRuns[a.WorkflowRunId] = true
		}
	}
	flagged := make([]*apiv1.OpsLane, 0, len(snap.Lanes))
	rest := make([]*apiv1.OpsLane, 0, len(snap.Lanes))
	for _, l := range snap.Lanes {
		if attentionRuns[l.GetRun().GetId()] || l.GetBlockageKind() != "" {
			flagged = append(flagged, l)
		} else {
			rest = append(rest, l)
		}
	}
	snap.Lanes = append(flagged, rest...)
	snap.Truncated = truncated
	return snap, nil
}

// opsLoadState performs the batched reads. The number of queries issued here is fixed: it does not
// grow with the number of live runs.
func opsLoadState(ctx context.Context, tx pgx.Tx, tenantID string, in opsInput, st *opsState) error {
	// 1. Live runs (capped at lane cap + 1 so truncation is detectable).
	runs, err := db.ListLiveWorkflowRuns(ctx, tx, tenantID, in.projectID, opsLaneCap+1)
	if err != nil {
		return err
	}
	st.runs = runs

	runIDs := make([]string, 0, len(runs))
	projectIDs := make([]string, 0, len(runs))
	workflowIDs := make([]string, 0, len(runs))
	versions := make([]int, 0, len(runs))
	workItemIDs := make([]string, 0, len(runs))
	seenProject := map[string]bool{}
	seenWF := map[string]bool{}
	seenWI := map[string]bool{}
	for _, r := range runs {
		runIDs = append(runIDs, r.ID)
		if r.ProjectID != "" && !seenProject[r.ProjectID] {
			seenProject[r.ProjectID] = true
			projectIDs = append(projectIDs, r.ProjectID)
		}
		if !seenWF[r.WorkflowID] {
			seenWF[r.WorkflowID] = true
			workflowIDs = append(workflowIDs, r.WorkflowID)
			versions = append(versions, r.WorkflowVersion)
		}
		if r.WorkItemID != "" && !seenWI[r.WorkItemID] {
			seenWI[r.WorkItemID] = true
			workItemIDs = append(workItemIDs, r.WorkItemID)
		}
	}

	// 2. Every step run of every live run, in one query.
	st.stepRuns, err = db.ListWorkflowStepRunsForRuns(ctx, tx, tenantID, runIDs)
	if err != nil {
		return err
	}

	// 3. Every execution those step runs reference, in one query.
	execIDs := make([]string, 0, len(st.stepRuns))
	seenExec := map[string]bool{}
	for _, sr := range st.stepRuns {
		if sr.WorkerExecutionID != "" && !seenExec[sr.WorkerExecutionID] {
			seenExec[sr.WorkerExecutionID] = true
			execIDs = append(execIDs, sr.WorkerExecutionID)
		}
	}
	st.execs, err = db.ListExecutionsByIDs(ctx, tx, tenantID, execIDs)
	if err != nil {
		return err
	}

	// 4. Workflow names + the pinned steps JSON, in one query.
	st.headers, err = db.ListWorkflowVersionHeaders(ctx, tx, tenantID, workflowIDs, versions)
	if err != nil {
		return err
	}

	// 4b. Names of workflows referenced by incoming items that have no live run (one query).
	st.workflowNames, err = db.ListWorkflowNamesByIDs(ctx, tx, tenantID, workflowIDs)
	if err != nil {
		return err
	}

	// 5. Projects, in one query.
	st.projects, err = db.ListProjectsByIDs(ctx, tx, tenantID, projectIDs)
	if err != nil {
		return err
	}

	// 6. Per-project active-execution counts and 7. stuck executions, one query each.
	st.activeCount, err = db.CountActiveExecutionsForProjects(ctx, tx, tenantID, projectIDs)
	if err != nil {
		return err
	}
	st.stuck, err = db.ListStuckExecutionsForProjects(ctx, tx, tenantID, projectIDs)
	if err != nil {
		return err
	}
	st.limits = make(map[string]int, len(projectIDs))
	for _, pid := range projectIDs {
		lim, lerr := db.GetEffectiveDispatchLimit(ctx, tx, tenantID, pid)
		if lerr != nil {
			// A project with no resolvable limit simply cannot be called "at capacity" — an
			// unknown limit must never manufacture a blockage.
			continue
		}
		st.limits[pid] = lim
	}

	// 8. Per-lane usage totals for the lane's executions, in one query.
	st.usage, err = db.SumUsageForExecutions(ctx, tx, tenantID, execIDs)
	if err != nil {
		return err
	}

	// 8b. The raw timing rows behind those totals, in ONE query for every execution in the snapshot.
	// Cost and tokens are SUMS (cheap to aggregate anywhere); speed is a mean over per-row rates and
	// must go through the shared helper, so it needs the rows themselves rather than a column total.
	st.speedRows, err = db.ListSpeedSamplesForExecutions(ctx, tx, tenantID, execIDs)
	if err != nil {
		return err
	}

	// 9. The TAIL of each active execution's transcript (never the whole transcript).
	activeExecIDs := make([]string, 0, len(execIDs))
	for _, sr := range st.stepRuns {
		if sr.Status != domain.StepRunRunning || sr.WorkerExecutionID == "" {
			continue
		}
		if e, ok := st.execs[sr.WorkerExecutionID]; ok && e.Status == domain.ExecutionRunning {
			activeExecIDs = append(activeExecIDs, sr.WorkerExecutionID)
		}
	}
	st.texts, err = db.LastTextPartsForExecutions(ctx, tx, tenantID, activeExecIDs, 3)
	if err != nil {
		return err
	}

	// 10. Incoming work items (scheduled / recurring / ready-unstarted), in one query.
	until := in.now.Add(time.Duration(in.lookahead) * time.Second)
	st.incoming, err = db.ListIncomingWorkItems(ctx, tx, tenantID, in.projectID, in.now, until, opsIncomingCap+1)
	if err != nil {
		return err
	}
	incomingIDs := make([]string, 0, len(st.incoming))
	for _, w := range st.incoming {
		incomingIDs = append(incomingIDs, w.ID)
	}

	// 11. One ancestry query covering BOTH the lane-bound work items and the incoming ones.
	allWorkItems := append(append([]string{}, workItemIDs...), incomingIDs...)
	ancestry, err := db.ListWorkItemAncestry(ctx, tx, tenantID, dedupe(allWorkItems))
	if err != nil {
		return err
	}
	st.crumbs = ancestry

	// 12. Last-hour usage, bucketed 12 × 5 min, in one query.
	st.tokens, st.costUSD, err = db.UsageBuckets(ctx, tx, tenantID, in.projectID, in.now.Add(-time.Hour), 5*time.Minute, 12)
	if err != nil {
		return err
	}
	return nil
}

// dedupe preserves order and drops duplicates.
func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// opsBuildBreadcrumb walks root→leaf: the project, then the ancestors, then the bound work item.
func opsBuildBreadcrumb(projectID string, workItemID string, st *opsState) []*apiv1.OpsCrumb {
	out := make([]*apiv1.OpsCrumb, 0, 5)
	if projectID != "" {
		crumb := &apiv1.OpsCrumb{Id: projectID, Kind: "project"}
		if p, ok := st.projects[projectID]; ok {
			crumb.Title = p.Name
		}
		out = append(out, crumb)
	}
	if workItemID == "" {
		return out
	}
	// Walk up to the root, then emit in reverse.
	var chain []*apiv1.OpsCrumb
	seen := map[string]bool{}
	for id := workItemID; id != "" && len(chain) < 5; {
		if seen[id] {
			break // cycle guard
		}
		seen[id] = true
		row, ok := st.crumbs[id]
		if !ok {
			break
		}
		chain = append(chain, &apiv1.OpsCrumb{Id: row.ID, Title: row.Title, Kind: row.Kind})
		id = row.ParentID
	}
	for i := len(chain) - 1; i >= 0; i-- {
		out = append(out, chain[i])
	}
	return out
}

// opsSamples maps stored usage rows onto aggregate inputs, resolving each row's prefill answer with
// the INJECTED per-adapter resolver rather than an import (internal/adapter imports this package, so
// the snapshot cannot call adapter.PerRequestTiming itself). A nil resolver answers false, which
// withholds the prefill figure only — completion time and decode are unaffected.
func opsSamples(rows []db.SpeedSampleRow, perRequest func(kind string) bool) []speed.Sample {
	if len(rows) == 0 {
		return nil
	}
	out := make([]speed.Sample, 0, len(rows))
	for _, r := range rows {
		per := perRequest != nil && perRequest(r.AdapterKind)
		out = append(out, r.Sample(per))
	}
	return out
}

// opsBuildLane assembles one live run's lane from the pre-loaded state.
func opsBuildLane(run db.WorkflowRunRow, st *opsState, now time.Time, perRequest func(kind string) bool) *apiv1.OpsLane {
	lane := &apiv1.OpsLane{
		Run:          runRowToProto(run),
		WorkflowName: st.headers[db.WorkflowVersionKey(run.WorkflowID, run.WorkflowVersion)].Name,
		ProjectId:    run.ProjectID,
		ProjectName:  st.projects[run.ProjectID].Name,
	}
	lane.Breadcrumb = opsBuildBreadcrumb(run.ProjectID, run.WorkItemID, st)

	// --- step beads -------------------------------------------------------
	var steps []StepWire
	if h, ok := st.headers[db.WorkflowVersionKey(run.WorkflowID, run.WorkflowVersion)]; ok && len(h.Steps) > 0 {
		if parsed, perr := ParseSteps(h.Steps); perr == nil {
			steps = parsed
		}
	}
	runRuns := make([]stepRunView, 0, len(st.stepRuns))
	for _, sr := range st.stepRuns {
		if sr.WorkflowRunID != run.ID {
			continue
		}
		runRuns = append(runRuns, stepRunView{
			ID:           sr.ID,
			StepID:       sr.StepID,
			Iteration:    sr.Iteration,
			SupersededBy: sr.SupersededBy,
			Status:       stepRunStatusToProto(sr.Status),
			Kind:         stepKindToProto(sr.StepKind),
			Result:       sr.Result,
		})
	}
	latest := opsLatestByStep(runRuns)
	order := opsQueueOrder(steps)
	queueIndex := make(map[string]int32, len(order))
	for i, id := range order {
		queueIndex[id] = int32(i + 1)
	}
	for _, s := range steps {
		bead := &apiv1.OpsStepBead{
			StepId:     s.ID,
			Name:       s.Name,
			Kind:       stepKindToProto(s.Kind),
			Status:     apiv1.StepRunStatus_STEP_RUN_STATUS_UNSPECIFIED,
			QueueIndex: queueIndex[s.ID],
		}
		if bead.Name == "" {
			bead.Name = s.ID
		}
		if lr, ok := latest[s.ID]; ok {
			bead.Status = lr.Status
			bead.LoopOutcome = opsLoopOutcomeTag(lr)
		}
		lane.Steps = append(lane.Steps, bead)
	}
	sort.SliceStable(lane.Steps, func(a, b int) bool {
		return lane.Steps[a].QueueIndex < lane.Steps[b].QueueIndex
	})

	// --- active executions + per-lane cost ---------------------------------
	var laneExecIDs []string
	for _, sr := range st.stepRuns {
		if sr.WorkflowRunID != run.ID || sr.WorkerExecutionID == "" {
			continue
		}
		laneExecIDs = append(laneExecIDs, sr.WorkerExecutionID)
	}
	// Whole run: every execution the run has ever stepped through, including retried ones — the same
	// set the cost/token totals above sum over, so the two scopes on a lane can never disagree about
	// which rows they describe.
	var laneSamples []speed.Sample
	for _, eid := range dedupe(laneExecIDs) {
		tot, ok := st.usage[eid]
		if ok {
			lane.CostUsd += tot.CostUSD
			lane.TotalTokens += tot.Tokens
		}
		laneSamples = append(laneSamples, opsSamples(st.speedRows[eid], perRequest)...)
	}
	// UNSET (nil) when the run has no usage rows at all: "not measured yet" is a different answer
	// from 0 tok/s, and the wire type is a message precisely so the two cannot be confused.
	lane.Speed = speedpb.Fold(laneSamples)
	for _, sr := range st.stepRuns {
		if sr.WorkflowRunID != run.ID || sr.Status != domain.StepRunRunning || sr.WorkerExecutionID == "" {
			continue
		}
		exec, ok := st.execs[sr.WorkerExecutionID]
		if !ok {
			continue
		}
		active := &apiv1.OpsActiveExecution{
			ExecutionId:   exec.ID,
			StepRunId:     sr.ID,
			WorkerId:      exec.WorkerID,
			WorkerName:    exec.WorkerName,
			WorkerVersion: int32(exec.WorkerVersion),
			Status:        exec.Status,
		}
		if exec.StartedAt != nil {
			active.StartedAt = timestamppb.New(*exec.StartedAt)
		}
		active.LastActivity = opsLastActivity(st.texts[exec.ID])
		if tot, ok := st.usage[exec.ID]; ok {
			active.CostUsd = tot.CostUSD
			active.TotalTokens = tot.Tokens
		}
		// THIS execution only — the same rows, folded over the same helper, as the lane's whole-run
		// figure. Nil (unset) until the execution has a usage row, i.e. until it has produced tokens.
		active.Speed = speedpb.Fold(opsSamples(st.speedRows[exec.ID], perRequest))
		lane.Active = append(lane.Active, active)
	}

	// --- blockage (RUNNING runs only, reusing the existing classification) --
	if run.Status == domain.WorkflowRunRunning {
		diag := buildRunDiagnosis(diagnosisInput{
			runStatus:    run.Status,
			runtimeReady: run.RuntimeReady,
			projectID:    run.ProjectID,
			active:       st.activeCount[run.ProjectID],
			limit:        st.limits[run.ProjectID],
			stepRuns:     opsRunStepRows(st.stepRuns, run.ID),
			stuck:        st.stuck[run.ProjectID],
			now:          now,
			errorMessage: run.ErrorMessage,
			errorKind:    run.ErrorKind,
		})
		if diag.GetBlocked() {
			lane.BlockageKind = diag.GetBlockageKind()
			lane.BlockageDetail = diag.GetDetail()
		}
	}
	return lane
}

// opsRunStepRows narrows the batched step runs to one run (diagnosisInput wants a per-run slice).
func opsRunStepRows(all []db.WorkflowStepRunRow, runID string) []db.WorkflowStepRunRow {
	out := make([]db.WorkflowStepRunRow, 0, len(all))
	for _, sr := range all {
		if sr.WorkflowRunID == runID {
			out = append(out, sr)
		}
	}
	return out
}

// opsLastActivity is the durable last text block trimmed to the wire cap (160 chars).
func opsLastActivity(parts []db.SessionPart) string {
	payloads := make([][]byte, 0, len(parts))
	for _, p := range parts {
		if p.Kind != "text" {
			continue
		}
		payloads = append(payloads, p.Payload)
	}
	text := opsExtractLastTextBlock(payloads, 160)
	text = strings.TrimSpace(text)
	if len(text) > 160 {
		text = text[:160]
	}
	return text
}
