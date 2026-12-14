// channel_bridge_commands_db_test.go — DB-backed slash-command tests against the REAL
// askorchicon.Service (Messaging epic, task 6/11): AC2 (/mode applies from the next turn),
// AC5 (/model Use → /status shows the source conversation), AC7 (/fullsend lifecycle with a
// fake clock + a simulated restart sweeper), AC8 (/stop aborts the running turn through the
// same RPC the web client uses). Skipped unless ORCHICON_TEST_DSN is set.
package askorchicon

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/messaging"
	"github.com/beardedparrott/orchicon/internal/modelcatalog"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// --- catalog fakes for /model -------------------------------------------------

type cmdGW struct{}

func (cmdGW) ListAdapterKinds(context.Context, *connect.Request[apiv1.ListAdapterKindsRequest]) (*connect.Response[apiv1.ListAdapterKindsResponse], error) {
	return connect.NewResponse(&apiv1.ListAdapterKindsResponse{
		AdapterKinds: []string{"orchicon"}, AskCapableKinds: []string{"orchicon"},
	}), nil
}
func (cmdGW) ListProviders(context.Context, *connect.Request[apiv1.ListProvidersRequest]) (*connect.Response[apiv1.ListProvidersResponse], error) {
	return connect.NewResponse(&apiv1.ListProvidersResponse{Providers: []*apiv1.AIProvider{
		{Id: "deepseek", Name: "DeepSeek"},
	}}), nil
}
func (cmdGW) ListOpenCodeModels(context.Context, *connect.Request[apiv1.ListOpenCodeModelsRequest]) (*connect.Response[apiv1.ListOpenCodeModelsResponse], error) {
	return connect.NewResponse(&apiv1.ListOpenCodeModelsResponse{}), nil
}

type cmdProv struct{}

func (cmdProv) ListProviders(context.Context, *connect.Request[apiv1.ProviderListRequest]) (*connect.Response[apiv1.ProviderListResponse], error) {
	return connect.NewResponse(&apiv1.ProviderListResponse{Providers: []*apiv1.ProviderEntry{
		{Id: "deepseek", DisplayName: "DeepSeek", Enabled: true},
	}}), nil
}

func (cmdProv) ListProviderModels(context.Context, *connect.Request[apiv1.ProviderModelsRequest]) (*connect.Response[apiv1.ProviderModelsResponse], error) {
	return connect.NewResponse(&apiv1.ProviderModelsResponse{Models: []*apiv1.ProviderModel{
		{Id: "deepseek-test", Visible: true, Context: 200000},
	}}), nil
}

// --- fixture ------------------------------------------------------------------

type cmdFixture struct {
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

type cmdFixtureOpts struct {
	catalog *modelcatalog.Catalog
	now     func() time.Time
}

func newCmdFixture(t *testing.T, o cmdFixtureOpts) *cmdFixture {
	t.Helper()
	pool := chatDBTestPool(t)
	client := &fakeSessionClient{}
	svc := newChatService(t, pool, client)
	ctx := context.Background()

	ttx, err := pool.BeginTenantTx(ctx, "tnt_dev")
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	project, err := db.CreateProject(ctx, ttx.Tx, db.ProjectRow{
		ID: db.NewID(), TenantID: "tnt_dev", Name: "Cmd test project",
		Slug: "cmd-test-" + strings.ToLower(db.NewID()), Status: "active", Goals: []byte("[]"),
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("create project: %v", err)
	}
	conn, err := db.CreateMessagingConnection(ctx, ttx.Tx, "tnt_dev", db.MessagingConnectionRow{
		ID: "conn_" + db.NewID(), TenantID: "tnt_dev", Kind: channels.KindSlack,
		DisplayName: "cmd-test", Enabled: false,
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
		identity, "tnt_dev", "subject-"+identity, "cmd tester"); err != nil {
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
		PlatformDisplayName: "cmd tester", OrchiconUserID: identity,
		DefaultProjectID: project.ID, DefaultMode: "",
		DefaultModelRef:  &modelRef, FullsendTTLSeconds: 3600,
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("create link: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	t.Cleanup(func() {
		cttx, cerr := pool.BeginTenantTx(context.Background(), "tnt_dev")
		if cerr != nil {
			return
		}
		_, _ = cttlExec(cttx, `DELETE FROM messaging_fullsend_grants WHERE tenant_id = 'tnt_dev' AND conversation_id IN (SELECT id FROM ask_orchicon_conversations WHERE tenant_id = 'tnt_dev' AND project_id = $1)`, project.ID)
		_, _ = cttlExec(cttx, `DELETE FROM audit_events WHERE tenant_id = 'tnt_dev' AND action LIKE 'messaging.%' OR (tenant_id = 'tnt_dev' AND target_type = 'conversation')`)
		_, _ = cttlExec(cttx, `DELETE FROM ask_orchicon_messages WHERE tenant_id = 'tnt_dev' AND conversation_id IN (SELECT conversation_id FROM messaging_threads WHERE tenant_id = 'tnt_dev')`)
		_, _ = cttlExec(cttx, `DELETE FROM ask_orchicon_conversations WHERE tenant_id = 'tnt_dev' AND project_id = $1`, project.ID)
		_, _ = cttlExec(cttx, `DELETE FROM messaging_connections WHERE tenant_id = 'tnt_dev' AND id = $1`, conn.ID)
		_, _ = cttlExec(cttx, `DELETE FROM projects WHERE tenant_id = 'tnt_dev' AND id = $1`, project.ID)
		_ = cttlCommit(cttx)
		_, _ = pool.Pool.Exec(context.Background(), `DELETE FROM identities WHERE tenant_id = 'tnt_dev' AND id = $1`, identity)
	})

	fake := channeltest.NewFakeConnector(channeltest.DefaultLimits)
	opts := messaging.BridgeOptions{
		Pool: pool, Engine: svc, Control: svc, Log: slog.Default(),
		Outbound:       func(string) (channels.Connector, bool) { return fake, true },
		WorkerInterval: 20 * time.Millisecond,
		PollInterval:   100 * time.Millisecond,
		TenantsOnly:    []string{"tnt_dev"},
		ButtonKey:      []byte("askorchicon-channel-bridge-test-key"),
	}
	if o.catalog != nil {
		opts.Catalog = o.catalog
	}
	if o.now != nil {
		opts.Now = o.now
	}
	bridge := messaging.NewBridge(opts)
	runCtx, cancel := context.WithCancel(context.Background())
	go bridge.Run(runCtx)
	t.Cleanup(cancel)

	return &cmdFixture{pool: pool, svc: svc, client: client, fake: fake, bridge: bridge, project: project, link: link, connID: conn.ID, identity: identity}
}

func (fx *cmdFixture) ctxFor(ents []string, admin bool) context.Context {
	ctx := auth.WithIdentity(context.Background(), auth.ResolvedIdentity{
		IdentityID:   fx.identity,
		TenantID:     "tnt_dev",
		Subject:      "subject-" + fx.identity,
		Entitlements: ents,
		IsAdmin:      admin,
		AuthMethod:   "messaging",
	})
	ctx = tenant.WithID(ctx, "tnt_dev")
	return messaging.WithLink(ctx, messaging.LinkInfo{
		LinkID: fx.link.ID, ConnectionID: fx.connID, PlatformUserID: "U_BRIDGE", ChatRef: "D_BRIDGE",
	})
}

func (fx *cmdFixture) actingAs() context.Context { return fx.ctxFor([]string{"*"}, true) }

func (fx *cmdFixture) deliverEvent(t *testing.T, ev channels.InboundEvent) {
	t.Helper()
	if err := fx.bridge.Deliver(fx.actingAs(), ev); err != nil {
		t.Fatalf("bridge deliver: %v", err)
	}
}

func (fx *cmdFixture) deliverCmd(t *testing.T, messageID, cmdName, text string) {
	t.Helper()
	fx.deliverEvent(t, channels.InboundEvent{
		Kind: channels.EventCommand, ConnectionID: fx.connID,
		PlatformUserID: "U_BRIDGE", ChatRef: "D_BRIDGE", ChatKind: channels.ChatDM,
		MessageID: messageID, Command: cmdName, Text: text,
	})
}

func (fx *cmdFixture) deliverText(t *testing.T, messageID, text string) {
	t.Helper()
	fx.deliverEvent(t, channels.InboundEvent{
		Kind: channels.EventMessage, ConnectionID: fx.connID,
		PlatformUserID: "U_BRIDGE", ChatRef: "D_BRIDGE", ChatKind: channels.ChatDM,
		MessageID: messageID, Text: text,
	})
}

func (fx *cmdFixture) activeConvID(t *testing.T) string {
	t.Helper()
	ttx, err := fx.pool.BeginTenantTx(context.Background(), "tnt_dev")
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(context.Background())
	thread, err := db.GetActiveMessagingThread(context.Background(), ttx.Tx, "tnt_dev", fx.link.ID, "")
	if err != nil {
		t.Fatalf("active thread: %v", err)
	}
	return thread.ConversationID
}

func (fx *cmdFixture) convRow(t *testing.T, convID string) db.ConversationRow {
	t.Helper()
	ttx, err := fx.pool.BeginTenantTx(context.Background(), "tnt_dev")
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(context.Background())
	row, err := db.GetConversation(context.Background(), ttx.Tx, "tnt_dev", convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	return row
}

func (fx *cmdFixture) sentHas(t *testing.T, sub string) bool {
	t.Helper()
	for _, m := range fx.fake.Sent() {
		if strings.Contains(m.Text, sub) {
			return true
		}
	}
	return false
}

func cmdWait(t *testing.T, what string, d time.Duration, cond func() bool) {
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

// --- AC2: /mode ----------------------------------------------------------------

// TestModeCommandAppliesToNextTurn asserts /mode (native and plain-text forms) changes the
// conversation's mode through the existing RPC, audits it with source=messaging, and the NEXT
// turn runs under the new mode (askmode.ModeFromContext at the send boundary).
func TestModeCommandAppliesToNextTurn(t *testing.T) {
	fx := newCmdFixture(t, cmdFixtureOpts{})

	// Native command form: /mode quick → quick_work.
	fx.deliverCmd(t, "mode-c1", "mode", "quick")
	cmdWait(t, "mode set reply", 3*time.Second, func() bool { return fx.sentHas(t, "Mode set to quick_work") })

	convID := fx.activeConvID(t)
	if got := fx.convRow(t, convID).Mode; got != "quick_work" {
		t.Fatalf("conversation mode = %q, want quick_work", got)
	}

	// The change is audited with source=messaging.
	rows, err := fx.pool.ListAuditEvents(context.Background(), "tnt_dev", "conversation.mode_changed", "", "conversation", convID, "", 100, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("no conversation.mode_changed audit row")
	}
	if !strings.Contains(string(rows[0].After), `"source":"messaging"`) && !strings.Contains(string(rows[0].After), `"source": "messaging"`) {
		t.Fatalf("mode_changed audit After lacks source=messaging: %s", rows[0].After)
	}

	// Plain-text form: /mode iteration.
	fx.deliverText(t, "mode-c2", "/mode iteration")
	cmdWait(t, "iteration set reply", 3*time.Second, func() bool { return fx.sentHas(t, "Mode set to iteration") })
	if got := fx.convRow(t, convID).Mode; got != "iteration" {
		t.Fatalf("conversation mode = %q, want iteration", got)
	}

	// The NEXT turn runs under iteration: the mode rides the send context.
	fx.deliverText(t, "mode-c3", "hello there")
	cmdWait(t, "turn send", 10*time.Second, func() bool {
		fx.client.mu.Lock()
		defer fx.client.mu.Unlock()
		return len(fx.client.sendModes) > 0
	})
	fx.client.mu.Lock()
	mode := fx.client.sendModes[len(fx.client.sendModes)-1]
	fx.client.mu.Unlock()
	if mode != "iteration" {
		t.Fatalf("turn ran under mode %q, want iteration", mode)
	}
}

// --- AC5: /model use + /status --------------------------------------------------

func TestModelUseThenStatus(t *testing.T) {
	cat := modelcatalog.New(cmdGW{}, cmdProv{}, modelcatalog.Options{})
	fx := newCmdFixture(t, cmdFixtureOpts{catalog: cat})

	fx.deliverText(t, "use-c1", "/model orchicon/deepseek/deepseek-test")
	cmdWait(t, "model set reply", 5*time.Second, func() bool { return fx.sentHas(t, "Model set to orchicon/deepseek/deepseek-test") })

	convID := fx.activeConvID(t)
	if got := fx.convRow(t, convID).ModelRef; got != "orchicon/deepseek/deepseek-test" {
		t.Fatalf("conversation model_ref = %q, want the used ref", got)
	}

	fx.deliverText(t, "use-c2", "/status")
	cmdWait(t, "status reply", 5*time.Second, func() bool { return fx.sentHas(t, "(conversation)") })
}

// --- AC7: /fullsend lifecycle ---------------------------------------------------

func TestFullsendCommandLifecycle(t *testing.T) {
	fixedNow := time.Unix(1700000000, 0)
	fx := newCmdFixture(t, cmdFixtureOpts{now: func() time.Time { return fixedNow }})

	// (1) A user WITHOUT channel:fullsend is refused, and nothing is enabled.
	noEntCtx := fx.ctxFor(nil, false)
	if err := fx.bridge.Deliver(noEntCtx, channels.InboundEvent{
		Kind: channels.EventCommand, ConnectionID: fx.connID,
		PlatformUserID: "U_BRIDGE", ChatRef: "D_BRIDGE", ChatKind: channels.ChatDM,
		MessageID: "fs-1", Command: "fullsend", Text: "on",
	}); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	cmdWait(t, "refusal reply", 3*time.Second, func() bool { return fx.sentHas(t, "You don't have permission to enable fullsend") })

	// (2) An admin gets a signed Confirm button; confirming enables fullsend with
	// expires_at = now + link TTL.
	fx.deliverCmd(t, "fs-2", "fullsend", "on")
	var confirmPayload []byte
	cmdWait(t, "confirm button", 3*time.Second, func() bool {
		for _, m := range fx.fake.Sent() {
			for _, b := range m.Buttons {
				if b.Label == "Confirm" {
					confirmPayload = b.Payload
				}
			}
		}
		return confirmPayload != nil
	})

	convID := fx.activeConvID(t)
	fx.deliverEvent(t, channels.InboundEvent{
		Kind: channels.EventButton, ConnectionID: fx.connID,
		PlatformUserID: "U_BRIDGE", ChatRef: "D_BRIDGE", ChatKind: channels.ChatDM,
		MessageID: "fs-click-1", ButtonPayload: confirmPayload,
	})
	cmdWait(t, "confirm reply", 5*time.Second, func() bool { return fx.sentHas(t, "Fullsend on until") })

	if !fx.convRow(t, convID).Fullsend {
		t.Fatal("conversation fullsend is false after confirm")
	}
	if !fx.svc.isFullsendEnabled(tenant.WithID(context.Background(), "tnt_dev"), convID) {
		t.Fatal("service fullsend cache is off after confirm")
	}

	ttx, err := fx.pool.BeginTenantTx(context.Background(), "tnt_dev")
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	grant, gerr := db.GetMessagingFullsendGrant(context.Background(), ttx.Tx, "tnt_dev", convID)
	_ = ttx.Rollback(context.Background())
	if gerr != nil {
		t.Fatalf("grant row: %v", gerr)
	}
	wantExpiry := fixedNow.Add(time.Duration(fx.link.FullsendTTLSeconds) * time.Second)
	if !grant.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("grant expires_at = %v, want %v", grant.ExpiresAt, wantExpiry)
	}

	if n, err := fx.pool.ListAuditEvents(context.Background(), "tnt_dev", "conversation.fullsend_enabled", "", "conversation", convID, "", 100, time.Time{}, time.Time{}); err != nil || len(n) == 0 {
		t.Fatalf("fullsend_enabled audit rows: %d (%v)", len(n), err)
	}

	// (3) SIMULATED RESTART: a second bridge with a fresh service and the clock advanced past the
	// TTL. The sweeper must turn fullsend off, read expiry from the DB, post the expiry notice and
	// audit it — surviving the restart.
	svc2 := newChatService(t, fx.pool, &fakeSessionClient{})
	fake2 := channeltest.NewFakeConnector(channeltest.DefaultLimits)
	b2 := messaging.NewBridge(messaging.BridgeOptions{
		Pool: fx.pool, Engine: svc2, Control: svc2, Log: slog.Default(),
		Outbound:       func(string) (channels.Connector, bool) { return fake2, true },
		WorkerInterval: 20 * time.Millisecond,
		PollInterval:   100 * time.Millisecond,
		TenantsOnly:    []string{"tnt_dev"},
		ButtonKey:      []byte("askorchicon-channel-bridge-test-key"),
		Now:            func() time.Time { return fixedNow.Add(time.Duration(fx.link.FullsendTTLSeconds+60) * time.Second) },
	})
	if n := b2.SweepFullsendOnce(context.Background()); n != 1 {
		t.Fatalf("SweepFullsendOnce expired %d conversations, want 1", n)
	}

	if fx.convRow(t, convID).Fullsend {
		t.Fatal("conversation fullsend still true after the expiry sweep")
	}
	if svc2.isFullsendEnabled(tenant.WithID(context.Background(), "tnt_dev"), convID) {
		t.Fatal("fresh service's fullsend cache says on after the sweep")
	}

	ttx, err = fx.pool.BeginTenantTx(context.Background(), "tnt_dev")
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	_, gerr = db.GetMessagingFullsendGrant(context.Background(), ttx.Tx, "tnt_dev", convID)
	_ = ttx.Rollback(context.Background())
	if gerr == nil {
		t.Fatal("grant row still present after the expiry sweep")
	}

	cmdWait(t, "expiry notice delivery", 3*time.Second, func() bool {
		var found bool
		rows, qerr := fx.pool.Pool.Query(context.Background(),
			`SELECT payload->>'text' FROM messaging_deliveries WHERE tenant_id = 'tnt_dev' AND kind = 'reply'`)
		if qerr != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			var txt string
			if rows.Scan(&txt) == nil && strings.Contains(txt, "Fullsend expired") {
				found = true
			}
		}
		return found
	})

	rows, err := fx.pool.ListAuditEvents(context.Background(), "tnt_dev", "conversation.fullsend_expired", "", "conversation", convID, "", 100, time.Time{}, time.Time{})
	if err != nil || len(rows) == 0 {
		t.Fatalf("fullsend_expired audit rows: %d (%v)", len(rows), err)
	}
	if !strings.Contains(string(rows[0].After), "messaging") {
		t.Fatalf("fullsend_expired audit lacks source=messaging: %s", rows[0].After)
	}
}

// --- AC8: /stop ------------------------------------------------------------------

// TestStopCommandAbortsTurn starts a turn whose session send blocks, sends /stop, and asserts the
// turn is aborted through the SAME RPC path the web client uses: the serve session is aborted, the
// turn stops being running, and the persisted assistant row carries the deliberate user-stop.
func TestStopCommandAbortsTurn(t *testing.T) {
	fx := newCmdFixture(t, cmdFixtureOpts{})
	fx.client.sendGate = make(chan struct{})

	fx.deliverText(t, "stop-c1", "long running request")
	cmdWait(t, "turn send to be in flight", 10*time.Second, func() bool {
		fx.client.mu.Lock()
		defer fx.client.mu.Unlock()
		return len(fx.client.sendCalls) > 0
	})

	convID := fx.activeConvID(t)
	if !fx.svc.TurnRunning(convID) {
		t.Fatal("turn is not running after the first message")
	}

	fx.deliverCmd(t, "stop-c2", "stop", "")
	cmdWait(t, "stopped reply", 3*time.Second, func() bool { return fx.sentHas(t, "Stopped.") })

	// The collector persists the partial reply marked as a deliberate stop, then the registry
	// releases the conversation.
	cmdWait(t, "user-stop persistence", 15*time.Second, func() bool {
		for _, m := range listMessages(t, fx.pool, convID) {
			if m.Role != "assistant" {
				continue
			}
			var meta map[string]any
			if err := json.Unmarshal(m.Metadata, &meta); err != nil {
				continue
			}
			if s, _ := meta["stopped"].(string); s == "Turn stopped by the user." {
				return true
			}
		}
		return false
	})
	cmdWait(t, "turn released", 10*time.Second, func() bool { return !fx.svc.TurnRunning(convID) })

	fx.client.mu.Lock()
	defer fx.client.mu.Unlock()
	var aborted string
	for _, a := range fx.client.aborted {
		aborted = a
	}
	if aborted == "" {
		t.Fatal("AbortConversationSession was never called on the session client")
	}
}
