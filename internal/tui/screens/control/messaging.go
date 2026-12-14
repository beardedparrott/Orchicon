// messaging.go — the Control → Messaging pane (Messaging epic, task 10).
//
// GUI parity, terminal edition: the same guided Slack setup wizard (create app → paste tokens →
// pair → defaults → test), the same status detail, the same rule that a credential VALUE is never
// fetched, rendered, or stored by the TUI (the server holds tokens as write-only tenant secrets;
// the pane only ever shows their KEYS).
//
// Client-parity statement (AGENTS.md "three clients"): web = task 9 (done); desktop wraps the web
// SPA; TUI = this file. Deliberate exclusions, each noted where it applies:
//
//	(a) no project PICKER for the default project — a text id; no project picker exists on Control;
//	(b) no "Open DM in Slack" deep link — a terminal cannot open a URL; the pairing body says
//	    "DM the Orchicon bot in Slack" instead;
//	(c) only Slack is creatable — Discord/Telegram are available=false server-side
//	    (ListConnectorKinds is not called in v1);
//	(d) partial-setup detection: the TUI keeps no caller identity, so "linked" is derived from
//	    zero-active-links-on-connection (see messagingSetupStep, plan D5).
package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"connectrpc.com/connect"
	tea "github.com/charmbracelet/bubbletea"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
	"github.com/beardedparrott/orchicon/internal/tui/screens/screenkit"
	"google.golang.org/protobuf/proto"
)

const messagingSourceName = "messaging"

// msgEmptyText is the pane's empty state (D10): the empty message is the call to action.
const msgEmptyText = "No messaging connections. Press n to set up Slack"

// msgLoadingText is shown while the first fetch is in flight (kit2's Table draws no loading text).
const msgLoadingText = "Loading messaging connections…"

// Mutation names — the wizard advances when the mutate.Result with that Name lands (plan D7).
const (
	msgMutSaveTokens = "save Slack tokens"
	msgMutPair       = "generate pairing code"
	msgMutDefaults   = "save messaging defaults"
	msgMutSelfTest   = "run messaging self-test"
)

// Setup steps (mirrors the GUI's STEP_TITLES in frontend/src/components/messaging/setupState.ts).
const (
	msgStepCreate = 1
	msgStepTokens = 2
	msgStepPair   = 3
	msgStepDone   = 4
	msgStepTest   = 5 // the self-test report step (wizard-only; not part of the resume derivation)
)

// msgStepTitles indexes by the step constants (1-based; 4 = "done").
var msgStepTitles = map[int]string{
	msgStepCreate: "Create the app",
	msgStepTokens: "Paste tokens",
	msgStepPair:   "Link your account",
	msgStepDone:   "Status",
}

// initMessagingRPCs assigns the default thunk bodies. Each guard follows the screen's one pattern:
// no client ⇒ a named error, never a nil-pointer panic.
func (m *Model) initMessagingRPCs() {
	m.rpcMsgListConnections = func(ctx context.Context) ([]*apiv1.MessagingConnection, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.ListConnections(ctx, connect.NewRequest(&apiv1.ListConnectionsRequest{}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetConnections(), nil
	}
	m.rpcMsgListLinks = func(ctx context.Context, connID string) ([]*apiv1.MessagingLink, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.ListLinks(ctx, connect.NewRequest(&apiv1.ListLinksRequest{
			ConnectionId: connID,
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetLinks(), nil
	}
	m.rpcMsgAccess = func(ctx context.Context) (*apiv1.GetMessagingAccessResponse, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.GetMessagingAccess(ctx, connect.NewRequest(&apiv1.GetMessagingAccessRequest{}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	m.rpcMsgStatus = func(ctx context.Context, id string) (*apiv1.MessagingConnectionStatus, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.GetConnectionStatus(ctx, connect.NewRequest(&apiv1.GetConnectionStatusRequest{Id: id}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetStatus(), nil
	}
	m.rpcMsgDeadLetters = func(ctx context.Context, connID string) ([]*apiv1.MessagingDelivery, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.ListDeadLetterDeliveries(ctx, connect.NewRequest(&apiv1.ListDeadLetterDeliveriesRequest{
			ConnectionId: connID,
			Limit:        20,
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetDeliveries(), nil
	}
	m.rpcMsgFullsend = func(ctx context.Context, connID string) ([]*apiv1.MessagingFullsendGrant, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.ListFullsendGrants(ctx, connect.NewRequest(&apiv1.ListFullsendGrantsRequest{
			ConnectionId: connID,
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetGrants(), nil
	}
	m.rpcMsgManifest = func(ctx context.Context) (*apiv1.GetSlackManifestResponse, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.GetSlackManifest(ctx, connect.NewRequest(&apiv1.GetSlackManifestRequest{}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	m.rpcMsgValidate = func(ctx context.Context, r *apiv1.ValidateCredentialsRequest) (*apiv1.ValidateCredentialsResponse, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.ValidateCredentials(ctx, connect.NewRequest(r))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	m.rpcMsgCreateConnection = func(ctx context.Context, r *apiv1.CreateConnectionRequest) (*apiv1.MessagingConnection, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.CreateConnection(ctx, connect.NewRequest(r))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetConnection(), nil
	}
	m.rpcMsgUpdateConnection = func(ctx context.Context, r *apiv1.UpdateConnectionRequest) (*apiv1.MessagingConnection, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.UpdateConnection(ctx, connect.NewRequest(r))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetConnection(), nil
	}
	m.rpcMsgDeleteConnection = func(ctx context.Context, id string) error {
		if m.cl == nil || m.cl.Messaging == nil {
			return errNoClient("messaging")
		}
		_, err := m.cl.Messaging.DeleteConnection(ctx, connect.NewRequest(&apiv1.DeleteConnectionRequest{Id: id}))
		return err
	}
	m.rpcMsgCreatePairing = func(ctx context.Context, connID string) (*apiv1.CreatePairingCodeResponse, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.CreatePairingCode(ctx, connect.NewRequest(&apiv1.CreatePairingCodeRequest{
			ConnectionId: connID,
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	m.rpcMsgPairingStatus = func(ctx context.Context, codeID string) (*apiv1.GetPairingStatusResponse, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.GetPairingStatus(ctx, connect.NewRequest(&apiv1.GetPairingStatusRequest{
			CodeId: codeID,
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	m.rpcMsgUpdateLink = func(ctx context.Context, r *apiv1.UpdateLinkRequest) (*apiv1.MessagingLink, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.UpdateLink(ctx, connect.NewRequest(r))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetLink(), nil
	}
	m.rpcMsgRevokeLink = func(ctx context.Context, id string) error {
		if m.cl == nil || m.cl.Messaging == nil {
			return errNoClient("messaging")
		}
		_, err := m.cl.Messaging.RevokeLink(ctx, connect.NewRequest(&apiv1.RevokeLinkRequest{Id: id}))
		return err
	}
	m.rpcMsgRetryDelivery = func(ctx context.Context, id string) error {
		if m.cl == nil || m.cl.Messaging == nil {
			return errNoClient("messaging")
		}
		_, err := m.cl.Messaging.RetryDelivery(ctx, connect.NewRequest(&apiv1.RetryDeliveryRequest{Id: id}))
		return err
	}
	m.rpcMsgSelfTest = func(ctx context.Context, r *apiv1.RunSelfTestRequest) (*apiv1.RunSelfTestResponse, error) {
		if m.cl == nil || m.cl.Messaging == nil {
			return nil, errNoClient("messaging")
		}
		resp, err := m.cl.Messaging.RunSelfTest(ctx, connect.NewRequest(r))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
}

// --- fetch ----------------------------------------------------------------

// fetchMessaging loads the connections. The FIRST row reports the access state explicitly
// (mirroring the Admin pane's permission row, screen.go fetchAdmin) so a credential that lacks
// messaging:write sees a read-only pane with a reason rather than a broken list.
func (m *Model) fetchMessaging(ctx context.Context, _ string) ([]kit2.Item, string, error) {
	acc, err := m.rpcMsgAccess(ctx)
	if err != nil {
		if isPermissionErr(err) {
			m.msgDenied = "read-only — this credential lacks messaging:write"
			m.msgAccess = nil
			return []kit2.Item{{ID: "messaging-access", Title: "read-only", Meta: m.msgDenied}}, "", nil
		}
		return nil, "", err
	}
	m.msgAccess = acc
	if acc.GetCanWrite() {
		m.msgDenied = ""
	} else {
		m.msgDenied = "read-only — this credential lacks messaging:write"
	}

	conns, err := m.rpcMsgListConnections(ctx)
	if err != nil {
		if isPermissionErr(err) {
			m.msgDenied = "read-only — this credential cannot read messaging connections"
			return []kit2.Item{{
				ID: "messaging-access", Title: "read-only",
				Meta: "permission required — this credential cannot read messaging connections",
			}}, "", nil
		}
		return nil, "", err
	}

	m.msgConns = make(map[string]*apiv1.MessagingConnection, len(conns))
	m.msgLinks = make(map[string][]*apiv1.MessagingLink, len(conns))
	m.msgOrder = m.msgOrder[:0]
	var items []kit2.Item
	if m.msgDenied != "" {
		items = append(items, kit2.Item{ID: "messaging-access", Title: "read-only", Meta: m.msgDenied})
	}
	for _, c := range conns {
		m.msgConns[c.GetId()] = c
		m.msgOrder = append(m.msgOrder, c.GetId())
		links, err := m.rpcMsgListLinks(ctx, c.GetId())
		if err != nil {
			// A link-read failure must never fail the whole list: the row renders with 0 links.
			links = nil
		}
		m.msgLinks[c.GetId()] = links
		meta := fmt.Sprintf("%s · %s · %d linked", c.GetKind(), msgStatusWord(c), len(links))
		if messagingSetupStep(c, links) != msgStepDone {
			meta += " · setup incomplete"
		}
		items = append(items, kit2.Item{ID: c.GetId(), Title: connTitle(c), Meta: meta})
	}
	return items, "", nil
}

// syncMessagingEmpty keeps the pane's empty/loading text honest (View calls it every frame).
// The Table draws no loading text of its own, so the loading state IS the empty text.
func (m *Model) syncMessagingEmpty() {
	if m.Base.SourceLoading(messagingSourceName) {
		m.Base.SetSourceEmpty(messagingSourceName, msgLoadingText)
		return
	}
	m.Base.SetSourceEmpty(messagingSourceName, msgEmptyText)
}

// connTitle is the row title: the display name, falling back to the kind.
func connTitle(c *apiv1.MessagingConnection) string {
	if c.GetDisplayName() != "" {
		return c.GetDisplayName()
	}
	return c.GetKind()
}

// msgStatusWord is the connection's status word for the row Meta.
func msgStatusWord(c *apiv1.MessagingConnection) string {
	if !c.GetEnabled() {
		return "disabled"
	}
	if s := c.GetStatus(); s != "" {
		return s
	}
	return "unknown"
}

// hasCred reports whether the connection stores a credential ref for the key (never the value).
func hasCred(c *apiv1.MessagingConnection, key string) bool {
	for _, cr := range c.GetCredentials() {
		if cr.GetKey() == key {
			return true
		}
	}
	return false
}

// messagingSetupStep derives the wizard's resume point from SERVER state only (plan D5):
//
//	no slack connection             ⇒ 1 (create the app)
//	connection, no bot+app refs    ⇒ 2 (paste tokens)
//	refs but zero active links     ⇒ 3 (link your account)
//	at least one active link       ⇒ done
//
// The TUI keeps no caller identity, so "linked" is connection-wide (the GUI narrows it per user);
// when ANOTHER user is linked and the caller is not, the pane shows done and the operator pairs
// explicitly with `p`.
func messagingSetupStep(c *apiv1.MessagingConnection, links []*apiv1.MessagingLink) int {
	if c == nil {
		return msgStepCreate
	}
	if c.GetKind() != "slack" {
		return msgStepDone // non-Slack kinds have no setup wizard (D11)
	}
	if !(hasCred(c, "bot_token") && hasCred(c, "app_token")) {
		return msgStepTokens
	}
	active := 0
	for _, l := range links {
		if l.GetRevokedAt() == nil || !l.GetRevokedAt().IsValid() {
			active++
		}
	}
	if active == 0 {
		return msgStepPair
	}
	return msgStepDone
}

// --- detail ---------------------------------------------------------------

// messagingDetail renders the connection status: state, last event, last error, setup progress,
// linked accounts, fullsend grants and dead letters. Credential VALUES are never rendered — only
// the stored KEYS. Each sub-read failure degrades to its own "unavailable" field, never failing
// the whole detail.
func (m *Model) messagingDetail(ctx context.Context, id string) (string, []kit2.Field, string, error) {
	if id == "messaging-access" {
		reason := m.msgDenied
		if reason == "" {
			reason = "no messaging access state known"
		}
		return "Messaging access", []kit2.Field{
			{Key: "state", Value: "read-only"},
			{Key: "reason", Value: reason},
			{Key: "fix", Value: "re-authenticate with /connect using a credential holding messaging:write"},
		}, "", nil
	}
	c := m.msgConns[id]
	if c == nil {
		return "Messaging connection", []kit2.Field{{Key: "id", Value: id}}, "", nil
	}
	links := m.msgLinks[id]

	fields := []kit2.Field{
		{Key: "kind", Value: c.GetKind()},
		{Key: "name", Value: connTitle(c)},
		{Key: "enabled", Value: screenkit.FmtBool(c.GetEnabled())},
	}

	// Live status (never fails the detail).
	statusWord := msgStatusWord(c)
	if st, err := m.rpcMsgStatus(ctx, c.GetId()); err == nil && st != nil {
		if st.GetState() != "" {
			statusWord = st.GetState()
			if !c.GetEnabled() {
				statusWord = "disabled"
			}
		}
		extra := []string{screenkit.FmtBool(st.GetLive()) + " live"}
		if st.GetRestarts() > 0 {
			extra = append(extra, fmt.Sprintf("%d restarts", st.GetRestarts()))
		}
		if st.GetLastError() != "" {
			extra = append(extra, st.GetLastError())
		}
		fields = append(fields, kit2.Field{Key: "status", Value: statusWord + " (" + strings.Join(extra, " · ") + ")"})
		lastEvent := c.GetLastEventAt()
		if st.GetLastEventAt() != nil && st.GetLastEventAt().IsValid() {
			lastEvent = st.GetLastEventAt()
		}
		fields = append(fields, kit2.Field{Key: "last event", Value: msgTimeOrNever(lastEvent)})
		errText := c.GetLastError()
		if st.GetLastError() != "" {
			errText = st.GetLastError()
		}
		if errText == "" {
			errText = "—"
		}
		fields = append(fields, kit2.Field{Key: "last error", Value: errText})
	} else {
		fields = append(fields, kit2.Field{Key: "status", Value: statusWord})
		fields = append(fields, kit2.Field{Key: "last event", Value: msgTimeOrNever(c.GetLastEventAt())})
		if c.GetLastError() == "" {
			fields = append(fields, kit2.Field{Key: "last error", Value: "—"})
		} else {
			fields = append(fields, kit2.Field{Key: "last error", Value: c.GetLastError()})
		}
	}

	// Setup progress (GUI STEP_TITLES wording).
	step := messagingSetupStep(c, links)
	if step == msgStepDone {
		fields = append(fields, kit2.Field{Key: "setup", Value: "complete"})
	} else {
		fields = append(fields, kit2.Field{Key: "setup", Value: "incomplete — next: " + msgStepTitles[step]})
	}

	// Linked accounts: @name (link id).
	if len(links) == 0 {
		fields = append(fields, kit2.Field{Key: "linked accounts", Value: "none"})
	} else {
		names := make([]string, 0, len(links))
		for _, l := range links {
			name := l.GetPlatformDisplayName()
			if name == "" {
				name = l.GetPlatformUserId()
			}
			names = append(names, "@"+name+" ("+l.GetId()+")")
		}
		fields = append(fields, kit2.Field{Key: "linked accounts", Value: strings.Join(names, ", ")})
	}

	// Fullsend grants (active conversations).
	switch grants, err := m.rpcMsgFullsend(ctx, c.GetId()); {
	case err != nil:
		fields = append(fields, kit2.Field{Key: "fullsend active", Value: "unavailable — " + err.Error()})
	case len(grants) == 0:
		fields = append(fields, kit2.Field{Key: "fullsend active", Value: "0"})
	default:
		names := make([]string, 0, len(grants))
		for _, g := range grants {
			names = append(names, g.GetConversationId())
		}
		fields = append(fields, kit2.Field{Key: "fullsend active", Value: fmt.Sprintf("%d — %s", len(grants), strings.Join(names, ", "))})
	}

	// Dead-lettered deliveries: count first, then one field per delivery (the retry cache).
	switch dls, err := m.rpcMsgDeadLetters(ctx, c.GetId()); {
	case err != nil:
		fields = append(fields, kit2.Field{Key: "dead-lettered", Value: "unavailable — " + err.Error()})
	case len(dls) == 0:
		fields = append(fields, kit2.Field{Key: "dead-lettered", Value: "0"})
		m.setDeadCache(c.GetId(), nil)
	default:
		m.setDeadCache(c.GetId(), dls)
		fields = append(fields, kit2.Field{Key: "dead-lettered", Value: fmt.Sprintf("%d — press R to retry the oldest", len(dls))})
		for _, d := range dls {
			id8 := d.GetId()
			if len(id8) > 8 {
				id8 = id8[:8]
			}
			fields = append(fields, kit2.Field{
				Key:   "dl " + id8,
				Value: fmt.Sprintf("%s · %d attempts · %s", d.GetKind(), d.GetAttempts(), d.GetLastError()),
			})
		}
	}

	// Token keys only — NEVER values (the server holds them as write-only tenant secrets).
	keys := make([]string, 0, len(c.GetCredentials()))
	for _, cr := range c.GetCredentials() {
		keys = append(keys, cr.GetKey())
	}
	tokens := "none stored"
	if len(keys) > 0 {
		tokens = strings.Join(keys, ", ") + " stored"
	}
	fields = append(fields, kit2.Field{Key: "tokens", Value: tokens})

	return "Messaging: " + connTitle(c), fields, "", nil
}

// msgTimeOrNever renders a timestamp, or "never" when unset (the detail's last-event line).
func msgTimeOrNever(ts screenkit.Timestamp) string {
	if ts == nil || !ts.IsValid() {
		return "never"
	}
	return screenkit.FmtTime(ts)
}

func (m *Model) setDeadCache(connID string, dls []*apiv1.MessagingDelivery) {
	if m.msgDead == nil {
		m.msgDead = map[string][]*apiv1.MessagingDelivery{}
	}
	m.msgDead[connID] = dls
}

// --- actions --------------------------------------------------------------

// messagingActions builds the pane's entity-bound actions. Read-only credentials (msgDenied) get
// NO write actions at all — the reason is rendered, not enforced silently (D9).
func (m *Model) messagingActions(item kit2.Item) []kit2.Action {
	if m.msgDenied != "" || item.ID == "messaging-access" || item.ID == "" {
		return nil
	}
	c := m.msgConns[item.ID]
	if c == nil {
		return nil
	}
	id, name := c.GetId(), connTitle(c)
	var acts []kit2.Action

	// T — rotate tokens (the setup form's step 2, reused).
	acts = append(acts, kit2.Action{Label: "rotate tokens", Key: "T", Source: messagingSourceName,
		UI: func() tea.Cmd { m.openTokensForm(id); return nil }})

	// t — enable/disable. Optimistic Meta swap; rollback refreshes.
	enabled := c.GetEnabled()
	newEnabled := !enabled
	toggleWord := "disable"
	if !enabled {
		toggleWord = "enable"
	}
	acts = append(acts, kit2.Action{
		Label: toggleWord, Key: "t", Source: messagingSourceName,
		Apply:    func() { m.setConnEnabledLocally(id, newEnabled) },
		Rollback: func() { m.setConnEnabledLocally(id, enabled) },
		Do: func(ctx context.Context) error {
			_, err := m.rpcMsgUpdateConnection(ctx, &apiv1.UpdateConnectionRequest{Id: id, Enabled: &newEnabled})
			return err
		},
	})

	// p — pairing code (only when the credential may pair).
	if m.msgAccess != nil && m.msgAccess.GetCanPair() && c.GetKind() == "slack" {
		acts = append(acts, kit2.Action{Label: "generate pairing code", Key: "p", Source: messagingSourceName,
			UI: func() tea.Cmd { return m.startPairingFor(id) }})
	}

	// d — edit defaults (needs at least one active link).
	if links := m.msgLinks[id]; len(links) > 0 {
		target := links[0]
		var multi bool
		if len(links) > 1 {
			multi = true
		}
		acts = append(acts, kit2.Action{Label: "edit defaults", Key: "d", Source: messagingSourceName,
			UI: func() tea.Cmd {
				m.openDefaultsForm(id, target.GetId(), multi)
				return nil
			}})
	}

	// m — send test message (basic self-test, no user steps).
	acts = append(acts, kit2.Action{Label: "send test message", Key: "m", Source: messagingSourceName,
		UI: func() tea.Cmd { return m.runSelfTestMsg(id, false) }})

	// M — full self-test (needs the masked test-user token form).
	acts = append(acts, kit2.Action{Label: "run full self-test", Key: "M", Source: messagingSourceName,
		UI: func() tea.Cmd { m.openTestTokenForm(id); return nil }})

	// R — retry the OLDEST dead-lettered delivery (only when some are cached).
	if dls := m.msgDead[id]; len(dls) > 0 {
		oldest := dls[0]
		id8 := oldest.GetId()
		if len(id8) > 8 {
			id8 = id8[:8]
		}
		acts = append(acts, kit2.Action{Label: "retry delivery " + id8, Key: "R", Source: messagingSourceName,
			Apply:    func() { m.setDeadCache(id, dls[1:]) },
			Rollback: func() { m.setDeadCache(id, dls) },
			Do:       func(ctx context.Context) error { return m.rpcMsgRetryDelivery(ctx, oldest.GetId()) }})
	}

	// v — revoke the first active link (the detail lists the rest). DECISION (revisitable, D-plan).
	if links := m.msgLinks[id]; len(links) > 0 {
		target := links[0]
		name := target.GetPlatformDisplayName()
		if name == "" {
			name = target.GetPlatformUserId()
		}
		acts = append(acts, kit2.Action{
			Label: "revoke link", Key: "v", Danger: true, Source: messagingSourceName,
			Confirm:  "Revoke the link for @" + name + "?\nThey will no longer be able to chat with Orchicon from Slack.",
			Apply:    func() { m.setLinksLocally(id, links[1:]) },
			Rollback: func() { m.setLinksLocally(id, links) },
			Do:       func(ctx context.Context) error { return m.rpcMsgRevokeLink(ctx, target.GetId()) },
		})
	}

	// x — delete the connection (confirmed; destructive).
	acts = append(acts, kit2.Action{
		Label: "delete connection", Key: "x", Danger: true, Source: messagingSourceName,
		Confirm: "Delete the connection " + name + "?\n" +
			"Its stored tokens and every linked account are removed. There is no undo.",
		Apply:    func() { m.RemoveRow(messagingSourceName, id) },
		Rollback: func() { m.Refresh(messagingSourceName) },
		Do:       func(ctx context.Context) error { return m.rpcMsgDeleteConnection(ctx, id) },
	})
	return acts
}

// setConnEnabledLocally rewrites the row's status word (the optimistic edit the mutation layer
// rolls back on failure).
func (m *Model) setConnEnabledLocally(id string, enabled bool) {
	c := m.msgConns[id]
	if c != nil {
		// proto.Clone (never a struct copy — the generated message carries a mutex).
		nc := proto.Clone(c).(*apiv1.MessagingConnection)
		nc.Enabled = enabled
		m.msgConns[id] = nc
	}
	word := "disabled"
	if enabled {
		word = "connected"
	}
	m.MutateRow(messagingSourceName, id, func(r *kit2.Row) {
		// Rebuild the status word IN PLACE: Meta is "kind · status · rest" where rest is "N linked"
		// (optionally followed by " · setup incomplete"). Replace ONLY the middle segment — a
		// fixed-length slice of the previous word corrupts it whenever the status isn't "unknown".
		parts := strings.SplitN(r.Meta, " · ", 3)
		if len(parts) == 3 {
			r.Meta = parts[0] + " · " + word + " · " + parts[2]
		}
	})
}

// setLinksLocally replaces a connection's cached links (the revoke rollback).
func (m *Model) setLinksLocally(id string, links []*apiv1.MessagingLink) {
	if m.msgLinks == nil {
		m.msgLinks = map[string][]*apiv1.MessagingLink{}
	}
	m.msgLinks[id] = links
}

// --- token validation (byte-for-byte port of setupState.ts validateTokenPrefix) ---------------

// validateTokenPrefix returns a plain-English error to show UNDER the field, or "" when the value
// is empty (not yet judged) or plausible. The bot field's xoxp message is the AC2 evidence.
func validateTokenPrefix(field, value string) string {
	if value == "" {
		return ""
	}
	if field == "bot" {
		switch {
		case strings.HasPrefix(value, "xoxp-"):
			return "That's a user token (xoxp-). Paste the Bot User OAuth Token — it starts with xoxb-."
		case strings.HasPrefix(value, "xapp-"):
			return "That's the App-Level Token — it belongs in the other field."
		case !strings.HasPrefix(value, "xoxb-"):
			return "Bot tokens start with xoxb-."
		}
		return ""
	}
	// app field
	switch {
	case strings.HasPrefix(value, "xoxb-"):
		return "That's a bot token (xoxb-). Paste the App-Level Token — it starts with xapp-."
	case strings.HasPrefix(value, "xoxp-"):
		return "That's a user token (xoxp-). Paste the App-Level Token — it starts with xapp-."
	case !strings.HasPrefix(value, "xapp-"):
		return "App-level tokens start with xapp-."
	}
	return ""
}

// msgTokenValidator wraps validateTokenPrefix into a kit2 field validator.
func msgTokenValidator(field string) func(string) error {
	return func(v string) error {
		if msg := validateTokenPrefix(field, v); msg != "" {
			return errors.New(msg)
		}
		return nil
	}
}

// --- quiet-hours zone default ------------------------------------------------

// msgLocalZone is the quiet-hours timezone default: the local IANA zone. time.Local.String() is a
// location NAME when loaded from $TZ; "Local"/"" ⇒ read $TZ, else "UTC".
func msgLocalZone() string {
	name := time.Local.String()
	if name != "" && name != "Local" {
		if _, err := time.LoadLocation(name); err == nil {
			return name
		}
	}
	if tz := os.Getenv("TZ"); tz != "" {
		if _, err := time.LoadLocation(tz); err == nil {
			return tz
		}
	}
	return "UTC"
}

// conn unused guard: the connect import is used by initMessagingRPCs above.
var _ = connect.NewClient[any, any]
