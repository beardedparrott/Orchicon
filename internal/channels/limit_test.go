package channels

import (
	"testing"
	"time"
)

// TestFailureWindow pins the rate-limit contract: 5 failures inside the 15-minute window block the
// key; once the window elapses from the first failure the key is live again; a reset clears it.
func TestFailureWindow(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	f := &FailureWindow{Max: 5, Window: 15 * time.Minute, Now: func() time.Time { return now }}

	if f.Blocked("c\x00u") {
		t.Fatal("fresh key must not be blocked")
	}
	for i := 1; i <= 5; i++ {
		if n := f.Fail("c\x00u"); n != i {
			t.Fatalf("Fail #%d returned %d", i, n)
		}
	}
	if !f.Blocked("c\x00u") {
		t.Fatal("5 failures must block the key")
	}
	// A different key is unaffected.
	if f.Blocked("c\x00other") {
		t.Fatal("keys are independent")
	}
	// 14m59s after the FIRST failure the window is still open.
	now = now.Add(14*time.Minute + 59*time.Second)
	if !f.Blocked("c\x00u") {
		t.Fatal("window must still be open 14m59s after the first failure")
	}
	// Past the window the key is live again.
	now = now.Add(2 * time.Second)
	if f.Blocked("c\x00u") {
		t.Fatal("window must have elapsed")
	}
	// Reset clears the count without waiting.
	now = now.Add(-1 * time.Second)
	_ = f.Fail("c\x00u")
	f.Reset("c\x00u")
	if f.Blocked("c\x00u") {
		t.Fatal("Reset must clear the window")
	}
}

// TestOncePer pins the 24h-once gatekeeper reply: allowed once, silent until the period elapses.
func TestOncePer(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	o := &OncePer{Period: 24 * time.Hour, Now: func() time.Time { return now }}

	if !o.Allow("k") {
		t.Fatal("first Allow must pass")
	}
	if o.Allow("k") {
		t.Fatal("second Allow within the period must be silent")
	}
	now = now.Add(23 * time.Hour)
	if o.Allow("k") {
		t.Fatal("still inside the period")
	}
	now = now.Add(2 * time.Hour)
	if !o.Allow("k") {
		t.Fatal("Allow must pass again after the period elapses")
	}
	// A zero period never allows.
	o0 := &OncePer{}
	if o0.Allow("k") {
		t.Fatal("zero period must never allow")
	}
}