package overview

import (
	tea "github.com/charmbracelet/bubbletea"
)

// armOpsTick starts the 5s fallback refresh while the Ops Deck source is focused. The generation
// counter is the cancellation: a tick whose gen no longer matches is dropped, and Close() bumps it so a
// screen that is gone never refreshes.
func (m *Model) armOpsTick() tea.Cmd {
	if m.ops.tickArmed {
		return nil
	}
	if m.ops.tickFn == nil {
		return nil
	}
	m.ops.tickArmed = true
	return m.ops.tickFn(m.ops.tickGen)
}

// opsHeld reports whether a snapshot has been fetched (so rows can be re-laid-out on a resize).
func (m *Model) opsHeld() bool {
	m.ops.mu.Lock()
	defer m.ops.mu.Unlock()
	return m.ops.snap != nil
}

// drainOpsPending hands over a Cmd produced by a callback that could not return one (OnActivate,
// OnEditDone). Exactly once — the fields are cleared as they are taken.
func (m *Model) drainOpsPending() tea.Cmd {
	cmds := make([]tea.Cmd, 0, 2)
	if c := m.opsPendingJump; c != nil {
		cmds = append(cmds, c)
		m.opsPendingJump = nil
	}
	if c := m.opsPendingCmd; c != nil {
		cmds = append(cmds, c)
		m.opsPendingCmd = nil
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}
