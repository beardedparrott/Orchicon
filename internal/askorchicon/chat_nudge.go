package askorchicon

import (
	"context"
	"strings"
)

// sendStallNudge is the first response to a stall trip: a hidden liveness message into the turn's live
// session, so a model that merely went quiet can carry on instead of the turn being killed.
//
// It is NOT persisted as a chat message (unlike an operator interjection) and nothing is streamed to the
// client; the operator sees the model resume, or — once the budget is spent — the usual retryable stall
// error. It returns true when a nudge was delivered and the collector should keep waiting.
//
// It declines (false → the caller aborts as before) when the nudge budget is spent, the adapter has no
// prompt queue, the turn has no session, or the send fails.
func (s *Service) sendStallNudge(ctx context.Context, c turnCollectOpts, sid string, monitor *chatStallMonitor, reason string) bool {
	if monitor == nil || ctx.Err() != nil || strings.TrimSpace(sid) == "" {
		return false
	}
	if !monitor.nudgeBudgetLeft() {
		return false
	}
	if !queuesPrompts(c.client) {
		s.log.Info("ask orchicon stall not nudged: this adapter has no prompt queue",
			"conversation", c.convID, "model", c.modelRef, "reason", reason)
		return false
	}
	msg := monitor.nextNudge(reason)
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), askTimeout())
	defer cancel()
	if err := c.client.SendTurnMessage(sendCtx, c.convID, sid, c.reuseSystem, c.modelRef, msg); err != nil {
		s.log.Warn("ask orchicon stall nudge could not be delivered — failing the turn",
			"conversation", c.convID, "session", sid, "model", c.modelRef, "reason", reason, "error", err)
		return false
	}
	// The collector must expect work from the session: without this a stale idle that was already in flight
	// would be taken as the turn's completion (see injectionIdleGrace). A queued-turn adapter (claude CLI)
	// runs the nudge as its own turn and owes one further idle, so it is counted the same way.
	s.turns.noteInjection(c.convID, c.token, queuedPromptsRunAsTurns(c.client))
	monitor.nudged()
	s.log.Warn("ask orchicon turn stalled — sent a hidden nudge",
		"conversation", c.convID, "session", sid, "model", c.modelRef, "reason", reason, "nudge", monitor.nudgeCount())
	return true
}
