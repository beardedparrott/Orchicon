package messaging

// selftest_db_test.go — DB-backed RunSelfTest tests (Messaging epic, task 8/11, AC5): the basic
// 4 steps and the full user-step suite, both driven against the REAL Slack connector pointed at
// the fake Slack server (slacktest). The wiring mirrors internal/api/api.go: a real
// channels.Manager with the slack factory registered, the gatekeeper as the first inbound stage,
// and the real bridge (scripted engine) as `next`. Skipped unless ORCHICON_TEST_DSN is set.

import (
	"context"
	"errors"
	"testing"
	"time"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/blobstore"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
	"github.com/beardedparrott/orchicon/internal/channels/slack"
	"github.com/beardedparrott/orchicon/internal/channels/slack/slacktest"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/modelcatalog"
	"github.com/beardedparrott/orchicon/internal/secrets"
)

// selfTestKEK is a fixed 32-byte KEK for the secrets store (secrets.New requires exactly 32).
func selfTestKEK() []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = byte(i + 1)
	}
	return k
}

// selfTestEnv is one RunSelfTest world: a fake Slack server, a real Manager running the real
// connector against it, the gatekeeper + bridge wired exactly as api.go wires them, and a
// connection created THROUGH the service so the credentials land in tenant secrets.
type selfTestEnv struct {
	*msgTestEnv
	srv      *slacktest.Server
	svc      *Service
	mgr      *channels.Manager
	connID   string
	identity string
}

func newSelfTestEnv(t *testing.T, withUserToken bool) *selfTestEnv {
	t.Helper()
	env := newMsgTestEnv(t)
	ctx := context.Background()

	srv := slacktest.New(t)

	identity := env.seedIdentity(t, "selftest operator")
	// The operator needs an admin role: the bridge authorizes turns, mode/model sets and card
	// answers with the same entitlement check an RPC would go through.
	role := env.seedRole(t, "st admin", []string{"*"})
	env.bind(t, identity, role)

	store, err := blobstore.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("blob store: %v", err)
	}
	engine := &scriptEngine{pool: env.pool, tenantID: env.tenantID, deltas: 1, deltaGap: time.Millisecond, final: "the reply"}
	engine.blobs = store

	// The self-test needs the Use click to PERSIST (fakeControl.setConversationModel writes
	// through the real db layer when pool/tenantID are set), so the user.model_turn step can
	// read the selected model back and prove the turn after Use recorded usage on it.
	ctl := &fakeControl{pool: env.pool, tenantID: env.tenantID}
	cat := modelcatalog.New(cmdFakeGW{}, cmdFakeProv{}, modelcatalog.Options{})
	projs := &fakeProjects{projects: []*apiv1.Project{{Id: "proj_alpha", Name: "Bridge Alpha"}}}

	// The gatekeeper is the FIRST inbound stage (api.go's order): unknown senders get one
	// private-bot reply, /link is consumed here, linked users' events reach `next` acting as
	// the pairing user. `next` is the bridge, which the Manager hands events to.
	var mgr *channels.Manager
	var bridge *Bridge
	inbound := NewInbound(env.pool, auth.NewResolver(env.pool),
		func(id string) (channels.Connector, bool) {
			if mgr == nil {
				return nil, false
			}
			return mgr.Connector(id)
		}, discardLog())

	mgr = channels.NewManager(registryWithSlack(srv), channels.ManagerOptions{
		Log: discardLog(),
		Backoff: channels.Backoff{
			Initial: 10 * time.Millisecond,
			Max:     50 * time.Millisecond,
		},
		SinkFor: func(cfg channels.ConnectionConfig) channels.Sink {
			var next channels.Sink = channels.LogSink(discardLog())
			if bridge != nil {
				next = bridge
			}
			return inbound.SinkFor(cfg, next)
		},
		OnStatus: PersistStatus(env.pool, discardLog()),
		Commands: commands.CommandSpecs(),
	})

	bridge = NewBridge(BridgeOptions{
		Pool: env.pool, Engine: engine, Log: discardLog(),
		Outbound:       func(id string) (channels.Connector, bool) { return mgr.Connector(id) },
		WorkerInterval: 20 * time.Millisecond,
		PollInterval:   50 * time.Millisecond,
		TenantsOnly:    []string{env.tenantID},
		Blobs:          store,
		Control:        ctl, Catalog: cat, Projects: projs,
	})
	runCtx, cancel := context.WithCancel(ctx)
	go bridge.Run(runCtx)
	t.Cleanup(func() {
		cancel()
		mgr.StopAll()
	})

	kek := selfTestKEK()
	svc := New(env.pool, secrets.New(env.pool, kek), mgr, discardLog())
	svc.SetSlackOptions(slack.Options{APIURL: srv.URL, Log: discardLog()})
	svc.SetBridge(bridge)

	// Create the connection THROUGH the service so bot/app/(test-user) tokens are stored in
	// tenant secrets and resolveCredentials can read them back — the production path.
	creds := map[string]string{
		"bot_token": slacktest.BotToken,
		"app_token": slacktest.AppToken,
	}
	if withUserToken {
		creds["test_user_token"] = slacktest.UserToken
	}
	resp, err := svc.CreateConnection(env.asCaller(identity), connect.NewRequest(&apiv1.CreateConnectionRequest{
		Kind: channels.KindSlack, DisplayName: "selftest slack", Enabled: true,
		CredentialValues: creds,
	}))
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	connID := resp.Msg.GetConnection().GetId()

	// The operator link the basic steps DM (selfTestTargetLink resolves the caller's own link on
	// this connection; modelPair falls back to its DefaultModelRef for /model list).
	modelRef := "claude/anthropic/claude-x"
	ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := db.CreateMessagingLink(ctx, ttx.Tx, env.tenantID, db.MessagingLinkRow{
		ID: "lnk_" + db.NewID(), TenantID: env.tenantID, ConnectionID: connID,
		PlatformUserID: "U1", PlatformDMRef: "DU1", OrchiconUserID: identity,
		DefaultModelRef: &modelRef,
	}); err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("create operator link: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit link: %v", err)
	}

	// Wait for the socket to be dialed and the Manager to report connected.
	if !srv.WaitConns(5 * time.Second) {
		t.Fatal("the fake Slack server never saw a socket connection")
	}
	waitFor(t, "the connector to report connected", 5*time.Second, func() bool {
		st, ok := mgr.Status(connID)
		return ok && st.State == channels.StateConnected
	})

	return &selfTestEnv{msgTestEnv: env, srv: srv, svc: svc, mgr: mgr, connID: connID, identity: identity}
}

// registryWithSlack registers the real slack factory (pointed at the fake) in a fresh registry.
func registryWithSlack(srv *slacktest.Server) *channels.Registry {
	reg := channels.NewRegistry()
	reg.Register(channels.KindSlack, slack.NewFactory(slack.Options{APIURL: srv.URL, Log: discardLog()}))
	return reg
}

// logSteps prints the step report (the AC5 evidence).
func logSteps(t *testing.T, label string, resp *apiv1.RunSelfTestResponse) {
	t.Helper()
	t.Logf("RunSelfTest %s report (connection %s):", label, "selftest")
	for _, s := range resp.GetSteps() {
		status := "ok"
		switch {
		case s.GetSkipped():
			status = "skipped"
		case !s.GetOk():
			status = "FAIL"
		}
		t.Logf("  step=%-20s status=%-8s duration=%-8s ok=%-5v detail=%s",
			s.GetStep(), status, s.GetDuration().AsDuration(), s.GetOk(), s.GetDetail())
	}
	t.Logf("  overall ok=%v", resp.GetOk())
}

// assertSelfTestReport checks the steps are exactly `want`, in order, all ok and none skipped.
func assertSelfTestReport(t *testing.T, resp *apiv1.RunSelfTestResponse, want []string) {
	t.Helper()
	steps := resp.GetSteps()
	if len(steps) != len(want) {
		t.Fatalf("step count = %d, want %d (got %+v)", len(steps), len(want), steps)
	}
	for i, name := range want {
		s := steps[i]
		if s.GetStep() != name {
			t.Fatalf("step %d = %q, want %q", i, s.GetStep(), name)
		}
		if s.GetSkipped() {
			t.Errorf("step %q was skipped: %s", name, s.GetDetail())
		}
		if !s.GetOk() {
			t.Errorf("step %q failed: %s", name, s.GetDetail())
		}
	}
	if !resp.GetOk() {
		t.Errorf("response ok = false; a step failed")
	}
}

// TestRunSelfTestBasic (AC5, basic): with no test-user token the run executes exactly the 4 basic
// steps — connect, auth.test, dm, button_card — all ok.
func TestRunSelfTestBasic(t *testing.T) {
	st := newSelfTestEnv(t, false)
	ctx := st.asCaller(st.identity)

	resp, err := st.svc.RunSelfTest(ctx, connect.NewRequest(&apiv1.RunSelfTestRequest{
		ConnectionId: st.connID,
	}))
	if err != nil {
		t.Fatalf("RunSelfTest: %v", err)
	}
	logSteps(t, "basic", resp.Msg)

	assertSelfTestReport(t, resp.Msg, []string{"connect", "auth.test", "dm", "button_card"})

	// No credential value may appear anywhere in the response.
	assertNoSecret(t, resp.Msg, slacktest.BotToken, slacktest.AppToken, slacktest.UserToken)

	// The audit row records the pass/fail summary.
	waitFor(t, "the self-test audit row", 5*time.Second, func() bool {
		ttx, _ := st.pool.BeginTenantTx(context.Background(), st.tenantID)
		defer ttx.Rollback(context.Background())
		var n int
		if err := ttx.QueryRow(context.Background(),
			`SELECT count(*) FROM audit_events WHERE tenant_id = $1 AND action = 'messaging.selftest.run'`,
			st.tenantID).Scan(&n); err != nil {
			return false
		}
		return n == 1
	})
}

// TestRunSelfTestUserSteps (AC5, user steps): with a fake test-user token and
// include_user_steps, every listed user step runs ok, and afterwards the test user's link and
// conversations are gone.
func TestRunSelfTestUserSteps(t *testing.T) {
	st := newSelfTestEnv(t, true)
	ctx := st.asCaller(st.identity)

	resp, err := st.svc.RunSelfTest(ctx, connect.NewRequest(&apiv1.RunSelfTestRequest{
		ConnectionId:     st.connID,
		IncludeUserSteps: true,
	}))
	if err != nil {
		t.Fatalf("RunSelfTest: %v", err)
	}
	logSteps(t, "user steps", resp.Msg)

	assertSelfTestReport(t, resp.Msg, []string{
		"connect", "auth.test", "dm", "button_card",
		"user.auth", "user.cleanup_before", "user.link", "user.text", "user.project",
		"user.mode", "user.model", "user.model_turn", "user.image", "user.file", "user.permission",
		"user.alert", "user.cleanup",
	})
	assertNoSecret(t, resp.Msg, slacktest.BotToken, slacktest.AppToken, slacktest.UserToken)

	// AC4: the turn after Use recorded usage against the selected model. The Use click set the
	// conversation's model_ref to the link default (claude/anthropic/claude-x); the scripted
	// engine's turn then wrote a usage_records row carrying that model, and the purge deliberately
	// leaves usage rows in place (only session_id survives the conversation's deletion), so the
	// row must still be queryable after the run.
	var usageModel, usageProvider string
	waitFor(t, "the post-Use usage row", 5*time.Second, func() bool {
		ttx, terr := st.pool.BeginTenantTx(context.Background(), st.tenantID)
		if terr != nil {
			return false
		}
		defer ttx.Rollback(context.Background())
		rows, rerr := db.ListUsageRecords(context.Background(), ttx.Tx, db.ListUsageRecordsFilter{
			TenantID: st.tenantID, PageSize: 50,
		})
		if rerr != nil {
			return false
		}
		for _, r := range rows {
			if r.Model == "claude-x" {
				usageModel, usageProvider = r.Model, r.Provider
				return true
			}
		}
		return false
	})
	if usageModel != "claude-x" || usageProvider != "anthropic" {
		t.Errorf("post-Use usage row = %s/%s, want anthropic/claude-x", usageProvider, usageModel)
	}

	// The test user's link is gone.
	ttx, err := st.pool.BeginTenantTx(context.Background(), st.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(context.Background())
	_, err = db.FindMessagingLinkByPlatformUser(context.Background(), ttx.Tx, st.tenantID, st.connID, slacktest.TestUserID)
	if !errors.Is(err, db.ErrNotFound) {
		t.Errorf("the test-user link survived cleanup: %v", err)
	}

	// Its conversations and threads are gone too: the only conversation any turn created in this
	// tenant belonged to the test link, and cleanup deletes it.
	var convs, threads int
	if err := ttx.QueryRow(context.Background(),
		`SELECT count(*) FROM ask_orchicon_conversations WHERE tenant_id = $1`, st.tenantID).Scan(&convs); err != nil {
		t.Fatalf("count conversations: %v", err)
	}
	if convs != 0 {
		t.Errorf("conversations survived cleanup: %d", convs)
	}
	if err := ttx.QueryRow(context.Background(),
		`SELECT count(*) FROM messaging_threads WHERE tenant_id = $1`, st.tenantID).Scan(&threads); err != nil {
		t.Fatalf("count threads: %v", err)
	}
	if threads != 0 {
		t.Errorf("threads survived cleanup: %d", threads)
	}

	// The audit row records the pass/fail summary.
	var auditN int
	if err := ttx.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_events WHERE tenant_id = $1 AND action = 'messaging.selftest.run'`,
		st.tenantID).Scan(&auditN); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	if auditN != 1 {
		t.Errorf("messaging.selftest.run audit rows = %d, want 1", auditN)
	}
}
