package control

// messaging_test.go — shared scaffolding + the pane-state tests (AC1, AC7).

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
	"github.com/beardedparrott/orchicon/internal/tui/screens/screenkit"
)

// msgRec records every stubbed messaging RPC call for payload assertions.
type msgRec struct {
	accessCalls    int
	listConnCalls  int
	listLinkCalls  []string
	validateReqs   []*apiv1.ValidateCredentialsRequest
	createReqs     []*apiv1.CreateConnectionRequest
	updateReqs     []*apiv1.UpdateConnectionRequest
	deleteCalls    []string
	pairCalls      []string
	pairStatusCall []string
	linkReqs       []*apiv1.UpdateLinkRequest
	revokeCalls    []string
	retryCalls     []string
	selfTestReqs   []*apiv1.RunSelfTestRequest
}

// msgStubs is the data the stubs serve.
type msgStubs struct {
	access   *apiv1.GetMessagingAccessResponse
	conns    []*apiv1.MessagingConnection
	links    map[string][]*apiv1.MessagingLink
	status   *apiv1.MessagingConnectionStatus
	fullsend []*apiv1.MessagingFullsendGrant
	dead     []*apiv1.MessagingDelivery
}

// newMessagingModel builds a sized Control screen on the messaging source with EVERY rpcMsg* thunk
// stubbed (recorders included), then runs fetchMessaging through the real thunk set so the caches
// and the rows land exactly as a live fetch would — no plane is touched.
func newMessagingModel(t *testing.T, st msgStubs) (*Model, *msgRec, *fakeDock) {
	t.Helper()
	m, dock := newWriteModel(t)
	rec := &msgRec{}
	if st.access == nil {
		st.access = &apiv1.GetMessagingAccessResponse{CanWrite: true, CanPair: true}
	}
	if st.links == nil {
		st.links = map[string][]*apiv1.MessagingLink{}
	}
	m.rpcMsgAccess = func(context.Context) (*apiv1.GetMessagingAccessResponse, error) {
		rec.accessCalls++
		return st.access, nil
	}
	m.rpcMsgListConnections = func(context.Context) ([]*apiv1.MessagingConnection, error) {
		rec.listConnCalls++
		return st.conns, nil
	}
	m.rpcMsgListLinks = func(_ context.Context, connID string) ([]*apiv1.MessagingLink, error) {
		rec.listLinkCalls = append(rec.listLinkCalls, connID)
		return st.links[connID], nil
	}
	m.rpcMsgStatus = func(context.Context, string) (*apiv1.MessagingConnectionStatus, error) {
		return st.status, nil
	}
	m.rpcMsgDeadLetters = func(context.Context, string) ([]*apiv1.MessagingDelivery, error) {
		return st.dead, nil
	}
	m.rpcMsgFullsend = func(context.Context, string) ([]*apiv1.MessagingFullsendGrant, error) {
		return st.fullsend, nil
	}
	m.rpcMsgManifest = func(context.Context) (*apiv1.GetSlackManifestResponse, error) {
		return &apiv1.GetSlackManifestResponse{
			ManifestJson: `{"display_information":{"name":"Orchicon"}}`,
			CreateAppUrl: "https://slack.com/create-url",
		}, nil
	}
	m.rpcMsgValidate = func(_ context.Context, r *apiv1.ValidateCredentialsRequest) (*apiv1.ValidateCredentialsResponse, error) {
		rec.validateReqs = append(rec.validateReqs, r)
		return &apiv1.ValidateCredentialsResponse{
			Ok: true, TeamName: "Acme",
			Checks: []*apiv1.CredentialCheck{{Name: "auth.test", Ok: true}},
		}, nil
	}
	m.rpcMsgCreateConnection = func(_ context.Context, r *apiv1.CreateConnectionRequest) (*apiv1.MessagingConnection, error) {
		rec.createReqs = append(rec.createReqs, r)
		return &apiv1.MessagingConnection{Id: "conn-new", Kind: "slack", DisplayName: r.GetDisplayName()}, nil
	}
	m.rpcMsgUpdateConnection = func(_ context.Context, r *apiv1.UpdateConnectionRequest) (*apiv1.MessagingConnection, error) {
		rec.updateReqs = append(rec.updateReqs, r)
		return &apiv1.MessagingConnection{Id: r.GetId(), Kind: "slack"}, nil
	}
	m.rpcMsgDeleteConnection = func(_ context.Context, id string) error {
		rec.deleteCalls = append(rec.deleteCalls, id)
		return nil
	}
	m.rpcMsgCreatePairing = func(_ context.Context, connID string) (*apiv1.CreatePairingCodeResponse, error) {
		rec.pairCalls = append(rec.pairCalls, connID)
		return &apiv1.CreatePairingCodeResponse{
			CodeId: "code-1", Code: "ABCD-1234",
			ExpiresAt: timestamppb.New(time.Now().Add(10 * time.Minute)),
		}, nil
	}
	m.rpcMsgPairingStatus = func(_ context.Context, codeID string) (*apiv1.GetPairingStatusResponse, error) {
		rec.pairStatusCall = append(rec.pairStatusCall, codeID)
		return &apiv1.GetPairingStatusResponse{State: "pending"}, nil
	}
	m.rpcMsgUpdateLink = func(_ context.Context, r *apiv1.UpdateLinkRequest) (*apiv1.MessagingLink, error) {
		rec.linkReqs = append(rec.linkReqs, r)
		return &apiv1.MessagingLink{Id: r.GetId()}, nil
	}
	m.rpcMsgRevokeLink = func(_ context.Context, id string) error {
		rec.revokeCalls = append(rec.revokeCalls, id)
		return nil
	}
	m.rpcMsgRetryDelivery = func(_ context.Context, id string) error {
		rec.retryCalls = append(rec.retryCalls, id)
		return nil
	}
	m.rpcMsgSelfTest = func(_ context.Context, r *apiv1.RunSelfTestRequest) (*apiv1.RunSelfTestResponse, error) {
		rec.selfTestReqs = append(rec.selfTestReqs, r)
		return &apiv1.RunSelfTestResponse{Ok: true}, nil
	}

	if !m.SelectSource(messagingSourceName) {
		t.Fatal("no messaging source registered")
	}
	items, _, err := m.fetchMessaging(context.Background(), "")
	if err != nil {
		t.Fatalf("fetchMessaging: %v", err)
	}
	m.LoadItems(messagingSourceName, items, "")
	return m, rec, dock
}

// deliver feeds a message through Update (the shell's loop, one hop).
func deliver(t *testing.T, m *Model, msg tea.Msg) tea.Cmd {
	t.Helper()
	_, cmd := m.Update(msg)
	return cmd
}

// runResult runs a mutation cmd and feeds its Result back through Update, returning the follow-up.
func runResult(t *testing.T, m *Model, cmd tea.Cmd) tea.Cmd {
	t.Helper()
	if cmd == nil {
		t.Fatal("nil mutation cmd")
	}
	res, ok := cmd().(mutateResult)
	if !ok {
		t.Fatalf("cmd produced %T, want mutate.Result", cmd())
	}
	return deliver(t, m, res)
}

// landMessaging drives the pane's own fetch through the thunks and lands the rows. Refresh may
// return nil (kit2 refreshItems skips a no-op), so the test harness loads directly.
func landMessaging(t *testing.T, m *Model) {
	t.Helper()
	items, _, err := m.fetchMessaging(context.Background(), "")
	if err != nil {
		t.Fatalf("fetchMessaging: %v", err)
	}
	m.LoadItems(messagingSourceName, items, "")
}

// viewStrips is View() with ANSI styling removed (content assertions).
func viewStrips(m *Model) string {
	return ansi.Strip(m.View())
}

// --- AC1: the source is declared and derived ---------------------------------------------------

func TestMessagingSourceDeclared(t *testing.T) {
	m := New(nil, nil)
	found := false
	for _, s := range m.Base.Sources() {
		if s.Name == messagingSourceName {
			found = true
			if s.Title != "Messaging" {
				t.Fatalf("source title = %q, want Messaging", s.Title)
			}
		}
	}
	if !found {
		t.Fatal("Sources() has no messaging source — nav.go derives the menu from it, so the " +
			"Control → Messaging entry and /messaging would not exist")
	}
}

// AC1: the source is selectable and its declaration carries the title the nav derives from.
func TestMessagingSourceDerivesNav(t *testing.T) {
	m := New(nil, nil)
	var meta *screenkit.SourceMeta
	srcs := m.Base.Sources()
	for i := range srcs {
		if srcs[i].Name == messagingSourceName {
			meta = &srcs[i]
		}
	}
	if meta == nil {
		t.Fatal("the messaging source is not declared - nav.go cannot derive /messaging from it")
	}
	if meta.Title != "Messaging" {
		t.Fatalf("source title = %q, want Messaging", meta.Title)
	}
	if !m.SelectSource(messagingSourceName) {
		t.Fatal("the messaging source is not selectable")
	}
	if got := m.ActiveSourceName(); got != messagingSourceName {
		t.Fatalf("active source = %q", got)
	}
}

// --- AC7: the five pane states -----------------------------------------------------------------

func TestMessagingEmptyState(t *testing.T) {
	m, _, _ := newMessagingModel(t, msgStubs{})
	v := viewStrips(m)
	if !strings.Contains(v, msgEmptyText) {
		t.Fatalf("empty state missing %q in:\n%s", msgEmptyText, v)
	}
}

func TestMessagingLoadingState(t *testing.T) {
	// A model that has NOT yet loaded: the pane starts with no rows, so the Empty message IS what
	// the Table draws — and syncMessagingEmpty swaps it to the loading text while a fetch is up.
	m, dock := newWriteModel(t)
	m.SetShell(dock)
	m.SetSize(140, 40)
	m.rpcMsgAccess = func(context.Context) (*apiv1.GetMessagingAccessResponse, error) {
		return &apiv1.GetMessagingAccessResponse{CanWrite: true}, nil
	}
	m.rpcMsgListConnections = func(context.Context) ([]*apiv1.MessagingConnection, error) {
		return nil, nil
	}
	m.rpcMsgListLinks = func(context.Context, string) ([]*apiv1.MessagingLink, error) {
		return nil, nil
	}
	m.SelectSource(messagingSourceName)
	// Before any fetch: the empty text is the call to action.
	if v := viewStrips(m); !strings.Contains(v, msgEmptyText) {
		t.Fatalf("pre-load: empty state missing %q in:\n%s", msgEmptyText, v)
	}
	// Refresh arms the pane's Loading flag; the Table draws no loading text of its own, so the
	// pane's empty message carries the state (kit2.SourceLoading).
	cmd := m.Refresh(messagingSourceName)
	if cmd == nil {
		t.Fatal("Refresh produced no load cmd")
	}
	if !m.Base.SourceLoading(messagingSourceName) {
		t.Fatal("Refresh did not set the loading flag")
	}
	if v := viewStrips(m); !strings.Contains(v, msgLoadingText) {
		t.Fatalf("loading state missing %q in:\n%s", msgLoadingText, v)
	}
	// The fetch landing clears it back to the empty text.
	msg := cmd()
	deliver(t, m, msg)
	if v := viewStrips(m); !strings.Contains(v, msgEmptyText) {
		t.Fatalf("after landing, empty state missing %q in:\n%s", msgEmptyText, v)
	}
}

func TestMessagingErrorState(t *testing.T) {
	m, dock := newWriteModel(t)
	m.SetShell(dock)
	m.SetSize(140, 40)
	m.rpcMsgAccess = func(context.Context) (*apiv1.GetMessagingAccessResponse, error) {
		return nil, errors.New("rpc error: code = Unavailable desc = transport closed")
	}
	m.SelectSource(messagingSourceName)
	cmd := m.Refresh(messagingSourceName)
	msg := cmd()
	deliver(t, m, msg)
	v := viewStrips(m)
	if !strings.Contains(v, "the plane is unreachable right now") {
		t.Fatalf("RPC error state missing the friendly text in:\n%s", v)
	}
}

func TestMessagingPermissionDenied(t *testing.T) {
	m, rec, dock := newMessagingModel(t, msgStubs{
		access: &apiv1.GetMessagingAccessResponse{CanWrite: false, CanPair: false},
		conns: []*apiv1.MessagingConnection{{
			Id: "conn1", Kind: "slack", DisplayName: "Slack — Acme", Enabled: true,
		}},
	})
	v := viewStrips(m)
	if !strings.Contains(v, "read-only") || !strings.Contains(v, "messaging:write") {
		t.Fatalf("permission-denied state missing its reason in:\n%s", v)
	}
	// The access row carries no write actions.
	if acts := m.actionsForSelection(); len(acts) != 0 {
		t.Fatalf("read-only pane offered %d actions, want 0", len(acts))
	}
	// `n` docks the read-only error and calls no further RPC.
	before := rec.listConnCalls
	deliver(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if len(dock.errs) == 0 || !strings.Contains(dock.errs[len(dock.errs)-1], "read-only") {
		t.Fatalf("pressing n on a read-only pane did not dock the reason: %#v", dock.errs)
	}
	if rec.listConnCalls != before {
		t.Fatal("pressing n on a read-only pane must call no RPC")
	}
}

func TestMessagingPartialSetupResumesAtPairing(t *testing.T) {
	conn := &apiv1.MessagingConnection{
		Id: "conn1", Kind: "slack", DisplayName: "Slack — Acme", Enabled: true,
		Credentials: []*apiv1.MessagingCredentialRef{
			{Key: "app_token", SecretId: "sec1"}, {Key: "bot_token", SecretId: "sec2"},
		},
	}
	m, rec, _ := newMessagingModel(t, msgStubs{conns: []*apiv1.MessagingConnection{conn}})
	// The row says setup is incomplete.
	item, ok := m.ActiveItem()
	if !ok || !strings.Contains(item.Meta, "setup incomplete") {
		t.Fatalf("partial-setup row Meta = %q, want the incomplete marker", item.Meta)
	}
	// `n` resumes AT PAIRING: CreatePairingCode with the conn id, then the dialog shows the code.
	cmd := deliver(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	runResult(t, m, cmd)
	if len(rec.pairCalls) != 1 || rec.pairCalls[0] != "conn1" {
		t.Fatalf("pairing resumed at the wrong step: calls = %v", rec.pairCalls)
	}
	v := viewStrips(m)
	if !strings.Contains(v, "Waiting for Slack") {
		t.Fatalf("pairing dialog missing in:\n%s", v)
	}
}

func TestMessagingDetailFields(t *testing.T) {
	conn := &apiv1.MessagingConnection{
		Id: "conn1", Kind: "slack", DisplayName: "Slack — Acme", Enabled: true,
		Credentials: []*apiv1.MessagingCredentialRef{{Key: "app_token", SecretId: "sec1"}},
	}
	link := &apiv1.MessagingLink{Id: "link1", ConnectionId: "conn1", PlatformDisplayName: "ada"}
	m, _, _ := newMessagingModel(t, msgStubs{
		conns:  []*apiv1.MessagingConnection{conn},
		links:  map[string][]*apiv1.MessagingLink{"conn1": {link}},
		status: &apiv1.MessagingConnectionStatus{ConnectionId: "conn1", State: "connected", Live: true},
		fullsend: []*apiv1.MessagingFullsendGrant{
			{ConversationId: "D123", LinkId: "link1", PlatformDisplayName: "ada"},
		},
		dead: []*apiv1.MessagingDelivery{
			{Id: "dl-00000001", Kind: "post_message", Attempts: 3, LastError: "ratelimited"},
		},
	})
	_, fields, _, err := m.messagingDetail(context.Background(), "conn1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"kind":            "slack",
		"status":          "connected (yes live)",
		"last event":      "never",
		"last error":      "—",
		"setup":           "incomplete — next: Paste tokens", // only app_token stored ⇒ step 2
		"linked accounts": "@ada (link1)",
		"fullsend active": "1 — D123",
		"dead-lettered":   "1 — press R to retry the oldest",
		"tokens":          "app_token stored",
	}
	for _, f := range fields {
		if w, ok := want[f.Key]; ok {
			if f.Value != w {
				t.Errorf("field %q = %q, want %q", f.Key, f.Value, w)
			}
			delete(want, f.Key)
		}
		// Credential VALUES are never rendered (there are none to render — the refs carry ids only).
		if strings.Contains(f.Value, "sec1") {
			t.Errorf("field %q leaks a credential secret id: %q", f.Key, f.Value)
		}
	}
	for k := range want {
		t.Errorf("detail is missing field %q", k)
	}
}

// kit2 import guard: the helper file references kit2 types indirectly through the screen.
var _ = kit2.Item{}

// keep the compiler honest about the imports this file's helpers use.
var (
	_ = timestamppb.Now
	_ = ansi.StringWidth
	_ = errors.New
)
