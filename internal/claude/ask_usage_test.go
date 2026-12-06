package claude

import (
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
)

type usageSink struct {
	mu   sync.Mutex
	rows []scheduler.UsageRecord
}

func (u *usageSink) record(_ context.Context, r scheduler.UsageRecord) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rows = append(u.rows, r)
	return nil
}

func newUsageSession(sink *usageSink) *askSession {
	return &askSession{
		b:         &Bridge{log: slog.Default(), usageRecorder: sink.record},
		convID:    "conv-1",
		tenantID:  "ten-1",
		projectID: "proj-1",
		model:     "claude-sonnet-4-5",
		bus:       newAskBus(),
		pending:   map[string]struct{}{},
		tools:     map[string]askToolCall{},
	}
}

const (
	msgOne = `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"working"}],` +
		`"usage":{"input_tokens":10,"cache_read_input_tokens":1000,"cache_creation_input_tokens":50,"output_tokens":5}}}`
	msgTwo = `{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"done"}],` +
		`"usage":{"input_tokens":12,"cache_read_input_tokens":2000,"cache_creation_input_tokens":0,"output_tokens":4}}}`
	resultOK = `{"type":"result","subtype":"success","result":"done","is_error":false,"num_turns":2,"total_cost_usd":0.0421,` +
		`"usage":{"input_tokens":22,"cache_read_input_tokens":3000,"cache_creation_input_tokens":50,"output_tokens":9}}`
)

// THE BUG: a claude Ask turn produced no usage row, so the composer showed no tokens, cost or context.
func TestAskResultRecordsTheTurnsUsageUnderTheConversation(t *testing.T) {
	sink := &usageSink{}
	s := newUsageSession(sink)
	for _, l := range []string{msgOne, msgTwo, resultOK} {
		s.handleLine(context.Background(), []byte(l))
	}
	if len(sink.rows) != 1 {
		t.Fatalf("recorded %d rows, want 1", len(sink.rows))
	}
	r := sink.rows[0]
	if r.SessionID != "conv-1" || r.AdapterKind != "claude" || r.Provider != "anthropic" || r.Model != "claude-sonnet-4-5" ||
		r.TenantID != "ten-1" || r.ProjectID != "proj-1" {
		t.Errorf("identity wrong: %+v", r)
	}
	// The row carries the turn AGGREGATE (what was spent) ...
	if r.PromptTokens != 22 || r.CacheReadTokens != 3000 || r.CacheWriteTokens != 50 || r.CompletionTokens != 9 || r.CostUSD != 0.0421 {
		t.Errorf("spend wrong: %+v", r)
	}
	// ... while the context gauge is the LAST request's occupancy (12 + 2000 + 0), not the cumulative 3072.
	if r.ContextTokens != 2012 {
		t.Errorf("ContextTokens = %d, want 2012 (the last request, not the cumulative turn)", r.ContextTokens)
	}
}

// The turn still ends: usage is recorded BEFORE idle, and idle is still emitted.
func TestAskResultStillEmitsIdleAfterRecordingUsage(t *testing.T) {
	sink := &usageSink{}
	s := newUsageSession(sink)
	s.handleLine(context.Background(), []byte(resultOK))
	var kinds []string
	for len(s.bus.events) > 0 {
		kinds = append(kinds, (<-s.bus.events).Kind)
	}
	if len(kinds) == 0 || kinds[len(kinds)-1] != "idle" {
		t.Fatalf("events = %v, want a trailing idle", kinds)
	}
	if len(sink.rows) != 1 {
		t.Errorf("rows = %d", len(sink.rows))
	}
}

// A failed turn spent tokens too, and the failure still surfaces as an error event.
func TestAskErrorResultStillRecordsUsage(t *testing.T) {
	sink := &usageSink{}
	s := newUsageSession(sink)
	s.handleLine(context.Background(), []byte(msgOne))
	s.handleLine(context.Background(), []byte(`{"type":"result","subtype":"error_max_turns","is_error":true,"result":"too many turns","total_cost_usd":0.01,`+
		`"usage":{"input_tokens":3,"output_tokens":1}}`))
	if len(sink.rows) != 1 || sink.rows[0].ContextTokens != 1060 {
		t.Fatalf("rows = %+v", sink.rows)
	}
}

// Occupancy is per turn: a second turn that reports no assistant usage must not inherit the first's.
func TestAskContextOccupancyDoesNotLeakAcrossTurns(t *testing.T) {
	sink := &usageSink{}
	s := newUsageSession(sink)
	s.handleLine(context.Background(), []byte(msgTwo))
	s.handleLine(context.Background(), []byte(resultOK))
	s.handleLine(context.Background(), []byte(resultOK))
	if len(sink.rows) != 2 || sink.rows[0].ContextTokens != 2012 || sink.rows[1].ContextTokens != 0 {
		t.Fatalf("rows = %+v", sink.rows)
	}
}

// Nothing reported, nothing recorded: no zero row, and no panic without a recorder.
func TestAskNoUsageRecordsNothing(t *testing.T) {
	sink := &usageSink{}
	s := newUsageSession(sink)
	s.handleLine(context.Background(), []byte(`{"type":"result","subtype":"success","result":"ok","is_error":false}`))
	if len(sink.rows) != 0 {
		t.Errorf("rows = %+v", sink.rows)
	}
	s2 := newUsageSession(sink)
	s2.b.usageRecorder = nil
	s2.handleLine(context.Background(), []byte(resultOK)) // must not panic
}

func TestAskUsageRecordStripsModelPrefix(t *testing.T) {
	r, ok := askUsageRecord("t", "p", "c", "claude/anthropic/claude-opus-4", Usage{InputTokens: 1}, 0, 0, speed.Marks{})
	if !ok || r.Model != "claude-opus-4" {
		t.Errorf("record = %+v ok=%v", r, ok)
	}
	if _, ok := askUsageRecord("t", "p", "c", "m", Usage{}, 0, 0, speed.Marks{}); ok {
		t.Error("an all-zero turn must not produce a row")
	}
}
