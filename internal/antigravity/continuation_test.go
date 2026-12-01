package antigravity

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// (a) a turn that ends "waiting for completion notifications" with no verdict is continued on the SAME
// session and finishes when turn 2 emits the summary.
func TestPrematureEndTurnContinuationSameSession(t *testing.T) {
	h := newHarness(t)
	h.serve(script{
		updates:     []string{updateMessage("Launched tests; waiting for completion notifications.")},
		nextUpdates: [][]string{{updateMessage("All green.\nORCHICON WORKER SUMMARY: success")}},
	})
	h.startAndWait()

	if h.procAtOrNil(1) != nil {
		t.Fatal("a second child was spawned — the live session must be kept, not re-spawned")
	}
	p := h.proc()
	prompts := p.promptsSeen()
	if len(prompts) != 2 {
		t.Fatalf("prompts = %d, want 2 (goal + one continuation)", len(prompts))
	}
	if !strings.Contains(prompts[1].Text, "ORCHICON WORKER SUMMARY") || !strings.Contains(prompts[1].Text, "manage_task") {
		t.Errorf("continuation prompt = %q", prompts[1].Text)
	}
	if got := len(p.sessionNewParams()); got != 1 {
		t.Errorf("session/new calls = %d, want 1", got)
	}
	if r := h.result(); !r.OK {
		t.Errorf("result ok=false: %+v", r)
	}
}

// (b) a turn that already carries the verdict finishes in one turn.
func TestSummaryPresentNoContinuation(t *testing.T) {
	h := newHarness(t)
	h.serve(script{updates: []string{updateMessage("done\norchicon worker summary: success")}})
	h.startAndWait()
	if n := len(h.proc().promptsSeen()); n != 1 {
		t.Fatalf("prompts = %d, want 1", n)
	}
}

// (c) a worker that never concludes stops after the bounded cap.
func TestPrematureEndTurnContinuationIsBounded(t *testing.T) {
	h := newHarness(t)
	h.serve(script{updates: []string{updateMessage("still waiting")}})
	h.startAndWait()
	want := 1 + maxSummaryContinuations
	if n := len(h.proc().promptsSeen()); n != want {
		t.Fatalf("prompts = %d, want %d (goal + %d continuations, then clean finish)", n, want, maxSummaryContinuations)
	}
	if r := h.result(); !r.OK {
		t.Errorf("a capped worker must still finish cleanly: %+v", r)
	}
}

// (d) ContinueSession Q&A is never forced to emit a worker summary.
func TestContinueSessionFollowUpNoSummaryContinuation(t *testing.T) {
	h := newHarness(t)
	h.serve(script{updates: []string{updateMessage("done\nORCHICON WORKER SUMMARY: success")}})
	h.startAndWait()

	// The follow-up child answers a question and says nothing about a verdict.
	h.serve(script{updates: []string{updateMessage("I created hello.txt.")}})
	if _, err := h.b.ContinueSession(context.Background(), scheduler.ContinueSessionOpts{
		ExecutionID: h.manifest.ExecutionID, TenantID: "tnt_test", SystemPrompt: h.manifest.SystemPrompt,
		ModelRef: h.manifest.ModelRef, ProjectDir: h.project, WorktreePath: h.worktree,
		ProjectID: h.manifest.ProjectID, TaskID: h.manifest.TaskID, WorkerID: h.manifest.WorkerID,
		SessionID: harnessSessionID, Message: "what did you do?",
	}); err != nil {
		t.Fatal(err)
	}
	h.awaitProc(t, 2)
	waitFor(t, "the follow-up prompt", func() bool { return len(h.procAt(1).promptsSeen()) >= 1 })
	waitFor(t, "the follow-up session to end", func() bool { return !h.b.isLive(h.manifest.ExecutionID) })
	if n := len(h.procAt(1).promptsSeen()); n != 1 {
		t.Fatalf("follow-up prompts = %d, want 1 (no summary continuation)", n)
	}
}

// The worker addendum reaches session/new's systemPrompt.append.
func TestWorkerSystemPromptAddendum(t *testing.T) {
	h := newHarness(t)
	h.serve(script{updates: []string{updateMessage("ORCHICON WORKER SUMMARY: success")}})
	h.startAndWait()
	var wire struct {
		Meta struct {
			Antigravity struct {
				SystemPrompt struct {
					Append string `json:"append"`
				} `json:"systemPrompt"`
			} `json:"antigravity"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(h.proc().sessionNewParams()[0], &wire); err != nil {
		t.Fatal(err)
	}
	got := wire.Meta.Antigravity.SystemPrompt.Append
	for _, want := range []string{"Orchicon worker", "do NOT auto-wake", "NEVER end your turn", "manage_task",
		"AC REPORT:", "ORCHICON WORKER SUMMARY", "todowrite", "todoread"} {
		if !strings.Contains(got, want) {
			t.Errorf("systemPrompt.append missing %q:\n%s", want, got)
		}
	}
}

// The worker gets the todos-only sidecar.
func TestWorkerGetsTodosMCPServer(t *testing.T) {
	h := newHarness(t)
	h.serve(script{updates: []string{updateMessage("ORCHICON WORKER SUMMARY: success")}})
	h.startAndWait()
	var wire struct {
		MCPServers []acp.MCPServer `json:"mcpServers"`
	}
	if err := json.Unmarshal(h.proc().sessionNewParams()[0], &wire); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range wire.MCPServers {
		if s.Name != "orchicon-todos" {
			continue
		}
		found = true
		env := map[string]string{}
		var entries []acp.EnvEntry
		_ = json.Unmarshal(s.Env, &entries)
		for _, e := range entries {
			env[e.Name] = e.Value
		}
		if env["ORCHICON_MCP_TODOS_ONLY"] != "1" || env["ORCHICON_MCP_WORKTREE_DIR"] != h.worktree ||
			env["ORCHICON_MCP_PROJECT_DIR"] != h.project {
			t.Errorf("todos sidecar env = %v", env)
		}
	}
	if !found {
		t.Fatalf("no orchicon-todos server in %+v", wire.MCPServers)
	}
}

func TestMCPTodoToolSpellingsCanonicalise(t *testing.T) {
	for in, want := range map[string]string{
		"mcp_orchicon-todos_todowrite":    "todowrite",
		"mcp_orchicon-worktree_todowrite": "todowrite",
		"mcp_orchicon_todowrite":          "todowrite",
		"mcp__orchicon__todowrite":        "todowrite",
		"mcp__orchicon-todos__todoread":   "todoread",
		"mcp_orchicon-todos_todoread":     "todoread",
		"mcp_other_todowrite":             "mcp_other_todowrite",
	} {
		if got := canonicalToolName(in); got != want {
			t.Errorf("canonicalToolName(%q) = %q, want %q", in, got, want)
		}
	}
	h := &PolicyHandler{}
	if v := h.Decide(acp.ToolCallInfo{Name: "mcp_orchicon-todos_todowrite", RawInput: json.RawMessage(`{"todos":[]}`)}); !v.Allow {
		t.Errorf("policy refused the worker's todowrite: %+v", v)
	}
}
