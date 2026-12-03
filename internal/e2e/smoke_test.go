package e2e

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

func exec(id string, st apiv1.ExecutionStatus) *apiv1.WorkerExecution {
	return &apiv1.WorkerExecution{Id: id, Status: st}
}

func TestSmokeAssess(t *testing.T) {
	run := apiv1.ExecutionStatus_EXECUTION_STATUS_RUNNING
	cases := []struct {
		name string
		e    *apiv1.WorkerExecution
		want smokeVerdict
	}{
		{"running, nothing yet", exec("a", run), smokeWaiting},
		{"empty conversation array", &apiv1.WorkerExecution{Status: run, Conversation: []byte("[]")}, smokeWaiting},
		{"output", &apiv1.WorkerExecution{Status: run, Output: "hi"}, smokeStarted},
		{"tokens", &apiv1.WorkerExecution{Status: run, TokenUsage: 5}, smokeStarted},
		{"conversation", &apiv1.WorkerExecution{Status: run, Conversation: []byte(`[{"role":"assistant"}]`)}, smokeStarted},
		{"failed to start", &apiv1.WorkerExecution{Status: apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED_TO_START, ErrorMessage: "no agy"}, smokeFailed},
		{"failed with no output", exec("a", apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED), smokeFailed},
		{"failed after output", &apiv1.WorkerExecution{Status: apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED, Output: "x"}, smokeStarted},
		{"succeeded fast", &apiv1.WorkerExecution{Status: apiv1.ExecutionStatus_EXECUTION_STATUS_SUCCEEDED, Output: "x"}, smokeStarted},
	}
	for _, c := range cases {
		if got, _ := smokeAssess(c.e); got != c.want {
			t.Errorf("%s: verdict %v, want %v", c.name, got, c.want)
		}
	}
}

type fakeSmoke struct {
	mu        sync.Mutex
	polls     [][]*apiv1.WorkerExecution // one entry per poll; the last repeats
	runID     string
	abortErr  error
	cancelErr error
	aborted   []string
	cancelled []string
	n         int
	parts     []*apiv1.ExecutionSessionPart // the transcript every poll returns
}

func (f *fakeSmoke) executions(context.Context, string) ([]*apiv1.WorkerExecution, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.n
	if i >= len(f.polls) {
		i = len(f.polls) - 1
	}
	f.n++
	return f.polls[i], f.runID, nil
}
func (f *fakeSmoke) sessionParts(context.Context, string) ([]*apiv1.ExecutionSessionPart, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.parts, nil
}
func (f *fakeSmoke) abortRun(_ context.Context, id, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborted = append(f.aborted, id)
	return f.abortErr
}
func (f *fakeSmoke) cancelExecution(_ context.Context, id, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, id)
	return f.cancelErr
}

func TestSmokeWaitPassesOnFirstEventAndCancels(t *testing.T) {
	run := apiv1.ExecutionStatus_EXECUTION_STATUS_RUNNING
	f := &fakeSmoke{runID: "run1", polls: [][]*apiv1.WorkerExecution{
		{exec("old", run)},                                            // pre-existing, must be ignored
		{exec("old", run), exec("new", run)},                          // new, not alive yet
		{exec("old", run), {Id: "new", Status: run, Output: "hello"}}, // alive
	}}
	res := smokeWait(context.Background(), f, "task", map[string]bool{"old": true}, time.Second, time.Millisecond)
	if !res.ok || !strings.Contains(res.detail, "cancelled") {
		t.Fatalf("res = %+v", res)
	}
	if len(f.cancelled) != 1 || f.cancelled[0] != "new" || len(f.aborted) != 1 || f.aborted[0] != "run1" {
		t.Errorf("cancelled=%v aborted=%v", f.cancelled, f.aborted)
	}
}

func TestSmokeWaitTimeoutFailsButStillStopsTheRun(t *testing.T) {
	f := &fakeSmoke{runID: "run1", polls: [][]*apiv1.WorkerExecution{{exec("new", apiv1.ExecutionStatus_EXECUTION_STATUS_RUNNING)}}}
	res := smokeWait(context.Background(), f, "task", nil, 30*time.Millisecond, time.Millisecond)
	if res.ok || !strings.Contains(res.detail, "no first event") {
		t.Fatalf("res = %+v", res)
	}
	if len(f.cancelled) != 1 || len(f.aborted) != 1 {
		t.Errorf("a timed-out smoke must still stop the run: cancelled=%v aborted=%v", f.cancelled, f.aborted)
	}
}

func TestSmokeWaitFailedToStartFails(t *testing.T) {
	f := &fakeSmoke{polls: [][]*apiv1.WorkerExecution{{{Id: "new", Status: apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED_TO_START, ErrorMessage: "agy missing"}}}}
	res := smokeWait(context.Background(), f, "task", nil, time.Second, time.Millisecond)
	if res.ok || !strings.Contains(res.detail, "agy missing") {
		t.Fatalf("res = %+v", res)
	}
}

func TestSmokeWaitNoExecutionAtAll(t *testing.T) {
	f := &fakeSmoke{polls: [][]*apiv1.WorkerExecution{nil}}
	res := smokeWait(context.Background(), f, "task", nil, 20*time.Millisecond, time.Millisecond)
	if res.ok || !strings.Contains(res.detail, "no execution appeared") {
		t.Fatalf("res = %+v", res)
	}
}

func TestSmokeWaitStartedButUnstoppableIsAFailure(t *testing.T) {
	run := apiv1.ExecutionStatus_EXECUTION_STATUS_RUNNING
	f := &fakeSmoke{runID: "r", abortErr: context.Canceled, cancelErr: context.Canceled,
		polls: [][]*apiv1.WorkerExecution{{{Id: "new", Status: run, Output: "x"}}}}
	res := smokeWait(context.Background(), f, "task", nil, time.Second, time.Millisecond)
	if res.ok || !strings.Contains(res.detail, "COULD NOT BE STOPPED") {
		t.Fatalf("res = %+v", res)
	}
}

func part(kind string) *apiv1.ExecutionSessionPart { return &apiv1.ExecutionSessionPart{Kind: kind} }

// THE BUG: antigravity writes transcript parts while it works but fills the execution row's output,
// tokens and conversation only at the end, so a row-only check never saw the activity the UI shows.
func TestSmokeWaitStartsOnSessionPartWhileRowIsStillEmpty(t *testing.T) {
	f := &fakeSmoke{runID: "run1",
		polls: [][]*apiv1.WorkerExecution{{exec("new", apiv1.ExecutionStatus_EXECUTION_STATUS_RUNNING)}},
		parts: []*apiv1.ExecutionSessionPart{part("user_message"), part("session_info"), part("reasoning")}}
	res := smokeWait(context.Background(), f, "task", map[string]bool{}, 2*time.Second, 10*time.Millisecond)
	if !res.ok || !strings.Contains(res.detail, "reasoning") {
		t.Fatalf("result = %+v", res)
	}
	if len(f.aborted) != 1 || len(f.cancelled) != 1 || f.cancelled[0] != "new" {
		t.Errorf("not stopped: aborted=%v cancelled=%v", f.aborted, f.cancelled)
	}
}

// Parts written at dispatch (before the model answered) are not a first event.
func TestSmokeWaitIgnoresDispatchTimeParts(t *testing.T) {
	f := &fakeSmoke{runID: "run1",
		polls: [][]*apiv1.WorkerExecution{{exec("new", apiv1.ExecutionStatus_EXECUTION_STATUS_RUNNING)}},
		parts: []*apiv1.ExecutionSessionPart{part("user_message"), part("session_info"), part("system_prompt")}}
	res := smokeWait(context.Background(), f, "task", map[string]bool{}, 150*time.Millisecond, 20*time.Millisecond)
	if res.ok {
		t.Fatalf("dispatch-time parts must not pass: %+v", res)
	}
}

func TestPartsShowModel(t *testing.T) {
	for _, k := range []string{"text", "reasoning", "tool_use", "step_finish"} {
		if _, ok := partsShowModel([]*apiv1.ExecutionSessionPart{part(k)}); !ok {
			t.Errorf("%s should count", k)
		}
	}
	for _, k := range []string{"user_message", "session_info", "system_prompt", "step_start", "error", "compacted"} {
		if _, ok := partsShowModel([]*apiv1.ExecutionSessionPart{part(k)}); ok {
			t.Errorf("%s should not count", k)
		}
	}
}

// Smoke runs ONE execution per adapter type, all local: smokePlan hands assignMatrixSlots one task per
// adapter with localOnly=true.
func TestSmokePlacesOneLocalTaskPerAdapter(t *testing.T) {
	four := []adapter{{kind: "orchicon"}, {kind: "claude"}, {kind: "antigravity"}, {kind: "opencode"}}
	items := []workItem{{id: "a"}, {id: "b"}, {id: "c"}, {id: "d"}}
	plan := assignMatrixSlots(items, four, true)
	if len(plan) != 4 {
		t.Fatalf("plan has %d slots, want 4", len(plan))
	}
	seen := map[string]bool{}
	for _, p := range plan {
		if seen[p.adapter.kind] {
			t.Errorf("%s appears twice", p.adapter.kind)
		}
		seen[p.adapter.kind] = true
		if p.mode != apiv1.ExecutionMode_EXECUTION_MODE_LOCAL {
			t.Errorf("%s runs %v, want local", p.adapter.kind, p.mode)
		}
	}
	one := assignMatrixSlots([]workItem{{id: "x"}}, []adapter{{kind: "antigravity"}}, true)
	if len(one) != 1 || one[0].adapter.kind != "antigravity" {
		t.Errorf("antigravity-only plan = %+v", one)
	}
}

// THE BUG: hard-delete refuses a parent that still has children, so the epic must go AFTER its tasks.
func TestSmokeCleanupRemovesTasksBeforeTheirEpic(t *testing.T) {
	items := []workItem{{id: "epic"}, {id: "t1"}, {id: "t2"}}
	got := smokeCleanupOrder(items, []string{"t1", "t2"})
	want := []string{"t1", "t2", "epic"}
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	// With no launched tasks recorded as extras, reverse creation order still puts the epic last.
	got = smokeCleanupOrder(items, nil)
	if got[len(got)-1] != "epic" {
		t.Errorf("order = %v, epic must be last", got)
	}
	// No id twice.
	if g := smokeCleanupOrder([]workItem{{id: "a"}, {id: "a"}}, []string{"a"}); len(g) != 1 {
		t.Errorf("duplicates: %v", g)
	}
}
