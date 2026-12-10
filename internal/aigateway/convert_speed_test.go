package aigateway

import (
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/db"
)

// convert_speed_test.go — AC7: the speed columns survive the trip from a stored row to the wire proto
// and to the NATS usage event, in BOTH directions of the presence question.
//
// The bug this exists to catch is not a wrong number; it is a correct row becoming a LIE on the way out.
// `usageRowToProto` could just as easily have read `r.TTFTMs` into a non-optional field, or dereferenced
// the pointer to satisfy a compiler, and every unmeasured row would then be broadcast as "first token in
// 0ms" — the exact opposite of unknown. The proto fields are `optional`, so Go gives them as *int64, and
// the assertion below is about POINTER IDENTITY OF PRESENCE: nil stays nil.

// TestUsageRowToProtoSpeedMeasured covers a row where every window was observed.
func TestUsageRowToProtoSpeedMeasured(t *testing.T) {
	row := usageRowForSpeedTest(db.UsageRecordRow{
		ID:               "usage-speed-measured",
		TenantID:         "tnt_speed",
		AdapterKind:      "orchicon",
		Provider:         "anthropic",
		Model:            "claude-test",
		PromptTokens:     1000,
		CompletionTokens: 500,
		DurationMs:       int64p(2400),
		TTFTMs:           int64p(400),
		DecodeMs:         int64p(2000),
	})

	got := usageRowToProto(row)
	assertProtoIntPtr(t, "DurationMs", got.DurationMs, 2400)
	assertProtoIntPtr(t, "TtftMs", got.TtftMs, 400)
	assertProtoIntPtr(t, "DecodeMs", got.DecodeMs, 2000)

	// The getters must also see the value — that is what a client using the generated accessors reads.
	if got.GetDurationMs() != 2400 || got.GetTtftMs() != 400 || got.GetDecodeMs() != 2000 {
		t.Errorf("getters = (%d, %d, %d), want (2400, 400, 2000)", got.GetDurationMs(), got.GetTtftMs(), got.GetDecodeMs())
	}
}

// TestUsageRowToProtoSpeedUnsetStaysUnset is the half that matters: a row with NULL speed columns must
// produce UNSET proto fields, not zeros. `GetTtftMs()` returning 0 for an unset field is generated
// proto3 behaviour and is fine for display; what must not happen is the field being PRESENT.
func TestUsageRowToProtoSpeedUnsetStaysUnset(t *testing.T) {
	row := usageRowForSpeedTest(db.UsageRecordRow{
		ID:               "usage-speed-unset",
		TenantID:         "tnt_speed",
		AdapterKind:      "antigravity",
		Provider:         "google",
		Model:            "gemini-test",
		PromptTokens:     10,
		CompletionTokens: 20,
		// DurationMs/TTFTMs/DecodeMs deliberately absent: an adapter that declared it cannot observe
		// these windows (internal/adapter/timing.go) leaves them nil.
	})

	got := usageRowToProto(row)
	if got.DurationMs != nil {
		t.Errorf("DurationMs = %d, want nil (unset): an unmeasured row must not look instant", *got.DurationMs)
	}
	if got.TtftMs != nil {
		t.Errorf("TtftMs = %d, want nil (unset)", *got.TtftMs)
	}
	if got.DecodeMs != nil {
		t.Errorf("DecodeMs = %d, want nil (unset)", *got.DecodeMs)
	}
}

// TestUsageRowToProtoSpeedPartiallyMeasured covers the realistic mixed case — antigravity measures a
// completion time but not a decode window — so a client can render two of three and a dash for the third.
func TestUsageRowToProtoSpeedPartiallyMeasured(t *testing.T) {
	row := usageRowForSpeedTest(db.UsageRecordRow{
		ID:          "usage-speed-partial",
		TenantID:    "tnt_speed",
		AdapterKind: "antigravity",
		DurationMs:  int64p(9000),
		TTFTMs:      int64p(1200),
	})

	got := usageRowToProto(row)
	assertProtoIntPtr(t, "DurationMs", got.DurationMs, 9000)
	assertProtoIntPtr(t, "TtftMs", got.TtftMs, 1200)
	if got.DecodeMs != nil {
		t.Errorf("DecodeMs = %d, want nil — agy declares decode unmeasurable", *got.DecodeMs)
	}
}

// TestUsageEventPayloadSpeedRoundTrip covers the NATS side: publish a measured row, read it back, and
// then do the same for a NULL row — the keys must be ABSENT from the JSON for the NULL one, which is
// what lets the consumer keep the field unset.
func TestUsageEventPayloadSpeedRoundTrip(t *testing.T) {
	measured := usageRowForSpeedTest(db.UsageRecordRow{
		ID:         "usage-event-measured",
		TenantID:   "tnt_speed",
		DurationMs: int64p(2400),
		TTFTMs:     int64p(400),
		DecodeMs:   int64p(2000),
	})
	evt, err := parseUsageEvent(usageEventPayload(measured))
	if err != nil {
		t.Fatalf("parseUsageEvent: %v", err)
	}
	assertProtoIntPtr(t, "DurationMs", evt.DurationMs, 2400)
	assertProtoIntPtr(t, "TtftMs", evt.TtftMs, 400)
	assertProtoIntPtr(t, "DecodeMs", evt.DecodeMs, 2000)

	unset := usageRowForSpeedTest(db.UsageRecordRow{
		ID:       "usage-event-unset",
		TenantID: "tnt_speed",
		DecodeMs: int64p(500), // measured, while the other two are not
	})
	payload := usageEventPayload(unset)
	evt2, err := parseUsageEvent(payload)
	if err != nil {
		t.Fatalf("parseUsageEvent(unset): %v", err)
	}
	if evt2.DurationMs != nil || evt2.TtftMs != nil {
		t.Errorf("round trip set DurationMs/TtftMs = (%v, %v), want both nil", evt2.DurationMs, evt2.TtftMs)
	}
	assertProtoIntPtr(t, "DecodeMs", evt2.DecodeMs, 500)

	// The wire shape itself: `omitempty` on a pointer means the KEY is gone, not present as null/0.
	if containsSpeedKey(t, string(payload), "ttft_ms") {
		t.Errorf("usage event JSON carries a ttft_ms key for an unmeasured row: %s", payload)
	}
	if !containsSpeedKey(t, string(payload), "decode_ms") {
		t.Errorf("usage event JSON dropped the measured decode_ms key: %s", payload)
	}
}

// --- helpers ---

func usageRowForSpeedTest(row db.UsageRecordRow) *db.UsageRecordRow {
	if row.OccurredAt.IsZero() {
		row.OccurredAt = time.Now().UTC()
	}
	return &row
}

func int64p(v int64) *int64 { return &v }

func assertProtoIntPtr(t *testing.T, name string, got *int64, want int64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %d", name, want)
	}
	if *got != want {
		t.Errorf("%s = %d, want %d", name, *got, want)
	}
}

// containsSpeedKey is a literal check for a quoted JSON key on the marshalled event — enough to prove
// the key is or is not on the wire without a JSON parser for two assertions.
func containsSpeedKey(_ *testing.T, payload, key string) bool {
	return strings.Contains(payload, "\""+key+"\":")
}
