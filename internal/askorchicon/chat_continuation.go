package askorchicon

import (
	"context"
	"os"
	"strconv"
)

// endedOnToolContinuationPrompt is the single re-prompt sent when an adapter closes a turn straight
// after a tool call. It is deliberately adapter-neutral: it names no tool and no transport.
const endedOnToolContinuationPrompt = "[platform] Your previous turn ended immediately after a tool call, with no answer for the operator. " +
	"Nothing resumes you after you end a turn. Continue from the tool result above: either make the next tool call, " +
	"or give the operator your answer now. If you are waiting on the operator, ask with the ask_user tool."

const defaultEndedOnToolContinuations = 1

// askEndedOnToolContinuations bounds the re-prompts per turn; ORCHICON_ASK_ENDED_ON_TOOL_CONTINUATIONS=0
// disables the guard.
func askEndedOnToolContinuations() int {
	if v := os.Getenv("ORCHICON_ASK_ENDED_ON_TOOL_CONTINUATIONS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return defaultEndedOnToolContinuations
}

// shouldContinueAfterTool reports whether a collected turn ended prematurely: the model's last act was
// a tool call, nothing was waiting on the operator (an ask_user card legitimately ends a turn), the
// turn's context is still live, and the bounded budget is not spent.
func (s *Service) shouldContinueAfterTool(ctx context.Context, c turnCollectOpts, res turnAttemptResult, spent int) bool {
	if !res.endedOnTool || spent >= askEndedOnToolContinuations() || ctx.Err() != nil {
		return false
	}
	if isAskToolName(res.lastTool) {
		return false
	}
	if c.consent != nil {
		if _, waiting := c.consent.waitingOnOperator(); waiting {
			return false
		}
	}
	return true
}
