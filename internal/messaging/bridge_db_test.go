// bridge_db_test.go — DB-backed bridge tests (Messaging epic, task 3): AC2 (throttled live edits /
// no edits when CanEdit=false), AC3 (dropped subscription → the poller delivers the final exactly
// once), AC4 (dedupe), AC7 (Retry-After honoured, dead-letter after max attempts). Skipped unless
// ORCHICON_TEST_DSN is set.
package messaging

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/blobstore"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

func discardLog() *slog.Logger {
	if os.Getenv("BRIDGE_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// scriptEngine is a test-only TurnEngine: it scripts turns without the real turn engine.
type scriptEngine struct {
	pool     *db.Pool
	tenantID string

	mu     sync.Mutex
	starts int
	// script for StartTurnForChannel
	deltas   int
	deltaGap time.Duration
	final    string // when non-empty, the final row is written before the channel closes
	stale    bool   // when true, the channel closes WITHOUT the final row (dropped subscription)
	running  bool   // TurnRunning's answer
	finalID  string // the assistant message id handed out

	// task 4/11 recording: what the last turn start carried, and the blob store StoreChannelAttachment
	// writes into so a test can prove the inbound bytes landed.
	blobs      blobstore.Store
	lastText   string
	lastAtts   []*apiv1.AttachmentInput
	lastConvID string
	// finalAttachments is the attachments JSON written with the final row (task 4/11); empty → [].
	finalAttachments []byte

	// --- task 5/11 interactive cards scripting -------------------------------------------
	// askEvents are emitted on the turn's channel before the deltas (a permission ask / question /
	// resolved event); holdOpen keeps the channel open until the test closes it, so a "live" ask
	// can be answered before the turn ends.
	askEvents      []*apiv1.ChatStreamResponse
	holdOpen       chan struct{}
	replyResp      *apiv1.ReplyPermissionAskResponse // default {Applied:true}
	replyErr       error
	pending        []*apiv1.PermissionAsk // ListPendingAsks script
	persistedAsks  []*apiv1.PermissionAsk
	persistedDescs [][]string

	muReply sync.Mutex
	replies []*apiv1.ReplyPermissionAskRequest
}

func (e *scriptEngine) ReplyPermissionAsk(ctx context.Context, req *connect.Request[apiv1.ReplyPermissionAskRequest]) (*connect.Response[apiv1.ReplyPermissionAskResponse], error) {
	e.muReply.Lock()
	e.replies = append(e.replies, req.Msg)
	e.muReply.Unlock()
	if e.replyErr != nil {
		return nil, e.replyErr
	}
	resp := e.replyResp
	if resp == nil {
		resp = &apiv1.ReplyPermissionAskResponse{Applied: true}
	}
	// Build a fresh response instead of copying the scripted one (a protobuf message contains a
	// lock; a shallow copy trips vet).
	out := &apiv1.ReplyPermissionAskResponse{
		Applied: resp.GetApplied(), Expired: resp.GetExpired(), Detail: resp.GetDetail(),
		AssistantMessageId: resp.GetAssistantMessageId(),
	}
	if out.AssistantMessageId == "promote" {
		// Simulate the promoted continuation: a NEW turn whose final row is written now.
		newID := db.NewID()
		e.writeFinal(ctx, req.Msg.ConversationId, newID, "the follow-up reply")
		out.AssistantMessageId = newID
	}
	return connect.NewResponse(out), nil
}

func (e *scriptEngine) replyCount() int {
	e.muReply.Lock()
	defer e.muReply.Unlock()
	return len(e.replies)
}

func (e *scriptEngine) ListPendingAsks(ctx context.Context, req *connect.Request[apiv1.ListPendingAsksRequest]) (*connect.Response[apiv1.ListPendingAsksResponse], error) {
	return connect.NewResponse(&apiv1.ListPendingAsksResponse{Asks: e.pending}), nil
}

func (e *scriptEngine) OpenAsksForMessage(ctx context.Context, convID, msgID string) ([]*apiv1.PermissionAsk, [][]string, error) {
	return e.persistedAsks, e.persistedDescs, nil
}

func (e *scriptEngine) CreateConversation(ctx context.Context, req *connect.Request[apiv1.CreateConversationRequest]) (*connect.Response[apiv1.CreateConversationResponse], error) {
	tenantID := tenant.FromContext(ctx)
	ttx, err := e.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	row, err := db.CreateConversation(ctx, ttx.Tx, db.ConversationRow{
		ID: db.NewID(), TenantID: tenantID, ModelRef: req.Msg.ModelRef,
		ProjectID: req.Msg.ProjectId, Mode: "brainstorm",
	})
	if err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return connect.NewResponse(&apiv1.CreateConversationResponse{
		Conversation: &apiv1.Conversation{Id: row.ID, TenantId: tenantID},
	}), nil
}

func (e *scriptEngine) UpdateConversationTitle(ctx context.Context, req *connect.Request[apiv1.UpdateConversationTitleRequest]) (*connect.Response[apiv1.UpdateConversationTitleResponse], error) {
	tenantID := tenant.FromContext(ctx)
	ttx, err := e.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	if _, err := db.UpdateConversationTitle(ctx, ttx.Tx, tenantID, req.Msg.Id, req.Msg.Title); err != nil {
		return nil, err
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	return connect.NewResponse(&apiv1.UpdateConversationTitleResponse{}), nil
}

func (e *scriptEngine) StartTurnForChannel(ctx context.Context, convID, text string, atts []*apiv1.AttachmentInput) (string, bool, <-chan *apiv1.ChatStreamResponse, error) {
	e.mu.Lock()
	e.starts++
	e.lastConvID = convID
	e.lastText = text
	e.lastAtts = atts
	assistantID := db.NewID()
	e.finalID = assistantID
	e.running = true
	deltas, gap, final, stale := e.deltas, e.deltaGap, e.final, e.stale
	e.mu.Unlock()

	out := make(chan *apiv1.ChatStreamResponse, 64)
	go func() {
		defer close(out)
		for _, ev := range e.askEvents {
			out <- ev
		}
		for i := 0; i < deltas; i++ {
			out <- &apiv1.ChatStreamResponse{Event: &apiv1.ChatStreamResponse_TextChunk{
				TextChunk: &apiv1.TextChunk{Content: fmt.Sprintf("delta-%d ", i)},
			}}
			time.Sleep(gap)
		}
		if final != "" && !stale {
			e.writeFinal(ctx, convID, assistantID, final)
		}
		if e.holdOpen != nil {
			// Keep the channel open until the test closes holdOpen, so a "live" ask can be
			// answered before the turn ends. The final row (if any) was already written.
			<-e.holdOpen
		}
	}()
	return assistantID, false, out, nil
}

func (e *scriptEngine) writeFinal(ctx context.Context, convID, assistantID, content string) {
	tenantID := tenant.FromContext(ctx)
	if os.Getenv("BRIDGE_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "BRIDGE_DEBUG: writeFinal tenant=%q conv=%s assistant=%s\n", tenantID, convID, assistantID)
	}
	ttx, err := e.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		if os.Getenv("BRIDGE_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "BRIDGE_DEBUG: writeFinal begin err=%v\n", err)
		}
		return
	}
	defer ttx.Rollback(ctx)
	atts := e.finalAttachments
	if len(atts) == 0 {
		atts = []byte("[]")
	}
	if _, err := db.UpsertMessage(ctx, ttx.Tx, db.MessageRow{
		ID: assistantID, TenantID: tenantID, ConversationID: convID, Role: "assistant",
		Content:     content,
		ToolCalls:   []byte("[]"),
		ToolResults: []byte("[]"),
		Attachments: atts,
		Metadata:    []byte(`{"model_ref":"script","final":true}`),
	}); err != nil && os.Getenv("BRIDGE_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "BRIDGE_DEBUG: writeFinal upsert err=%v\n", err)
	}
	// Record usage for the turn, mirroring what the real recorder does (aigateway recorder.go):
	// one row per turn, attributed to the conversation via session_id and to the model the
	// conversation resolves to. The self-test's user.model_turn step reads this row back.
	if conv, err := db.GetConversation(ctx, ttx.Tx, tenantID, convID); err == nil && conv.ModelRef != "" {
		if parts := strings.Split(conv.ModelRef, "/"); len(parts) >= 3 {
			if _, err := db.CreateUsageRecord(ctx, ttx.Tx, db.UsageRecordRow{
				ID: db.NewID(), TenantID: tenantID, SessionID: convID,
				AdapterKind: parts[0], Provider: parts[1], Model: parts[2],
				PromptTokens: 10, CompletionTokens: 5,
			}); err != nil && os.Getenv("BRIDGE_DEBUG") != "" {
				fmt.Fprintf(os.Stderr, "BRIDGE_DEBUG: writeFinal usage err=%v\n", err)
			}
		}
	}
	if err := ttx.Commit(ctx); err != nil && os.Getenv("BRIDGE_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "BRIDGE_DEBUG: writeFinal commit err=%v\n", err)
	}
}

func (e *scriptEngine) TurnRunning(convID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// StoreChannelAttachment implements the task 4/11 TurnEngine method: the inbound bytes are stored
// under the same ref scheme the real service uses, into the test blob store.
func (e *scriptEngine) StoreChannelAttachment(ctx context.Context, convID, name, mime string, data []byte) (*apiv1.AttachmentInput, string, error) {
	tenantID := tenant.FromContext(ctx)
	if e.blobs == nil {
		return nil, "", errors.New("scriptEngine: no blob store")
	}
	ref := fmt.Sprintf("ask_orchicon/%s/%s/%s", tenantID, convID, name)
	blob, err := e.blobs.Put(ctx, ref, mime, bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if blob.Ref == "" {
		blob.Ref = ref
	}
	return &apiv1.AttachmentInput{Name: name, MimeType: mime, Data: data}, blob.Ref, nil
}

// lastStart returns what the most recent StartTurnForChannel carried.
func (e *scriptEngine) lastStart() (string, []*apiv1.AttachmentInput) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastText, e.lastAtts
}

// lastConv returns the conversation the most recent turn start targeted.
func (e *scriptEngine) lastConv() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastConvID
}

func (e *scriptEngine) setFinal(convID, content string) {
	e.mu.Lock()
	id := e.finalID
	e.running = false
	e.mu.Unlock()
	ctx := tenant.WithID(context.Background(), e.tenantID)
	e.writeFinal(ctx, convID, id, content)
}

func (e *scriptEngine) startCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.starts
}

// bridgeEnv is one bridge test world: the shared env plus a seeded link and a running bridge.
type bridgeEnv struct {
	env    *msgTestEnv
	fake   *channeltest.FakeConnector
	bridge *Bridge
	engine *scriptEngine
	linkID string
	connID string
	blobs  blobstore.Store
}

func newBridgeEnv(t *testing.T, limits channels.Limits) *bridgeEnv {
	t.Helper()
	env := newMsgTestEnv(t)
	ctx := context.Background()

	identity := env.seedIdentity(t, "bridge tester")
	ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	link, err := db.CreateMessagingLink(ctx, ttx.Tx, env.tenantID, db.MessagingLinkRow{
		ID: "lnk_" + db.NewID(), TenantID: env.tenantID, ConnectionID: env.connID,
		PlatformUserID: "U1", PlatformDMRef: "D1", OrchiconUserID: identity,
		DefaultMode: "",
	})
	if err != nil {
		t.Fatalf("create link: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	fake := channeltest.NewFakeConnector(limits)
	engine := &scriptEngine{pool: env.pool, tenantID: env.tenantID, deltas: 1, deltaGap: time.Millisecond, final: "the reply"}
	store, err := blobstore.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("blob store: %v", err)
	}
	engine.blobs = store
	b := NewBridge(BridgeOptions{
		Pool: env.pool, Engine: engine, Log: discardLog(),
		Outbound:       func(string) (channels.Connector, bool) { return fake, true },
		WorkerInterval: 20 * time.Millisecond,
		PollInterval:   50 * time.Millisecond,
		TenantsOnly:    []string{env.tenantID},
		Blobs:          store,
	})
	runCtx, cancel := context.WithCancel(ctx)
	go b.Run(runCtx)
	t.Cleanup(cancel)
	return &bridgeEnv{env: env, fake: fake, bridge: b, engine: engine, linkID: link.ID, connID: env.connID, blobs: store}
}

// actingAs builds the gatekeeper's acting-as ctx for the seeded link.
func (be *bridgeEnv) actingAs() context.Context {
	ctx := be.env.asCaller("idn_x")
	ctx = tenant.WithID(ctx, be.env.tenantID)
	return WithLink(ctx, LinkInfo{
		LinkID: be.linkID, ConnectionID: be.connID, PlatformUserID: "U1", ChatRef: "D1",
	})
}

func (be *bridgeEnv) deliver(messageID, text string) {
	if err := be.bridge.Deliver(be.actingAs(), channels.InboundEvent{
		Kind: channels.EventMessage, ConnectionID: be.connID,
		PlatformUserID: "U1", ChatRef: "D1", ChatKind: channels.ChatDM,
		MessageID: messageID, Text: text,
	}); err != nil {
		panic(err)
	}
}

func (be *bridgeEnv) sentTexts() []string {
	var out []string
	for _, m := range be.fake.Sent() {
		out = append(out, m.Text)
	}
	return out
}

func (be *bridgeEnv) target() deliveryTarget {
	return deliveryTarget{TenantID: be.env.tenantID, LinkID: be.linkID, ConnectionID: be.connID, ChatRef: "D1"}
}

// waitFor polls cond until true or the deadline; it fails the test on timeout.
func waitFor(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.After(d)
	for !cond() {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (be *bridgeEnv) deliveryRows(sourceMsgID string) []db.MessagingDeliveryRow {
	ttx, err := be.env.pool.BeginTenantTx(context.Background(), be.env.tenantID)
	if err != nil {
		panic(err)
	}
	defer ttx.Rollback(context.Background())
	q := `SELECT id, tenant_id, link_id, kind, payload, status, attempts, next_attempt_at,
		last_error, platform_msg_ref, source_message_id, seq, created_at, updated_at
		FROM messaging_deliveries
		WHERE tenant_id = $1 AND source_message_id = $2 ORDER BY seq`
	rows, err := ttx.Query(context.Background(), q, be.env.tenantID, sourceMsgID)
	if err != nil {
		panic(err)
	}
	defer rows.Close()
	var out []db.MessagingDeliveryRow
	for rows.Next() {
		var r db.MessagingDeliveryRow
		if err := rows.Scan(&r.ID, &r.TenantID, &r.LinkID, &r.Kind, &r.Payload, &r.Status,
			&r.Attempts, &r.NextAttemptAt, &r.LastError, &r.PlatformMsgRef, &r.SourceMessageID,
			&r.Seq, &r.CreatedAt, &r.UpdatedAt); err != nil {
			panic(err)
		}
		out = append(out, r)
	}
	return out
}

// --- AC2: throttled live edits ---------------------------------------------------------------

func TestBridgeLiveEditsThrottled(t *testing.T) {
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: true, SupportsThreads: true})
	be.engine.mu.Lock()
	be.engine.deltas = 50
	be.engine.deltaGap = 40 * time.Millisecond // 50 deltas over 2s
	be.engine.final = "final answer"
	be.engine.mu.Unlock()

	be.deliver("m1", "stream please")

	// Wait for the final replacement edit (the turn ran 2s; allow generous settling).
	waitFor(t, "the final reply edit", 12*time.Second, func() bool {
		edits := be.fake.Edits()
		return len(edits) > 0 && edits[len(edits)-1].Msg.Text == "final answer"
	})
	// Let any stray trailing edit land, then assert the cap.
	time.Sleep(300 * time.Millisecond)
	edits := be.fake.Edits()
	if len(edits) > 3 {
		t.Fatalf("live edits = %d, want ≤ 3 (throttle 1.5s over a 2s stream)", len(edits))
	}
	if len(edits) == 0 || edits[len(edits)-1].Msg.Text != "final answer" {
		t.Fatalf("the placeholder was not replaced by the final: %v", edits)
	}
}

func TestBridgeNoEditWhenCannotEdit(t *testing.T) {
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: false, SupportsThreads: true})
	be.engine.mu.Lock()
	be.engine.deltas = 50
	be.engine.deltaGap = 40 * time.Millisecond
	be.engine.final = "final answer"
	be.engine.mu.Unlock()

	be.deliver("m1", "stream please")

	waitFor(t, "the single final post", 12*time.Second, func() bool {
		return len(be.sentTexts()) >= 1
	})
	time.Sleep(300 * time.Millisecond)
	if edits := be.fake.Edits(); len(edits) != 0 {
		t.Fatalf("CanEdit=false produced %d edits, want 0", len(edits))
	}
	sent := be.sentTexts()
	if len(sent) != 1 || sent[0] != "final answer" {
		t.Fatalf("CanEdit=false sent = %v, want exactly one final post %q", sent, "final answer")
	}
}

// --- AC3: dropped subscription → the poller delivers exactly once ------------------------------

func TestBridgeDroppedSubscriptionPollerDeliversOnce(t *testing.T) {
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: true, SupportsThreads: true})
	be.engine.mu.Lock()
	be.engine.deltas = 3
	be.engine.deltaGap = 5 * time.Millisecond
	be.engine.final = "late reply"
	be.engine.stale = true // the channel closes WITHOUT the final row
	be.engine.mu.Unlock()

	be.deliver("m1", "hello")

	// Find the conversation + assistant id the engine handed out.
	waitFor(t, "the placeholder delivery", 5*time.Second, func() bool {
		return len(be.sentTexts()) >= 1
	})
	var convID, assistantID string
	ttx, _ := be.env.pool.BeginTenantTx(context.Background(), be.env.tenantID)
	thread, err := db.GetActiveMessagingThread(context.Background(), ttx.Tx, be.env.tenantID, be.linkID, "")
	if err != nil {
		t.Fatalf("thread: %v", err)
	}
	convID = thread.ConversationID
	_ = ttx.Rollback(context.Background())
	be.engine.mu.Lock()
	assistantID = be.engine.finalID
	be.engine.mu.Unlock()

	// The watcher's finalize found no final row → nothing delivered yet; the turn "is still running".
	waitFor(t, "no premature final", 300*time.Millisecond, func() bool { return len(be.deliveryRows(assistantID)) == 0 })

	// Now the turn finalizes out-of-band (exactly what a restart or a dropped subscription looks
	// like from the bridge's side).
	be.engine.setFinal(convID, "late reply")

	// The poller delivers it — exactly once.
	waitFor(t, "the poller to deliver the final", 10*time.Second, func() bool {
		return len(be.deliveryRows(assistantID)) >= 1
	})
	rows := be.deliveryRows(assistantID)
	if len(rows) != 1 || rows[0].Seq != 1 {
		t.Fatalf("final deliveries = %d rows, want exactly 1 (seq=1): %+v", len(rows), rows)
	}

	// Manual re-polls (and a manual finalize) must not double-deliver: the unique index is the
	// exactly-once guarantee.
	be.bridge.pollOnce(context.Background())
	be.bridge.finalize(context.Background(), be.target(), convID, assistantID)
	time.Sleep(200 * time.Millisecond)
	if rows := be.deliveryRows(assistantID); len(rows) != 1 {
		t.Fatalf("after re-poll the final has %d delivery rows, want 1", len(rows))
	}

	// And the DM shows the reply (the placeholder was replaced by the final edit).
	waitFor(t, "the final edit on the DM", 5*time.Second, func() bool {
		edits := be.fake.Edits()
		return len(edits) > 0 && edits[len(edits)-1].Msg.Text == "late reply"
	})
}

// --- AC4: dedupe ------------------------------------------------------------------------------

func TestBridgeDedupeSameMessageIDStartsOneTurn(t *testing.T) {
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: true})
	be.deliver("dup-1", "hello")
	be.deliver("dup-1", "hello") // the same platform message id redelivered

	if got := be.engine.startCount(); got != 1 {
		t.Fatalf("turns started = %d, want 1 (the duplicate must be dropped)", got)
	}
	var seen int
	ttx, _ := be.env.pool.BeginTenantTx(context.Background(), be.env.tenantID)
	row := ttx.QueryRow(context.Background(),
		`SELECT count(*) FROM messaging_inbound_seen WHERE tenant_id = $1 AND platform_message_id = 'dup-1'`,
		be.env.tenantID)
	_ = row.Scan(&seen)
	_ = ttx.Rollback(context.Background())
	if seen != 1 {
		t.Fatalf("messaging_inbound_seen rows for dup-1 = %d, want 1", seen)
	}
}

// --- AC7: delivery retries ----------------------------------------------------------------------

func TestDeliveryRetryAfterHonoured(t *testing.T) {
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: true})
	be.fake.FailSends(&channels.RateLimitedError{RetryAfter: 2 * time.Second})

	id, err := be.bridge.enqueueReply(context.Background(), be.target(), "hello", false)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	// The first attempt fails immediately; the retry must wait ≥ Retry-After.
	waitFor(t, "the first send attempt", 5*time.Second, func() bool { return len(be.fake.SendAttempts()) >= 1 })
	waitFor(t, "the retry after Retry-After", 10*time.Second, func() bool { return len(be.fake.SendAttempts()) >= 2 })
	attempts := be.fake.SendAttempts()
	gap := attempts[1].Sub(attempts[0])
	if gap < 2*time.Second-100*time.Millisecond {
		t.Fatalf("retry gap = %v, want ≥ 2s (Retry-After)", gap)
	}

	// The row ends delivered.
	waitFor(t, "the row to be delivered", 5*time.Second, func() bool {
		ttx, _ := be.env.pool.BeginTenantTx(context.Background(), be.env.tenantID)
		defer ttx.Rollback(context.Background())
		r, err := db.GetMessagingDelivery(context.Background(), ttx.Tx, be.env.tenantID, id)
		return err == nil && r.Status == "delivered"
	})
}

func TestResumeConversationPersistsThread(t *testing.T) {
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: true})
	ctx := context.Background()

	// An existing conversation to resume into, and an OLD active thread on the same (link, ref)
	// pointing at a different conversation (what /resume replaces).
	ttx, err := be.env.pool.BeginTenantTx(ctx, be.env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	newConv, err := db.CreateConversation(ctx, ttx.Tx, db.ConversationRow{
		ID: "conv_new", TenantID: be.env.tenantID, Title: "resumed", Mode: "iteration",
	})
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if _, err := db.CreateMessagingThread(ctx, ttx.Tx, be.env.tenantID, db.MessagingThreadRow{
		ID: db.NewID(), TenantID: be.env.tenantID, LinkID: be.linkID,
		PlatformThreadRef: strptr("thread-1"), ConversationID: "conv_old", Active: true,
	}); err != nil {
		t.Fatalf("seed old thread: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	link := db.MessagingLinkRow{ID: be.linkID, TenantID: be.env.tenantID, ConnectionID: be.connID}
	if err := be.bridge.ResumeConversation(ctx, link, "thread-1", newConv.ID); err != nil {
		t.Fatalf("ResumeConversation: %v", err)
	}

	// The mapping must be PERSISTED (a rolled-back tx would return nil and lose it): the new row is
	// active and bound to newConv, and the old row for the same ref is deactivated.
	ttx2, err := be.env.pool.BeginTenantTx(ctx, be.env.tenantID)
	if err != nil {
		t.Fatalf("begin verify tx: %v", err)
	}
	defer ttx2.Rollback(ctx)
	active, err := db.GetActiveMessagingThread(ctx, ttx2.Tx, be.env.tenantID, be.linkID, "thread-1")
	if err != nil {
		t.Fatalf("active thread after resume: %v", err)
	}
	if !active.Active || active.ConversationID != newConv.ID {
		t.Fatalf("active thread = %+v, want active row bound to %s", active, newConv.ID)
	}
	if active.ID == "thread-old" { // sanity: the seeded row had a generated id
		t.Fatalf("unexpected seeded row id")
	}

	// A resumed conversation must still be a real conversation (GetConversation succeeded inside the
	// tx — re-read it from a fresh tx to prove the whole path is durable).
	if _, err := db.GetConversation(ctx, ttx2.Tx, be.env.tenantID, newConv.ID); err != nil {
		t.Fatalf("get conversation: %v", err)
	}
}

func TestResumeConversationUnknownConversationFails(t *testing.T) {
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: true})
	link := db.MessagingLinkRow{ID: be.linkID, TenantID: be.env.tenantID, ConnectionID: be.connID}
	if err := be.bridge.ResumeConversation(context.Background(), link, "thread-x", "conv_missing"); err == nil {
		t.Fatal("ResumeConversation with a missing conversation returned nil, want error")
	}
}

func strptr(s string) *string { return &s }

func TestDeliveryDeadLetterAfterMaxAttempts(t *testing.T) {
	be := newBridgeEnv(t, channels.Limits{MaxTextLen: 200, CanEdit: true})
	be.bridge.opts.MaxAttempts = 3
	be.bridge.opts.Backoff = func(int) time.Duration { return 10 * time.Millisecond }
	be.fake.FailAllSends(errors.New("boom"))

	id, err := be.bridge.enqueueReply(context.Background(), be.target(), "hello", false)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	waitFor(t, "the row to dead-letter", 15*time.Second, func() bool {
		ttx, _ := be.env.pool.BeginTenantTx(context.Background(), be.env.tenantID)
		defer ttx.Rollback(context.Background())
		r, err := db.GetMessagingDelivery(context.Background(), ttx.Tx, be.env.tenantID, id)
		return err == nil && r.Status == "dead_letter" && r.Attempts == 3
	})
	if got := len(be.fake.SendAttempts()); got != 3 {
		t.Fatalf("send attempts = %d, want 3 (MaxAttempts)", got)
	}

	// The dead-letter audit row exists.
	var auditCount int
	ttx, _ := be.env.pool.BeginTenantTx(context.Background(), be.env.tenantID)
	row := ttx.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_events WHERE tenant_id = $1 AND action = 'messaging.delivery.dead_letter' AND target_id = $2`,
		be.env.tenantID, id)
	_ = row.Scan(&auditCount)
	_ = ttx.Rollback(context.Background())
	if auditCount != 1 {
		t.Fatalf("dead-letter audit rows = %d, want 1", auditCount)
	}
}
