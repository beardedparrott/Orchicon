package claude

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// TestFollowUpPersistsQuestionAndReplyAfterTheOriginalRun is the regression for "worker is responding"
// forever: a resumed session numbered its transcript parts from 1 again, and execution_session_parts is
// ON CONFLICT DO NOTHING on (tenant, execution, seq), so the question and the reply were dropped against
// the original run's rows. The follow-up must land strictly AFTER the original run's last seq.
func TestFollowUpPersistsQuestionAndReplyAfterTheOriginalRun(t *testing.T) {
	rh := newResumeHarness(t)
	var mu sync.Mutex
	var got []db.SessionPart
	rh.b.SetSessionStore(func(_ context.Context, _, _ string, parts []db.SessionPart) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, parts...)
		return nil
	})

	const startSeq = 41 // the original run already wrote seq 1..40
	if _, err := rh.b.ContinueSession(context.Background(), scheduler.ContinueSessionOpts{
		ExecutionID: "exec-fu", TenantID: "t1", SessionID: "sess-prior", Message: "open the PR",
		ModelRef: "claude/anthropic/claude-sonnet-5", ProjectDir: t.TempDir(), StartSeq: startSeq,
	}); err != nil {
		t.Fatalf("ContinueSession: %v", err)
	}
	waitFor(t, func() bool { return rh.spawned() == 1 }, "resumed session spawn")
	fp := rh.fake(0)
	fp.push(initLine)
	fp.push(`{"type":"assistant","message":{"content":[{"type":"text","text":"on it"}]}}`)
	fp.push(resultOne)
	waitFor(t, func() bool { return !rh.b.IsExecutionActive("exec-fu") }, "follow-up session finished")

	mu.Lock()
	defer mu.Unlock()
	seen := map[int64]bool{}
	var q, reply bool
	for _, p := range got {
		if p.Seq < startSeq {
			t.Errorf("part %q landed at seq %d, below StartSeq %d — it would collide with the original run's rows and be dropped", p.Kind, p.Seq, startSeq)
		}
		if seen[p.Seq] {
			t.Errorf("seq %d written twice — the second write is dropped by ON CONFLICT DO NOTHING", p.Seq)
		}
		seen[p.Seq] = true
		if p.Kind == db.SessionPartUserMessage && strings.Contains(string(p.Payload), "open the PR") && p.Seq == startSeq {
			q = true
		}
		if p.Kind == db.SessionPartText && strings.Contains(string(p.Payload), "on it") {
			reply = true
		}
	}
	if !q {
		t.Errorf("the user's question was not recorded at seq %d: %+v", startSeq, got)
	}
	if !reply {
		t.Errorf("the worker's reply was not recorded: %+v", got)
	}
}
