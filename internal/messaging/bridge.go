// bridge.go — the conversation bridge (Messaging epic, task 3): a DM message starts a real Ask
// turn in the linked conversation, and the reply reaches the DM reliably.
//
// Dependency direction (architect's plan §1.1): this package defines the TurnEngine interface and
// *askorchicon.Service satisfies it — messaging never imports askorchicon.
//
// Everything an outbound send does goes through messaging_deliveries (bridge_delivery.go); the live
// watcher (bridge_live.go) and the restart poller (bridge_poller.go) race on the durable final via
// a unique (link, source_message_id, seq) index, so no reply is ever lost and none is doubled.
package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/blobstore"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/middleware"
	"github.com/beardedparrott/orchicon/internal/modelcatalog"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// Notices the bridge sends. Kept as constants so tests and task 6 (/stop, /new) pin the same text.
const (
	NoticeQueued    = "⏳ Queued. I'll answer after the current step"
	NoticeThinking  = "🤔 Thinking…"
	FailPrefix      = "⚠️ The turn failed: "
	NoticeNoAsk     = "⛔ Your Orchicon role does not allow Ask Orchicon."
	noticeNoReply   = "(no reply text)"
	interruptedNote = "\n\n⚠️ The turn was interrupted."
	stoppedNote     = "\n\n⏹ Stopped."

	// NoticeFileFailedFmt is the per-file warning when an inbound file is too large or its download
	// fails (task 4/11). The rest of the event still starts its turn.
	NoticeFileFailedFmt = "⚠️ %s was too large or could not be downloaded"
	// DefaultAttachmentText is the turn text when a file-only message carries no words: a file with
	// no text still needs SOMETHING to start a turn (StartTurnForChannel refuses empty text).
	DefaultAttachmentText = "(attached file)"
	// maxInboundFileBytes mirrors askorchicon.MaxAttachmentBytes. It is NOT imported because the
	// messaging package must not depend on askorchicon (dependency direction, plan §1.1).
	maxInboundFileBytes = 50 << 20
)

// defaultBridgeMaxTextLen is the chunk cap used when no live connector is known (the plan: zero
// Limits → CanEdit=false, MaxTextLen=4000).
const defaultBridgeMaxTextLen = 4000

// TurnEngine is the bridge's view of the Ask turn engine. *askorchicon.Service satisfies it; the
// compile-time assertion lives in the askorchicon test package (no prod import cycle).
type TurnEngine interface {
	CreateConversation(context.Context, *connect.Request[apiv1.CreateConversationRequest]) (*connect.Response[apiv1.CreateConversationResponse], error)
	UpdateConversationTitle(context.Context, *connect.Request[apiv1.UpdateConversationTitleRequest]) (*connect.Response[apiv1.UpdateConversationTitleResponse], error)
	StartTurnForChannel(ctx context.Context, convID, text string, atts []*apiv1.AttachmentInput) (assistantMsgID string, queued bool, events <-chan *apiv1.ChatStreamResponse, err error)
	TurnRunning(convID string) bool
	// StoreChannelAttachment stores one inbound platform file and returns the AttachmentInput the
	// turn start carries plus the blob ref (task 4/11; *askorchicon.Service satisfies it).
	StoreChannelAttachment(ctx context.Context, convID, name, mime string, data []byte) (*apiv1.AttachmentInput, string, error)
	// ReplyPermissionAsk answers a permission ask or clarifying question (task 5/11; the RPC
	// method *askorchicon.Service already exposes).
	ReplyPermissionAsk(context.Context, *connect.Request[apiv1.ReplyPermissionAskRequest]) (*connect.Response[apiv1.ReplyPermissionAskResponse], error)
	// ListPendingAsks returns the conversation's still-open asks — the sweep that catches an ask
	// the turn stream's non-blocking channel dropped (task 5/11).
	ListPendingAsks(context.Context, *connect.Request[apiv1.ListPendingAsksRequest]) (*connect.Response[apiv1.ListPendingAsksResponse], error)
	// OpenAsksForMessage returns the UNANSWERED promoted question cards on one persisted assistant
	// row, in the PermissionAsk shape, plus each option's description (same index; "" when none).
	OpenAsksForMessage(ctx context.Context, convID, msgID string) ([]*apiv1.PermissionAsk, [][]string, error)
}

// BridgeOptions carries everything NewBridge needs. Zero durations fall back to the defaults.
type BridgeOptions struct {
	Pool     *db.Pool
	Engine   TurnEngine
	Outbound Outbound
	Log      *slog.Logger
	// EditInterval throttles live edits to at most one per conversation per interval (default 1.5s).
	EditInterval time.Duration
	// PollInterval is the durable-final poller's cadence (default 2s).
	PollInterval time.Duration
	// WorkerInterval is the delivery worker's tick (default 250ms; kick() wakes it sooner).
	WorkerInterval time.Duration
	// StaleTurnAfter is how old an unfinalized partial may get before the poller delivers it as
	// interrupted (a turn a restart orphaned). Default 10m.
	StaleTurnAfter time.Duration
	// MaxAttempts is the delivery retry cap before dead-letter (default 8).
	MaxAttempts int
	// Backoff computes the retry delay for attempt n (default backoffDuration: min(2^n s, 300 s)).
	Backoff func(attempt int) time.Duration
	// TenantsOnly, when non-empty, restricts the worker/poller tenant scan to these tenants.
	// Production leaves it nil (the durable ListTenants scan); tests pin it to their own tenant
	// so concurrent tests on a shared database cannot cross-deliver each other's rows.
	TenantsOnly []string
	// Blobs is the blob store the OUTBOUND file delivery reads its bytes from (task 4/11). nil means
	// every outgoing file degrades to the console deep link.
	Blobs blobstore.Store
	// ConsoleBaseURL is the public origin of the console, used to build the deep link in the
	// "too large to send here" line (task 4/11). Empty → the link is the bare path.
	ConsoleBaseURL string
	// ButtonKey is the HMAC key for signed chat buttons (task 5/11). Derive it with
	// DeriveButtonKey(deps.SecretsKEK); nil makes NewBridge derive an ephemeral per-process key
	// and log a Warn (buttons posted before a restart will be rejected — fail-safe).
	ButtonKey []byte
	// Slash commands (task 6/11). Control is the conversation-RPC surface (/mode, /model, /stop,
	// /fullsend); Catalog the server-side model catalog; Projects/WorkItems/Runs the list RPCs
	// for /project, /items, /runs. Nil ⇒ that command replies "not available on this server".
	Control   ConversationControl
	Catalog   *modelcatalog.Catalog
	Projects  ProjectLister
	WorkItems WorkItemLister
	Runs      RunLister
	// Now overrides the clock for the fullsend expiry sweeper (tests). Default time.Now.
	Now func() time.Time
	// FullsendSweepInterval is the fullsend expiry sweeper's cadence (default 30s).
	FullsendSweepInterval time.Duration
}

// Bridge is the conversation bridge. One instance per process.
type Bridge struct {
	opts BridgeOptions
	log  *slog.Logger
	// kickCh wakes the delivery worker when a row is enqueued (cap 1; a coalesced wake is fine).
	kickCh chan struct{}

	mu           sync.Mutex
	watching     map[string]string // convID → assistantMsgID with a live watcher attached
	placeholders map[string]string // convID → placeholder delivery id awaiting its final
	tenants      map[string]struct{}

	// throttles is one live-edit throttle per conversation (keyed by convID).
	throttles map[string]*liveEditThrottle

	// signer signs the interactive cards' button payloads (task 5/11). Never nil after NewBridge.
	signer *ButtonSigner

	// sweepHook replaces the fullsend sweeper's tick action (tests only; nil in production,
	// which runs SweepFullsendOnce). Exists so a test can assert Run starts the sweeper.
	sweepHook func(ctx context.Context)

	// alertActions handles ButtonActionAlert clicks (task 7/11); set by SetAlertActions after
	// construction (the notifier imports messaging, not the reverse).
	alertActions AlertActionHandler
}

// SetAlertActions installs the proactive-alert button handler (task 7/11). The notifier package
// satisfies AlertActionHandler; messaging never imports notifier (no cycle).
func (b *Bridge) SetAlertActions(h AlertActionHandler) {
	b.mu.Lock()
	b.alertActions = h
	b.mu.Unlock()
}

// Signer returns the bridge's button signer, for the later epic tasks (fullsend /fullsend on
// confirmation, alert action buttons) that reuse the same signed-payload mechanism.
func (b *Bridge) Signer() *ButtonSigner { return b.signer }

// NewBridge builds the bridge. Engine and Pool are required.
func NewBridge(o BridgeOptions) *Bridge {
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.EditInterval <= 0 {
		o.EditInterval = 1500 * time.Millisecond
	}
	if o.PollInterval <= 0 {
		o.PollInterval = 2 * time.Second
	}
	if o.WorkerInterval <= 0 {
		o.WorkerInterval = 250 * time.Millisecond
	}
	if o.StaleTurnAfter <= 0 {
		o.StaleTurnAfter = 10 * time.Minute
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = 8
	}
	if o.FullsendSweepInterval <= 0 {
		o.FullsendSweepInterval = 30 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Backoff == nil {
		o.Backoff = backoffDuration
	}
	key := o.ButtonKey
	if len(key) == 0 {
		// No KEK: derive an ephemeral per-process key. Buttons posted before a restart will be
		// rejected — the fail-safe direction, never unsigned. The caller (api.go) Warns.
		key, _ = DeriveButtonKey(nil)
	}
	return &Bridge{
		opts:         o,
		log:          o.Log,
		kickCh:       make(chan struct{}, 1),
		watching:     map[string]string{},
		placeholders: map[string]string{},
		tenants:      map[string]struct{}{},
		throttles:    map[string]*liveEditThrottle{},
		signer:       NewButtonSigner(key),
	}
}

// Run starts the delivery worker, the durable-final poller and the fullsend expiry sweeper,
// and blocks until ctx is done.
func (b *Bridge) Run(ctx context.Context) {
	go b.workerLoop(ctx)
	go b.pollerLoop(ctx)
	go b.fullsendLoop(ctx)
	<-ctx.Done()
}

// now is the bridge's clock (test-injectable via BridgeOptions.Now).
func (b *Bridge) now() time.Time { return b.opts.Now() }

// Deliver implements channels.Sink: one inbound event from a linked user. It ALWAYS returns nil
// except on ctx cancellation — a returned error makes the connector drop the session.
func (b *Bridge) Deliver(ctx context.Context, ev channels.InboundEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	li, ok := LinkFromContext(ctx)
	tenantID := tenant.FromContext(ctx)
	if !ok || tenantID == "" {
		// Fail closed: no acting-as context, nothing we can do with this event.
		b.log.Debug("messaging bridge: dropping event with no link/tenant context", "connection", ev.ConnectionID)
		return nil
	}
	// Task 5/11: a button click never touches the inbound-seen dedupe — the card's conditional
	// state claim (open → answering) is the idempotency key, and platforms reuse click ids.
	// It is handled BEFORE the message/file kind filter.
	if ev.Kind == channels.EventButton {
		b.noteTenant(tenantID)
		return b.handleButton(ctx, li, ev)
	}
	// Task 6/11: a slash command is handled by Go code, never by the model — deterministic,
	// instant and free. Caught BEFORE the message-kind filter so a command never starts a turn.
	if inv, isCmd := commands.Parse(ev); isCmd {
		b.noteTenant(tenantID)
		if !b.claimInbound(ctx, tenantID, ev) {
			return nil
		}
		return b.handleCommand(ctx, li, ev, inv)
	}
	if name, isSlash := commands.Unknown(ev); isSlash {
		b.noteTenant(tenantID)
		if !b.claimInbound(ctx, tenantID, ev) {
			return nil
		}
		b.enqueueNotice(ctx, li, ev, "Unknown command /"+name+" — send /help")
		return nil
	}
	// Task 4/11: a message starts a turn when it carries text OR files. Commands/buttons are tasks
	// 5/6. An event with neither is still dropped.
	hasFiles := len(ev.Files) > 0
	if (ev.Kind != channels.EventMessage && ev.Kind != channels.EventFile) || (strings.TrimSpace(ev.Text) == "" && !hasFiles) {
		b.log.Debug("messaging bridge: dropping non-message event", "kind", ev.Kind, "connection", ev.ConnectionID)
		return nil
	}
	b.noteTenant(tenantID)

	// Dedupe: claim the platform message id FIRST. A redelivery is dropped silently.
	if !b.claimInbound(ctx, tenantID, ev) {
		return nil
	}

	// The linked user goes through exactly the same entitlement check as an RPC from that user.
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceChatStreamProcedure); err != nil {
		b.enqueueNotice(ctx, li, ev, NoticeNoAsk)
		return nil
	}

	// Link row + limits. No live connector is NOT a reason to fail closed: the worker retries
	// delivery later, so zero Limits (CanEdit=false, default MaxTextLen) is the honest degradation.
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		b.log.Warn("messaging bridge: link tx failed", "connection", ev.ConnectionID, "error", err)
		return nil
	}
	link, err := db.GetMessagingLink(ctx, ttx.Tx, tenantID, li.LinkID)
	if err != nil {
		_ = ttx.Rollback(ctx)
		b.log.Warn("messaging bridge: link lookup failed", "link", li.LinkID, "error", err)
		return nil
	}
	if err := ttx.Commit(ctx); err != nil {
		_ = ttx.Rollback(ctx)
		return nil
	}
	if link.RevokedAt != nil {
		return nil // revoked between the gatekeeper and here
	}
	limits := channels.Limits{MaxTextLen: defaultBridgeMaxTextLen}
	if c, ok := b.opts.Outbound(link.ConnectionID); ok {
		limits = c.Limits()
	}

	threadRef := ""
	if limits.SupportsThreads && ev.ThreadRef != "" {
		threadRef = ev.ThreadRef
	}

	// Thread → conversation mapping.
	convID := ""
	ttx, err = b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		b.log.Warn("messaging bridge: thread tx failed", "error", err)
		return nil
	}
	thread, terr := db.GetActiveMessagingThread(ctx, ttx.Tx, tenantID, link.ID, threadRef)
	_ = ttx.Rollback(ctx)
	switch {
	case terr == nil:
		convID = thread.ConversationID
	case errors.Is(terr, db.ErrNotFound):
		// A file-only message has no words to title the conversation with; the title falls back to
		// the default attachment text so the conversation still gets a name.
		firstText := ev.Text
		if strings.TrimSpace(firstText) == "" {
			firstText = DefaultAttachmentText
		}
		if convID, terr = b.NewConversation(ctx, link, threadRef, firstText); terr != nil {
			b.log.Warn("messaging bridge: conversation create failed", "link", link.ID, "error", terr)
			b.enqueueNotice(ctx, li, ev, FailPrefix+shortReason(terr.Error()))
			return nil
		}
	default:
		b.log.Warn("messaging bridge: thread lookup failed", "error", terr)
		return nil
	}

	// Task 5/11: a free-text reply to an OPEN card answers the card instead of starting a turn —
	// a threaded reply on the card's own message, or the next DM message while a question card is
	// open. The inbound-seen claim above already ran, so a redelivered answer is dropped.
	if strings.TrimSpace(ev.Text) != "" && !hasFiles {
		if b.answerByText(ctx, li, ev, link, convID, threadRef) {
			return nil
		}
	}

	// Inbound files (task 4/11): download + store each, warning on the DM per failure and
	// continuing with the rest. A file-only message starts the turn with the default text.
	atts := b.ingestFiles(ctx, li, ev, convID, limits)
	text := ev.Text
	if strings.TrimSpace(text) == "" {
		if len(atts) == 0 {
			// Every file failed and there is no text: nothing to say to the turn engine.
			return nil
		}
		text = DefaultAttachmentText
	}

	// Start (or join) the turn — the SAME entry point the web's mid-turn send uses.
	return b.startTurn(ctx, li, tenantID, link, ev.ChatRef, threadRef, convID, text, atts, limits)
}

// startTurn is the shared turn tail of Deliver and StartSeededConversation (task 7/11): one code
// path so an alert's follow-up turn behaves exactly like a typed message (placeholder, watcher,
// queued/failure notices). It ALWAYS returns nil; failures are announced on the DM.
func (b *Bridge) startTurn(ctx context.Context, li LinkInfo, tenantID string, link db.MessagingLinkRow, chatRef, threadRef, convID, text string, atts []*apiv1.AttachmentInput, limits channels.Limits) error {
	assistantID, queued, events, serr := b.opts.Engine.StartTurnForChannel(ctx, convID, text, atts)
	if serr != nil {
		b.log.Warn("messaging bridge: turn start failed", "conversation", convID, "error", serr)
		b.enqueueNotice(ctx, li, channels.InboundEvent{ConnectionID: li.ConnectionID, ChatRef: chatRef}, FailPrefix+shortReason(serr.Error()))
		return nil
	}
	if queued {
		// The existing follow-up path answered it; the poller mirrors the reply (decision 9).
		b.enqueueNotice(ctx, li, channels.InboundEvent{ConnectionID: li.ConnectionID, ChatRef: chatRef}, NoticeQueued)
		return nil
	}

	target := b.target(tenantID, link, chatRef, threadRef)
	if limits.CanEdit {
		if phID, perr := b.enqueueReply(ctx, target, NoticeThinking, true); perr != nil {
			b.log.Warn("messaging bridge: placeholder enqueue failed", "conversation", convID, "error", perr)
		} else {
			b.setPlaceholder(convID, phID)
		}
	}
	b.setWatching(convID, assistantID)
	// Everything past here runs in a goroutine: the caller must never block on a long turn.
	go b.watch(context.WithoutCancel(ctx), target, convID, assistantID, limits, events)
	return nil
}

// NewConversation creates the Ask conversation for a thread's first message, using the link's
// default project and mode, titles it "<platform> DM: <first 40 chars>", stores the mapping and
// returns the conversation id. Exported for task 6's /new.
func (b *Bridge) NewConversation(ctx context.Context, link db.MessagingLinkRow, threadRef, firstText string) (string, error) {
	tenantID := link.TenantID
	resp, err := b.opts.Engine.CreateConversation(ctx, connect.NewRequest(&apiv1.CreateConversationRequest{
		ModelRef:  derefStr(link.DefaultModelRef),
		Mode:      modeToProto(link.DefaultMode),
		ProjectId: link.DefaultProjectID,
		// NO InitialMessage: the bridge starts the turn itself so it gets the events channel.
	}))
	if err != nil && connect.CodeOf(err) == connect.CodeNotFound {
		// The link's default project is gone — retry once unassigned and log (decision: the link
		// default is stale; the conversation still gets made).
		b.log.Warn("messaging bridge: link default project missing, creating without it",
			"link", link.ID, "project", link.DefaultProjectID)
		resp, err = b.opts.Engine.CreateConversation(ctx, connect.NewRequest(&apiv1.CreateConversationRequest{
			ModelRef: derefStr(link.DefaultModelRef),
			Mode:     modeToProto(link.DefaultMode),
		}))
	}
	if err != nil {
		return "", fmt.Errorf("create conversation: %w", err)
	}
	convID := resp.Msg.Conversation.GetId()

	kind := b.connectionKind(ctx, tenantID, link.ConnectionID)
	title := fmt.Sprintf("%s DM: %s", platformLabel(kind), first40Runes(strings.TrimSpace(firstText)))
	if _, terr := b.opts.Engine.UpdateConversationTitle(ctx, connect.NewRequest(&apiv1.UpdateConversationTitleRequest{
		Id:    convID,
		Title: title,
	})); terr != nil {
		// The title is cosmetic (persistUserMessage would auto-title from the first message); the
		// conversation already exists, so this is not fatal.
		b.log.Warn("messaging bridge: conversation title update failed", "conversation", convID, "error", terr)
	}

	return convID, b.storeThread(ctx, tenantID, link.ID, threadRef, convID)
}

// ResumeConversation binds an existing conversation to a thread (task 6's /resume). The
// conversation must exist; the previous active thread for this (link, threadRef) is deactivated.
func (b *Bridge) ResumeConversation(ctx context.Context, link db.MessagingLinkRow, threadRef, convID string) error {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, link.TenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	if _, err := db.GetConversation(ctx, ttx.Tx, link.TenantID, convID); err != nil {
		return err
	}
	if err := b.storeThreadTx(ctx, ttx, link.TenantID, link.ID, threadRef, convID); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

// storeThread deactivates any active thread for (link, threadRef) and inserts the new mapping in
// one tenant tx.
func (b *Bridge) storeThread(ctx context.Context, tenantID, linkID, threadRef, convID string) error {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	if err := b.storeThreadTx(ctx, ttx, tenantID, linkID, threadRef, convID); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

func (b *Bridge) storeThreadTx(ctx context.Context, ttx *db.TenantTx, tenantID, linkID, threadRef, convID string) error {
	if err := db.DeactivateMessagingThread(ctx, ttx.Tx, tenantID, linkID, threadRef); err != nil {
		return err
	}
	_, err := db.CreateMessagingThread(ctx, ttx.Tx, tenantID, db.MessagingThreadRow{
		ID:                db.NewID(),
		TenantID:          tenantID,
		LinkID:            linkID,
		PlatformThreadRef: &threadRef,
		ConversationID:    convID,
	})
	return err
}

func (b *Bridge) connectionKind(ctx context.Context, tenantID, connID string) string {
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return connID
	}
	defer ttx.Rollback(ctx)
	conn, err := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, connID)
	if err != nil {
		return connID
	}
	return conn.Kind
}

// target resolves the delivery target (which chat/thread the outbound goes to).
func (b *Bridge) target(tenantID string, link db.MessagingLinkRow, chatRef, threadRef string) deliveryTarget {
	ref := strings.TrimSpace(chatRef)
	if ref == "" {
		ref = link.PlatformDMRef
	}
	return deliveryTarget{TenantID: tenantID, LinkID: link.ID, ConnectionID: link.ConnectionID, ChatRef: ref, ThreadRef: threadRef}
}

func (b *Bridge) enqueueNotice(ctx context.Context, li LinkInfo, ev channels.InboundEvent, text string) {
	link := db.MessagingLinkRow{ID: li.LinkID, ConnectionID: li.ConnectionID, PlatformDMRef: li.ChatRef}
	target := b.target(tenantFromCtx(ctx), link, ev.ChatRef, "")
	if _, err := b.enqueueReply(ctx, target, text, false); err != nil {
		b.log.Warn("messaging bridge: notice enqueue failed", "error", err)
	}
}

func (b *Bridge) setWatching(convID, assistantID string) {
	b.mu.Lock()
	b.watching[convID] = assistantID
	b.mu.Unlock()
}

func (b *Bridge) setPlaceholder(convID, deliveryID string) {
	b.mu.Lock()
	b.placeholders[convID] = deliveryID
	b.mu.Unlock()
}

func (b *Bridge) noteTenant(tenantID string) {
	b.mu.Lock()
	b.tenants[tenantID] = struct{}{}
	b.mu.Unlock()
}

// claimInbound claims the platform message id in messaging_inbound_seen. Returns false (event
// dropped) when the id is absent (no claim needed), already claimed, or the DB failed — fail
// closed, never a double turn. Shared by the message path and the slash-command path so a
// redelivered /new cannot create two conversations.
func (b *Bridge) claimInbound(ctx context.Context, tenantID string, ev channels.InboundEvent) bool {
	if ev.MessageID == "" {
		return true
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		b.log.Warn("messaging bridge: dedupe tx failed", "connection", ev.ConnectionID, "error", err)
		return false // fail closed
	}
	claimed, err := db.ClaimMessagingInboundSeen(ctx, ttx.Tx, tenantID, ev.ConnectionID, ev.MessageID)
	if err != nil {
		_ = ttx.Rollback(ctx)
		b.log.Warn("messaging bridge: dedupe claim failed", "connection", ev.ConnectionID, "error", err)
		return false
	}
	if !claimed {
		_ = ttx.Rollback(ctx)
		b.log.Debug("messaging bridge: duplicate platform message dropped",
			"connection", ev.ConnectionID, "platform_message", ev.MessageID)
		return false
	}
	if err := ttx.Commit(ctx); err != nil {
		_ = ttx.Rollback(ctx)
		b.log.Warn("messaging bridge: dedupe commit failed", "connection", ev.ConnectionID, "error", err)
		return false
	}
	return true
}

// modeToProto maps a DB mode text value (askmode constants) to the proto enum; unknown → the
// UNSPECIFIED value, which the engine normalizes to brainstorm.
func modeToProto(mode string) apiv1.ConversationMode {
	switch mode {
	case "iteration":
		return apiv1.ConversationMode_CONVERSATION_MODE_ITERATION
	case "quick_work":
		return apiv1.ConversationMode_CONVERSATION_MODE_QUICK_WORK
	default:
		return apiv1.ConversationMode_CONVERSATION_MODE_UNSPECIFIED
	}
}

func platformLabel(kind string) string {
	switch kind {
	case channels.KindSlack:
		return "Slack"
	case channels.KindDiscord:
		return "Discord"
	case channels.KindTelegram:
		return "Telegram"
	default:
		return kind
	}
}

func first40Runes(s string) string {
	r := []rune(s)
	if len(r) <= 40 {
		return s
	}
	return string(r[:40])
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func tenantFromCtx(ctx context.Context) string { return tenant.FromContext(ctx) }

// shortReason renders a failure's first line, ≤ 200 runes (decision 14): the full error stays in
// the console (the persisted row).
func shortReason(err string) string {
	err = strings.TrimSpace(err)
	if i := strings.IndexByte(err, '\n'); i >= 0 {
		err = strings.TrimSpace(err[:i])
	}
	r := []rune(err)
	if len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return err
}

// payloadToRef decodes a delivery's platform_msg_ref jsonb into a channels.PlatformMsgRef.
func payloadToRef(raw []byte) (channels.PlatformMsgRef, error) {
	var ref channels.PlatformMsgRef
	if len(raw) == 0 {
		return ref, errors.New("empty platform_msg_ref")
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		return ref, fmt.Errorf("decode platform_msg_ref: %w", err)
	}
	return ref, nil
}

// refToPayload encodes a platform ref for storage.
func refToPayload(ref channels.PlatformMsgRef) ([]byte, error) {
	return json.Marshal(ref)
}

// recordDeadLetterAudit writes the messaging.delivery.dead_letter row (system actor), mirroring
// the audit shape inbound.go's recordPairFailure uses.
func (b *Bridge) recordDeadLetterAudit(ctx context.Context, ttx *db.TenantTx, tenantID string, row db.MessagingDeliveryRow, lastErr string) {
	after, _ := json.Marshal(map[string]any{
		"link_id":    row.LinkID,
		"kind":       row.Kind,
		"attempts":   row.Attempts,
		"last_error": lastErr,
	})
	if err := audit.Record(ctx, ttx.Tx, audit.Entry{
		TenantID:   tenantID,
		ActorType:  "system",
		AuthMethod: "system",
		Action:     "messaging.delivery.dead_letter",
		TargetType: "messaging_delivery",
		TargetID:   row.ID,
		After:      after,
	}); err != nil {
		b.log.Warn("messaging bridge: dead-letter audit failed", "delivery", row.ID, "error", err)
	}
}
