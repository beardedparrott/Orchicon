// messaging_setup.go — the Control → Messaging setup wizard (Messaging epic, task 10).
//
// Five steps mirroring the GUI (frontend/src/components/messaging/*): create the app, paste tokens,
// pair, defaults, test. Non-input steps are kit2 Dialogs; input steps are kit2 Forms opened through
// the same inline detail editor the screen's `n`/`e` chords use. Every WRITE runs through the ONE
// mutation executor; the wizard advances when the mutate.Result with its Name lands (plan D7), and
// the RPC results the wizard must render are captured by the Do closure into a struct the closure
// owns — never rendered from the mutation goroutine.
//
// Token values are write-only end to end (plan D8): the form fields are KSecret (masked), the
// captured strings are zeroed after the RPC, and the saved-state panel shows "•••• saved".
package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/mutate"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
)

// --- wizard state (plan D4: nil on the Model = no setup in progress) ---------------------------

type messagingWizard struct {
	step   int // msgStepCreate … msgStepDone, plus msgStepTest
	connID string
	// fromWizard marks a wizard opened by the `n` flow (as opposed to a lone action), so the
	// defaults save knows to advance to the test step.
	fromWizard bool

	manifest  string // GetSlackManifestResponse.ManifestJson
	createURL string // "" ⇒ only "copy manifest" is offered

	// out is written by the mutation goroutine (captured RPC results) and read ONLY after its
	// mutate.Result lands — the plan D7 hand-off.
	out *msgWizOut

	teamName    string
	tokensSaved bool

	codeID, code string
	expiresAt    time.Time
	pairState    string // pending | linked | expired
	linkedAs     string
	linkID       string

	selfTest *apiv1.RunSelfTestResponse
}

// msgWizOut carries the RPC responses a mutation captured for the wizard to render.
type msgWizOut struct {
	validate *apiv1.ValidateCredentialsResponse
	conn     *apiv1.MessagingConnection
	pairing  *apiv1.CreatePairingCodeResponse
	selfTest *apiv1.RunSelfTestResponse
	link     *apiv1.MessagingLink
}

// --- messages ------------------------------------------------------------------------------

type msgManifestMsg struct {
	resp *apiv1.GetSlackManifestResponse
	err  error
}

type msgPairTickMsg struct{ codeID string }

type msgPairStatusMsg struct {
	codeID string
	resp   *apiv1.GetPairingStatusResponse
	err    error
}

// --- entry (plan §4.1) ---------------------------------------------------------------------

// startMessagingSetup resumes the wizard at the step SERVER state implies (never stored locally).
func (m *Model) startMessagingSetup() tea.Cmd {
	if m.msgDenied != "" {
		m.Fail("Messaging is read-only for this credential (needs messaging:write)")
		return nil
	}
	var conn *apiv1.MessagingConnection
	for _, id := range m.msgOrder {
		if c := m.msgConns[id]; c != nil && c.GetKind() == "slack" {
			conn = c
			break
		}
	}
	w := &messagingWizard{fromWizard: true}
	if conn != nil {
		step := messagingSetupStep(conn, m.msgLinks[conn.GetId()])
		if step == msgStepDone {
			m.Notice("Slack is already set up — use T to rotate tokens or p to pair another account")
			return nil
		}
		w.step, w.connID = step, conn.GetId()
	} else {
		w.step = msgStepCreate
	}
	m.msgWiz = w
	switch w.step {
	case msgStepCreate:
		return m.loadManifest()
	case msgStepTokens:
		m.openTokensForm(w.connID)
		return nil
	default: // msgStepPair
		return m.startPairing()
	}
}

// firstSlackConn is the connection the wizard/actions operate on when none is selected.
func (m *Model) firstSlackConn() *apiv1.MessagingConnection {
	for _, id := range m.msgOrder {
		if c := m.msgConns[id]; c != nil && c.GetKind() == "slack" {
			return c
		}
	}
	return nil
}

// ensureWiz points the model at a wizard for connID at the given step (form openers run on the UI
// thread, so they may set this safely; the mutation goroutine never touches m.msgWiz itself).
func (m *Model) ensureWiz(connID string, step int) *messagingWizard {
	if m.msgWiz == nil || m.msgWiz.connID != connID {
		m.msgWiz = &messagingWizard{step: step, connID: connID, out: &msgWizOut{}}
	}
	if m.msgWiz.out == nil {
		m.msgWiz.out = &msgWizOut{}
	}
	return m.msgWiz
}

// loadManifest fetches the app manifest + create-app URL (a READ — not the mutation executor).
func (m *Model) loadManifest() tea.Cmd {
	fn := m.rpcMsgManifest
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		resp, err := fn(ctx)
		return msgManifestMsg{resp: resp, err: err}
	}
}

// onManifest stores the manifest and opens step 1.
func (m *Model) onManifest(msg msgManifestMsg) tea.Cmd {
	w := m.msgWiz
	if w == nil {
		return nil
	}
	if msg.err != nil {
		m.Fail("couldn't load the Slack app manifest: " + msg.err.Error())
		m.msgWiz = nil
		return nil
	}
	w.manifest = msg.resp.GetManifestJson()
	w.createURL = msg.resp.GetCreateAppUrl()
	m.openCreateAppDialog()
	return nil
}

// --- step 1: create the app (Dialog) ----------------------------------------------------------

// openCreateAppDialog shows the create-app URL and the manifest copy gestures. Dialog keys are
// arrows + enter only (kit2 has no letter accelerators), so the body never promises `c:`/`m:`.
func (m *Model) openCreateAppDialog() {
	w := m.msgWiz
	if w == nil {
		return
	}
	body := "Create a Slack app from Orchicon's manifest, then install it to your workspace.\n"
	if w.createURL != "" {
		body += "\n" + w.createURL + "\n"
	}
	body += "\n←/→ choose · enter select · esc close"
	buttons := []string{"copy manifest"}
	if w.createURL != "" {
		buttons = []string{"copy link", "copy manifest"}
	}
	buttons = append(buttons, "next", "cancel")
	d := kit2.NewDialog("Set up Slack — 1/5 Create the app", body, buttons...)
	m.Open = d
	m.OnDialog = func(choice string) tea.Cmd {
		switch choice {
		case "copy link":
			cmd := m.copyClip(w.createURL)
			m.Notice("Copied. Open it in your browser")
			m.openCreateAppDialog() // re-open (D3): the dialog must survive the copy
			return cmd
		case "copy manifest":
			cmd := m.copyClip(w.manifest)
			m.Notice(`Copied the manifest. Paste it into Slack's "From a manifest" dialog`)
			m.openCreateAppDialog()
			return cmd
		case "next":
			m.openTokensForm(w.connID)
			return nil
		default: // "cancel" or dismissed
			m.msgWiz = nil
			return nil
		}
	}
}

// --- step 2: tokens (Form) ---------------------------------------------------------------------

// openTokensForm is the wizard's step 2 and the `T` rotate action: masked KSecret fields with the
// GUI's prefix validation. Rotate mode leaves the fields optional — an empty one means "use stored"
// (ValidateCredentialsRequest.connection_id); the server rejects both-empty.
func (m *Model) openTokensForm(connID string) {
	m.ensureWiz(connID, msgStepTokens)
	rotate := connID != ""
	appSpec := kit2.FieldSpec{Name: "app_token", Label: "App-Level Token (xapp-…)", Kind: kit2.KSecret, Required: !rotate, Validate: msgTokenValidator("app")}
	botSpec := kit2.FieldSpec{Name: "bot_token", Label: "Bot User OAuth Token (xoxb-…)", Kind: kit2.KSecret, Required: !rotate, Validate: msgTokenValidator("bot")}
	title := "Set up Slack — 2/5 Paste tokens"
	note := "Save & check validates both tokens with Slack, then stores them as tenant secrets. They are never shown again."
	if rotate {
		title = "Rotate Slack tokens"
		note = "Leave a field empty to keep the stored token. Save & check validates, then stores the new values as tenant secrets."
	}
	f := kit2.NewForm(title, appSpec, botSpec)
	f.Note = note
	// connID is captured by value: the form is the UI thread's, the mutation reads it after.
	target := connID
	f.OnSubmit = func(v map[string]string, _ map[string][]string) (tea.Cmd, error) {
		app, bot := v["app_token"], v["bot_token"]
		if app == "" && bot == "" && target != "" {
			return nil, errors.New("paste at least one new token, or leave the form to keep the stored ones")
		}
		out := &msgWizOut{}
		if m.msgWiz == nil || m.msgWiz.out == nil {
			m.ensureWiz(target, msgStepTokens).out = out
		} else {
			m.msgWiz.out = out
		}
		return m.Mutate(mutate.Request{
			Name: msgMutSaveTokens, Source: messagingSourceName,
			Do: func(ctx context.Context) error {
				res, err := m.rpcMsgValidate(ctx, &apiv1.ValidateCredentialsRequest{
					Kind: "slack", AppToken: app, BotToken: bot, ConnectionId: target,
				})
				if err != nil {
					return err
				}
				out.validate = res
				if !res.GetOk() {
					return errors.New("Slack rejected the tokens — see the checks")
				}
				// Save shape (GUI parity, frontend/src/api/messaging.ts useSaveSlackConnection):
				// create = {kind slack, display name from team, disabled until linked, values};
				// existing = UpdateConnection with only the non-empty values.
				vals := map[string]string{}
				if app != "" {
					vals["app_token"] = app
				}
				if bot != "" {
					vals["bot_token"] = bot
				}
				if target == "" {
					name := "Slack"
					if res.GetTeamName() != "" {
						name = "Slack — " + res.GetTeamName()
					}
					conn, err := m.rpcMsgCreateConnection(ctx, &apiv1.CreateConnectionRequest{
						Kind: "slack", DisplayName: name, Enabled: false, CredentialValues: vals,
					})
					if err != nil {
						return err
					}
					out.conn = conn
				} else {
					conn, err := m.rpcMsgUpdateConnection(ctx, &apiv1.UpdateConnectionRequest{
						Id: target, CredentialValues: vals,
					})
					if err != nil {
						return err
					}
					out.conn = conn
				}
				// D8: the tokens are stored server-side as tenant secrets; zero the locals this
				// closure holds. (The request payload itself is already on the wire and must not
				// be mutated underneath the recorder/transport.)
				app, bot = "", ""
				return nil
			},
		}), nil
	}
	m.Base.BeginDetailEdit(f.Title, f)
}

// --- step 3: pairing (Dialog + poll) ----------------------------------------------------------------

// startPairingFor is the `p` action: pair another account on an existing connection.
func (m *Model) startPairingFor(connID string) tea.Cmd {
	m.ensureWiz(connID, msgStepPair)
	if m.msgAccess == nil || !m.msgAccess.GetCanPair() {
		m.Fail("pairing needs messaging:pair")
		return nil
	}
	return m.startPairing()
}

// startPairing asks the server for a code and opens the pairing dialog. There is NO WatchPairing
// RPC: the plan D6 poll (2s ticks, stale codeIDs dropped) replaces it.
func (m *Model) startPairing() tea.Cmd {
	w := m.msgWiz
	if w == nil || w.connID == "" {
		return nil
	}
	if m.msgAccess != nil && !m.msgAccess.GetCanPair() {
		m.Fail("pairing needs messaging:pair")
		return nil
	}
	connID := w.connID
	out := w.out
	if out == nil {
		out = &msgWizOut{}
		w.out = out
	}
	return m.Mutate(mutate.Request{
		Name: msgMutPair, Source: messagingSourceName,
		Do: func(ctx context.Context) error {
			resp, err := m.rpcMsgCreatePairing(ctx, connID)
			if err != nil {
				return err
			}
			out.pairing = resp
			return nil
		},
	})
}

// pairTick arms the next status poll (D6: one 2s tick per code).
func (m *Model) pairTick(codeID string) tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return msgPairTickMsg{codeID} })
}

// onPairTick re-reads the pairing status off the UI goroutine; a tick whose codeID is not the
// CURRENT code is dropped (a stale timer must never resurrect a closed dialog).
func (m *Model) onPairTick(msg msgPairTickMsg) tea.Cmd {
	w := m.msgWiz
	if w == nil || msg.codeID != w.codeID || w.pairState != "pending" {
		return nil
	}
	fn := m.rpcMsgPairingStatus
	codeID := msg.codeID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		resp, err := fn(ctx, codeID)
		return msgPairStatusMsg{codeID: codeID, resp: resp, err: err}
	}
}

// onPairStatus rewrites the pairing dialog in place and keeps polling while pending.
func (m *Model) onPairStatus(msg msgPairStatusMsg) tea.Cmd {
	w := m.msgWiz
	if w == nil || msg.codeID != w.codeID {
		return nil
	}
	var pollErr string
	switch {
	case msg.err != nil:
		pollErr = msg.err.Error()
	case msg.resp.GetState() == "linked":
		w.pairState = "linked"
		w.linkedAs = msg.resp.GetPlatformDisplayName()
		w.linkID = msg.resp.GetLinkId()
	case msg.resp.GetState() == "expired":
		w.pairState = "expired"
	default:
		if msg.resp.GetExpiresAt() != nil && msg.resp.GetExpiresAt().IsValid() {
			w.expiresAt = msg.resp.GetExpiresAt().AsTime()
		}
		if time.Until(w.expiresAt) <= 0 {
			w.pairState = "expired"
		}
	}
	// Only rewrite the dialog while it is STILL the pairing dialog — the operator may have moved on.
	if m.Open != nil && strings.HasPrefix(m.Open.Title, "Set up Slack — 3/5") {
		m.openPairingDialog(pollErr)
	}
	if w.pairState == "linked" {
		return tea.Batch(m.maybeEnableConnection(w.connID), m.Refresh(messagingSourceName))
	}
	if w.pairState == "pending" && pollErr == "" {
		return m.pairTick(msg.codeID)
	}
	return nil
}

// maybeEnableConnection enables a freshly-linked connection through the mutation executor
// (GUI parity, SlackSetup.tsx:113).
func (m *Model) maybeEnableConnection(connID string) tea.Cmd {
	c := m.msgConns[connID]
	if c == nil || c.GetEnabled() {
		return nil
	}
	enabled := true
	return m.Mutate(mutate.Request{
		Name: "enable Slack connection", Source: messagingSourceName,
		Do: func(ctx context.Context) error {
			_, err := m.rpcMsgUpdateConnection(ctx, &apiv1.UpdateConnectionRequest{Id: connID, Enabled: &enabled})
			return err
		},
	})
}

// openPairingDialog renders the pairing step's dialog body for the wizard's current state.
func (m *Model) openPairingDialog(pollErr string) {
	w := m.msgWiz
	if w == nil {
		return
	}
	var body string
	var buttons []string
	switch w.pairState {
	case "linked":
		body = "✅ Linked as @" + w.linkedAs + "\n\n←/→ choose · enter select · esc close"
		buttons = []string{"defaults", "close"}
	case "expired":
		body = "Code expired.\n\n←/→ choose · enter select · esc close"
		buttons = []string{"new code", "close"}
	default:
		remaining := time.Until(w.expiresAt)
		if remaining < 0 {
			remaining = 0
		}
		body = "DM the Orchicon bot in Slack and send:\n\n" + bigCode(w.code) +
			"\n\nExpires in " + mmss(remaining) + "\nWaiting for Slack…"
		if pollErr != "" {
			body += "\nCouldn't check status: " + pollErr + " — retrying"
		}
		body += "\n\n←/→ choose · enter select · esc close"
		buttons = []string{"new code", "cancel"}
	}
	m.Open = kit2.NewDialog("Set up Slack — 3/5 Link your account", body, buttons...)
	m.OnDialog = func(choice string) tea.Cmd {
		switch choice {
		case "new code":
			return m.startPairing()
		case "defaults":
			w.step = msgStepDone
			m.openDefaultsFormForLink(w.connID, w.linkID)
			return nil
		default: // cancel / close / dismissed
			m.msgWiz = nil
			return nil
		}
	}
}

// bigCode spaces the code's runes so it reads large in a cell grid (plan §4.4).
func bigCode(code string) string {
	spaced := strings.Join(strings.Split(code, ""), " ")
	return lipgloss.NewStyle().Bold(true).Render(spaced)
}

// mmss renders a duration as m:ss.
func mmss(d time.Duration) string {
	sec := int(d.Seconds())
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// --- step 4: defaults (Form) ----------------------------------------------------------------------

// msgAlertClasses is the GUI's ALERT_CLASSES list (setupState.ts): wire keys from
// internal/channels/notifier/classes.go, doc-table order.
var msgAlertClasses = []struct{ key, label string }{
	{"work_item", "Work item succeeded / failed"},
	{"run_failed", "Run failed (no work item)"},
	{"run_succeeded", "Run succeeded (no work item)"},
	{"approval", "Approval required"},
	{"recovery", "Recovery escalated"},
	{"automation", "Automation finished"},
	{"stalled", "Execution stalled"},
}

// msgMaxFavourites mirrors setupState.ts MAX_FAVOURITES.
const msgMaxFavourites = 10

// msgQuietHHMM accepts HH:MM (24h) or empty.
var msgQuietHHMM = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// activeLinks returns the connection's non-revoked links.
func (m *Model) activeLinks(connID string) []*apiv1.MessagingLink {
	var out []*apiv1.MessagingLink
	for _, l := range m.msgLinks[connID] {
		if l.GetRevokedAt() == nil || !l.GetRevokedAt().IsValid() {
			out = append(out, l)
		}
	}
	return out
}

// msgLink returns the link the defaults form edits: by id when known, else the connection's first
// active link.
func (m *Model) msgLink(connID, linkID string) *apiv1.MessagingLink {
	for _, l := range m.msgLinks[connID] {
		if l.GetRevokedAt() != nil && l.GetRevokedAt().IsValid() {
			continue
		}
		if linkID == "" || l.GetId() == linkID {
			return l
		}
	}
	return nil
}

// openDefaultsForm is the `d` action (and the wizard's post-link step): the defaults form is
// seeded from the cached link, with a link picker when the connection has >1 active link.
func (m *Model) openDefaultsForm(connID, linkID string, _ bool) {
	m.openDefaultsFormForLink(connID, linkID)
}

// openDefaultsFormForLink builds the defaults form seeded from the cached link.
func (m *Model) openDefaultsFormForLink(connID, linkID string) {
	multi := len(m.activeLinks(connID)) > 1
	link := m.msgLink(connID, linkID)
	if link == nil {
		m.Fail("no linked account to set defaults for — pair first (p)")
		return
	}
	w := m.ensureWiz(connID, msgStepDone)
	w.linkID = link.GetId()

	// Seed the alert prefs from the stored JSON (tolerant parse, GUI parseAlertPrefs).
	preset, classes, footer := msgParseAlertPrefs(link.GetAlertPrefsJson())

	specs := []kit2.FieldSpec{}
	if multi {
		var opts []kit2.Option
		for _, l := range m.activeLinks(connID) {
			name := l.GetPlatformDisplayName()
			if name == "" {
				name = l.GetPlatformUserId()
			}
			opts = append(opts, kit2.Option{Value: l.GetId(), Label: "@" + name})
		}
		specs = append(specs, kit2.FieldSpec{Name: "link", Label: "Linked account", Kind: kit2.KSelect,
			Options: opts, Initial: link.GetId(), Required: true})
	}
	specs = append(specs,
		kit2.FieldSpec{Name: "project", Label: "Default project id", Kind: kit2.KText, Initial: link.GetDefaultProjectId(),
			Placeholder: "e.g. proj_abc123 (text id — no project picker on Control)"},
		kit2.FieldSpec{Name: "mode", Label: "Default mode", Kind: kit2.KSelect,
			Options: []kit2.Option{
				{Value: "brainstorm", Label: "Brainstorm"},
				{Value: "iteration", Label: "Iteration"},
				{Value: "quick_work", Label: "Quick Work"},
			},
			Initial: msgDefaultMode(link.GetDefaultMode())},
	)
	specs = append(specs, kit2.FieldSpec{
		Name: "default_model", Label: "Default model", Kind: kit2.KModel,
		Initial: link.GetDefaultModelRef(), Validate: validModelRef,
		Placeholder: "— none — (enter to choose a model)",
	})
	for k := 1; k <= msgMaxFavourites; k++ {
		name := fmt.Sprintf("fav_%d", k)
		initial := ""
		if k-1 < len(link.GetFavouriteModelRefs()) {
			initial = link.GetFavouriteModelRefs()[k-1]
		}
		prev := fmt.Sprintf("fav_%d", k-1)
		visible := func(values map[string]string) bool {
			if k == 1 {
				return true
			}
			return values[prev] != ""
		}
		specs = append(specs, kit2.FieldSpec{Name: name, Label: fmt.Sprintf("Favourite model %d", k),
			Kind: kit2.KModel, Initial: initial, Validate: validModelRef, Visible: visible,
			Placeholder: "— (enter to choose)"})
	}
	specs = append(specs, kit2.FieldSpec{Name: "alert_preset", Label: "Alert preset", Kind: kit2.KSelect,
		Options: []kit2.Option{
			{Value: "important", Label: "Important only"},
			{Value: "everything", Label: "Everything"},
			{Value: "off", Label: "Off"},
		}, Initial: preset})
	for _, c := range msgAlertClasses {
		initial := ""
		if v, ok := classes[c.key]; ok {
			initial = fmt.Sprintf("%t", v)
		}
		specs = append(specs, kit2.FieldSpec{Name: "alert_" + c.key, Label: c.label, Kind: kit2.KCheckbox, Initial: initial})
	}
	qh := link.GetQuietHours()
	quietStart, quietEnd, quietTZ := "", "", msgLocalZone()
	if qh != nil {
		quietStart, quietEnd, quietTZ = qh.GetStart(), qh.GetEnd(), qh.GetTz()
		if quietTZ == "" {
			quietTZ = msgLocalZone()
		}
	}
	ttl := link.GetFullsendTtlSeconds()
	ttlStr := "7200"
	if ttl > 0 {
		ttlStr = fmt.Sprintf("%d", ttl)
	}
	specs = append(specs,
		kit2.FieldSpec{Name: "quiet_start", Label: "Quiet hours start (HH:MM, empty = off)", Kind: kit2.KText,
			Initial: quietStart, Validate: msgValidateHHMM},
		kit2.FieldSpec{Name: "quiet_end", Label: "Quiet hours end (HH:MM)", Kind: kit2.KText,
			Initial: quietEnd, Validate: msgValidateHHMM},
		kit2.FieldSpec{Name: "quiet_tz", Label: "Quiet hours timezone (IANA)", Kind: kit2.KText,
			Initial: quietTZ, Validate: msgValidateTZ},
		kit2.FieldSpec{Name: "fullsend_ttl", Label: "Fullsend time limit", Kind: kit2.KSelect,
			Options: []kit2.Option{
				{Value: "1800", Label: "30 minutes"},
				{Value: "3600", Label: "1 hour"},
				{Value: "7200", Label: "2 hours"},
				{Value: "14400", Label: "4 hours"},
				{Value: "28800", Label: "8 hours"},
			}, Initial: ttlStr},
		kit2.FieldSpec{Name: "reply_footer", Label: "Show reply footer", Kind: kit2.KCheckbox,
			Initial: fmt.Sprintf("%t", footer)},
	)

	f := kit2.NewForm("Messaging defaults", specs...)
	f.Note = "Saved on the linked account with UpdateLink. Empty favourite slots close the list."
	// The SHARED model picker: entering a KModel field opens it, and finishModelPicker writes the
	// committed ref back into THIS form (model_picker.go).
	f.OnOpenModelPicker = func(name, current string) tea.Cmd {
		return m.openModelPicker(name, current)
	}
	targetLink := link.GetId()
	f.OnSubmit = func(v map[string]string, _ map[string][]string) (tea.Cmd, error) {
		if sel, ok := v["link"]; ok && sel != "" {
			targetLink = sel
		}
		req := m.buildUpdateLinkRequest(targetLink, v, classes)
		out := m.msgWiz.out
		return m.Mutate(mutate.Request{
			Name: msgMutDefaults, Source: messagingSourceName,
			Do: func(ctx context.Context) error {
				l, err := m.rpcMsgUpdateLink(ctx, req)
				if err != nil {
					return err
				}
				if out != nil {
					out.link = l
				}
				return nil
			},
		}), nil
	}
	m.Base.BeginDetailEdit(f.Title, f)
}

// buildUpdateLinkRequest assembles the ONE UpdateLink payload (GUI DefaultsForm.tsx parity):
// pointers only for fields the request carries; favourites are the non-empty fav_1..10 in order,
// deduped; alert_prefs_json keeps the notifier's keys ({preset, classes, reply_footer}).
func (m *Model) buildUpdateLinkRequest(linkID string, v map[string]string, storedClasses map[string]bool) *apiv1.UpdateLinkRequest {
	req := &apiv1.UpdateLinkRequest{Id: linkID}
	if p := strings.TrimSpace(v["project"]); p != "" {
		req.DefaultProjectId = &p
	}
	if mode := v["mode"]; mode != "" {
		req.DefaultMode = &mode
	}
	// An empty model ref CLEARS the default (proto: empty string ⇒ NULL).
	ref := v["default_model"]
	req.DefaultModelRef = &ref
	var favs []string
	seen := map[string]bool{}
	for k := 1; k <= msgMaxFavourites; k++ {
		r := strings.TrimSpace(v[fmt.Sprintf("fav_%d", k)])
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		favs = append(favs, r)
	}
	if len(favs) > 0 {
		req.FavouriteModelRefs = &apiv1.FavouriteModelRefs{Refs: favs}
	}
	prefs := map[string]any{"preset": msgOrDefaultPreset(v["alert_preset"])}
	cls := map[string]bool{}
	for _, c := range msgAlertClasses {
		if cur, ok := v["alert_"+c.key]; ok && cur == "true" {
			cls[c.key] = true
		} else if stored, ok := storedClasses[c.key]; ok && stored {
			// Untouched by the operator: keep what the preset stored.
			cls[c.key] = stored
		}
	}
	prefs["classes"] = cls
	prefs["reply_footer"] = v["reply_footer"] == "true"
	if b, err := json.Marshal(prefs); err == nil {
		s := string(b)
		req.AlertPrefsJson = &s
	}
	qh := &apiv1.MessagingQuietHours{Start: v["quiet_start"], End: v["quiet_end"]}
	if tz := v["quiet_tz"]; tz != "" {
		qh.Tz = tz
	}
	req.QuietHours = qh
	if ttl, err := strconv.Atoi(v["fullsend_ttl"]); err == nil && ttl > 0 {
		ttl32 := int32(ttl)
		req.FullsendTtlSeconds = &ttl32
	}
	return req
}

// msgOrDefaultPreset validates the preset value (unknown ⇒ important, GUI parity).
func msgOrDefaultPreset(p string) string {
	switch p {
	case "everything", "off":
		return p
	default:
		return "important"
	}
}

// msgParseAlertPrefs tolerates absent/invalid JSON and falls back to the important preset
// (port of setupState.ts parseAlertPrefs).
func msgParseAlertPrefs(raw string) (preset string, classes map[string]bool, footer bool) {
	classes = map[string]bool{}
	preset = "important"
	if strings.TrimSpace(raw) == "" {
		return preset, classes, footer
	}
	var parsed struct {
		Preset      string          `json:"preset"`
		Classes     map[string]bool `json:"classes"`
		ReplyFooter *bool           `json:"reply_footer"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return preset, classes, footer
	}
	switch parsed.Preset {
	case "important", "everything", "off":
		preset = parsed.Preset
	}
	for _, c := range msgAlertClasses {
		if v, ok := parsed.Classes[c.key]; ok {
			classes[c.key] = v
		}
	}
	if parsed.ReplyFooter != nil {
		footer = *parsed.ReplyFooter
	}
	return preset, classes, footer
}

// msgValidateHHMM accepts HH:MM or empty.
func msgValidateHHMM(v string) error {
	if v == "" || msgQuietHHMM.MatchString(v) {
		return nil
	}
	return errors.New("use HH:MM (24-hour), e.g. 22:00")
}

// msgValidateTZ accepts a loadable IANA zone.
func msgValidateTZ(v string) error {
	if v == "" {
		return nil
	}
	if _, err := time.LoadLocation(v); err != nil {
		return errors.New("unknown IANA timezone — e.g. America/New_York")
	}
	return nil
}

// msgDefaultMode seeds the mode select (unknown/empty ⇒ brainstorm, GUI DEFAULT_MODE).
func msgDefaultMode(mode string) string {
	switch mode {
	case "iteration", "quick_work", "brainstorm":
		return mode
	default:
		return "brainstorm"
	}
}

// --- step 5: test (Dialog + masked test-user token form) -----------------------------------------

// openTestDialog is the wizard's final step: send a test message or run the full self-test.
func (m *Model) openTestDialog(connID string) {
	m.ensureWiz(connID, msgStepTest)
	m.openSelfTestChoiceDialog(connID, true)
}

// openSelfTestChoiceDialog offers the two test levels. fromWizard adds the "done" button that
// closes the wizard out.
func (m *Model) openSelfTestChoiceDialog(connID string, fromWizard bool) {
	body := "Send a test message to check the bot can reach you, or run the full automated " +
		"self-test (needs a Slack test-user token).\n\n←/→ choose · enter select · esc close"
	buttons := []string{"send test message", "full self-test"}
	if fromWizard {
		buttons = append(buttons, "done")
	}
	m.Open = kit2.NewDialog("Set up Slack — 5/5 Test", body, buttons...)
	m.OnDialog = func(choice string) tea.Cmd {
		switch choice {
		case "send test message":
			// The mutation cmd MUST be returned: dropping it leaves the wizard on the dialog while
			// RunSelfTest never runs, so the ✓/✗ report dialog never opens.
			return m.runSelfTestMsg(connID, false)
		case "full self-test":
			m.openTestTokenForm(connID)
			return nil
		default: // done / dismissed
			m.msgWiz = nil
			return nil
		}
	}
}

// runSelfTestMsg runs the BASIC self-test (no user steps) through the executor; the report dialog
// opens when the Result lands. It returns the mutation cmd so the UI thunk can dispatch it.
func (m *Model) runSelfTestMsg(connID string, includeUser bool) tea.Cmd {
	w := m.ensureWiz(connID, msgStepTest)
	out := w.out
	if out == nil {
		out = &msgWizOut{}
		w.out = out
	}
	return m.Mutate(mutate.Request{
		Name: msgMutSelfTest, Source: messagingSourceName,
		Do: func(ctx context.Context) error {
			resp, err := m.rpcMsgSelfTest(ctx, &apiv1.RunSelfTestRequest{
				ConnectionId: connID, IncludeUserSteps: includeUser,
			})
			if err != nil {
				return err
			}
			out.selfTest = resp
			return nil
		},
	})
}

// openTestTokenForm is the full self-test's masked test-user token entry (GUI SelfTestStep.tsx:44).
func (m *Model) openTestTokenForm(connID string) {
	m.ensureWiz(connID, msgStepTest)
	f := kit2.NewForm("Full self-test",
		kit2.FieldSpec{Name: "test_user_token", Label: "Slack test-user token (xoxp-…)", Kind: kit2.KSecret,
			Required: true, Validate: msgTestUserTokenValidator})
	f.Note = "Stored write-only as this connection's test-user token, then the full self-test runs."
	target := connID
	f.OnSubmit = func(v map[string]string, _ map[string][]string) (tea.Cmd, error) {
		tok := v["test_user_token"]
		out := m.msgWiz.out
		return m.Mutate(mutate.Request{
			Name: msgMutSelfTest, Source: messagingSourceName,
			Do: func(ctx context.Context) error {
				if _, err := m.rpcMsgUpdateConnection(ctx, &apiv1.UpdateConnectionRequest{
					Id: target, CredentialValues: map[string]string{"test_user_token": tok},
				}); err != nil {
					return err
				}
				// D8: the token is stored server-side; zero the local copy.
				tok = ""
				resp, err := m.rpcMsgSelfTest(ctx, &apiv1.RunSelfTestRequest{
					ConnectionId: target, IncludeUserSteps: true,
				})
				if err != nil {
					return err
				}
				if out != nil {
					out.selfTest = resp
				}
				return nil
			},
		}), nil
	}
	m.Base.BeginDetailEdit(f.Title, f)
}

// msgTestUserTokenValidator is the GUI SelfTestStep rule: the full self-test needs an xoxp- token.
func msgTestUserTokenValidator(v string) error {
	if !strings.HasPrefix(v, "xoxp-") {
		return errors.New("That is not a user token — the full self-test needs an xoxp- user token.")
	}
	return nil
}

// --- the mutation hook (plan §4.7) -----------------------------------------------------------------

// onMessagingMutation performs the wizard's per-step continuation. It returns nil unless the Result
// belongs to the messaging source AND a wizard (or a transient self-test context) is waiting on it.
func (m *Model) onMessagingMutation(res mutate.Result) tea.Cmd {
	if res.Source != messagingSourceName || m.msgWiz == nil {
		return nil
	}
	w := m.msgWiz
	out := w.out
	switch res.Name {
	case msgMutSaveTokens:
		if res.Err != nil {
			// Failure WITH checks: show the per-check results (the inline editor host has already
			// closed the form on submit — a dialog is the surface that can still say why).
			if out != nil && out.validate != nil && len(out.validate.GetChecks()) > 0 {
				m.Open = kit2.NewDialog("Slack rejected the tokens", renderChecks(out.validate.GetChecks())+
					"\n\n←/→ choose · enter select · esc close", "close")
				m.OnDialog = func(choice string) tea.Cmd { return nil }
			}
			return nil
		}
		if out.conn == nil {
			return nil
		}
		// Cache the server's connection (plan D7). m.msgConns is filled by fetchMessaging only, so a
		// connection CREATED in this session is absent from it — and the pairing step's
		// maybeEnableConnection looks the conn up there, which would make the enable a no-op right
		// after creating a Slack connection.
		if id := out.conn.GetId(); id != "" {
			if _, ok := m.msgConns[id]; !ok {
				m.msgOrder = append(m.msgOrder, id)
			}
			m.msgConns[id] = out.conn
		}
		w.connID = out.conn.GetId()
		w.tokensSaved = true
		if out.validate != nil {
			w.teamName = out.validate.GetTeamName()
		}
		m.clearForm() // the token form must not stay on screen with the values in it
		m.openTokensSavedDialog()
		return nil

	case msgMutPair:
		if res.Err != nil || out == nil || out.pairing == nil {
			return nil
		}
		w.codeID = out.pairing.GetCodeId()
		w.code = out.pairing.GetCode()
		if out.pairing.GetExpiresAt() != nil && out.pairing.GetExpiresAt().IsValid() {
			w.expiresAt = out.pairing.GetExpiresAt().AsTime()
		}
		w.pairState = "pending"
		m.openPairingDialog("")
		return m.pairTick(w.codeID)

	case msgMutDefaults:
		m.clearForm()
		if res.Err != nil {
			return nil
		}
		if out.link != nil {
			m.cacheLink(out.link)
		}
		if w.fromWizard {
			m.openTestDialog(w.connID)
		} else {
			m.Notice("defaults saved")
			m.msgWiz = nil
		}
		return m.Refresh(messagingSourceName)

	case msgMutSelfTest:
		if res.Err != nil || out == nil || out.selfTest == nil {
			return nil
		}
		m.openSelfTestReport(out.selfTest)
		return nil
	}
	return nil
}

// cacheLink replaces the cached link with its server-returned self (id, revoked state included).
func (m *Model) cacheLink(l *apiv1.MessagingLink) {
	if l == nil {
		return
	}
	conns := m.msgLinks[l.GetConnectionId()]
	for i, old := range conns {
		if old.GetId() == l.GetId() {
			conns[i] = l
			return
		}
	}
	m.msgLinks[l.GetConnectionId()] = append(conns, l)
}

// openTokensSavedDialog is the step-2 success panel: the per-check results plus the masked saved
// confirmation (never the token text — plan D8).
func (m *Model) openTokensSavedDialog() {
	w := m.msgWiz
	body := ""
	if w.out != nil && w.out.validate != nil && len(w.out.validate.GetChecks()) > 0 {
		body += renderChecks(w.out.validate.GetChecks()) + "\n"
	}
	if w.tokensSaved {
		body += "app token  •••• saved\nbot token  •••• saved"
	}
	body += "\n\n←/→ choose · enter select · esc close"
	m.Open = kit2.NewDialog("Set up Slack — 2/5 Tokens saved", body, "next", "close")
	m.OnDialog = func(choice string) tea.Cmd {
		if choice == "next" {
			return m.startPairing()
		}
		m.msgWiz = nil
		return nil
	}
}

// openSelfTestReport renders the ✓/✗ step list.
func (m *Model) openSelfTestReport(resp *apiv1.RunSelfTestResponse) {
	title := "Self-test passed"
	if resp != nil && !resp.GetOk() {
		title = "Self-test failed"
	}
	m.Open = kit2.NewDialog(title, renderSelfTest(resp)+"\n\n←/→ choose · enter select · esc close", "close")
	m.OnDialog = func(choice string) tea.Cmd {
		m.msgWiz = nil
		return nil
	}
}

// renderChecks renders the validation check list (✓/✗ per check).
func renderChecks(checks []*apiv1.CredentialCheck) string {
	var b strings.Builder
	for _, c := range checks {
		mark := "✗ "
		if c.GetOk() {
			mark = "✓ "
		}
		b.WriteString(mark + c.GetName())
		if d := c.GetDetail(); d != "" {
			b.WriteString(" — " + d)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// renderSelfTest renders the self-test step list: "✓ step", "✗ step — detail", "– step (skipped)",
// with the duration suffix when set.
func renderSelfTest(resp *apiv1.RunSelfTestResponse) string {
	if resp == nil {
		return "(no report)"
	}
	var b strings.Builder
	for _, s := range resp.GetSteps() {
		switch {
		case s.GetSkipped():
			b.WriteString("– " + s.GetStep() + " (skipped)\n")
		case s.GetOk():
			b.WriteString("✓ " + s.GetStep())
		default:
			b.WriteString("✗ " + s.GetStep())
			if d := s.GetDetail(); d != "" {
				b.WriteString(" — " + d)
			}
		}
		if d := s.GetDuration(); d != nil && d.AsDuration() > 0 {
			b.WriteString(fmt.Sprintf(" (%dms)", d.AsDuration().Milliseconds()))
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
