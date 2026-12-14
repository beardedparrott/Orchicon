// commands_db_test.go — DB-backed slash-command tests (Messaging epic, task 6/11): AC3 (/project
// fuzzy + Did-you-mean), AC6 (/model unknown adapter leaves the ref untouched). Skipped unless
// ORCHICON_TEST_DSN is set. Pattern from bridge_db_test.go.
package messaging

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/modelcatalog"
)

// --- command fakes ----------------------------------------------------------------

type fakeControl struct {
	mu         sync.Mutex
	setProject []string
	setModel   []string
	// When pool/tenantID are set (the self-test env), SetConversationModel PERSISTS the ref
	// through the real db layer, mirroring *askorchicon.Service — the self-test's
	// user.model_turn step reads the conversation's model back from the database.
	pool     *db.Pool
	tenantID string
}

func (f *fakeControl) GetConversation(context.Context, *connect.Request[apiv1.GetConversationRequest]) (*connect.Response[apiv1.GetConversationResponse], error) {
	return connect.NewResponse(&apiv1.GetConversationResponse{}), nil
}
func (f *fakeControl) ListConversations(context.Context, *connect.Request[apiv1.ListConversationsRequest]) (*connect.Response[apiv1.ListConversationsResponse], error) {
	return connect.NewResponse(&apiv1.ListConversationsResponse{}), nil
}
func (f *fakeControl) SetConversationMode(context.Context, *connect.Request[apiv1.SetConversationModeRequest]) (*connect.Response[apiv1.SetConversationModeResponse], error) {
	return connect.NewResponse(&apiv1.SetConversationModeResponse{}), nil
}
func (f *fakeControl) SetConversationModel(ctx context.Context, req *connect.Request[apiv1.SetConversationModelRequest]) (*connect.Response[apiv1.SetConversationModelResponse], error) {
	f.mu.Lock()
	f.setModel = append(f.setModel, req.Msg.GetModelRef())
	f.mu.Unlock()
	if f.pool != nil && f.tenantID != "" {
		ttx, err := f.pool.BeginTenantTx(ctx, f.tenantID)
		if err != nil {
			return nil, err
		}
		defer ttx.Rollback(ctx)
		if _, err := db.UpdateConversationModel(ctx, ttx.Tx, f.tenantID, req.Msg.GetId(), req.Msg.GetModelRef()); err != nil {
			return nil, err
		}
		if err := ttx.Commit(ctx); err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(&apiv1.SetConversationModelResponse{}), nil
}
func (f *fakeControl) SetConversationProject(_ context.Context, req *connect.Request[apiv1.SetConversationProjectRequest]) (*connect.Response[apiv1.SetConversationProjectResponse], error) {
	f.mu.Lock()
	f.setProject = append(f.setProject, req.Msg.GetProjectId())
	f.mu.Unlock()
	return connect.NewResponse(&apiv1.SetConversationProjectResponse{}), nil
}
func (f *fakeControl) SetConversationFullsend(context.Context, *connect.Request[apiv1.SetConversationFullsendRequest]) (*connect.Response[apiv1.SetConversationFullsendResponse], error) {
	return connect.NewResponse(&apiv1.SetConversationFullsendResponse{}), nil
}
func (f *fakeControl) AbortConversationTurn(context.Context, *connect.Request[apiv1.AbortConversationTurnRequest]) (*connect.Response[apiv1.AbortConversationTurnResponse], error) {
	return connect.NewResponse(&apiv1.AbortConversationTurnResponse{}), nil
}
func (f *fakeControl) ResolveConversationModel(context.Context, string) (string, string, error) {
	return "", "", nil
}

type fakeProjects struct{ projects []*apiv1.Project }

func (f *fakeProjects) ListProjects(context.Context, *connect.Request[apiv1.ListProjectsRequest]) (*connect.Response[apiv1.ListProjectsResponse], error) {
	return connect.NewResponse(&apiv1.ListProjectsResponse{Projects: f.projects}), nil
}

type cmdFakeGW struct{}

func (cmdFakeGW) ListAdapterKinds(context.Context, *connect.Request[apiv1.ListAdapterKindsRequest]) (*connect.Response[apiv1.ListAdapterKindsResponse], error) {
	return connect.NewResponse(&apiv1.ListAdapterKindsResponse{
		AdapterKinds: []string{"opencode", "claude", "codex"}, AskCapableKinds: []string{"opencode", "claude"},
	}), nil
}
func (cmdFakeGW) ListProviders(_ context.Context, req *connect.Request[apiv1.ListProvidersRequest]) (*connect.Response[apiv1.ListProvidersResponse], error) {
	if req.Msg.GetAdapter() == "claude" {
		return connect.NewResponse(&apiv1.ListProvidersResponse{Providers: []*apiv1.AIProvider{{Id: "anthropic", Name: "Anthropic"}}}), nil
	}
	return connect.NewResponse(&apiv1.ListProvidersResponse{Providers: []*apiv1.AIProvider{{Id: "opencode-go", Name: "OpenCode Go"}}}), nil
}
func (cmdFakeGW) ListOpenCodeModels(context.Context, *connect.Request[apiv1.ListOpenCodeModelsRequest]) (*connect.Response[apiv1.ListOpenCodeModelsResponse], error) {
	return connect.NewResponse(&apiv1.ListOpenCodeModelsResponse{}), nil
}

// --- command test env -----------------------------------------------------------

type cmdEnv struct {
	*bridgeEnv
	control *fakeControl
	alphaID string
}

func newCmdEnv(t *testing.T) *cmdEnv {
	t.Helper()
	env := newMsgTestEnv(t)
	ctx := context.Background()
	identity := env.seedIdentity(t, "cmd tester")
	ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	link, err := db.CreateMessagingLink(ctx, ttx.Tx, env.tenantID, db.MessagingLinkRow{
		ID: "lnk_" + db.NewID(), TenantID: env.tenantID, ConnectionID: env.connID,
		PlatformUserID: "U1", PlatformDMRef: "D1", OrchiconUserID: identity, DefaultMode: "",
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("create link: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	fake := channeltest.NewFakeConnector(channeltest.DefaultLimits)
	engine := &scriptEngine{pool: env.pool, tenantID: env.tenantID, deltas: 1, deltaGap: time.Millisecond, final: "the reply"}
	ctl := &fakeControl{}
	cat := modelcatalog.New(cmdFakeGW{}, cmdFakeProv{}, modelcatalog.Options{})
	projs := &fakeProjects{projects: []*apiv1.Project{
		{Id: "proj_alpha", Name: "Bridge Alpha"},
		{Id: "proj_gamma", Name: "Gamma Ray"},
	}}
	b := NewBridge(BridgeOptions{
		Pool: env.pool, Engine: engine, Log: discardLog(),
		Outbound:       func(string) (channels.Connector, bool) { return fake, true },
		WorkerInterval: 20 * time.Millisecond,
		PollInterval:   50 * time.Millisecond,
		TenantsOnly:    []string{env.tenantID},
		Control:        ctl, Catalog: cat, Projects: projs,
	})
	runCtx, cancel := context.WithCancel(ctx)
	go b.Run(runCtx)
	t.Cleanup(cancel)
	return &cmdEnv{bridgeEnv: &bridgeEnv{env: env, fake: fake, bridge: b, engine: engine, linkID: link.ID, connID: env.connID}, control: ctl, alphaID: "proj_alpha"}
}

func sentHas(fake *channeltest.FakeConnector, sub string) bool {
	for _, m := range fake.Sent() {
		if strings.Contains(m.Text, sub) {
			return true
		}
	}
	return false
}

// TestProjectCommandFuzzy (AC3): /project <fuzzy name> sets the conversation's project through the
// existing RPC; an unknown name returns "Did you mean" and makes no Set call.
func TestProjectCommandFuzzy(t *testing.T) {
	ce := newCmdEnv(t)

	ce.deliver("cmd-1", "/project alph")
	waitFor(t, "project set", 3*time.Second, func() bool {
		ce.control.mu.Lock()
		defer ce.control.mu.Unlock()
		return len(ce.control.setProject) > 0
	})
	ce.control.mu.Lock()
	got := ce.control.setProject[0]
	ce.control.mu.Unlock()
	if got != ce.alphaID {
		t.Fatalf("SetConversationProject(%q) = %q, want %q", "/project alph", got, ce.alphaID)
	}
	waitFor(t, "project set reply", 3*time.Second, func() bool { return sentHas(ce.fake, "Project set to Bridge Alpha") })

	// Unknown name → "Did you mean", no Set call.
	before := len(ce.control.setProject)
	ce.deliver("cmd-2", "/project brifge alpha")
	waitFor(t, "did-you-mean reply", 3*time.Second, func() bool { return sentHas(ce.fake, "Did you mean") })
	ce.control.mu.Lock()
	after := len(ce.control.setProject)
	ce.control.mu.Unlock()
	if after != before {
		t.Fatalf("unknown project made a Set call: before=%d after=%d", before, after)
	}
}

// TestModelUnknownAdapter (AC6): /model foo/bar/baz replies with the valid adapters and does NOT
// change the model ref.
func TestModelUnknownAdapter(t *testing.T) {
	ce := newCmdEnv(t)

	ce.deliver("cmd-1", "/model foo/bar/baz")
	waitFor(t, "valid adapters reply", 3*time.Second, func() bool { return sentHas(ce.fake, "Valid adapters") })
	for _, k := range []string{"opencode", "claude", "codex"} {
		if !sentHas(ce.fake, k) {
			t.Errorf("unknown-adapter reply must list valid adapter %q", k)
		}
	}
	ce.control.mu.Lock()
	defer ce.control.mu.Unlock()
	if len(ce.control.setModel) != 0 {
		t.Fatalf("SetConversationModel called %d times, want 0", len(ce.control.setModel))
	}
}

type cmdFakeProv struct{}

func (cmdFakeProv) ListProviders(context.Context, *connect.Request[apiv1.ProviderListRequest]) (*connect.Response[apiv1.ProviderListResponse], error) {
	return connect.NewResponse(&apiv1.ProviderListResponse{Providers: []*apiv1.ProviderEntry{
		{Id: "anthropic", DisplayName: "Anthropic", Enabled: true},
	}}), nil
}

func (cmdFakeProv) ListProviderModels(context.Context, *connect.Request[apiv1.ProviderModelsRequest]) (*connect.Response[apiv1.ProviderModelsResponse], error) {
	return connect.NewResponse(&apiv1.ProviderModelsResponse{
		Models:   []*apiv1.ProviderModel{{Id: "claude-x", Visible: true}},
		Degraded: true,
	}), nil
}

// TestModelAdaptersWorkersOnly (AC5): /model list marks the non-Ask-capable adapter
// "*(workers only)*" and posts no button that would list or use it.
func TestModelAdaptersWorkersOnly(t *testing.T) {
	ce := newCmdEnv(t)

	ce.deliver("cmd-w1", "/model list")
	waitFor(t, "adapters reply", 3*time.Second, func() bool { return sentHas(ce.fake, "workers only") })
	for _, m := range ce.fake.Sent() {
		if !strings.Contains(m.Text, "workers only") {
			continue
		}
		for _, btn := range m.Buttons {
			p, err := ce.bridge.Signer().Verify(btn.Payload)
			if err != nil {
				t.Fatalf("button payload: %v", err)
			}
			if p.Extra == "model list codex" || strings.HasPrefix(p.Extra, "model use codex") {
				t.Fatalf("non-Ask-capable adapter codex has a selectable button: %q", p.Extra)
			}
		}
	}
	if !sentHas(ce.fake, "codex *(workers only)*") {
		t.Fatal("codex line must carry the *(workers only)* marker")
	}
}

// TestDegradedListing (AC6): a degraded catalog shows the incomplete-list warning as the
// first line of the model page.
func TestDegradedListing(t *testing.T) {
	ce := newCmdEnv(t)

	ce.deliver("cmd-d1", "/model list claude/anthropic")
	waitFor(t, "degraded page", 3*time.Second, func() bool { return sentHas(ce.fake, degradedWarning) })
	for _, m := range ce.fake.Sent() {
		if strings.Contains(m.Text, degradedWarning) {
			if !strings.HasPrefix(m.Text, degradedWarning) {
				t.Fatalf("degraded warning must be the FIRST line: %q", m.Text)
			}
			return
		}
	}
	t.Fatal("no degraded model page was posted")
}
