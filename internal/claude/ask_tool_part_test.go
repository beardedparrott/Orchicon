package claude

// AC1/AC2 regression tests for the Claude Ask adapter:
//
//   AC1 — a tool call ISSUED by the model must be visible to the collector as a START
//   (`tool_part`, Text = tool name) as well as a RESOLUTION (`tool_result` correlated by id),
//   so the stall monitor's open-tool clock is accurate while a Bash/subagent call runs.
//   AC2 — prepareAskTurn's mid-turn respawn (project/MCP change) must NOT close the bus the
//   collector already holds: it retires only the child (retireChild), and the new child keeps
//   delivering to the SAME bus the collector's Subscribe handed out.

import (
	"context"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/askmode"
)

// TestToolStartEmittedWhileToolInFlight pins AC1's adapter half: the `tool_part` event is emitted
// when the assistant message ISSUES the tool call — BEFORE any tool_result exists — and carries the
// tool name; the `tool_result` arrives only when the call resolves, correlated by id.
func TestToolStartEmittedWhileToolInFlight(t *testing.T) {
	proc := newFakeProc()
	h := newHarness(t, func() *fakeProc { return proc })
	h.b.SetAskRoot(t.TempDir())
	ctx := context.Background()

	// CreateConversationSession binds a session id; Subscribe creates the bus the collector holds.
	sid, err := h.b.CreateConversationSession(ctx, "conv-tool-part", "ask-orchicon:conv-tool-part")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	busIf, err := h.b.Subscribe(ctx, "conv-tool-part")
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	bus := busIf.(*askBus)
	defer bus.Close()

	// The send spawns the child and starts its read loop.
	if err := h.b.SendTurnMessage(ctx, "conv-tool-part", sid, "SYS", "claude/test", "run a tool"); err != nil {
		t.Fatalf("send: %v", err)
	}

	// The assistant message ISSUES the Bash tool call; the tool_result arrives only later.
	proc.push(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu-bash","name":"Bash","input":{"command":"sleep 5"}}]}}`)

	// The tool_start event must arrive while the call is still in flight (no result yet), carrying
	// BOTH the tool name and the call id: the id is what lets the collector PAIR this start with the
	// tool_result that resolves it (askorchicon's resolveToolResult), so a start without one would
	// leave a resolved call looking open until the no-progress window tripped.
	var startName, startID string
	deadline := time.After(3 * time.Second)
	for startName == "" {
		select {
		case evt := <-bus.Events():
			if evt.Kind == "tool_part" {
				startName, startID = evt.Text, evt.ToolCallID
			}
		case <-deadline:
			t.Fatal("no tool_part event arrived while the tool call was in flight")
		}
	}
	if startName != "Bash" {
		t.Errorf("tool_part.Text = %q, want the tool name \"Bash\"", startName)
	}
	if startID != "tu-bash" {
		t.Errorf("tool_part.ToolCallID = %q, want the tool_use id \"tu-bash\" so the resolution pairs with it", startID)
	}

	// Now the resolution: a user message carrying the tool_result correlated by id.
	proc.push(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-bash","content":"done"}]}}`)
	var resultName string
	deadline = time.After(3 * time.Second)
	for resultName == "" {
		select {
		case evt := <-bus.Events():
			if evt.Kind == "tool_result" && evt.ToolCallID == "tu-bash" {
				resultName = evt.ToolName
			}
		case <-deadline:
			t.Fatal("no tool_result correlated with the in-flight call")
		}
	}
	if resultName != "Bash" {
		t.Errorf("tool_result.ToolName = %q, want Bash", resultName)
	}
}

// TestPrepareAskTurnRespawnKeepsTheBus pins AC2: the collector Subscribe'd BEFORE the send was
// dispatched and holds the bus by value; when prepareAskTurn respawns the child (the conversation's
// project changed) it must retire ONLY the child so the held bus keeps delivering the new child's
// events. Closing the bus here used to strand the collector (nil bus, spurious turnReattach).
func TestPrepareAskTurnRespawnKeepsTheBus(t *testing.T) {
	spawns := 0
	var live *fakeProc
	h := newHarness(t, func() *fakeProc {
		spawns++
		live = newFakeProc()
		return live
	})
	h.b.SetAskRoot(t.TempDir())
	ctx := context.Background()

	sid, err := h.b.CreateConversationSession(ctx, "conv-respawn", "ask-orchicon:conv-respawn")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	// Subscribe FIRST — exactly what runOneTurnAttempt does before dispatching the send.
	busIf, err := h.b.Subscribe(ctx, "conv-respawn")
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer busIf.Close()
	held := busIf.(*askBus)

	s := h.b.ensureAskSession("conv-respawn")
	if err := s.ensureRunning(ctx); err != nil {
		t.Fatalf("first ensureRunning: %v", err)
	}
	if spawns != 1 {
		t.Fatalf("spawn count after first turn = %d, want 1", spawns)
	}

	// The collector's bus is the session's bus.
	s.mu.Lock()
	firstBus := s.bus
	s.mu.Unlock()
	if firstBus != held {
		t.Fatal("the bus the collector holds is not the session's bus")
	}

	// A project change on the next turn forces the respawn path: the stamped scope's project
	// differs from the session's, so prepareAskTurn retires the child.
	turnCtx := askmode.WithConversationScope(ctx, askmode.ConversationScope{
		ConversationID: "conv-respawn",
		ProjectID:      "proj-1",
	})
	s.mu.Lock()
	s.projectID = "proj-0" // differs from the stamped scope -> retireChild
	s.mu.Unlock()

	if err := h.b.SendTurnMessage(turnCtx, "conv-respawn", sid, "SYS", "claude/test", "follow up"); err != nil {
		t.Fatalf("send after respawn: %v", err)
	}
	if spawns != 2 {
		t.Fatalf("spawn count = %d, want 2 (the respawn must have happened)", spawns)
	}

	s.mu.Lock()
	gotBus := s.bus
	gotProc := s.proc
	s.mu.Unlock()
	if gotBus == nil {
		t.Fatal("the respawn left the session with a nil bus — the collector's subscription is stranded")
	}
	if gotBus != firstBus {
		t.Error("the respawn REPLACED the session bus instead of keeping it — the collector holds the old one")
	}
	if gotProc == nil {
		t.Fatal("the respawn did not spawn a replacement child")
	}
	select {
	case <-held.Done():
		t.Fatal("the bus the collector holds was CLOSED by the respawn")
	default:
	}

	// THE NEW CHILD'S EVENTS ARRIVE ON THE HELD BUS — no nil write, no spurious terminal event.
	live.push(`{"type":"assistant","message":{"content":[{"type":"text","text":"respawned answer"}]}}`)
	select {
	case evt := <-held.Events():
		if evt.Kind != "part" || evt.Type != "text" || evt.Text != "respawned answer" {
			t.Errorf("respawned child event = %+v, want the text part carrying the answer", evt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the respawned child's events never reached the collector's bus")
	}
}

// TestPrepareAskTurnDefersARespawnUnderALiveTurn pins the other half of AC2: a project/MCP change is
// NEVER applied by retiring the child that is answering a live turn. prepareAskTurn runs on every
// send — including the INTERJECTION and the STALL NUDGE, which are written mid-turn — so retiring
// there silently killed the operator's running turn (and, before retireChild, closed its bus).
// A change is therefore DEFERRED: the session keeps its project, the same child serves the turn, and
// the NEXT turn (openTurns back to 0) re-detects the change and respawns then.
func TestPrepareAskTurnDefersARespawnUnderALiveTurn(t *testing.T) {
	spawns := 0
	var live *fakeProc
	h := newHarness(t, func() *fakeProc {
		spawns++
		live = newFakeProc()
		return live
	})
	h.b.SetAskRoot(t.TempDir())
	ctx := context.Background()

	stamped := askmode.WithConversationScope(ctx, askmode.ConversationScope{
		ConversationID: "conv-defer",
		ProjectID:      "proj-1",
	})

	if _, err := h.b.CreateConversationSession(ctx, "conv-defer", "ask-orchicon:conv-defer"); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := h.b.SendTurnMessage(ctx, "conv-defer", "", "SYS", "claude/test", "first turn"); err != nil {
		t.Fatalf("first send: %v", err)
	}
	waitFor(t, func() bool { return live != nil && live.turnCount() == 1 }, "the first turn reaching the child")
	first := live
	s := h.b.ensureAskSession("conv-defer")
	s.mu.Lock()
	s.projectID = "proj-0" // differs from the stamped scope -> would retire the child without the guard
	s.mu.Unlock()

	// THE INTERJECTION-SHAPED SEND, MID-TURN: no `result` has come back yet.
	if err := h.b.SendTurnMessage(stamped, "conv-defer", "", "SYS", "claude/test", "interjection"); err != nil {
		t.Fatalf("send under a live turn: %v", err)
	}
	if spawns != 1 {
		t.Fatalf("spawn count = %d, want 1 — a respawn under a live turn killed the operator's running turn", spawns)
	}
	if first.isClosed() {
		t.Fatal("the child serving the live turn was RETIRED under it")
	}
	waitFor(t, func() bool { return first.turnCount() == 2 }, "the deferred-turn send reaching the SAME child")
	s.mu.Lock()
	open, keptProject, gotProc := s.openTurns, s.projectID, s.proc
	s.mu.Unlock()
	// TWO turns are outstanding: the first turn, plus the deferred send claude QUEUED behind it.
	if open != 2 {
		t.Errorf("openTurns = %d, want 2 (the first turn plus the queued one, neither answered)", open)
	}
	if gotProc != first {
		t.Error("the session's child was replaced under the live turn")
	}
	if keptProject != "proj-0" {
		t.Errorf("projectID = %q, want it DEFERRED to the next turn (a recorded change would never re-detect)", keptProject)
	}

	// THE TURNS FINISH: claude queued the deferred send as its OWN turn, so it owes one `result` per
	// turn WRITTEN to this child (the first turn + the queued one), and the guard clears with the last.
	first.push(`{"type":"result","subtype":"success","result":"done","is_error":false}`)
	first.push(`{"type":"result","subtype":"success","result":"done","is_error":false}`)
	waitFor(t, func() bool { return !s.turnOpen() }, "the open-turn guard to clear when the child has answered every turn")

	// THE NEXT TURN APPLIES THE DEFERRED CHANGE.
	if err := h.b.SendTurnMessage(stamped, "conv-defer", "", "SYS", "claude/test", "next turn"); err != nil {
		t.Fatalf("send after the turn: %v", err)
	}
	waitFor(t, func() bool { return spawns == 2 }, "the deferred respawn to happen on the next turn")
	s.mu.Lock()
	applied := s.projectID
	s.mu.Unlock()
	if applied != "proj-1" {
		t.Errorf("projectID = %q, want the deferred project applied on the next turn", applied)
	}
}
