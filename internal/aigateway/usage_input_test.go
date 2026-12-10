package aigateway

import (
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/speed"
)

// usage_input_test.go — AC4: ONE mapper, and it carries the speed columns.
//
// Two hand-written copies of this mapping used to exist (internal/server/usage_input.go and an inline
// copy in the nativeBridge.SetUsageRecorder closure in server.go) and they had already drifted. Both now
// call this function, so these assertions are about the contract BOTH adapters inherit: every attribution
// field crosses over, and the speed columns are derived from the record's instants rather than set by
// hand at a call site.

// TestUsageInputFromRecordCarriesEveryField is the field-by-field guard: if a field is added to
// scheduler.UsageRecord and forgotten here, this test names it.
func TestUsageInputFromRecordCarriesEveryField(t *testing.T) {
	rec := scheduler.UsageRecord{
		TenantID:         "tnt_1",
		ProjectID:        "prj_1",
		TaskID:           "task_1",
		ExecutionID:      "exec_1",
		WorkerID:         "wkr_1",
		Provider:         "anthropic",
		Model:            "claude-test",
		PromptTokens:     1000,
		CacheReadTokens:  200,
		CacheWriteTokens: 50,
		CompletionTokens: 500,
		ReasoningTokens:  25,
		CostUSD:          0.0123,
		AdapterKind:      "claude",
		SessionID:        "ses_ask_1",
		CorrelationID:    "corr_1",
		TraceID:          "trace_1",
		WorkflowRunID:    "run_1",
		Billing:          "usage_api",
		ContextTokens:    4096,
	}

	got := UsageInputFromRecord(rec)

	checks := []struct {
		name string
		got  any
		want any
	}{
		{"TenantID", got.TenantID, rec.TenantID},
		{"ProjectID", got.ProjectID, rec.ProjectID},
		{"TaskID", got.TaskID, rec.TaskID},
		{"ExecutionID", got.ExecutionID, rec.ExecutionID},
		{"WorkerID", got.WorkerID, rec.WorkerID},
		{"Provider", got.Provider, rec.Provider},
		{"Model", got.Model, rec.Model},
		{"PromptTokens", got.PromptTokens, rec.PromptTokens},
		{"CacheReadTokens", got.CacheReadTokens, rec.CacheReadTokens},
		{"CacheWriteTokens", got.CacheWriteTokens, rec.CacheWriteTokens},
		{"CompletionTokens", got.CompletionTokens, rec.CompletionTokens},
		{"ReasoningTokens", got.ReasoningTokens, rec.ReasoningTokens},
		{"CostUSD", got.CostUSD, rec.CostUSD},
		{"AdapterKind", got.AdapterKind, rec.AdapterKind},
		{"SessionID", got.SessionID, rec.SessionID},
		{"CorrelationID", got.CorrelationID, rec.CorrelationID},
		{"TraceID", got.TraceID, rec.TraceID},
		{"WorkflowRunID", got.WorkflowRunID, rec.WorkflowRunID},
		{"Billing", got.Billing, rec.Billing},
		{"ContextTokens", got.ContextTokens, rec.ContextTokens},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

// TestUsageInputFromRecordDerivesSpeed is the reason the mapper is shared: it reduces the record's
// speed.Marks through speed.Measure, so every adapter's rows get timings computed the same way.
func TestUsageInputFromRecordDerivesSpeed(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rec := scheduler.UsageRecord{
		TenantID: "tnt_1",
		Timing: speed.Marks{
			Start:      base,
			FirstToken: base.Add(400 * time.Millisecond),
			LastToken:  base.Add(2400 * time.Millisecond),
		},
	}

	got := UsageInputFromRecord(rec)
	assertIntPtrVal(t, "DurationMs", got.DurationMs, 2400)
	assertIntPtrVal(t, "TTFTMs", got.TTFTMs, 400)
	assertIntPtrVal(t, "DecodeMs", got.DecodeMs, 2000)
}

// TestUsageInputFromRecordUnmeasuredSpeedStaysNil is the NULL half: an adapter that observed nothing
// (the zero Marks) must produce nil pointers, which become SQL NULL — never zeros.
func TestUsageInputFromRecordUnmeasuredSpeedStaysNil(t *testing.T) {
	got := UsageInputFromRecord(scheduler.UsageRecord{TenantID: "tnt_1"})
	if got.DurationMs != nil || got.TTFTMs != nil || got.DecodeMs != nil {
		t.Errorf("speed = (%v, %v, %v), want all nil — an unobserved row must not look instant",
			got.DurationMs, got.TTFTMs, got.DecodeMs)
	}
}

// TestUsageInputFromRecordDefaultsBlankAdapterKind preserves the parity rule the two old copies
// disagreed about: a record with no adapter kind is attributed to opencode, the historic worker shape.
func TestUsageInputFromRecordDefaultsBlankAdapterKind(t *testing.T) {
	got := UsageInputFromRecord(scheduler.UsageRecord{TenantID: "tnt_1"})
	if got.AdapterKind != "opencode" {
		t.Errorf("AdapterKind = %q, want %q for a blank kind", got.AdapterKind, "opencode")
	}
}

func assertIntPtrVal(t *testing.T, name string, got *int64, want int64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %d", name, want)
	}
	if *got != want {
		t.Errorf("%s = %d, want %d", name, *got, want)
	}
}
