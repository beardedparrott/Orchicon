package opencode

import (
	"testing"
	"time"
)

// TestToolHangDefaultMatchesMonitor pins that sessionRun's toolHangWindow() and progressMonitor's
// toolHangDefaultWindow() return the same 600s default (previously session_run.go still returned
// 180s after progress.go was raised to 600s).
func TestToolHangDefaultMatchesMonitor(t *testing.T) {
	t.Setenv("ORCHICON_STALL_TOOL_HANG_WINDOW", "")
	t.Setenv("ORCHICON_TOOL_HANG_WINDOW", "")

	want := 600 * time.Second
	if got := toolHangDefaultWindow(); got != want {
		t.Errorf("toolHangDefaultWindow() = %v, want %v", got, want)
	}
	if got := toolHangWindow(); got != want {
		t.Errorf("toolHangWindow() = %v, want %v", got, want)
	}
}
