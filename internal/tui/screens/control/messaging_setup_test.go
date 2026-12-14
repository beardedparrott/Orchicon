package control

// messaging_setup_test.go — the wizard's payload + flow tests (AC2).

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// slackConn is the connection used by the flow tests: both token refs stored, one active link.
func slackConn() *apiv1.MessagingConnection {
	return &apiv1.MessagingConnection{
		Id: "conn1", Kind: "slack", DisplayName: "Slack — Acme", Enabled: true,
		Credentials: []*apiv1.MessagingCredentialRef{
			{Key: "app_token", SecretId: "sec1"}, {Key: "bot_token", SecretId: "sec2"},
		},
	}
}

// typeRunes types a string into the focused form field (the shell's rune path).
func typeRunes(t *testing.T, m *Model, s string) {
	t.Helper()
	for _, r := range s {
		if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}); cmd != nil {
			t.Fatalf("typing %q dispatched %v", r, cmd)
		}
	}
}

// submitForm presses ctrl+s (the save chord). A REJECTED submit keeps the form open with field
// errors (kit2's contract); an ACCEPTED one hands back the mutation cmd.
func submitForm(t *testing.T, m *Model) tea.Cmd {
	t.Helper()
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if m.EditingDetail() {
		if len(m.activeForm().Errors) > 0 {
			t.Fatalf("ctrl+s was rejected: %v", m.activeForm().Errors)
		}
		t.Fatal("ctrl+s neither dispatched a mutation nor rejected the form")
	}
	return cmd
}

// runBatch drains a tea.Batch cmd: every sub-cmd is run and its message fed back through Update.
func runBatch(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	msg := cmd()
	switch msg.(type) {
	case tea.BatchMsg:
		for _, sub := range msg.(tea.BatchMsg) {
			runBatch(t, m, sub)
		}
	default:
		deliver(t, m, msg)
	}
}

// AC2: an xoxp- token in the bot field is rejected by the FORM, before any RPC.
func TestMessagingTokensRejectXoxpBeforeRPC(t *testing.T) {
	m, rec, _ := newMessagingModel(t, msgStubs{})
	m.openTokensForm("")
	if !m.EditingDetail() {
		t.Fatal("openTokensForm did not open the inline editor")
	}
	if !m.activeForm().FocusName("bot_token") {
		t.Fatal("no bot_token field")
	}
	typeRunes(t, m, "xoxp-123-secret")
	typeRunes(t, m, "")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if cmd != nil {
		t.Fatal("an xoxp- bot token must not reach the mutation executor")
	}
	if len(rec.validateReqs) != 0 || len(rec.createReqs) != 0 {
		t.Fatalf("validation/create ran despite the rejected token: %v %v", rec.validateReqs, rec.createReqs)
	}
	if got := m.activeForm().Errors["bot_token"]; !strings.Contains(got, "That's a user token (xoxp-)") {
		t.Fatalf("field error = %q, want the GUI's user-token message", got)
	}
}

// AC2: the tokens form validates, then creates, with the expected payloads through the thunks.
func TestMessagingTokensValidateThenCreate(t *testing.T) {
	m, rec, dock := newMessagingModel(t, msgStubs{})
	m.openTokensForm("")
	m.activeForm().FocusName("app_token")
	typeRunes(t, m, "xapp-app-token-1")
	m.activeForm().FocusName("bot_token")
	typeRunes(t, m, "xoxb-bot-token-1")

	cmd := submitForm(t, m)
	runResult(t, m, cmd)

	if len(rec.validateReqs) != 1 {
		t.Fatalf("ValidateCredentials calls = %d, want 1", len(rec.validateReqs))
	}
	vr := rec.validateReqs[0]
	if vr.GetKind() != "slack" || vr.GetAppToken() != "xapp-app-token-1" || vr.GetBotToken() != "xoxb-bot-token-1" || vr.GetConnectionId() != "" {
		t.Fatalf("ValidateCredentialsRequest = %+v", vr)
	}
	if len(rec.createReqs) != 1 {
		t.Fatalf("CreateConnection calls = %d, want 1", len(rec.createReqs))
	}
	cr := rec.createReqs[0]
	if cr.GetKind() != "slack" || cr.GetDisplayName() != "Slack — Acme" || cr.GetEnabled() {
		t.Fatalf("CreateConnectionRequest = %+v", cr)
	}
	if cr.GetCredentialValues()["app_token"] != "xapp-app-token-1" ||
		cr.GetCredentialValues()["bot_token"] != "xoxb-bot-token-1" {
		t.Fatalf("credential values = %v", cr.GetCredentialValues())
	}
	// The wizard advanced: the tokens-saved dialog shows the masked confirmation.
	if v := viewStrips(m); !strings.Contains(v, "Tokens saved") || !strings.Contains(v, "•••• saved") {
		t.Fatalf("tokens-saved dialog missing in:\n%s", v)
	}
	_ = dock
}

// AC2: rotate (T on an existing conn) goes through UpdateConnection, never Create.
func TestMessagingRotateUsesUpdateConnection(t *testing.T) {
	m, rec, _ := newMessagingModel(t, msgStubs{conns: []*apiv1.MessagingConnection{slackConn()}})
	m.openTokensForm("conn1")
	m.activeForm().FocusName("bot_token")
	typeRunes(t, m, "xoxb-rotated")
	cmd := submitForm(t, m)
	runResult(t, m, cmd)

	if len(rec.validateReqs) != 1 || rec.validateReqs[0].GetConnectionId() != "conn1" {
		t.Fatalf("validate = %+v, want connection_id conn1", rec.validateReqs)
	}
	if len(rec.createReqs) != 0 {
		t.Fatalf("rotate must not create: %v", rec.createReqs)
	}
	if len(rec.updateReqs) != 1 || rec.updateReqs[0].GetId() != "conn1" ||
		rec.updateReqs[0].GetCredentialValues()["bot_token"] != "xoxb-rotated" {
		t.Fatalf("UpdateConnectionRequest = %+v", rec.updateReqs)
	}
	if _, ok := rec.updateReqs[0].GetCredentialValues()["app_token"]; ok {
		t.Fatal("an untouched token must not be sent (empty = keep stored)")
	}
}

// AC2: a validation failure (Ok=false) saves NOTHING and shows the per-check results.
func TestMessagingValidationFailureShowsChecks(t *testing.T) {
	m, rec, _ := newMessagingModel(t, msgStubs{})
	m.rpcMsgValidate = func(_ context.Context, r *apiv1.ValidateCredentialsRequest) (*apiv1.ValidateCredentialsResponse, error) {
		rec.validateReqs = append(rec.validateReqs, r)
		return &apiv1.ValidateCredentialsResponse{
			Ok: false,
			Checks: []*apiv1.CredentialCheck{
				{Name: "auth.test", Ok: false, Detail: "invalid_auth"},
			},
		}, nil
	}
	m.openTokensForm("")
	m.activeForm().FocusName("app_token")
	typeRunes(t, m, "xapp-app-token-1")
	m.activeForm().FocusName("bot_token")
	typeRunes(t, m, "xoxb-bot-token-1")
	cmd := submitForm(t, m)
	runResult(t, m, cmd)

	if len(rec.createReqs) != 0 || len(rec.updateReqs) != 0 {
		t.Fatalf("a rejected token set must not be saved: create=%v update=%v", rec.createReqs, rec.updateReqs)
	}
	v := viewStrips(m)
	if !strings.Contains(v, "✗ auth.test") || !strings.Contains(v, "invalid_auth") {
		t.Fatalf("check results missing in:\n%s", v)
	}
}

// AC2: the pairing flow — CreatePairingCode payload, tick → pending → linked, stale ticks dropped.
func TestMessagingPairingFlow(t *testing.T) {
	conn := slackConn()
	conn.Enabled = false // created disabled; linking ENABLES it (GUI parity, SlackSetup.tsx:113)
	m, rec, _ := newMessagingModel(t, msgStubs{
		conns: []*apiv1.MessagingConnection{conn},
		links: map[string][]*apiv1.MessagingLink{"conn1": {}},
	})
	// `n` resumes at pairing (step 3): the conn has both refs and zero links.
	cmd := deliver(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	runResult(t, m, cmd)
	if len(rec.pairCalls) != 1 || rec.pairCalls[0] != "conn1" {
		t.Fatalf("CreatePairingCode calls = %v, want [conn1]", rec.pairCalls)
	}
	if v := viewStrips(m); !strings.Contains(v, "Waiting for Slack") {
		t.Fatalf("pairing dialog missing in:\n%s", v)
	}

	// A stale tick (a code from a closed dialog) is dropped: no status RPC.
	before := len(rec.pairStatusCall)
	deliver(t, m, msgPairTickMsg{codeID: "some-other-code"})
	if len(rec.pairStatusCall) != before {
		t.Fatal("a stale tick must be dropped")
	}

	// The current tick polls the status.
	cmd = deliver(t, m, msgPairTickMsg{codeID: "code-1"})
	if cmd == nil {
		t.Fatal("the tick must dispatch the status read")
	}
	// The status read's message is produced by the returned cmd.
	msg := cmd()
	still := deliver(t, m, msg)
	if len(rec.pairStatusCall) != 1 || rec.pairStatusCall[0] != "code-1" {
		t.Fatalf("GetPairingStatus calls = %v", rec.pairStatusCall)
	}
	// Still pending: polling continues.
	if still == nil {
		t.Fatal("a pending pairing must keep polling")
	}

	// Now the link lands.
	m.rpcMsgPairingStatus = func(context.Context, string) (*apiv1.GetPairingStatusResponse, error) {
		return &apiv1.GetPairingStatusResponse{
			State: "linked", PlatformDisplayName: "ada", LinkId: "link-9",
		}, nil
	}
	cmd = deliver(t, m, msgPairTickMsg{codeID: "code-1"})
	msg = cmd()
	follow := deliver(t, m, msg)
	if v := viewStrips(m); !strings.Contains(v, "✅ Linked as @ada") {
		t.Fatalf("linked dialog missing in:\n%s", v)
	}
	// Enabling the freshly linked connection went through the executor (GUI parity): the linked
	// path returns a Batch carrying that mutation cmd — drive it to completion.
	if follow == nil {
		t.Fatal("linking must dispatch the enable-connection mutation")
	}
	runBatch(t, m, follow)
	if len(rec.updateReqs) == 0 || !rec.updateReqs[0].GetEnabled() {
		t.Fatalf("linking must enable the connection: %v", rec.updateReqs)
	}
}

// AC2: an expired code shows the expired dialog.
func TestMessagingPairingExpired(t *testing.T) {
	conn := slackConn()
	m, _, _ := newMessagingModel(t, msgStubs{
		conns: []*apiv1.MessagingConnection{conn},
		links: map[string][]*apiv1.MessagingLink{"conn1": {}},
	})
	cmd := deliver(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	runResult(t, m, cmd)
	m.rpcMsgPairingStatus = func(context.Context, string) (*apiv1.GetPairingStatusResponse, error) {
		return &apiv1.GetPairingStatusResponse{State: "expired"}, nil
	}
	cmd = deliver(t, m, msgPairTickMsg{codeID: "code-1"})
	deliver(t, m, cmd())
	if v := viewStrips(m); !strings.Contains(v, "Code expired.") {
		t.Fatalf("expired dialog missing in:\n%s", v)
	}
}

// AC2: the defaults form builds ONE UpdateLink payload with the expected shape.
func TestMessagingDefaultsPayload(t *testing.T) {
	link := &apiv1.MessagingLink{
		Id: "link1", ConnectionId: "conn1", PlatformDisplayName: "ada",
		DefaultMode: "iteration", QuietHours: &apiv1.MessagingQuietHours{Start: "22:00", End: "07:00", Tz: "America/New_York"},
		FullsendTtlSeconds: 3600,
	}
	conn := slackConn()
	m, rec, _ := newMessagingModel(t, msgStubs{
		conns: []*apiv1.MessagingConnection{conn},
		links: map[string][]*apiv1.MessagingLink{"conn1": {link}},
	})
	m.openDefaultsForm("conn1", "link1", false)
	if !m.EditingDetail() {
		t.Fatal("openDefaultsForm did not open the inline editor")
	}
	f := m.activeForm()
	if got := f.Values["mode"]; got != "iteration" {
		t.Fatalf("mode seed = %q, want the stored iteration", got)
	}
	if got := f.Values["quiet_start"]; got != "22:00" {
		t.Fatalf("quiet_start seed = %q", got)
	}
	if got := f.Values["fullsend_ttl"]; got != "3600" {
		t.Fatalf("ttl seed = %q", got)
	}
	// Fill the defaults the operator would set.
	f.Set("project", "proj-x")
	f.Set("mode", "quick_work")
	f.Set("default_model", "orchicon/anthropic/claude-opus-4")
	f.Set("fav_1", "orchicon/openai/gpt-5")
	f.Set("fav_2", "orchicon/openai/gpt-5") // duplicate: must be dropped
	f.Set("fav_3", "ollama/llama3")
	f.Set("alert_preset", "everything")
	f.Set("alert_approval", "true")
	f.Set("quiet_start", "23:00")
	f.Set("quiet_end", "06:00")
	f.Set("quiet_tz", "Europe/Berlin")
	f.Set("reply_footer", "true")

	cmd := submitForm(t, m)
	runResult(t, m, cmd)
	if len(rec.linkReqs) != 1 {
		t.Fatalf("UpdateLink calls = %d, want 1", len(rec.linkReqs))
	}
	r := rec.linkReqs[0]
	if r.GetId() != "link1" {
		t.Fatalf("link id = %q", r.GetId())
	}
	if r.GetDefaultProjectId() != "proj-x" || r.GetDefaultMode() != "quick_work" ||
		r.GetDefaultModelRef() != "orchicon/anthropic/claude-opus-4" {
		t.Fatalf("scalars = %+v", r)
	}
	favs := r.GetFavouriteModelRefs().GetRefs()
	if len(favs) != 2 || favs[0] != "orchicon/openai/gpt-5" || favs[1] != "ollama/llama3" {
		t.Fatalf("favourites = %v, want the two deduped refs in order", favs)
	}
	if r.GetQuietHours().GetStart() != "23:00" || r.GetQuietHours().GetEnd() != "06:00" ||
		r.GetQuietHours().GetTz() != "Europe/Berlin" {
		t.Fatalf("quiet hours = %+v", r.GetQuietHours())
	}
	if r.GetFullsendTtlSeconds() != 3600 {
		// The select still holds the seeded 3600 (the test did not change it).
		t.Fatalf("ttl = %d, want the seeded 3600", r.GetFullsendTtlSeconds())
	}
	pj := r.GetAlertPrefsJson()
	if !strings.Contains(pj, `"preset":"everything"`) || !strings.Contains(pj, `"reply_footer":true`) ||
		!strings.Contains(pj, `"approval":true`) {
		t.Fatalf("alert prefs json = %s", pj)
	}
}

// The defaults form seeds the quiet-hours zone from the local zone when the link has none.
func TestMessagingDefaultsSeedsLocalZone(t *testing.T) {
	link := &apiv1.MessagingLink{Id: "link1", ConnectionId: "conn1"}
	conn := slackConn()
	m, _, _ := newMessagingModel(t, msgStubs{
		conns: []*apiv1.MessagingConnection{conn},
		links: map[string][]*apiv1.MessagingLink{"conn1": {link}},
	})
	m.openDefaultsForm("conn1", "link1", false)
	if got := m.activeForm().Values["quiet_tz"]; got == "" {
		t.Fatal("quiet_tz must default to the local zone, not empty")
	}
	if got := m.activeForm().Values["mode"]; got != "brainstorm" {
		t.Fatalf("mode default = %q, want brainstorm", got)
	}
}
