// commands.go — the slash-command router (Messaging epic, task 6/11).
//
// THREE-CLIENT NOTE: the commands drive the EXISTING conversation RPCs in-process, so the web
// console, the TUI and the desktop client show mode/model/project changes through their normal
// conversation refresh. No client change is required and modelpick is deliberately untouched —
// the modelcatalog parity test binds the server-side catalog to it.
//
// Commands are deterministic, instant and free: handled by Go code, never by the model.
package messaging

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/middleware"
)

// ConversationControl is the conversation-RPC surface the command router uses. NOT part of
// TurnEngine (so existing fakes keep compiling); *askorchicon.Service satisfies it — the
// compile-time assertion lives in the askorchicon test package.
type ConversationControl interface {
	GetConversation(context.Context, *connect.Request[apiv1.GetConversationRequest]) (*connect.Response[apiv1.GetConversationResponse], error)
	ListConversations(context.Context, *connect.Request[apiv1.ListConversationsRequest]) (*connect.Response[apiv1.ListConversationsResponse], error)
	SetConversationMode(context.Context, *connect.Request[apiv1.SetConversationModeRequest]) (*connect.Response[apiv1.SetConversationModeResponse], error)
	SetConversationModel(context.Context, *connect.Request[apiv1.SetConversationModelRequest]) (*connect.Response[apiv1.SetConversationModelResponse], error)
	SetConversationProject(context.Context, *connect.Request[apiv1.SetConversationProjectRequest]) (*connect.Response[apiv1.SetConversationProjectResponse], error)
	SetConversationFullsend(context.Context, *connect.Request[apiv1.SetConversationFullsendRequest]) (*connect.Response[apiv1.SetConversationFullsendResponse], error)
	AbortConversationTurn(context.Context, *connect.Request[apiv1.AbortConversationTurnRequest]) (*connect.Response[apiv1.AbortConversationTurnResponse], error)
	// ResolveConversationModel applies the three-step precedence (conversation > messaging_link >
	// tenant_default) and reports which source won.
	ResolveConversationModel(ctx context.Context, convID string) (ref, source string, err error)
}

// ProjectLister, WorkItemLister and RunLister are the narrow list surfaces for /project, /items
// and /runs. Nil ⇒ the command replies "not available on this server" (never a silent no-op).
type ProjectLister interface {
	ListProjects(context.Context, *connect.Request[apiv1.ListProjectsRequest]) (*connect.Response[apiv1.ListProjectsResponse], error)
}
type WorkItemLister interface {
	ListWorkItems(context.Context, *connect.Request[apiv1.ListWorkItemsRequest]) (*connect.Response[apiv1.ListWorkItemsResponse], error)
}
type RunLister interface {
	ListWorkflowRuns(context.Context, *connect.Request[apiv1.ListWorkflowRunsRequest]) (*connect.Response[apiv1.ListWorkflowRunsResponse], error)
}

const cmdNotAvailable = "This command is not available on this server."

// cmdCtx is one command's resolved context: the acting link, the link row, the connector's
// limits, the thread ref and the delivery target — all derived exactly like the message path.
type cmdCtx struct {
	li        LinkInfo
	ev        channels.InboundEvent
	tenantID  string
	link      db.MessagingLinkRow
	limits    channels.Limits
	threadRef string
	target    deliveryTarget
}

// handleCommand dispatches one parsed command. It ALWAYS returns nil (the Deliver contract).
func (b *Bridge) handleCommand(ctx context.Context, li LinkInfo, ev channels.InboundEvent, inv commands.Invocation) error {
	tenantID := tenantFromCtx(ctx)
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil
	}
	link, err := db.GetMessagingLink(ctx, ttx.Tx, tenantID, li.LinkID)
	_ = ttx.Rollback(ctx)
	if err != nil {
		b.log.Warn("messaging bridge: command link lookup failed", "link", li.LinkID, "error", err)
		return nil
	}
	if link.RevokedAt != nil {
		return nil
	}
	limits := channels.Limits{MaxTextLen: defaultBridgeMaxTextLen}
	if c, ok := b.opts.Outbound(link.ConnectionID); ok {
		limits = c.Limits()
	}
	threadRef := ""
	if limits.SupportsThreads && ev.ThreadRef != "" {
		threadRef = ev.ThreadRef
	}
	c := &cmdCtx{
		li:        li,
		ev:        ev,
		tenantID:  tenantID,
		link:      link,
		limits:    limits,
		threadRef: threadRef,
		target:    b.target(tenantID, link, ev.ChatRef, threadRef),
	}
	switch inv.Name {
	case commands.CmdHelp:
		return b.cmdHelp(ctx, c)
	case commands.CmdStatus:
		return b.cmdStatus(ctx, c)
	case commands.CmdMode:
		return b.cmdMode(ctx, c, inv)
	case commands.CmdProject:
		return b.cmdProject(ctx, c, inv)
	case commands.CmdModel:
		return b.cmdModel(ctx, c, inv)
	case commands.CmdFullsend:
		return b.cmdFullsend(ctx, c, inv)
	case commands.CmdItems:
		return b.cmdItems(ctx, c, inv)
	case commands.CmdRuns:
		return b.cmdRuns(ctx, c, inv)
	case commands.CmdNew:
		return b.cmdNew(ctx, c)
	case commands.CmdResume:
		return b.cmdResume(ctx, c, inv)
	case commands.CmdStop:
		return b.cmdStop(ctx, c)
	case commands.CmdLink:
		// The gatekeeper consumes /link before the bridge; a stray one is a no-op.
		return nil
	}
	return nil
}

// --- button re-dispatch (task 6) ----------------------------------------------

// handleCommandButton handles a signed command / fullsend-confirm button click. The signature is
// already verified by handleButton; the link and platform-user checks mirror cards.go.
func (b *Bridge) handleCommandButton(ctx context.Context, li LinkInfo, ev channels.InboundEvent, p ButtonPayload) error {
	tenantID := tenantFromCtx(ctx)
	if p.LinkID != li.LinkID {
		b.recordCardRejection(ctx, tenantID, li.LinkID, p.ConvID, "unknown_card")
		return nil
	}
	if p.LinkID != "" && ev.PlatformUserID != li.PlatformUserID {
		b.recordCardRejection(ctx, tenantID, li.LinkID, p.ConvID, "wrong_user")
		return nil
	}
	switch p.Action {
	case ButtonActionCommand:
		inv, ok := commands.ParseLine(p.Extra)
		if !ok {
			return nil
		}
		return b.handleCommand(ctx, li, ev, inv)
	case ButtonActionFullsendConfirm:
		return b.confirmFullsend(ctx, li, ev, p)
	}
	b.recordCardRejection(ctx, tenantID, li.LinkID, p.ConvID, "unknown_card")
	return nil
}

// cmdButton is one button a command reply carries.
type cmdButton struct {
	Label  string
	Style  channels.ButtonStyle
	Action string
	Extra  string
	ConvID string
}

// reply posts one command reply, signing each button with the bridge signer. A button whose
// signed payload would exceed the platform cap is dropped (its row still shows the full text).
func (b *Bridge) reply(ctx context.Context, c *cmdCtx, text string, buttons ...cmdButton) {
	var btns []channels.Button
	for i, sb := range buttons {
		raw, err := b.signer.Sign(ButtonPayload{
			V:      1,
			Action: sb.Action,
			LinkID: c.link.ID,
			ConvID: sb.ConvID,
			Extra:  sb.Extra,
		})
		if err != nil || len(raw) > channels.MaxButtonPayload {
			continue
		}
		style := sb.Style
		if style == "" {
			style = channels.ButtonDefault
		}
		btns = append(btns, channels.Button{
			ID:      fmt.Sprintf("cmd-%d", i),
			Label:   sb.Label,
			Style:   style,
			Payload: raw,
		})
	}
	t := c.target
	if _, err := b.insertDelivery(ctx, t, "reply", deliveryPayload{
		ConnectionID: t.ConnectionID, ChatRef: t.ChatRef, ThreadRef: t.ThreadRef,
		Text: text, Buttons: btns,
	}, "", 0); err != nil {
		b.log.Warn("messaging bridge: command reply enqueue failed", "error", err)
	}
}

// --- conversation helpers ------------------------------------------------------

// currentConversation returns the thread's active conversation, if any.
func (b *Bridge) currentConversation(ctx context.Context, c *cmdCtx) (string, bool) {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, c.tenantID)
	if err != nil {
		return "", false
	}
	defer ttx.Rollback(ctx)
	thread, err := db.GetActiveMessagingThread(ctx, ttx.Tx, c.tenantID, c.link.ID, c.threadRef)
	if err != nil {
		return "", false
	}
	return thread.ConversationID, true
}

// ensureConversation returns the thread's active conversation, creating one when the thread has
// none — mutating commands need a conversation for the setting to land on.
func (b *Bridge) ensureConversation(ctx context.Context, c *cmdCtx) (string, error) {
	if convID, ok := b.currentConversation(ctx, c); ok {
		return convID, nil
	}
	return b.NewConversation(ctx, c.link, c.threadRef, "New conversation")
}

// getConversation fetches the conversation proto, or nil on any failure.
func (b *Bridge) getConversation(ctx context.Context, convID string) *apiv1.Conversation {
	if b.opts.Control == nil || convID == "" {
		return nil
	}
	resp, err := b.opts.Control.GetConversation(ctx, connect.NewRequest(&apiv1.GetConversationRequest{Id: convID}))
	if err != nil {
		return nil
	}
	return resp.Msg.GetConversation()
}

// currentOrEmpty is the current conversation id, or "" (no conversation).
func (b *Bridge) currentOrEmpty(ctx context.Context, c *cmdCtx) string {
	return mustConvID(b.currentConversation(ctx, c))
}

// mustConvID unwraps a (id, ok) pair.
func mustConvID(id string, ok bool) string {
	if !ok {
		return ""
	}
	return id
}

// projectName resolves a project id to its display name ("" → falls back to the id).
func (b *Bridge) projectName(ctx context.Context, id string) string {
	if id == "" || b.opts.Projects == nil {
		return ""
	}
	if err := middleware.Authorize(ctx, apiv1connect.ProjectServiceListProjectsProcedure); err != nil {
		return id
	}
	resp, err := b.opts.Projects.ListProjects(ctx, connect.NewRequest(&apiv1.ListProjectsRequest{PageSize: 200}))
	if err != nil {
		return id
	}
	for _, p := range resp.Msg.GetProjects() {
		if p.GetId() == id {
			return p.GetName()
		}
	}
	return id
}

// protoModeText maps the conversation mode enum to its askmode text value.
func protoModeText(m apiv1.ConversationMode) string {
	switch m {
	case apiv1.ConversationMode_CONVERSATION_MODE_ITERATION:
		return "iteration"
	case apiv1.ConversationMode_CONVERSATION_MODE_QUICK_WORK:
		return "quick_work"
	default:
		return "brainstorm"
	}
}

// linkMode is the link's default mode, defaulted to brainstorm.
func linkMode(link db.MessagingLinkRow) string {
	if link.DefaultMode == "" {
		return "brainstorm"
	}
	return link.DefaultMode
}

// --- /help ---------------------------------------------------------------------

func (b *Bridge) cmdHelp(ctx context.Context, c *cmdCtx) error {
	b.reply(ctx, c, commands.HelpText())
	return nil
}

// --- /status --------------------------------------------------------------------

func (b *Bridge) cmdStatus(ctx context.Context, c *cmdCtx) error {
	id, _ := auth.FromContext(ctx)
	who := id.Subject
	if who == "" {
		who = c.link.PlatformDisplayName
	}
	if who == "" {
		who = c.li.PlatformUserID
	}
	var sb strings.Builder
	sb.WriteString("👤 " + who + "\n")

	convID, hasConv := b.currentConversation(ctx, c)
	conv := b.getConversation(ctx, convID)
	switch {
	case conv != nil:
		proj := conv.GetProjectId()
		if proj == "" {
			sb.WriteString("📁 Project: none\n")
		} else if name := b.projectName(ctx, proj); name != "" {
			sb.WriteString("📁 Project: " + name + "\n")
		} else {
			sb.WriteString("📁 Project: " + proj + "\n")
		}
		sb.WriteString("🧭 Mode: " + protoModeText(conv.GetMode()) + "\n")
		if b.opts.Control != nil {
			if ref, src, err := b.opts.Control.ResolveConversationModel(ctx, convID); err == nil {
				sb.WriteString(fmt.Sprintf("🤖 Model: %s (%s)\n", ref, src))
			}
		}
		// Fullsend line: on/off from the conversation, expiry from the grant row.
		if conv.GetFullsend() {
			ttx, err := b.opts.Pool.BeginTenantTx(ctx, c.tenantID)
			if err == nil {
				g, gerr := db.GetMessagingFullsendGrant(ctx, ttx.Tx, c.tenantID, convID)
				_ = ttx.Rollback(ctx)
				if gerr == nil {
					loc := time.UTC
					if l, lerr := time.LoadLocation(c.link.QuietHoursTZ); lerr == nil {
						loc = l
					}
					sb.WriteString("🚀 Fullsend: on until " + g.ExpiresAt.In(loc).Format("15:04 MST") + "\n")
				} else {
					sb.WriteString("🚀 Fullsend: on\n")
				}
			}
		} else {
			sb.WriteString("🚀 Fullsend: off\n")
		}
		if b.opts.Engine != nil {
			if b.opts.Engine.TurnRunning(convID) {
				sb.WriteString("⏳ Turn: running\n")
			} else {
				sb.WriteString("⏳ Turn: idle\n")
			}
		}
		// Running work items count.
		if b.opts.WorkItems != nil && conv.GetProjectId() != "" {
			st := apiv1.WorkItemStatus_WORK_ITEM_STATUS_RUNNING
			if err := middleware.Authorize(ctx, apiv1connect.WorkItemServiceListWorkItemsProcedure); err == nil {
				if resp, err := b.opts.WorkItems.ListWorkItems(ctx, connect.NewRequest(&apiv1.ListWorkItemsRequest{
					ProjectId: conv.GetProjectId(),
					Status:    &st,
					PageSize:  100,
				})); err == nil {
					sb.WriteString(fmt.Sprintf("📋 Running work items: %d\n", len(resp.Msg.GetWorkItems())))
				}
			}
		}
	default:
		// No conversation yet: show the link defaults, labelled as such.
		if c.link.DefaultProjectID != "" {
			if name := b.projectName(ctx, c.link.DefaultProjectID); name != "" {
				sb.WriteString("📁 Project: " + name + " (link default)\n")
			} else {
				sb.WriteString("📁 Project: " + c.link.DefaultProjectID + " (link default)\n")
			}
		} else {
			sb.WriteString("📁 Project: none (link default)\n")
		}
		sb.WriteString("🧭 Mode: " + linkMode(c.link) + " (link default)\n")
		modelRef := derefStr(c.link.DefaultModelRef)
		if modelRef == "" {
			sb.WriteString("🤖 Model: (none) (link default)\n")
		} else {
			sb.WriteString("🤖 Model: " + modelRef + " (link default)\n")
		}
		sb.WriteString("🚀 Fullsend: off\n")
	}
	_ = hasConv
	b.reply(ctx, c, strings.TrimRight(sb.String(), "\n"))
	return nil
}

// --- /mode ---------------------------------------------------------------------

func (b *Bridge) cmdMode(ctx context.Context, c *cmdCtx, inv commands.Invocation) error {
	if len(inv.Args) == 0 {
		cur := linkMode(c.link)
		if conv := b.getConversation(ctx, b.currentOrEmpty(ctx, c)); conv != nil {
			cur = protoModeText(conv.GetMode())
		}
		var buttons []cmdButton
		for _, m := range []string{"brainstorm", "iteration", "quick"} {
			style := channels.ButtonDefault
			if m == cur || (m == "quick" && cur == "quick_work") {
				style = channels.ButtonPrimary
			}
			buttons = append(buttons, cmdButton{
				Label:  m,
				Style:  style,
				Action: ButtonActionCommand,
				Extra:  "mode " + m,
			})
		}
		b.reply(ctx, c, fmt.Sprintf("🧭 Mode: %s (applies from the next message)", cur), buttons...)
		return nil
	}
	mode, ok := commands.ModeArg(strings.ToLower(inv.Args[0]))
	if !ok {
		spec, _ := commands.Lookup(commands.CmdMode)
		b.reply(ctx, c, "Usage: "+spec.Usage)
		return nil
	}
	if b.opts.Control == nil {
		b.reply(ctx, c, cmdNotAvailable)
		return nil
	}
	convID, err := b.ensureConversation(ctx, c)
	if err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceSetConversationModeProcedure); err != nil {
		b.reply(ctx, c, "You don't have permission to change the mode.")
		return nil
	}
	if _, err := b.opts.Control.SetConversationMode(ctx, connect.NewRequest(&apiv1.SetConversationModeRequest{
		Id:   convID,
		Mode: modeToProto(mode),
	})); err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	b.reply(ctx, c, fmt.Sprintf("🧭 Mode set to %s — applies from your next message.", mode))
	return nil
}

// --- /new ----------------------------------------------------------------------

func (b *Bridge) cmdNew(ctx context.Context, c *cmdCtx) error {
	if b.opts.Control == nil {
		b.reply(ctx, c, cmdNotAvailable)
		return nil
	}
	projID, mode := "", linkMode(c.link)
	if conv := b.getConversation(ctx, b.currentOrEmpty(ctx, c)); conv != nil {
		projID = conv.GetProjectId()
		mode = protoModeText(conv.GetMode())
	}
	if _, err := b.NewConversation(ctx, c.link, c.threadRef, "New conversation"); err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	// Carry the current project and mode over (task text). Failures are logged and reported.
	carry := []string{}
	newConvID := b.currentOrEmpty(ctx, c)
	if projID != "" {
		if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceSetConversationProjectProcedure); err == nil {
			if _, err := b.opts.Control.SetConversationProject(ctx, connect.NewRequest(&apiv1.SetConversationProjectRequest{
				Id: newConvID, ProjectId: projID,
			})); err != nil {
				b.log.Warn("messaging bridge: /new project carry failed", "error", err)
				carry = append(carry, "project")
			}
		}
	}
	if mode != "" && mode != "brainstorm" {
		if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceSetConversationModeProcedure); err == nil {
			if _, err := b.opts.Control.SetConversationMode(ctx, connect.NewRequest(&apiv1.SetConversationModeRequest{
				Id:   newConvID,
				Mode: modeToProto(mode),
			})); err != nil {
				b.log.Warn("messaging bridge: /new mode carry failed", "error", err)
				carry = append(carry, "mode")
			}
		}
	}
	msg := fmt.Sprintf("🆕 New conversation started (mode %s).", mode)
	if projID != "" {
		if name := b.projectName(ctx, projID); name != "" {
			msg = fmt.Sprintf("🆕 New conversation started (project %s · mode %s).", name, mode)
		}
	}
	if len(carry) > 0 {
		msg += " (could not carry " + strings.Join(carry, ", ") + ")"
	}
	b.reply(ctx, c, msg)
	return nil
}

// --- /resume -------------------------------------------------------------------

func (b *Bridge) cmdResume(ctx context.Context, c *cmdCtx, inv commands.Invocation) error {
	var rows []db.RecentThreadConversation
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, c.tenantID)
	if err == nil {
		rows, err = db.ListRecentMessagingThreadConversations(ctx, ttx.Tx, c.tenantID, c.link.ID, 5)
		_ = ttx.Rollback(ctx)
	}
	if err != nil && !errors.Is(err, db.ErrNotFound) {
		b.log.Warn("messaging bridge: resume list failed", "error", err)
	}
	if len(inv.Args) > 0 {
		for _, r := range rows {
			if r.ConversationID == inv.Args[0] {
				if err := b.ResumeConversation(ctx, c.link, c.threadRef, r.ConversationID); err != nil {
					b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
					return nil
				}
				b.reply(ctx, c, fmt.Sprintf("Resumed %q.", first40Runes(r.Title)))
				return nil
			}
		}
		b.reply(ctx, c, "Not one of your recent conversations.")
		return nil
	}
	if len(rows) == 0 {
		b.reply(ctx, c, "No recent conversations — send a message or /new.")
		return nil
	}
	var buttons []cmdButton
	for _, r := range rows {
		title := r.Title
		if title == "" {
			title = r.ConversationID
		}
		buttons = append(buttons, cmdButton{
			Label:  first40Runes(title),
			Action: ButtonActionCommand,
			Extra:  "resume " + r.ConversationID,
			ConvID: r.ConversationID,
		})
	}
	b.reply(ctx, c, "Recent conversations:", buttons...)
	return nil
}

// --- /stop ----------------------------------------------------------------------

func (b *Bridge) cmdStop(ctx context.Context, c *cmdCtx) error {
	convID, ok := b.currentConversation(ctx, c)
	if !ok {
		b.reply(ctx, c, "Nothing is running.")
		return nil
	}
	if b.opts.Engine == nil || !b.opts.Engine.TurnRunning(convID) {
		b.reply(ctx, c, "Nothing is running.")
		return nil
	}
	if b.opts.Control == nil {
		b.reply(ctx, c, cmdNotAvailable)
		return nil
	}
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceAbortConversationTurnProcedure); err != nil {
		b.reply(ctx, c, "You don't have permission to stop the turn.")
		return nil
	}
	if _, err := b.opts.Control.AbortConversationTurn(ctx, connect.NewRequest(&apiv1.AbortConversationTurnRequest{
		ConversationId: convID,
	})); err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	b.reply(ctx, c, "⏹ Stopped.")
	return nil
}