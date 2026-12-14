package askorchicon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/askmode"
	"github.com/beardedparrott/orchicon/internal/opencode"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// --- Fakes for the Task 1 session transport turn loop ---------------------

// fakeBusSub implements opencode.BusSub backed by a caller-fed channel so a
// test can replay serve bus events (text, tool_use, session.idle, ...).
type fakeBusSub struct {
	events chan opencode.BusEvent
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	closed bool
}

func newFakeBusSub() *fakeBusSub {
	return &fakeBusSub{events: make(chan opencode.BusEvent, 64), done: make(chan struct{})}
}

func (f *fakeBusSub) Events() <-chan opencode.BusEvent { return f.events }
func (f *fakeBusSub) Done() <-chan struct{}            { return f.done }
func (f *fakeBusSub) Close() {
	f.once.Do(func() {
		f.mu.Lock()
		f.closed = true
		f.mu.Unlock()
		close(f.done)
		close(f.events)
	})
}

// feed pushes an event onto the subscription (test helper).
func (f *fakeBusSub) feed(evt opencode.BusEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	f.events <- evt
}

// sentMessage captures one SendMessage call.
type sentMessage struct {
	sessionID string
	system    string
	modelRef  string
	text      string
}

// fakeSessionClient is a sessionTurnClient that records every call and lets
// tests drive the SSE event stream and inject failures.
type fakeSessionClient struct {
	mu           sync.Mutex
	nextID       int
	created      []string
	createTitles []string
	createErr    error
	sendCalls    []sentMessage
	// sendModes captures askmode.ModeFromContext at every SendTurnMessage call (task 6/11 AC2):
	// the mode stamped on the turn's context must be the conversation's mode.
	sendModes []string
	sendParts [][]scheduler.ChatAttachment // one entry per SendTurnMessageWithAttachments call
	sendErrs     []error                      // consumed in order; nil when exhausted
	sendCall     int
	// sendGate, when non-nil, makes SendMessage block until the channel is closed.
	sendGate chan struct{}
	// sentCh, when non-nil, is closed once a gated SendMessage returns nil —
	// a deterministic "the send was accepted" signal for guard tests.
	sentCh       chan struct{}
	sentOnce     sync.Once
	aborted      []string
	replies      []string
	sub          *fakeBusSub
	sbus         scheduler.SessionBus
	subscribeErr error
	// serveDownFails is the number of Subscribe calls to fail before the serve "recovers" (a serve that
	// dropped and is restarting).
	serveDownFails int
}

func (f *fakeSessionClient) Subscribe(ctx context.Context, conversationID string) (scheduler.SessionBus, error) {
	// serveDownFails lets a test make the serve "go down": fail the next N Subscribe calls (a serve
	// that never accepts a connection), then recover.
	f.mu.Lock()
	if f.serveDownFails > 0 {
		f.serveDownFails--
		f.mu.Unlock()
		return nil, errors.New("serve not reachable")
	}
	if f.subscribeErr != nil {
		f.mu.Unlock()
		return nil, f.subscribeErr
	}
	// Reuse the live subscription (existing turn tests feed the stream the turn is draining).
	//
	// THE SWAP IS UNDER THE SAME LOCK closeLiveSub reads it under: a test that drops the subscription
	// while the turn is being collected (TestCollectConversationReplyReattachIsBounded) races an
	// unguarded re-subscribe here, which -race flags as a data race on the fake itself. The lock is
	// STILL HELD from the serveDownFails check above (one Lock, one Unlock on every path).
	defer f.mu.Unlock()
	if f.sub == nil || isClosed(f.sub.done) {
		f.sub = newFakeBusSub()
		f.sbus = opencode.NewSessionBusFromSub(f.sub)
	}
	return f.sbus, nil
}

// failNextSubscribes makes the next n Subscribe calls fail (serve down), then
// recovers. Mutex-guarded so a test can drop the serve mid-turn.
func (f *fakeSessionClient) failNextSubscribes(n int) {
	f.mu.Lock()
	f.serveDownFails = n
	f.mu.Unlock()
}

// isClosed reports whether a channel has been closed (non-blocking).
func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (f *fakeSessionClient) CreateConversationSession(ctx context.Context, conversationID, title string) (string, error) {
	if f.createErr != nil {
		return "", f.createErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := fmt.Sprintf("ses_%d", f.nextID)
	f.created = append(f.created, id)
	f.createTitles = append(f.createTitles, title)
	return id, nil
}

func (f *fakeSessionClient) SendTurnMessage(ctx context.Context, conversationID, sessionID, system, modelRef, text string) error {
	f.mu.Lock()
	f.sendCalls = append(f.sendCalls, sentMessage{sessionID, system, modelRef, text})
	f.sendModes = append(f.sendModes, askmode.ModeFromContext(ctx))
	if f.sendCall < len(f.sendErrs) {
		err := f.sendErrs[f.sendCall]
		f.sendCall++
		f.mu.Unlock()
		return err
	}
	f.mu.Unlock()
	// Block on the gate AFTER recording the call so a test can observe the
	// in-flight send and replay events while sent == false.
	if f.sendGate != nil {
		select {
		case <-f.sendGate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.sentOnce.Do(func() {
		if f.sentCh != nil {
			close(f.sentCh)
		}
	})
	return nil
}

// SendTurnMessageWithAttachments is the attachment-aware capability; the test fake implements it so
// attachment turns test the capability-gated path (recorded just like a plain send.
func (f *fakeSessionClient) SendTurnMessageWithAttachments(ctx context.Context, conversationID, sessionID, system, modelRef, text string, attachments []scheduler.ChatAttachment) error {
	f.mu.Lock()
	f.sendParts = append(f.sendParts, append([]scheduler.ChatAttachment(nil), attachments...))
	f.mu.Unlock()
	return f.SendTurnMessage(ctx, conversationID, sessionID, system, modelRef, text)
}

func (f *fakeSessionClient) AbortConversationSession(ctx context.Context, sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborted = append(f.aborted, sessionID)
	return nil
}

func (f *fakeSessionClient) ReplyPermission(ctx context.Context, sessionID, permissionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies = append(f.replies, permissionID)
	return nil
}

func (f *fakeSessionClient) ReplyPermissionDecision(ctx context.Context, sessionID, permissionID, decision string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies = append(f.replies, decision)
	return nil
}

// busText builds a completed text-part bus event for a session.
func busText(sessionID, text string) opencode.BusEvent {
	return opencode.BusEvent{
		Type: "message.part.updated",
		Properties: map[string]any{
			"sessionID": sessionID,
			"part": map[string]any{
				"type": "text", "text": text,
				"time": map[string]any{"start": 1.0, "end": 2.0},
			},
		},
	}
}

// busReasoning builds a completed reasoning-part bus event for a session (the same shape the serve
// emits for thinking blocks and LegacyEventFromBus maps to {type: "reasoning", part: {...}}).
func busReasoning(sessionID, text string) opencode.BusEvent {
	return opencode.BusEvent{
		Type: "message.part.updated",
		Properties: map[string]any{
			"sessionID": sessionID,
			"part": map[string]any{
				"type": "reasoning", "text": text,
				"time": map[string]any{"start": 1.0, "end": 2.0},
			},
		},
	}
}

func busTool(sessionID string) opencode.BusEvent {
	return opencode.BusEvent{
		Type: "message.part.updated",
		Properties: map[string]any{
			"sessionID": sessionID,
			"part": map[string]any{
				"type":  "tool",
				"tool":  "list_projects",
				"state": map[string]any{"status": "completed", "output": "[]"},
			},
		},
	}
}

func busIdle(sessionID string) opencode.BusEvent {
	return opencode.BusEvent{Type: "session.idle", Properties: map[string]any{"sessionID": sessionID}}
}

// busDelta builds a modern mid-generation token-delta bus event (the serve's
// text-delta stream: message.part.delta with field "text").
func busDelta(sessionID, delta string) opencode.BusEvent {
	return opencode.BusEvent{Type: "message.part.delta", Properties: map[string]any{
		"sessionID": sessionID, "messageID": "m1", "partID": "p1", "field": "text", "delta": delta,
	}}
}

func busSessionError(sessionID, message string) opencode.BusEvent {
	return opencode.BusEvent{Type: "session.error", Properties: map[string]any{
		"sessionID": sessionID,
		"error":     map[string]any{"name": "APIError", "message": message},
	}}
}

func busPermissionAsked(sessionID, permID string) opencode.BusEvent {
	return opencode.BusEvent{Type: "permission.asked", Properties: map[string]any{
		"sessionID": sessionID, "id": permID,
	}}
}

// collectEvents is a streamCallback that accumulates text and relays tool
// calls, mirroring what ChatStream's callback does.
type collectEvents struct {
	mu   sync.Mutex
	text []string
	tool int
	err  error
}

func (c *collectEvents) cb(evt opencodeEvent) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch evt.Type {
	case "text":
		if t, _ := evt.Part["text"].(string); t != "" {
			c.text = append(c.text, t)
		}
	case "tool_use":
		c.tool++
	}
	return c.err
}

// texts returns a snapshot of the accumulated text parts (the cb runs on the
// turn goroutine while the test asserts on its own goroutine).
func (c *collectEvents) texts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.text...)
}

func (c *collectEvents) toolCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tool
}

// runTurn runs runOpenCodeTurn against a fake client. It returns after the
// turn loop reaches a terminal state, then the caller inspects the fake.
func runTurn(t *testing.T, client *fakeSessionClient, sessionID string, feed func(*fakeBusSub)) (string, string, error) {
	t.Helper()
	s := &Service{log: slog.Default()}
	t.Setenv("ORCHICON_ASK_TIMEOUT", "2s")

	col := &collectEvents{}
	done := make(chan struct{})
	var resMsgID, resSid string
	var resErr error
	go func() {
		defer close(done)
		sub, serr := client.Subscribe(context.Background(), "conv_1")
		if serr != nil {
			resErr = serr
			return
		}
		defer sub.Close()
		if feed != nil {
			// Feed events only after the send has been accepted so the sent guard is deterministic — feeding
			// before the send flips sent makes the idle-vs-send ordering a timing race (flaky under -race /.
			go func() {
				waitForSend(t, client, 1)
				feed(client.sub)
			}()
		}
		resMsgID, resSid, _, resErr = s.runOpenCodeTurn(context.Background(), client, "tnt_dev",
			"conv_1", sessionID, "opencode/deepseek-v4-flash-free",
			"SEED_SYSTEM", "REUSE_SYSTEM", "hello", col.cb)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("runOpenCodeTurn did not return within 10s")
	}
	return resMsgID, resSid, resErr
}

// --- First message: create + seed + persist ----------------------------------

// TestRunOpenCodeTurnFirstMessageCreatesAndSeedsSession verifies the first message in a
// conversation (no persisted session id) creates a fresh session.
func TestRunOpenCodeTurnFirstMessageCreatesAndSeedsSession(t *testing.T) {
	client := &fakeSessionClient{}
	feed := func(sub *fakeBusSub) {
		sub.feed(busText("ses_1", "Hello there"))
		sub.feed(busIdle("ses_1"))
	}
	msgID, sid, err := runTurn(t, client, "", feed)
	if err != nil {
		t.Fatalf("turn error: %v", err)
	}
	if msgID == "" {
		t.Error("expected a message id")
	}
	if sid != "ses_1" {
		t.Errorf("returned session id = %q, want ses_1", sid)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.created) != 1 || client.created[0] != "ses_1" {
		t.Errorf("created = %v, want [ses_1]", client.created)
	}
	if len(client.createTitles) != 1 || client.createTitles[0] != "ask-orchicon:conv_1" {
		t.Errorf("create titles = %v, want [ask-orchicon:conv_1]", client.createTitles)
	}
	if len(client.sendCalls) != 1 {
		t.Fatalf("send calls = %d, want 1", len(client.sendCalls))
	}
	if got := client.sendCalls[0]; got.sessionID != "ses_1" || got.system != "SEED_SYSTEM" {
		t.Errorf("send = %+v, want session ses_1 with SEED_SYSTEM", got)
	}
}

// TestRunOpenCodeTurnFollowUpReusesSameSession verifies a follow-up message (persisted session id)
// reuses the SAME session — no CreateSession, the reuse (no-history) system prompt.
func TestRunOpenCodeTurnFollowUpReusesSameSession(t *testing.T) {
	client := &fakeSessionClient{}
	feed := func(sub *fakeBusSub) {
		sub.feed(busText("ses_live", "Picking up"))
		sub.feed(busIdle("ses_live"))
	}
	msgID, sid, err := runTurn(t, client, "ses_live", feed)
	if err != nil {
		t.Fatalf("turn error: %v", err)
	}
	if msgID == "" {
		t.Error("expected a message id")
	}
	if sid != "ses_live" {
		t.Errorf("returned session id = %q, want ses_live", sid)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.created) != 0 {
		t.Errorf("created = %v, want none (reuse)", client.created)
	}
	if len(client.sendCalls) != 1 {
		t.Fatalf("send calls = %d, want 1", len(client.sendCalls))
	}
	if got := client.sendCalls[0]; got.sessionID != "ses_live" || got.system != "REUSE_SYSTEM" {
		t.Errorf("send = %+v, want session ses_live with REUSE_SYSTEM", got)
	}
}

// TestChatTurnSendsAttachments proves an attachment attached to a message reaches the send path via
// the attachment-aware capability (SendTurnMessageWithAttachments.
func TestChatTurnSendsAttachments(t *testing.T) {
	client := &fakeSessionClient{}
	imgData := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "what is this?",
		attachments: []*apiv1.AttachmentInput{
			{Name: "a.png", MimeType: "image/png", Data: imgData},
		},
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busText("ses_live", "it's a png"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, _, _, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "it's a png" {
		t.Errorf("reply = %q, want %q", reply, "it's a png")
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.sendParts) != 1 {
		t.Fatalf("SendTurnMessageWithAttachments calls = %d, want 1 (attachment must go through the attachment-aware capability sender)", len(client.sendParts))
	}
	got := client.sendParts[0]
	if len(got) != 1 {
		t.Fatalf("parts = %d, want 1", len(got))
	}
	if got[0].Name != "a.png" || got[0].MimeType != "image/png" {
		t.Errorf("part = %+v, want name a.png mime image/png", got[0])
	}
	if !bytes.Equal(got[0].Data, imgData) {
		t.Errorf("part data = %v, want %v", got[0].Data, imgData)
	}
}

// --- Stale idle before send --------------------------------------------------

// TestRunOpenCodeTurnIgnoresIdleBeforeSend verifies the sent guard: a session.idle replayed on the
// bus while OUR message is still being sent (sent == false) must NOT complete the turn.
func TestRunOpenCodeTurnIgnoresIdleBeforeSend(t *testing.T) {
	client := &fakeSessionClient{sendGate: make(chan struct{})}
	s := &Service{log: slog.Default()}
	t.Setenv("ORCHICON_ASK_TIMEOUT", "2s")

	col := &collectEvents{}
	done := make(chan struct{})
	var resMsgID, resSid string
	var resErr error
	go func() {
		defer close(done)
		sub, serr := client.Subscribe(context.Background(), "conv_1")
		if serr != nil {
			resErr = serr
			return
		}
		defer sub.Close()
		resMsgID, resSid, _, resErr = s.runOpenCodeTurn(context.Background(), client, "tnt_dev",
			"conv_1", "", "opencode/deepseek-v4-flash-free",
			"SEED_SYSTEM", "REUSE_SYSTEM", "hello", col.cb)
	}()

	// Give the turn loop time to subscribe and block on the send gate.
	deadline := time.After(5 * time.Second)
	for {
		client.mu.Lock()
		n := len(client.sendCalls)
		client.mu.Unlock()
		if n > 0 {
			break
		}
		select {
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatal("send did not start before deadline")
		}
	}

	fsub := client.sub
	// Stale idle + text from a PRIOR turn replayed before our send is accepted.
	fsub.feed(busText("ses_1", "stale text"))
	fsub.feed(busIdle("ses_1"))
	fsub.feed(busText("ses_1", "stale marker"))
	for len(col.texts()) < 2 {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatal("the stale idle was never consumed before deadline")
		}
	}
	// Release the send; then the real turn produces text + the real idle.
	close(client.sendGate)
	fsub.feed(busText("ses_1", "fresh reply"))
	fsub.feed(busIdle("ses_1"))
	time.Sleep(100 * time.Millisecond)
	fsub.feed(busIdle("ses_1"))

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("runOpenCodeTurn did not return within 10s")
	}
	if resErr != nil {
		t.Fatalf("turn error: %v", resErr)
	}
	if resMsgID == "" {
		t.Error("expected a message id")
	}
	if resSid != "ses_1" {
		t.Errorf("returned session id = %q, want ses_1", resSid)
	}
	// The stale idle must not have ended the turn early with only stale text.
	got := col.texts()
	if len(got) != 3 || got[0] != "stale text" || got[1] != "stale marker" || got[2] != "fresh reply" {
		t.Errorf("collected text = %v, want [stale text stale marker fresh reply] — the fresh reply missing "+
			"means the STALE idle ended the turn", got)
	}
}

// --- Timeout abort -----------------------------------------------------------

// TestRunOpenCodeTurnTimeoutAborts verifies that when the model never finishes (no idle within
// ORCHICON_ASK_TIMEOUT) the turn aborts the session (keeping it for the next message) and returns.
func TestRunOpenCodeTurnTimeoutAborts(t *testing.T) {
	client := &fakeSessionClient{}
	s := &Service{log: slog.Default()}
	t.Setenv("ORCHICON_ASK_TIMEOUT", "100ms")

	done := make(chan struct{})
	var resErr error
	go func() {
		defer close(done)
		sub, _ := client.Subscribe(context.Background(), "conv_1")
		defer sub.Close()
		_, _, _, resErr = s.runOpenCodeTurn(context.Background(), client, "tnt_dev",
			"conv_1", "ses_live", "opencode/deepseek-v4-flash-free",
			"SEED_SYSTEM", "REUSE_SYSTEM", "hello", func(evt opencodeEvent) error { return nil })
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("runOpenCodeTurn did not return within 10s")
	}
	if resErr == nil || !strings.Contains(resErr.Error(), "timed out") {
		t.Errorf("error = %v, want timeout", resErr)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.aborted) != 1 || client.aborted[0] != "ses_live" {
		t.Errorf("aborted = %v, want [ses_live]", client.aborted)
	}
}

// --- Session error -----------------------------------------------------------

// TestRunOpenCodeTurnSessionErrorEndsTurn verifies a session.error bus event
// ends the turn with an error (session kept — no abort) rather than hanging.
func TestRunOpenCodeTurnSessionErrorEndsTurn(t *testing.T) {
	client := &fakeSessionClient{}
	feed := func(sub *fakeBusSub) {
		sub.feed(busSessionError("ses_live", "provider 500"))
	}
	_, _, err := runTurn(t, client, "ses_live", feed)
	if err == nil || !strings.Contains(err.Error(), "provider 500") {
		t.Fatalf("error = %v, want provider 500 message", err)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.aborted) != 0 {
		t.Errorf("aborted = %v, want none (session kept)", client.aborted)
	}
}

// --- Lost session recreation -------------------------------------------------

// TestRunOpenCodeTurnRecreatesLostSession verifies a follow-up send that 404s (serve data dir wiped
// / session gone) recreates a fresh session, re-seeds the DB history (seed system).
func TestRunOpenCodeTurnRecreatesLostSession(t *testing.T) {
	client := &fakeSessionClient{
		sendErrs: []error{scheduler.ErrSessionNotFound},
	}
	// Wait until the retry send has been accepted before feeding text + idle, otherwise the idle can
	// arrive while sent == false and be ignored (and the retry needs the sendErr consumed first).
	feed := func(sub *fakeBusSub) {
		deadline := time.After(5 * time.Second)
		for {
			client.mu.Lock()
			n := len(client.sendCalls)
			client.mu.Unlock()
			if n >= 2 {
				break
			}
			select {
			case <-time.After(5 * time.Millisecond):
			case <-deadline:
				return
			}
		}
		sub.feed(busText("ses_1", "recreated"))
		sub.feed(busIdle("ses_1"))
	}
	_, sid, err := runTurn(t, client, "ses_lost", feed)
	if err != nil {
		t.Fatalf("turn error: %v", err)
	}
	if sid != "ses_1" {
		t.Errorf("returned session id = %q, want recreated ses_1", sid)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.created) != 1 || client.created[0] != "ses_1" {
		t.Errorf("created = %v, want [ses_1]", client.created)
	}
	if len(client.sendCalls) != 2 {
		t.Fatalf("send calls = %d, want 2 (lost then recreated)", len(client.sendCalls))
	}
	if got := client.sendCalls[0]; got.sessionID != "ses_lost" {
		t.Errorf("first send session = %q, want ses_lost", got.sessionID)
	}
	// The retry uses the fresh session with the SEED system (DB history
	// re-injected — the recreated session has no memory of prior turns).
	if got := client.sendCalls[1]; got.sessionID != "ses_1" || got.system != "SEED_SYSTEM" {
		t.Errorf("retry send = %+v, want session ses_1 with SEED_SYSTEM", got)
	}
}

// TestRunOpenCodeTurnCreateFailureReturnsError verifies a CreateSession failure on a first message
// is terminal (error returned, no fallback mid-request — the next message retries).
func TestRunOpenCodeTurnCreateFailureReturnsError(t *testing.T) {
	client := &fakeSessionClient{createErr: errors.New("serve down")}
	_, _, err := runTurn(t, client, "", nil)
	if err == nil || !strings.Contains(err.Error(), "create conversation session") {
		t.Fatalf("error = %v, want create conversation session error", err)
	}
}

// --- Relay of permission.asked and tool_use ---------------------------------

// TestRunOpenCodeTurnRelaysPermissionAndTool verifies that a permission.asked goes through the
// CONSENT path (never a blind auto-approve) and that tool_use events are still relayed.
func TestRunOpenCodeTurnRelaysPermissionAndTool(t *testing.T) {
	client := &fakeSessionClient{}
	feed := func(sub *fakeBusSub) {
		sub.feed(busPermissionAsked("ses_live", "perm_1"))
		sub.feed(busTool("ses_live"))
		sub.feed(busText("ses_live", "done"))
		sub.feed(busIdle("ses_live"))
	}
	col := &collectEvents{}
	s := &Service{log: slog.Default(), grants: newGrantStore(), pending: newPendingAskRegistry()}
	t.Setenv("ORCHICON_ASK_TIMEOUT", "2s")
	done := make(chan struct{})
	var resErr error
	go func() {
		defer close(done)
		sub, _ := client.Subscribe(context.Background(), "conv_1")
		defer sub.Close()
		go func() {
			waitForSend(t, client, 1)
			feed(client.sub)
		}()
		_, _, _, resErr = s.runOpenCodeTurn(context.Background(), client, "tnt_dev",
			"conv_1", "ses_live", "opencode/deepseek-v4-flash-free",
			"SEED_SYSTEM", "REUSE_SYSTEM", "hello", col.cb)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("runOpenCodeTurn did not return within 10s")
	}
	if resErr != nil {
		t.Fatalf("turn error: %v", resErr)
	}
	// The consent path replaced the blind auto-approve: while the ask is open the serve is NOT
	// answered, and at turn end the unanswered ask is expired with `reject` — reported.
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.replies) != 1 || client.replies[0] != "reject" {
		t.Errorf("decisions sent to the serve = %v, want [reject] (the unanswered ask expires at turn end)", client.replies)
	}
	if col.toolCount() != 1 {
		t.Errorf("tool relays = %d, want 1", col.toolCount())
	}
	gotTexts := col.texts()
	if len(gotTexts) != 1 || gotTexts[0] != "done" {
		t.Errorf("text = %v, want [done]", gotTexts)
	}
}

// --- Subscribe failure -------------------------------------------------------

// TestRunOpenCodeTurnSubscribeFailureReturnsError verifies a Subscribe failure is terminal (error
// returned).
func TestRunOpenCodeTurnSubscribeFailureReturnsError(t *testing.T) {
	client := &fakeSessionClient{subscribeErr: errors.New("stream down")}
	s := &Service{log: slog.Default()}
	t.Setenv("ORCHICON_ASK_TIMEOUT", "2s")
	done := make(chan struct{})
	var resErr error
	go func() {
		defer close(done)
		_, _, _, resErr = s.runOpenCodeTurn(context.Background(), client, "tnt_dev",
			"conv_1", "ses_live", "opencode/deepseek-v4-flash-free",
			"SEED_SYSTEM", "REUSE_SYSTEM", "hello", func(evt opencodeEvent) error { return nil })
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("runOpenCodeTurn did not return within 10s")
	}
	if resErr == nil || !strings.Contains(resErr.Error(), "subscribe") {
		t.Fatalf("error = %v, want subscribe error", resErr)
	}
}

// --- Task 2: detached reply collector --------------------------------------

// collectTurn runs collectConversationReply against a fake client and returns
// when the collector finalizes (success or error).
func collectTurn(t *testing.T, client scheduler.ChatTurnClient, opts turnCollectOpts) (string, []string, string, error) {
	t.Helper()
	s := &Service{log: slog.Default(), turns: newTurnRegistry()}
	t.Setenv("ORCHICON_ASK_REATTACH_BACKOFF", "1ms")
	done := make(chan struct{})
	var reply string
	var reasoning []string
	var sid string
	var err error
	go func() {
		defer close(done)
		reply, reasoning, sid, err = s.collectConversationReply(context.Background(), opts)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("collectConversationReply did not return within 10s")
	}
	return reply, reasoning, sid, err
}

// waitForSend polls the fake until SendMessage has been called n times.
func waitForSend(t *testing.T, client *fakeSessionClient, n int) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		client.mu.Lock()
		c := len(client.sendCalls)
		client.mu.Unlock()
		if c >= n {
			return
		}
		select {
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			t.Fatalf("expected %d send calls, saw %d", n, c)
		}
	}
}

// TestCollectConversationReplyCollectsReply verifies the collector subscribes,
// sends on the reused session, drains text, and returns the reply on idle.
func TestCollectConversationReplyCollectsReply(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busText("ses_live", "Hi there"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, _, sid, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "Hi there" {
		t.Errorf("reply = %q, want %q", reply, "Hi there")
	}
	if sid != "ses_live" {
		t.Errorf("final session = %q, want ses_live", sid)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.sendCalls) != 1 {
		t.Fatalf("send calls = %d, want 1", len(client.sendCalls))
	}
	if got := client.sendCalls[0]; got.sessionID != "ses_live" || got.system != "REUSE_SYSTEM" {
		t.Errorf("send = %+v, want session ses_live with REUSE_SYSTEM", got)
	}
}

// TestCollectConversationReplyDeltaStreamPreventsStall verifies the mid-generation delta feed (D1
// chat mirror) on the REAL chat path (collectConversationReply → runOneTurnAttempt.
func TestCollectConversationReplyDeltaStreamPreventsStall(t *testing.T) {
	// Window 2s (min stall-ticker interval is 1s; 2s gives deterministic ticks at 2s/4s).
	t.Setenv("ORCHICON_ASK_STALL_NO_PROGRESS_WINDOW", "2s")
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_delta", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		// A slow generation: only deltas stream for well past the window,
		// then the completed part + idle finish the turn.
		for i := 0; i < 4; i++ {
			client.sub.feed(busDelta("ses_delta", "tok"))
			time.Sleep(1000 * time.Millisecond)
		}
		client.sub.feed(busText("ses_delta", "The answer"))
		client.sub.feed(busIdle("ses_delta"))
	}()
	reply, _, sid, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "The answer" {
		t.Errorf("reply = %q, want %q", reply, "The answer")
	}
	if sid != "ses_delta" {
		t.Errorf("final session = %q, want ses_delta", sid)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.aborted) != 0 {
		t.Errorf("aborted sessions = %v, want none (deltas must prevent the stall abort)", client.aborted)
	}
}

// TestCollectConversationReplyCollectsReasoning verifies reasoning parts on the bus are unwrapped
// via LegacyEventFromBus.
func TestCollectConversationReplyCollectsReasoning(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busReasoning("ses_live", "think step 1"))
		client.sub.feed(busText("ses_live", "Answer"))
		client.sub.feed(busReasoning("ses_live", "think step 2"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, reasoning, sid, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "Answer" {
		t.Errorf("reply = %q, want %q (reasoning must not fold into content)", reply, "Answer")
	}
	want := []string{"think step 1", "think step 2"}
	if len(reasoning) != len(want) {
		t.Fatalf("reasoning = %v, want %v", reasoning, want)
	}
	for i := range want {
		if reasoning[i] != want[i] {
			t.Errorf("reasoning[%d] = %q, want %q (boundaries preserved)", i, reasoning[i], want[i])
		}
	}
	if sid != "ses_live" {
		t.Errorf("final session = %q, want ses_live", sid)
	}
}

// TestCollectConversationReplyNoReasoningYieldsEmpty verifies a turn with no reasoning parts (a
// model that emits none) yields an empty slice — additive, no events, no noise.
func TestCollectConversationReplyNoReasoningYieldsEmpty(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busText("ses_live", "plain answer"))
		client.sub.feed(busIdle("ses_live"))
	}()
	_, reasoning, _, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if len(reasoning) != 0 {
		t.Errorf("reasoning = %v, want empty", reasoning)
	}
}

// TestCollectConversationReplyFirstMessageCreatesSession verifies a first message (no persisted
// session id) creates the session and uses the seed system prompt.
func TestCollectConversationReplyFirstMessageCreatesSession(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "", seedSystem: "SEED_SYSTEM", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busText("ses_1", "created"))
		client.sub.feed(busIdle("ses_1"))
	}()
	_, _, sid, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if sid != "ses_1" {
		t.Errorf("final session = %q, want ses_1", sid)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.created) != 1 || client.created[0] != "ses_1" {
		t.Errorf("created = %v, want [ses_1]", client.created)
	}
	if got := client.sendCalls[0]; got.system != "SEED_SYSTEM" {
		t.Errorf("first send system = %q, want SEED_SYSTEM", got.system)
	}
}

// TestCollectConversationReplyTimeoutPersistsError verifies a turn that never
// completes within the reply window returns a timeout error.
func TestCollectConversationReplyTimeout(t *testing.T) {
	t.Setenv("ORCHICON_ASK_REPLY_WINDOW", "100ms")
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	_, _, _, err := collectTurn(t, client, opts)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v, want timeout", err)
	}
}

// TestCollectConversationReplySessionError verifies a session.error bus event
// ends the collector with the model/API error (session kept — no abort).
func TestCollectConversationReplySessionError(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busSessionError("ses_live", "provider 500"))
	}()
	_, _, _, err := collectTurn(t, client, opts)
	if err == nil || !strings.Contains(err.Error(), "provider 500") {
		t.Fatalf("error = %v, want provider 500 message", err)
	}
}

// TestCollectConversationReplyReattachesOnBusLoss verifies serve loss mid-reply (bus closes)
// re-attaches to the SAME session: the collector re-subscribes and re-dispatches.
func TestCollectConversationReplyReattachesOnBusLoss(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.Close() // simulate the serve dying (bus closes)
		waitForSend(t, client, 2)
		client.sub.feed(busText("ses_live", "recovered"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, _, sid, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "recovered" {
		t.Errorf("reply = %q, want recovered", reply)
	}
	if sid != "ses_live" {
		t.Errorf("final session = %q, want ses_live (re-attached, not recreated)", sid)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.created) != 0 {
		t.Errorf("created = %v, want none (re-attach keeps the session)", client.created)
	}
	if len(client.sendCalls) != 2 {
		t.Fatalf("send calls = %d, want 2 (original + re-dispatch)", len(client.sendCalls))
	}
	// The re-dispatch stays on the SAME session with the reuse system.
	if got := client.sendCalls[1]; got.sessionID != "ses_live" || got.system != "REUSE_SYSTEM" {
		t.Errorf("re-dispatch send = %+v, want session ses_live with REUSE_SYSTEM", got)
	}
}

// TestCollectConversationReplyRecreatesLostSession verifies a 404 on a reused session (serve data
// dir wiped) creates a FRESH session seeded from the DB transcript (seedSystem) and re-dispatches.
func TestCollectConversationReplyRecreatesLostSession(t *testing.T) {
	client := &fakeSessionClient{sendErrs: []error{scheduler.ErrSessionNotFound}}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_lost", seedSystem: "SEED_SYSTEM", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 2)
		client.sub.feed(busText("ses_1", "recreated"))
		client.sub.feed(busIdle("ses_1"))
	}()
	reply, _, sid, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "recreated" {
		t.Errorf("reply = %q, want recreated", reply)
	}
	if sid != "ses_1" {
		t.Errorf("final session = %q, want recreated ses_1", sid)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.created) != 1 || client.created[0] != "ses_1" {
		t.Errorf("created = %v, want [ses_1]", client.created)
	}
	if len(client.sendCalls) != 2 {
		t.Fatalf("send calls = %d, want 2 (lost then recreated)", len(client.sendCalls))
	}
	if got := client.sendCalls[0]; got.sessionID != "ses_lost" {
		t.Errorf("first send session = %q, want ses_lost", got.sessionID)
	}
	if got := client.sendCalls[1]; got.sessionID != "ses_1" || got.system != "SEED_SYSTEM" {
		t.Errorf("retry send = %+v, want session ses_1 with SEED_SYSTEM", got)
	}
}

// TestCollectConversationReplyIgnoresIdleBeforeSend verifies the sent guard also protects the
// detached collector.
func TestCollectConversationReplyIgnoresIdleBeforeSend(t *testing.T) {
	client := &fakeSessionClient{sendGate: make(chan struct{}), sentCh: make(chan struct{})}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_1", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	done := make(chan struct{})
	var reply, sid string
	var err error
	go func() {
		defer close(done)
		s := &Service{log: slog.Default(), turns: newTurnRegistry()}
		reply, _, sid, err = s.collectConversationReply(context.Background(), opts)
	}()
	waitForSend(t, client, 1)
	// Stale idle + text from a prior turn replayed before our send is accepted: the idle must be
	// ignored and the stale text must not leak into this turn's reply.
	fsub := client.sub
	fsub.feed(busText("ses_1", "stale text"))
	fsub.feed(busIdle("ses_1"))
	// The stale idle must NOT complete the turn — it is still running.
	select {
	case <-done:
		t.Fatal("stale idle completed the turn prematurely")
	case <-time.After(200 * time.Millisecond):
	}
	// Release the send and wait for it to be accepted (sent flips true in
	// the drain), then feed the real reply.
	close(client.sendGate)
	select {
	case <-client.sentCh:
	case <-time.After(5 * time.Second):
		t.Fatal("send was never accepted")
	}
	time.Sleep(100 * time.Millisecond) // let the drain flip sent before the reply
	fsub.feed(busText("ses_1", "fresh reply"))
	fsub.feed(busIdle("ses_1"))
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("collector did not return within 10s")
	}
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "fresh reply" {
		t.Errorf("reply = %q, want fresh reply (stale idle must not end the turn)", reply)
	}
	if sid != "ses_1" {
		t.Errorf("final session = %q, want ses_1", sid)
	}
}

// TestCollectConversationReplyStopCancels verifies the registry-cancel path (Stop button).
func TestCollectConversationReplyStopCancels(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var err error
	go func() {
		defer close(done)
		s := &Service{log: slog.Default(), turns: newTurnRegistry()}
		_, _, _, err = s.collectConversationReply(ctx, opts)
	}()
	waitForSend(t, client, 1)
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("collector did not return within 10s")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

// TestCollectConversationReplyServeDownFailsFast verifies a serve that never accepts a connection
// at send time fails fast with a clean.
func TestCollectConversationReplyServeDownFailsFast(t *testing.T) {
	t.Setenv("ORCHICON_ASK_SERVE_DOWN_GRACE", "100ms")
	// The reply window stays at its default (30m) — a correct fast-fail must
	// return on the grace, not the window.
	client := &fakeSessionClient{serveDownFails: 1 << 30}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	start := time.Now()
	_, _, _, err := collectTurn(t, client, opts)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("serve-down turn took %v to fail, want fast-fail well under the 30m window", elapsed)
	}
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("error = %v, want serve-unavailable error", err)
	}
}

// TestCollectConversationReplyServeDownRecovers verifies the serve-down grace is not a hard
// failure.
func TestCollectConversationReplyServeDownRecovers(t *testing.T) {
	t.Setenv("ORCHICON_ASK_SERVE_DOWN_GRACE", "5s")
	client := &fakeSessionClient{serveDownFails: 2}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busText("ses_live", "back after drop"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, _, sid, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "back after drop" {
		t.Errorf("reply = %q, want %q", reply, "back after drop")
	}
	if sid != "ses_live" {
		t.Errorf("final session = %q, want ses_live", sid)
	}
}

// TestCollectConversationReplyDropAfterLiveKeepsWindow verifies a serve that WAS live during the
// turn (a reply attempt connected) then drops again on a later subscribe is NOT bounded.
func TestCollectConversationReplyDropAfterLiveKeepsWindow(t *testing.T) {
	t.Setenv("ORCHICON_ASK_SERVE_DOWN_GRACE", "10ms")
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		// First attempt: live, send accepted, then the bus dies.
		waitForSend(t, client, 1)
		client.sub.Close()
		// The serve is "restarting": the next subscribe (the re-attach) fails once — the serve-down grace
		// (10ms) must NOT fast-fail a turn that was already live.
		client.failNextSubscribes(1)
		// Then it recovers and completes the turn on the re-dispatch.
		waitForSend(t, client, 2)
		client.sub.feed(busText("ses_live", "recovered after restart"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, _, _, err := collectTurn(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "recovered after restart" {
		t.Errorf("reply = %q, want %q", reply, "recovered after restart")
	}
}

// TestTurnRegistry verifies the one-turn-per-conversation gate.
func TestTurnRegistry(t *testing.T) {
	r := newTurnRegistry()
	ctx1, c1 := context.WithCancelCause(context.Background())
	_, c2 := context.WithCancelCause(context.Background())

	tok1, ok := r.register("conv_a", "tnt_dev", "msg_a1", c1)
	if !ok {
		t.Fatal("first register should succeed")
	}
	if tok1 == 0 {
		t.Fatal("register must return a non-zero token")
	}
	if _, ok := r.register("conv_a", "tnt_dev", "msg_a2", c2); ok {
		t.Fatal("second register for the same conversation must fail (one turn at a time)")
	}

	// get reports the running turn and its pending assistant message id (the id the frontend uses to
	// re-attach the Stop button + completion poll after a refresh).
	entry, ok := r.get("conv_a")
	if !ok || entry.assistantMsgID != "msg_a1" {
		t.Fatalf("get after register = (assistantMsgID %q, ok %v), want msg_a1/true", entry.assistantMsgID, ok)
	}
	if _, ok := r.get("conv_missing"); ok {
		t.Fatal("get for an unregistered conversation must report not in flight")
	}

	// cancel fires the collector's cancel with the cause and returns the
	// token, leaving the entry until the collector removes it.
	cancelled := make(chan struct{})
	go func() {
		<-ctx1.Done()
		if cause := context.Cause(ctx1); cause != errUserStop {
			t.Errorf("cancel cause = %v, want errUserStop", cause)
		}
		close(cancelled)
	}()
	tok, ok := r.cancel("conv_a", errUserStop)
	if !ok || tok != tok1 {
		t.Fatalf("cancel = (%d, %v), want (%d, true)", tok, ok, tok1)
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("cancelling the turn did not fire the collector cancel")
	}
	// A CANCELLED TURN MUST NOT HOLD THE CONVERSATION. Stop is the operator telling us they are done
	// with this attempt; the entry stays so the stale collector can still finalize, but it no longer
	// reserves the conversation. Gating the next send here is what left a stopped conversation unable
	// to accept anything.
	if entry, _ := r.get("conv_a"); !entry.idle {
		t.Fatal("cancel must mark the entry idle so it stops reserving the conversation")
	}
	tok3, ok := r.register("conv_a", "tnt_dev", "msg_a3", c2)
	if !ok {
		t.Fatal("register must succeed after cancel — the operator stopped the turn, so the conversation is free")
	}
	if tok3 <= tok1 {
		t.Fatalf("a turn started over an idle entry must get a fresh token (got %d, previous %d)", tok3, tok1)
	}
	// AND THE STALE COLLECTOR MUST NOT DISTURB IT: the old turn's finalize runs with the OLD token and
	// must be a no-op, or it would evict the live turn's registration.
	r.remove("conv_a", tok1)
	if entry, ok := r.get("conv_a"); !ok || entry.token != tok3 {
		t.Fatal("a stale-token finalize must not delete the replacement turn's entry")
	}
	// Token-guarded removal still holds for the CURRENT token.
	r.remove("conv_a", tok3)
	tok2, ok := r.register("conv_a", "tnt_dev", "msg_a2", c2)
	if !ok || tok2 <= tok1 {
		t.Fatal("register must succeed after the collector removes its entry, with a fresh token")
	}
	if tok, ok := r.cancel("conv_a", errUserStop); !ok || tok != tok2 {
		t.Fatalf("cancel after re-register = (%d, %v), want (%d, true)", tok, ok, tok2)
	}
}

// TestTurnRegistrySweep verifies the TTL sweeper: entries older than the max age are cancelled with
// errTurnExpired, removed.
func TestTurnRegistrySweep(t *testing.T) {
	r := newTurnRegistry()
	_, c1 := context.WithCancelCause(context.Background())
	_, c2 := context.WithCancelCause(context.Background())
	_, ok := r.register("conv_old", "tnt_old", "msg_old", c1)
	if !ok {
		t.Fatal("register conv_old")
	}
	_, ok = r.register("conv_fresh", "tnt_fresh", "msg_fresh", c2)
	if !ok {
		t.Fatal("register conv_fresh")
	}
	// Manually age the old entry past the TTL.
	now := time.Now()
	r.mu.Lock()
	old := r.turns["conv_old"]
	old.started = now.Add(-10 * time.Minute)
	// BOTH stamps: the sweep measures lastActivity now (see TestTurnRegistrySweepKeepsAWorkingTurn for
	// the long-but-productive turn that must survive it).
	old.lastActivity = now.Add(-10 * time.Minute)
	r.turns["conv_old"] = old
	r.mu.Unlock()

	evicted := r.sweep(now, 5*time.Minute, nil)
	if len(evicted) != 1 || evicted[0].convID != "conv_old" || evicted[0].tenant != "tnt_old" {
		t.Fatalf("evicted = %+v, want [conv_old/tnt_old]", evicted)
	}
	// The old entry is gone; the fresh one survives.
	if _, ok := r.turns["conv_old"]; ok {
		t.Error("expired entry must be removed by sweep")
	}
	if _, ok := r.turns["conv_fresh"]; !ok {
		t.Error("fresh entry must survive the sweep")
	}
	// The expired cancel fired with errTurnExpired (captured above via
	// context.Cause on the cancelled context).
}

// TestTurnRegistrySweepKeepsAWorkingTurn is the second half of the operator's "sessions seem to be
// timing out on me".
func TestTurnRegistrySweepKeepsAWorkingTurn(t *testing.T) {
	r := newTurnRegistry()
	_, cancel := context.WithCancelCause(context.Background())
	if _, ok := r.register("conv_long", "tnt_dev", "msg_long", cancel); !ok {
		t.Fatal("register conv_long")
	}
	now := time.Now()
	r.mu.Lock()
	long := r.turns["conv_long"]
	long.started = now.Add(-time.Hour)
	long.lastActivity = now.Add(-time.Second)
	r.turns["conv_long"] = long
	r.mu.Unlock()

	evicted := r.sweep(now, 5*time.Minute, nil)
	if len(evicted) != 0 {
		t.Fatalf("a turn still producing output was swept: %+v", evicted)
	}
	if _, ok := r.turns["conv_long"]; !ok {
		t.Fatal("a still-productive turn must survive the sweep")
	}
}

// TestTurnRegistrySweepSparesATurnParkedOnACard is the SECOND quiet-time deadline, and it is the
// one that makes the first one's fix hold.
func TestTurnRegistrySweepSparesATurnParkedOnACard(t *testing.T) {
	r := newTurnRegistry()
	_, cancelParked := context.WithCancelCause(context.Background())
	if _, ok := r.register("conv_parked", "tnt_dev", "msg_parked", cancelParked); !ok {
		t.Fatal("register conv_parked")
	}
	now := time.Now()
	r.mu.Lock()
	parked := r.turns["conv_parked"]
	parked.lastActivity = now.Add(-2 * time.Hour)
	r.turns["conv_parked"] = parked
	r.mu.Unlock()

	parkedOnly := func(convID string) bool { return convID == "conv_parked" }
	if evicted := r.sweep(now, 5*time.Minute, parkedOnly); len(evicted) != 0 {
		t.Fatalf("a turn parked on the operator was swept: %+v", evicted)
	}
	if _, ok := r.turns["conv_parked"]; !ok {
		t.Fatal("a parked turn must survive the sweep — reaping it finalizes the very ask the operator " +
			"is being asked to answer")
	}

	// AND THE CARVE-OUT IS NARROW.
	_, cancelQuiet := context.WithCancelCause(context.Background())
	if _, ok := r.register("conv_quiet", "tnt_dev", "msg_quiet", cancelQuiet); !ok {
		t.Fatal("register conv_quiet")
	}
	r.mu.Lock()
	quiet := r.turns["conv_quiet"]
	quiet.lastActivity = now.Add(-2 * time.Hour)
	r.turns["conv_quiet"] = quiet
	r.mu.Unlock()

	evicted := r.sweep(now, 5*time.Minute, parkedOnly)
	if len(evicted) != 1 || evicted[0].convID != "conv_quiet" {
		t.Fatalf("evicted = %+v, want [conv_quiet] — the carve-out must spare only the parked turn", evicted)
	}
}

// --- Folded think-segment demux (GLM/DeepSeek) -------------------------------

// collectTurnEvents drives collectConversationReply and captures both the partial-mirror snapshots
// and the stream events so a test can assert the exact channels (text vs reasoning) a folded-think.
type turnEvents struct {
	mu       sync.Mutex
	partials []struct {
		text      string
		reasoning []string
	}
	chunks  []string // TextChunk event contents, in order
	reasons []string // Reasoning event contents, in order
}

func (e *turnEvents) onStreamEvent(resp *apiv1.ChatStreamResponse) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch ev := resp.Event.(type) {
	case *apiv1.ChatStreamResponse_TextChunk:
		if ev.TextChunk != nil {
			e.chunks = append(e.chunks, ev.TextChunk.Content)
		}
	case *apiv1.ChatStreamResponse_Reasoning:
		if ev.Reasoning != nil {
			e.reasons = append(e.reasons, ev.Reasoning.Content)
		}
	}
}

func (e *turnEvents) onPartial(text string, reasoning []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.partials = append(e.partials, struct {
		text      string
		reasoning []string
	}{text: text, reasoning: append([]string(nil), reasoning...)})
}

func (e *turnEvents) snapshot() (partials []struct {
	text      string
	reasoning []string
}, chunks, reasons []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	partials = append([]struct {
		text      string
		reasoning []string
	}(nil), e.partials...)
	chunks = append([]string(nil), e.chunks...)
	reasons = append([]string(nil), e.reasons...)
	return partials, chunks, reasons
}

// collectTurnWithEvents runs collectConversationReply and returns the reply,
// reasoning, sid, error plus the captured stream/partial events.
func collectTurnWithEvents(t *testing.T, client *fakeSessionClient, opts turnCollectOpts) (string, []string, string, error, *turnEvents) {
	t.Helper()
	ev := &turnEvents{}
	opts.onStreamEvent = ev.onStreamEvent
	opts.onPartial = ev.onPartial
	reply, reasoning, sid, err := collectTurn(t, client, opts)
	return reply, reasoning, sid, err, ev
}

// TestThinkSegmenterSplitOpenTagAcrossThreeChunks verifies the cross-delta carry-over state machine
// recognizes a think open/close tag split across three chunks (GLM's folded-think output arrives.
func TestThinkSegmenterSplitOpenTagAcrossThreeChunks(t *testing.T) {
	var text, body strings.Builder
	seg := thinkSegmenter{}
	feed := func(s string) {
		seg.feed(s, func(t string) { text.WriteString(t) }, func(b string) {}, func(b string) { body.WriteString(b) })
	}
	// Open tag split across three chunks: "|<t", "hink", "ing>".
	feed("|<t")
	feed("hink")
	feed("ing>")
	// Body + close tag split across three chunks: "|</thi", "nking>".
	feed("hidden body ")
	feed("|</thi")
	feed("nking>")
	// Unterminated trailing think (flushed at the boundary): "|<thinking>more" is an open tag whose
	// body "more" never gets a close.
	feed("|<thinking>more")
	seg.flushBody(func(b string) { body.WriteString(b) })

	if got := body.String(); got != "hidden body more" {
		t.Errorf("think body = %q, want %q", got, "hidden body more")
	}
	if got := text.String(); got != "" {
		t.Errorf("text = %q, want empty (no tag fragments leaked)", got)
	}
}

// TestCollectConversationReplyFoldedThinkInCompletedTextPart verifies a completed text part
// carrying a folded think block is demuxed: the reply is the clean text.
func TestCollectConversationReplyFoldedThinkInCompletedTextPart(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busText("ses_live", "|<thinking>hidden</thinking>answer"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, reasoning, _, err, ev := collectTurnWithEvents(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "answer" {
		t.Errorf("reply = %q, want %q (folded body stripped)", reply, "answer")
	}
	want := []string{"hidden"}
	if len(reasoning) != len(want) || reasoning[0] != want[0] {
		t.Errorf("reasoning = %v, want %v", reasoning, want)
	}
	_, chunks, _ := ev.snapshot()
	if len(chunks) != 1 || chunks[0] != "answer" {
		t.Errorf("TextChunk events = %v, want [answer] (body excluded)", chunks)
	}
}

// TestCollectConversationReplyFoldedThinkLiveDeltaDemux verifies the common leak case: a folded
// think body streamed as TEXT deltas (not a native reasoning part).
func TestCollectConversationReplyFoldedThinkLiveDeltaDemux(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busDelta("ses_live", "|<thinking>hi"))
		client.sub.feed(busDelta("ses_live", " there"))
		client.sub.feed(busDelta("ses_live", "|</thinking>"))
		client.sub.feed(busText("ses_live", "answer"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, reasoning, _, err, ev := collectTurnWithEvents(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "answer" {
		t.Errorf("reply = %q, want %q (delta think body must not leak into text)", reply, "answer")
	}
	want := []string{"hi there"}
	if len(reasoning) != len(want) || reasoning[0] != want[0] {
		t.Errorf("reasoning = %v, want %v", reasoning, want)
	}
	partials, chunks, _ := ev.snapshot()
	// The live partial mirror's text side must never carry the think body ("hi there") or a tag
	// remnant.
	for _, p := range partials {
		if strings.Contains(p.text, "hi there") || strings.Contains(p.text, "think") {
			t.Errorf("partial text = %q, contains leaked think body/remnant", p.text)
		}
	}
	// TextChunk events must only carry the completed clean text.
	if len(chunks) != 1 || chunks[0] != "answer" {
		t.Errorf("TextChunk events = %v, want [answer]", chunks)
	}
}

// TestCollectConversationReplyTurnEndsMidThinkFlushesToReasoning verifies a turn that ends (idle)
// with an UNTERMINATED think block flushes the buffered body to the reasoning channel and leaves.
func TestCollectConversationReplyTurnEndsMidThinkFlushesToReasoning(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busDelta("ses_live", "|<thinking>unterminated"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, reasoning, _, err, _ := collectTurnWithEvents(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "" {
		t.Errorf("reply = %q, want empty (no leaked think body)", reply)
	}
	want := []string{"unterminated"}
	if len(reasoning) != len(want) || reasoning[0] != want[0] {
		t.Errorf("reasoning = %v, want %v (flushed)", reasoning, want)
	}
}

// TestCollectConversationReplySupersedeMidThinkPersistsCleanPartial verifies a supersede mid-think
// (context cancel) persists a partial whose content is clean text and whose reasoning array has.
func TestCollectConversationReplySupersedeMidThinkPersistsCleanPartial(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	cancelCtx := context.Background()
	// Use interject-style supersede: cancel the collector context.
	ctx, cancel := context.WithCancelCause(cancelCtx)
	s := &Service{log: slog.Default(), turns: newTurnRegistry()}
	done := make(chan struct{})
	var reply string
	var reasoning []string
	go func() {
		defer close(done)
		reply, reasoning, _, _ = s.collectConversationReply(ctx, opts)
	}()
	waitForSend(t, client, 1)
	client.sub.feed(busDelta("ses_live", "|<thinking>partial"))
	// Give the translate→drain pipeline a beat to deliver the delta before
	// superseding, so the mid-think flush has a body to persist.
	select {
	case <-time.After(100 * time.Millisecond):
	case <-done:
	}
	cancel(errTurnSuperseded)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("superseded collector did not return")
	}
	if reply != "" {
		t.Errorf("reply = %q, want clean (no think body leaked)", reply)
	}
	want := []string{"partial"}
	if len(reasoning) != len(want) || reasoning[0] != want[0] {
		t.Errorf("reasoning = %v, want %v (flush on supersede)", reasoning, want)
	}
	// Ensure no think-tag remnant in the reply content.
	if strings.Contains(reply, "thinking") || strings.Contains(reply, "</think") {
		t.Errorf("reply contains think remnant: %q", reply)
	}
}

// TestCollectConversationReplyFoldedThinkNoDedupe verifies a native reasoning part AND a folded
// think body in the same turn coexist as separate reasoning entries (no dedupe/merge against.
func TestCollectConversationReplyFoldedThinkNoDedupe(t *testing.T) {
	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}
	go func() {
		waitForSend(t, client, 1)
		client.sub.feed(busReasoning("ses_live", "think step 1"))
		client.sub.feed(busDelta("ses_live", "|<thinking>folded</thinking>"))
		client.sub.feed(busText("ses_live", "answer"))
		client.sub.feed(busIdle("ses_live"))
	}()
	reply, reasoning, _, err, _ := collectTurnWithEvents(t, client, opts)
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if reply != "answer" {
		t.Errorf("reply = %q, want answer", reply)
	}
	want := []string{"think step 1", "folded"}
	if len(reasoning) != len(want) {
		t.Fatalf("reasoning = %v, want %v", reasoning, want)
	}
	for i := range want {
		if reasoning[i] != want[i] {
			t.Errorf("reasoning[%d] = %q, want %q (no dedupe against native)", i, reasoning[i], want[i])
		}
	}
}

// closeLiveSub closes the currently-cached subscription.
func (f *fakeSessionClient) closeLiveSub() {
	f.mu.Lock()
	s := f.sub
	f.mu.Unlock()
	if s != nil {
		s.Close()
	}
}

// TestCollectConversationReplyReattachIsBounded pins the bound on re-attaching after a serve
// restart.
func TestCollectConversationReplyReattachIsBounded(t *testing.T) {
	t.Setenv("ORCHICON_ASK_REATTACH_ATTEMPT_BUDGET", "3")
	// collectTurn already pins the reattach backoff to 1ms, so the budget is reached quickly.

	client := &fakeSessionClient{}
	opts := turnCollectOpts{
		client: client, sessionID: "ses_live", reuseSystem: "REUSE_SYSTEM",
		modelRef: "opencode/deepseek-v4-flash-free", userMsg: "hello",
	}

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		waitForSend(t, client, 1)
		// A serve that comes back but keeps dropping the connection: every re-attach loses it again.
		for {
			select {
			case <-stop:
				return
			default:
			}
			client.closeLiveSub()
			time.Sleep(time.Millisecond)
		}
	}()

	start := time.Now()
	_, _, _, err := collectTurn(t, client, opts)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("a turn whose serve keeps dropping must FAIL, not retry until the 30-minute window")
	}
	if !strings.Contains(err.Error(), "could not be re-established") {
		t.Errorf("the error must say the session could not be re-established so the operator knows to "+
			"resend; got: %v", err)
	}
	// The point of the budget: a bounded failure well inside the reply window. The window is 30m, so
	// anything near it means the budget did not apply.
	if elapsed > 20*time.Second {
		t.Errorf("the turn took %v to give up; the budget is 3 attempts at a 1ms backoff, so it must "+
			"fail almost immediately — %v means the re-attach loop is still unbounded", elapsed, elapsed)
	}
}

// A STOPPED TURN MUST NOT WEDGE THE CONVERSATION.
//
// The reported symptom: the operator pressed Stop (Ctrl+Y), the turn ended, and they still could not
// send anything. The registry refused the next send with "a reply is still in progress", because
// cancel() cancelled the collector but left the entry reserving the conversation until that collector
// happened to finalize — and a collector parked on an open consent ask is never evicted, because sweep
// skips parked conversations. Stop must free the conversation, not merely signal the collector.
func TestAStoppedTurnStopsReservingItsConversation(t *testing.T) {
	r := newTurnRegistry()
	ctx1, c1 := context.WithCancelCause(context.Background())
	tok1, ok := r.register("conv_stop", "tnt_dev", "msg_1", c1)
	if !ok {
		t.Fatal("first register failed")
	}

	// A message while the turn is genuinely running IS refused: one turn per conversation.
	if _, ok := r.register("conv_stop", "tnt_dev", "msg_2", func(error) {}); ok {
		t.Fatal("a second send must be refused while the turn is genuinely running")
	}

	r.cancel("conv_stop", errUserStop)
	if cause := context.Cause(ctx1); cause != errUserStop {
		t.Fatalf("cancel cause = %v, want errUserStop", cause)
	}

	// THE FIX: the conversation is free the moment Stop lands.
	tok2, ok := r.register("conv_stop", "tnt_dev", "msg_3", func(error) {})
	if !ok {
		t.Fatal("after Stop the conversation must accept a new turn — this is the wedge the operator hit")
	}
	if tok2 <= tok1 {
		t.Fatalf("the replacement turn must get a fresh token (got %d, previous %d)", tok2, tok1)
	}

	// And the OLD turn must not be able to reclaim the hub on its way out.
	if r.ownsHub("conv_stop", tok1) {
		t.Error("a replaced turn still claims the hub — its finalize would close the live turn's hub")
	}
	if !r.ownsHub("conv_stop", tok2) {
		t.Error("the current turn must own the hub")
	}
}

// AN IDLE ENTRY NOBODY RECLAIMED MUST STILL BE SWEPT.
//
// register() accepts an idle entry, so an idle entry is harmless while it sits there — except that it
// hides a conversation from len(), which is the admission cap. A collector that never finalizes would
// otherwise leave a registration nothing ever removes.
func TestTheSweeperReclaimsAnAbandonedIdleEntry(t *testing.T) {
	r := newTurnRegistry()
	if _, ok := r.register("conv_abandoned", "tnt_dev", "msg_1", func(error) {}); !ok {
		t.Fatal("register failed")
	}
	r.cancel("conv_abandoned", errUserStop)

	// IMMEDIATELY swept, even though it is not old: idle means nothing is using it.
	evicted := r.sweep(time.Now(), time.Hour, nil)
	if len(evicted) != 1 || evicted[0].convID != "conv_abandoned" {
		t.Fatalf("the sweeper must reclaim an idle entry regardless of age, evicted = %+v", evicted)
	}
	if _, ok := r.get("conv_abandoned"); ok {
		t.Fatal("the idle entry survived the sweep")
	}
}

// THE HUB GUARD MUST BE WIRED, NOT MERELY AVAILABLE.
//
// ownsHub is only useful if startConversationTurn consults it: a turn started over an idle
// predecessor is legal, and the predecessor's collector calls hubs.remove on its way out. Source-level
// on purpose — the interleaving needs two real turns racing a collector, which this package cannot
// construct without the serve. This proves the WIRING; the guard's logic is covered above.
func TestStartingATurnChecksItStillOwnsTheHub(t *testing.T) {
	src, err := os.ReadFile("chat.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	guard := strings.Index(body, "s.turns.ownsHub(convID, token)")
	create := strings.Index(body, "s.hubs.create(convID)")
	if guard == -1 {
		t.Fatal("startConversationTurn never consults ownsHub — a dying collector can close the live turn's hub")
	}
	if create == -1 {
		t.Fatal("s.hubs.create is gone; this assertion is now vacuous and must be rewritten")
	}
	if guard > create {
		t.Error("the ownsHub check must come BEFORE s.hubs.create, or the hub is already replaced when it runs")
	}
}
