// channel_bridge_db_test.go — the end-to-end bridge tests through the REAL Ask turn engine
// (Messaging epic, task 3): AC1 (DM "hello" creates a conversation with the link's default
// project/mode, starts a turn, posts the persisted final reply), AC5 (mid-turn message rides the
// existing follow-up path) and AC8 (the conversation is visible and continuable in the web Ask
// view). Skipped unless ORCHICON_TEST_DSN is set.
package askorchicon

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/messaging"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// The bridge lives in internal/messaging and defines the TurnEngine interface; the production
// wiring (api.go) passes *Service where that interface is required. Assert it here so the wiring
// cannot silently break (the plan keeps messaging from importing askorchicon).
var _ messaging.TurnEngine = (*Service)(nil)

// bridgeFixture is one AC1/AC5/AC8 test world: pool + real Service on the fake session client, a
// seeded project/connection/identity/link, a FakeConnector as the outbound, and a running bridge.
type bridgeFixture struct {
	pool     *db.Pool
	svc      *Service
	client   *fakeSessionClient
	fake     *channeltest.FakeConnector
	bridge   *messaging.Bridge
	project  db.ProjectRow
	link     db.MessagingLinkRow
	connID   string
	identity string
}

func newBridgeFixture(t *testing.T) *bridgeFixture {
	t.Helper()
	pool := chatDBTestPool(t)
	client := &fakeSessionClient{}
	svc := newChatService(t, pool, client)
	ctx := context.Background()

	// Project (the link's default home).
	ttx, err := pool.BeginTenantTx(ctx, "tnt_dev")
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	project, err := db.CreateProject(ctx, ttx.Tx, db.ProjectRow{
		ID: db.NewID(), TenantID: "tnt_dev", Name: "Bridge test project",
		Slug: "bridge-test-" + strings.ToLower(db.NewID()), Status: "active", Goals: []byte("[]"),
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("create project: %v", err)
	}
	conn, err := db.CreateMessagingConnection(ctx, ttx.Tx, "tnt_dev", db.MessagingConnectionRow{
		ID: "conn_" + db.NewID(), TenantID: "tnt_dev", Kind: channels.KindSlack,
		DisplayName: "bridge-test", Enabled: false,
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("create connection: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	identity := "idn_" + db.NewID()
	if _, err := pool.Pool.Exec(ctx,
		`INSERT INTO identities (id, tenant_id, subject, display_name) VALUES ($1,$2,$3,$4)`,
		identity, "tnt_dev", "subject-"+identity, "bridge tester"); err != nil {
		t.Fatalf("seed identity: %v", err)
	}

	ttx, err = pool.BeginTenantTx(ctx, "tnt_dev")
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	modelRef := askTestModelRef
	link, err := db.CreateMessagingLink(ctx, ttx.Tx, "tnt_dev", db.MessagingLinkRow{
		ID: "lnk_" + db.NewID(), TenantID: "tnt_dev", ConnectionID: conn.ID,
		PlatformUserID: "U_BRIDGE", PlatformDMRef: "D_BRIDGE",
		PlatformDisplayName: "bridge tester", OrchiconUserID: identity,
		DefaultProjectID: project.ID, DefaultMode: "iteration",
		DefaultModelRef: &modelRef,
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("create link: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// Cleanup: everything this fixture wrote (connections cascade to links/threads/seen/deliveries).
	t.Cleanup(func() {
		cttx, cerr := pool.BeginTenantTx(context.Background(), "tnt_dev")
		if cerr != nil {
			return
		}
		_, _ = cttlExec(cttx, `DELETE FROM audit_events WHERE tenant_id = 'tnt_dev' AND action LIKE 'messaging.%' OR (tenant_id = 'tnt_dev' AND target_type = 'conversation')`)
		_, _ = cttlExec(cttx, `DELETE FROM ask_orchicon_messages WHERE tenant_id = 'tnt_dev' AND conversation_id IN (SELECT conversation_id FROM messaging_threads WHERE tenant_id = 'tnt_dev')`)
		_, _ = cttlExec(cttx, `DELETE FROM ask_orchicon_conversations WHERE tenant_id = 'tnt_dev' AND project_id = $1`, project.ID)
		_, _ = cttlExec(cttx, `DELETE FROM messaging_connections WHERE tenant_id = 'tnt_dev' AND id = $1`, conn.ID)
		_, _ = cttlExec(cttx, `DELETE FROM projects WHERE tenant_id = 'tnt_dev' AND id = $1`, project.ID)
		_ = cttlCommit(cttx)
		_, _ = pool.Pool.Exec(context.Background(), `DELETE FROM identities WHERE tenant_id = 'tnt_dev' AND id = $1`, identity)
	})

	fake := channeltest.NewFakeConnector(channeltest.DefaultLimits)
	bridge := messaging.NewBridge(messaging.BridgeOptions{
		Pool: pool, Engine: svc, Control: svc, Log: slog.Default(),
		Outbound:       func(string) (channels.Connector, bool) { return fake, true },
		WorkerInterval: 20 * time.Millisecond,
		PollInterval:   100 * time.Millisecond,
		TenantsOnly:    []string{"tnt_dev"},
		// Task 5/11: a fixed test key so the cards' signed buttons verify in tests (the production
		// wiring derives it from the secrets KEK).
		ButtonKey: []byte("askorchicon-channel-bridge-test-key"),
	})
	runCtx, cancel := context.WithCancel(context.Background())
	go bridge.Run(runCtx)
	t.Cleanup(cancel)

	return &bridgeFixture{pool: pool, svc: svc, client: client, fake: fake, bridge: bridge, project: project, link: link, connID: conn.ID, identity: identity}
}

func cttlExec(ttx *db.TenantTx, q string, args ...any) (int64, error) {
	tag, err := ttx.Exec(context.Background(), q, args...)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func cttlCommit(ttx *db.TenantTx) error { return ttx.Commit(context.Background()) }

// actingAs returns the gatekeeper's acting-as ctx shape for the fixture's link.
func (f *bridgeFixture) actingAs() context.Context {
	ctx := auth.WithIdentity(context.Background(), auth.ResolvedIdentity{
		IdentityID:   f.identity,
		TenantID:     "tnt_dev",
		Subject:      "subject-" + f.identity,
		Entitlements: []string{"*"},
		IsAdmin:      true,
		AuthMethod:   "messaging",
	})
	ctx = tenant.WithID(ctx, "tnt_dev")
	return messaging.WithLink(ctx, messaging.LinkInfo{
		LinkID: f.link.ID, ConnectionID: f.connID, PlatformUserID: "U_BRIDGE", ChatRef: "D_BRIDGE",
	})
}

func (f *bridgeFixture) deliver(t *testing.T, messageID, text string) {
	t.Helper()
	if err := f.bridge.Deliver(f.actingAs(), channels.InboundEvent{
		Kind: channels.EventMessage, ConnectionID: f.connID,
		PlatformUserID: "U_BRIDGE", ChatRef: "D_BRIDGE", ChatKind: channels.ChatDM,
		MessageID: messageID, Text: text,
	}); err != nil {
		t.Fatalf("bridge deliver: %v", err)
	}
}

// threadFor loads the fixture link's active thread row.
func (f *bridgeFixture) threadFor(t *testing.T, threadRef string) db.MessagingThreadRow {
	t.Helper()
	ctx := context.Background()
	ttx, err := f.pool.BeginTenantTx(ctx, "tnt_dev")
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	row, err := db.GetActiveMessagingThread(ctx, ttx.Tx, "tnt_dev", f.link.ID, threadRef)
	if err != nil {
		t.Fatalf("active thread: %v", err)
	}
	return row
}

func (f *bridgeFixture) sentTexts() []string {
	var out []string
	for _, m := range f.fake.Sent() {
		out = append(out, m.Text)
	}
	return out
}

// TestBridgeDMHelloCreatesConversationAndPostsFinalReply is AC1 (+ AC8): a linked DM "hello"
// creates a conversation with the link's default project and mode, starts a turn, and posts the
// persisted final reply text; the conversation is listed by the web Ask view and continuable.
func TestBridgeDMHelloCreatesConversationAndPostsFinalReply(t *testing.T) {
	f := newBridgeFixture(t)
	client := f.client

	f.deliver(t, "m1", "hello")

	// The turn reached the model.
	waitForSend(t, client, 1)
	sid := "ses_1"
	client.sub.feed(busText(sid, "Hello from the bridge"))
	client.sub.feed(busIdle(sid))

	// The thread → conversation mapping exists with the link's default project and mode.
	thread := f.threadFor(t, "")
	if thread.ConversationID == "" {
		t.Fatal("thread maps to an empty conversation")
	}
	ctx := context.Background()
	ttx, err := f.pool.BeginTenantTx(ctx, "tnt_dev")
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	conv, err := db.GetConversation(ctx, ttx.Tx, "tnt_dev", thread.ConversationID)
	if err != nil {
		t.Fatalf("load conversation: %v", err)
	}
	if conv.ProjectID != f.project.ID {
		t.Errorf("conversation project = %q, want the link default %q", conv.ProjectID, f.project.ID)
	}
	if conv.Mode != "iteration" {
		t.Errorf("conversation mode = %q, want %q", conv.Mode, "iteration")
	}
	if conv.Title != "Slack DM: hello" {
		t.Errorf("conversation title = %q, want %q", conv.Title, "Slack DM: hello")
	}

	// The durable final: the persisted assistant message, delivered to the DM. Persistence is
	// asynchronous (the collector finalizes after idle), so poll for the row.
	deadlineF := time.After(15 * time.Second)
	var final db.MessageRow
	for {
		final = lastAssistantOrZero(t, f.pool, thread.ConversationID)
		if final.ID != "" {
			break
		}
		select {
		case <-deadlineF:
			t.Fatal("no persisted assistant reply")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if strings.TrimSpace(final.Content) != "Hello from the bridge" {
		t.Fatalf("persisted reply = %q, want %q", final.Content, "Hello from the bridge")
	}
	var meta map[string]any
	_ = json.Unmarshal(final.Metadata, &meta)
	if isFinal, _ := meta["final"].(bool); !isFinal {
		t.Fatalf("persisted reply lacks the final marker: %v", meta)
	}

	// The placeholder was replaced by the final (the last edit targets it) — the DM shows the reply.
	// Delivery is asynchronous (the worker loop ticks), so wait for the final edit.
	deadline := time.After(15 * time.Second)
	var edits []channeltest.Edited
	for {
		edits = f.fake.Edits()
		if len(edits) > 0 && edits[len(edits)-1].Msg.Text == final.Content {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("the placeholder was never replaced by the final reply; edits = %d, sent = %v", len(edits), f.sentTexts())
		case <-time.After(20 * time.Millisecond):
		}
	}

	// AC8: the same conversation is visible in the web Ask view's list…
	listCtx := f.actingAs()
	resp, err := f.svc.ListConversations(listCtx, connect.NewRequest(&apiv1.ListConversationsRequest{PageSize: 100}))
	if err != nil {
		t.Fatalf("list conversations: %v", err)
	}
	found := false
	for _, c := range resp.Msg.Conversations {
		if c.Id == thread.ConversationID {
			found = true
		}
	}
	if !found {
		t.Fatalf("conversation %s not in ListConversations", thread.ConversationID)
	}

	// …and continuable from the web path (a second turn on the same conversation).
	waitForSend(t, client, 1)
	_, _, _, err = f.svc.startConversationTurn(listCtx, "tnt_dev", thread.ConversationID, "again", nil)
	if err != nil {
		t.Fatalf("continue conversation from the web path: %v", err)
	}
	waitForSend(t, client, 2)
	client.sub.feed(busText("ses_1", "second reply"))
	client.sub.feed(busIdle("ses_1"))
	// The reply persists asynchronously after idle; wait for it.
	deadline2 := time.After(15 * time.Second)
	var second db.MessageRow
	for {
		second = lastAssistantAfterOrZero(t, f.pool, thread.ConversationID, final.ID)
		if second.ID != "" {
			break
		}
		select {
		case <-deadline2:
			t.Fatal("the continued turn produced no new assistant message")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if strings.TrimSpace(second.Content) != "second reply" {
		t.Errorf("continued reply = %q, want %q", second.Content, "second reply")
	}
}

// lastAssistantAfterOrZero is lastAssistantOrZero restricted to rows after afterID: the zero row
// when only a mid-turn partial (or nothing) is there yet.
func lastAssistantAfterOrZero(t *testing.T, pool *db.Pool, convID, afterID string) db.MessageRow {
	t.Helper()
	msgs := listMessages(t, pool, convID)
	for _, m := range msgs {
		if m.Role != "assistant" || m.ID == afterID || strings.TrimSpace(m.Content) == "" {
			continue
		}
		var meta map[string]any
		_ = json.Unmarshal(m.Metadata, &meta)
		if isFinal, _ := meta["final"].(bool); isFinal {
			return m
		}
	}
	return db.MessageRow{}
}

// lastAssistantOrZero returns the conversation's newest FINALIZED assistant row (metadata carries
// final=true), or the zero row while only a mid-turn partial exists — the partial has non-empty
// content too, so "non-empty" alone is not enough to identify the durable reply.
func lastAssistantOrZero(t *testing.T, pool *db.Pool, convID string) db.MessageRow {
	t.Helper()
	msgs := listMessages(t, pool, convID)
	for _, m := range msgs {
		if m.Role != "assistant" || strings.TrimSpace(m.Content) == "" {
			continue
		}
		var meta map[string]any
		_ = json.Unmarshal(m.Metadata, &meta)
		if isFinal, _ := meta["final"].(bool); isFinal {
			return m
		}
	}
	return db.MessageRow{}
}

// TestBridgeMidTurnMessageUsesFollowUpPath is AC5: a message sent while a turn is running goes
// through the EXISTING follow-up path — the user gets the "Queued" notice and the next turn answers
// it (the plain fakeSessionClient does not queue prompts, so it is the native-bridge queueFollowUp
// route, exactly like a web mid-turn send on this adapter).
func TestBridgeMidTurnMessageUsesFollowUpPath(t *testing.T) {
	f := newBridgeFixture(t)
	client := f.client

	f.deliver(t, "m1", "first question")
	waitForSend(t, client, 1)

	// Turn 1 is still running (no idle fed). The mid-turn message must ride the follow-up path.
	f.deliver(t, "m2", "and also")

	// The thread exists; the queued notice must reach the DM.
	thread := f.threadFor(t, "")
	deadline := time.After(10 * time.Second)
	for {
		queued := false
		for _, txt := range f.sentTexts() {
			if txt == messaging.NoticeQueued {
				queued = true
			}
		}
		if queued {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("the Queued notice was never sent; sent = %v", f.sentTexts())
		case <-time.After(20 * time.Millisecond):
		}
	}

	// It went through the existing queue, not a parallel one.
	if !f.svc.followUps.has(thread.ConversationID) {
		t.Fatalf("mid-turn message did not ride the follow-up queue (conversation %s)", thread.ConversationID)
	}

	// Finish turn 1: the collector finalizes and the held message starts its own turn.
	client.sub.feed(busText("ses_1", "first answer"))
	client.sub.feed(busIdle("ses_1"))
	waitForSend(t, client, 2)
	client.sub.feed(busText("ses_1", "answer-2"))
	client.sub.feed(busIdle("ses_1"))

	// The follow-up turn's reply reaches the DM (the poller mirrors it — the bridge attached no
	// watcher to a follow-up turn).
	deadline = time.After(15 * time.Second)
	for {
		done := false
		for _, txt := range f.sentTexts() {
			if txt == "answer-2" {
				done = true
			}
		}
		edits := f.fake.Edits()
		for _, e := range edits {
			if e.Msg.Text == "answer-2" {
				done = true
			}
		}
		if done {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("the follow-up reply never reached the DM; sent = %v", f.sentTexts())
		case <-time.After(25 * time.Millisecond):
		}
	}
}
