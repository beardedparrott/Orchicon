package e2e

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/client"
)

// -smoke: PROVE AN EXECUTION KICKS OFF, THEN STOP SPENDING.
//
// A full launch follows each task to a terminal state, which is the right test of the whole pipeline and
// the wrong one when the question is only "does this adapter still start?". Smoke mode launches the task,
// waits for the execution's FIRST SIGN OF LIFE (the model answered: output, tokens or a conversation
// entry), cancels the run, and records the row as a pass. Everything it created is removed afterwards.

// smokeVerdict is the decision about one execution snapshot.
type smokeVerdict int

const (
	smokeWaiting smokeVerdict = iota // not alive yet — keep polling
	smokeStarted                     // first event observed — cancel it and pass
	smokeFailed                      // died before producing anything
)

// smokeAssess classifies an execution. THE FIRST EVENT is any of: model output, spent tokens, or a
// non-empty conversation array — each is written only after the adapter spawned and the model answered.
// A bare RUNNING status is NOT enough: that is set at dispatch, before the adapter has proven anything.
func smokeAssess(e *apiv1.WorkerExecution) (smokeVerdict, string) {
	switch e.GetStatus() {
	case apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED_TO_START:
		return smokeFailed, "failed to start: " + oneLine(e.GetErrorMessage())
	case apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED:
		if hasFirstEvent(e) {
			return smokeStarted, "first event seen, then failed on its own"
		}
		return smokeFailed, "failed before any output: " + oneLine(e.GetErrorMessage())
	}
	if hasFirstEvent(e) {
		return smokeStarted, "first event seen"
	}
	return smokeWaiting, ""
}

// partsShowModel reports whether the execution's durable session transcript already holds something the
// MODEL produced. Adapters append transcript parts as they work (antigravity's mapper.go records text,
// reasoning and tool_use as each event arrives), and that is the activity the UI shows. The execution row's
// output, token_usage and conversation are a different, later signal — smoke waited on those alone and did
// not stop an antigravity run that was visibly active. user_message, session_info and system_prompt are
// written at dispatch, BEFORE the model has answered, so they do not count.
func partsShowModel(parts []*apiv1.ExecutionSessionPart) (string, bool) {
	for _, p := range parts {
		switch p.GetKind() {
		case "text", "reasoning", "tool_use", "step_finish":
			return p.GetKind(), true
		}
	}
	return "", false
}

func hasFirstEvent(e *apiv1.WorkerExecution) bool {
	if strings.TrimSpace(e.GetOutput()) != "" || e.GetTokenUsage() > 0 {
		return true
	}
	c := strings.TrimSpace(string(e.GetConversation()))
	return c != "" && c != "[]" && c != "null"
}

// smokeAPI is the plane surface smoke needs; a seam so the poll loop is testable without a plane.
type smokeAPI interface {
	// executions returns the task's executions (any order) and the work item's bound workflow run id.
	executions(ctx context.Context, taskID string) ([]*apiv1.WorkerExecution, string, error)
	// sessionParts returns the execution's durable transcript so far (the mid-run activity signal).
	sessionParts(ctx context.Context, execID string) ([]*apiv1.ExecutionSessionPart, error)
	abortRun(ctx context.Context, runID, reason string) error
	cancelExecution(ctx context.Context, execID, reason string) error
}

type smokeResult struct {
	ok     bool
	detail string
}

// smokeWait polls until the task's NEW execution (one not in `seen`) shows a first event, fails, or the
// start window closes. In EVERY case it stops the run afterwards: a timeout must not leave tokens burning.
func smokeWait(ctx context.Context, api smokeAPI, taskID string, seen map[string]bool,
	window, every time.Duration) smokeResult {

	deadline := time.Now().Add(window)
	var runID, execID string
	verdict, detail := smokeWaiting, ""
	for {
		execs, rid, err := api.executions(ctx, taskID)
		if rid != "" {
			runID = rid
		}
		if err == nil {
			for _, e := range execs {
				if seen[e.GetId()] {
					continue
				}
				execID = e.GetId()
				if verdict, detail = smokeAssess(e); verdict != smokeWaiting {
					break
				}
				// The row says nothing yet — ask the transcript, which fills in as the model works.
				if parts, perr := api.sessionParts(ctx, execID); perr == nil {
					if kind, ok := partsShowModel(parts); ok {
						verdict, detail = smokeStarted, "first session event seen ("+kind+")"
						break
					}
				}
			}
		}
		if verdict != smokeWaiting || ctx.Err() != nil || !time.Now().Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(every):
		}
	}
	if verdict == smokeWaiting {
		detail = fmt.Sprintf("no first event within %s", window)
		if execID == "" {
			detail = fmt.Sprintf("no execution appeared within %s", window)
		}
	}

	stopCtx := context.WithoutCancel(ctx)
	const reason = "e2e -smoke: first event observed, stopping to save tokens"
	var stopErrs []string
	stopped := false
	if runID != "" {
		if err := api.abortRun(stopCtx, runID, reason); err != nil {
			stopErrs = append(stopErrs, "abort run: "+oneLine(err.Error()))
		} else {
			stopped = true
		}
	}
	if execID != "" {
		if err := api.cancelExecution(stopCtx, execID, reason); err != nil {
			stopErrs = append(stopErrs, "cancel execution: "+oneLine(err.Error()))
		} else {
			stopped = true
		}
	}
	if verdict == smokeStarted && !stopped && (runID != "" || execID != "") {
		return smokeResult{false, "started, but COULD NOT BE STOPPED (still spending): " + strings.Join(stopErrs, "; ")}
	}
	if verdict == smokeStarted {
		return smokeResult{true, detail + ", cancelled"}
	}
	return smokeResult{false, detail}
}

// planeSmoke is the real smokeAPI over the plane's connect clients.
type planeSmoke struct{ cs *client.Clients }

func (p planeSmoke) executions(ctx context.Context, taskID string) ([]*apiv1.WorkerExecution, string, error) {
	var runID string
	if item, err := p.cs.WorkItems.GetWorkItem(ctx, connect.NewRequest(&apiv1.GetWorkItemRequest{Id: taskID})); err == nil {
		runID = item.Msg.GetWorkItem().GetWorkflowRunId()
	}
	tid := taskID
	resp, err := p.cs.Executions.ListExecutions(ctx, connect.NewRequest(&apiv1.ListExecutionsRequest{
		TaskId: &tid, PageSize: 20, SortBy: "created_at", SortOrder: "desc",
	}))
	if err != nil {
		return nil, runID, err
	}
	return resp.Msg.GetExecutions(), runID, nil
}

func (p planeSmoke) sessionParts(ctx context.Context, execID string) ([]*apiv1.ExecutionSessionPart, error) {
	resp, err := p.cs.Executions.GetExecutionSession(ctx, connect.NewRequest(&apiv1.GetExecutionSessionRequest{
		ExecutionId: execID, Limit: 50,
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetParts(), nil
}

func (p planeSmoke) abortRun(ctx context.Context, runID, reason string) error {
	_, err := p.cs.Workflows.AbortWorkflow(ctx, connect.NewRequest(&apiv1.AbortWorkflowRequest{RunId: runID, Reason: reason}))
	return err
}

func (p planeSmoke) cancelExecution(ctx context.Context, execID, reason string) error {
	_, err := p.cs.Executions.CancelExecution(ctx, connect.NewRequest(&apiv1.CancelExecutionRequest{Id: execID, Reason: reason}))
	return err
}

// snapshotExecutions records the task's EXISTING execution ids, so a re-launched task's old executions
// are never mistaken for the new one.
func snapshotExecutions(ctx context.Context, api smokeAPI, taskID string) map[string]bool {
	seen := map[string]bool{}
	if execs, _, err := api.executions(ctx, taskID); err == nil {
		for _, e := range execs {
			seen[e.GetId()] = true
		}
	}
	return seen
}

// smokeCleanupItems REMOVES (hard-deletes) the work items a smoke run created, whatever state they ended
// in — a soft delete would leave a cancelled row behind for every run.
func smokeCleanupItems(ctx context.Context, cs *client.Clients, rep *report, extra []string) {
	ids := map[string]bool{}
	for _, it := range rep.items {
		ids[it.id] = true
	}
	for _, id := range extra {
		ids[id] = true
	}
	for id := range ids {
		if _, err := cs.WorkItems.HardDeleteWorkItem(ctx, connect.NewRequest(&apiv1.HardDeleteWorkItemRequest{Id: id})); err != nil {
			rep.cleanupFailures = append(rep.cleanupFailures, "work item "+id)
		}
	}
	if len(rep.cleanupFailures) == 0 {
		fmt.Printf("cleanup  : %d work item(s) removed (smoke)\n", len(ids))
	}
}

// smokePlan creates the smoke run's work items: ONE flat top-level task per enabled adapter (no epic, no
// sibling tasks), each a small stand-in for real work, run in LOCAL mode. That is one execution per adapter
// type — the proof that every adapter still starts — instead of the matrix's eight tasks across local and
// runtime. The full matrix remains the default; this is only what -smoke builds.
func smokePlan(ctx context.Context, cs *client.Clients, rep *report, projectID string,
	adapters []adapter, _ bool) ([]launchPlan, error) {

	task := planEpic.tasks[0]
	items := make([]workItem, 0, len(adapters))
	for _, a := range adapters {
		title := "[smoke " + a.kind + "] " + task.title
		id, err := createWorkItemWithAC(ctx, cs, projectID, "", apiv1.WorkItemKind_WORK_ITEM_KIND_TASK,
			title, "Smoke-test task: only needs to start, then it is cancelled.", numberedAC(task.ac))
		if err != nil {
			return nil, fmt.Errorf("create the %s smoke task: %w", a.kind, err)
		}
		it := workItem{id: id, title: title, status: "WORK_ITEM_STATUS_PENDING"}
		rep.items = append(rep.items, it)
		items = append(items, it)
	}
	fmt.Printf("smoke    : %d work item(s) created, one per adapter (no epic, no task plan)\n", len(items))
	// localOnly=true is what makes this one-per-adapter: it round-robins a task onto each adapter, local.
	return assignMatrixSlots(items, adapters, true), nil
}
