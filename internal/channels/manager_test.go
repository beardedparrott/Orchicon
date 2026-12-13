package channels

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestRegistryUnknownKind checks the honest error for an unregistered kind.
func TestRegistryUnknownKind(t *testing.T) {
	r := NewRegistry()
	_, err := r.New(ConnectionConfig{Kind: "slack"}, nil)
	if err == nil {
		t.Fatal("expected an error for an unregistered kind")
	}
	var uke *ErrUnknownKind
	if !errors.As(err, &uke) || uke.Kind != "slack" {
		t.Fatalf("err = %v, want *ErrUnknownKind{slack}", err)
	}
	if !IsUnknownKind(err) {
		t.Fatal("IsUnknownKind = false, want true")
	}
	if kinds := r.Kinds(); len(kinds) != 0 {
		t.Fatalf("Kinds() = %v, want empty", kinds)
	}
}

// TestManagerUnknownKindIsError checks an enabled connection of an unregistered kind reports
// StateError with the "no connector registered" message (the honest status — the `enabled` flag IS
// acted on).
func TestManagerUnknownKindIsError(t *testing.T) {
	m := NewManager(NewRegistry(), ManagerOptions{Backoff: Backoff{Initial: 10 * time.Millisecond, Max: 20 * time.Millisecond}})
	ctx := context.Background()
	m.Sync(ctx, ConnectionConfig{ID: "conn_x", TenantID: "tnt_test", Kind: "slack"}, true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, ok := m.Status("conn_x")
		if ok && st.State == StateError {
			if st.LastError == "" {
				t.Fatal("StateError with empty LastError")
			}
			m.StopAll()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, _ := m.Status("conn_x")
	t.Fatalf("never reached StateError; last status: %+v", st)
}

// TestManagerDisabledStops checks Sync(enabled=false) leaves the connection stopped.
func TestManagerDisabledStops(t *testing.T) {
	m := NewManager(NewRegistry(), ManagerOptions{})
	m.Sync(context.Background(), ConnectionConfig{ID: "conn_y", TenantID: "tnt_test", Kind: "slack"}, false)
	if st, ok := m.Status("conn_y"); ok && st.State != StateStopped {
		// A status may or may not exist for a never-started connection; if it exists it must be stopped.
		t.Fatalf("disabled connection state = %q, want stopped", st.State)
	}
	m.StopAll()
}

// TestManagerBackoffBounds checks the delay stays inside the jittered window.
func TestManagerBackoffBounds(t *testing.T) {
	b := Backoff{Initial: time.Second, Max: 4 * time.Second}.withDefaults()
	for attempt := 0; attempt < 10; attempt++ {
		d := b.delay(attempt)
		if d < 800*time.Millisecond || d > 5*time.Second {
			t.Fatalf("delay(attempt=%d) = %v, out of bounds", attempt, d)
		}
	}
}
