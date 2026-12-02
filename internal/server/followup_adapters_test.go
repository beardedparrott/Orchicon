package server

import (
	"testing"

	"github.com/beardedparrott/orchicon/internal/antigravity"
	"github.com/beardedparrott/orchicon/internal/claude"
	"github.com/beardedparrott/orchicon/internal/opencode"
	"github.com/beardedparrott/orchicon/internal/orchicon"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// TestEveryAdapterKindSupportsFollowUps: ContinueSession is resolved through a type assertion on the bridge
// (server.go), so an adapter that loses the method turns every follow-up into "does not support follow-up
// sessions". All four adapter kinds must keep it; the per-adapter tests prove the transcript persistence.
func TestEveryAdapterKindSupportsFollowUps(t *testing.T) {
	var (
		_ scheduler.SessionContinuer = (*opencode.Adapter)(nil)
		_ scheduler.SessionContinuer = (*orchicon.NativeBridge)(nil)
		_ scheduler.SessionContinuer = (*claude.Bridge)(nil)
		_ scheduler.SessionContinuer = (*antigravity.Bridge)(nil)
	)
}
