// channel_bridge.go — the messaging bridge's entry into the turn engine (Messaging epic, task 3).
//
// The bridge (internal/messaging) lives in another package and must not import askorchicon (the
// dependency direction is decided in the architect's plan: messaging defines a TurnEngine
// interface; *askorchicon.Service satisfies it). This façade adds exactly the two entry points the
// bridge needs, without copying any turn-engine logic.
package askorchicon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/chatlimits"
	"github.com/beardedparrott/orchicon/internal/db"
)

var (
	errEmptyChannelMessage = errors.New("message must not be empty")
	errEmptyChannelConv    = errors.New("conversation_id must not be empty")
)

// StartTurnForChannel starts (or joins) a turn for a conversation on behalf of a chat channel
// (the messaging bridge). It takes exactly InterjectConversationTurn's branch, so a message sent
// mid-turn rides the SAME follow-up path a web mid-turn send uses (deliverInjection → inject into
// the running turn, or queueFollowUp for adapters that cannot hold it):
//
//	running && !wedged → persisted + injected/queued; returns (runningAssistantID, queued=true, nil, nil)
//	otherwise          → startConversationTurnOpts(supersede: running); returns the new assistant
//	                     id and a best-effort event channel.
//
// WHY the returned channel and not a hub subscription: the turn hub is published to ONLY by an RPC
// drain loop (drainTurnStream), and a turn the bridge starts has no RPC draining it; the hub also
// CLOSES BEFORE persistConversationReply runs (collectConversationReply defers the hub/turn
// removal). The dispatch channel's close is therefore the only signal that "the final reply row
// has been written" — which is what the bridge's durable-final path waits for. The drain goroutine
// below also publishes every event to the hub, so a web client watching the same conversation
// (WatchTurnStream) sees DM-started turns live.
func (s *Service) StartTurnForChannel(ctx context.Context, convID, text string, atts []*apiv1.AttachmentInput) (string, bool, <-chan *apiv1.ChatStreamResponse, error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return "", false, nil, connect.NewError(connect.CodeInternal, err)
	}
	msg := strings.TrimSpace(text)
	if msg == "" {
		return "", false, nil, connect.NewError(connect.CodeInvalidArgument, errEmptyChannelMessage)
	}
	if convID == "" {
		return "", false, nil, connect.NewError(connect.CodeInvalidArgument, errEmptyChannelConv)
	}
	if err := chatlimits.TooLong(msg); err != nil {
		return "", false, nil, err
	}

	entry, running := s.turns.get(convID)

	// THE INJECTION PATH, checked before anything else — the same branch as InterjectConversationTurn.
	if running && !entry.wedged {
		if derr := s.deliverInjection(ctx, tenantID, convID, msg, atts, entry); derr != nil {
			return "", false, nil, derr
		}
		return entry.assistantMsgID, true, nil, nil
	}

	// A connector's ctx cancelling must NOT cancel the turn, so the dispatch runs detached.
	assistantID, streamEventCh, st, err := s.startConversationTurnOpts(context.WithoutCancel(ctx), tenantID, convID, msg, atts, turnDispatchOpts{supersede: running})
	if err != nil {
		return "", false, nil, err
	}
	out := make(chan *apiv1.ChatStreamResponse, dispatchBufferSize)
	go func() {
		defer st.drainActive.Store(false)
		defer close(out)
		for resp := range streamEventCh {
			// Best effort to web watchers; a dropped hub publish never breaks the bridge.
			if h, ok := s.hubs.get(convID); ok {
				h.publish(resp)
			}
			select {
			case out <- resp:
			default: // a slow bridge drops live events — the durable final comes from the DB
			}
		}
	}()
	return assistantID, false, out, nil
}

// TurnRunning reports whether a turn is in flight for the conversation (the bridge's poller skips
// conversations whose turn is still running so it never races the live watcher).
func (s *Service) TurnRunning(convID string) bool {
	_, running := s.turns.get(convID)
	return running
}

// StoreChannelAttachment stores one inbound platform file for a chat channel on behalf of the
// messaging bridge (task 4/11): the same storage path as the RPC UploadAttachment — sanitised name,
// the `ask_orchicon/<tenant>/<conv>/<name>` ref scheme, the conversation.attachment_uploaded audit
// with source="messaging" — returned as the AttachmentInput the turn start carries, plus the stored
// blob ref. The bridge gets the ref so its DB test can prove the bytes landed.
func (s *Service) StoreChannelAttachment(ctx context.Context, convID, name, mime string, data []byte) (*apiv1.AttachmentInput, string, error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, "", connect.NewError(connect.CodeInternal, err)
	}
	if convID == "" {
		return nil, "", connect.NewError(connect.CodeInvalidArgument, errEmptyChannelConv)
	}
	// Verify the conversation exists, exactly as UploadAttachment does.
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, "", connect.NewError(connect.CodeInternal, err)
	}
	if _, err := db.GetConversation(ctx, ttx.Tx, tenantID, convID); err != nil {
		ttx.Rollback(ctx)
		return nil, "", connect.NewError(connect.CodeNotFound, errors.New("conversation not found"))
	}
	ttx.Rollback(ctx)

	blob, storedName, err := s.StoreAttachment(ctx, tenantID, convID, name, mime, data, "messaging")
	if err != nil {
		if errors.Is(err, errBlobStoreUnavailable) {
			return nil, "", connect.NewError(connect.CodeUnavailable, err)
		}
		return nil, "", connect.NewError(connect.CodeInternal, err)
	}
	ref := blob.Ref
	if ref == "" {
		ref = fmt.Sprintf("ask_orchicon/%s/%s/%s", tenantID, convID, storedName)
	}
	return &apiv1.AttachmentInput{Name: storedName, MimeType: mime, Data: data}, ref, nil
}

// OpenAsksForMessage returns the promoted ask_user cards on one persisted assistant row that are
// still awaiting an answer, in the PermissionAsk shape (+ per-option descriptions, same index;
// "" when an option has none). It mirrors the clients' card detection (isAskToolName on the call,
// IsAwaitingAnswer — or no result — on the result) so the DM and the console agree on which
// cards are open. The messaging bridge reaches it through its TurnEngine interface, so this
// package stays the only reader of the ledger's internal shapes.
func (s *Service) OpenAsksForMessage(ctx context.Context, convID, msgID string) ([]*apiv1.PermissionAsk, [][]string, error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, nil, connect.NewError(connect.CodeInternal, err)
	}
	if s.pool == nil {
		return nil, nil, nil
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	row, err := db.GetMessage(ctx, ttx.Tx, tenantID, convID, msgID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, nil, nil
		}
		return nil, nil, connect.NewError(connect.CodeInternal, err)
	}
	return openAsksFromRow(row, convID)
}

// openAsksFromRow is the pure half: the row's ledger parsed into awaiting question cards.
func openAsksFromRow(row db.MessageRow, convID string) ([]*apiv1.PermissionAsk, [][]string, error) {
	var calls []toolCallEntry
	if err := json.Unmarshal(row.ToolCalls, &calls); err != nil || len(calls) == 0 {
		return nil, nil, nil
	}
	results := map[string]string{}
	var rs []toolResultEntry
	if err := json.Unmarshal(row.ToolResults, &rs); err == nil {
		for _, r := range rs {
			results[r.ToolCallID] = r.Output
		}
	}
	var (
		asks  []*apiv1.PermissionAsk
		descs [][]string
	)
	for _, c := range calls {
		if !isAskToolName(c.FunctionName) {
			continue
		}
		// A promoted ask is OPEN when its result is the awaiting marker, empty, or absent — the
		// same reading findPromotedAsk uses, so the DM and the reply endpoint agree.
		out, has := results[c.ID]
		if has && !IsAwaitingAnswer(out) && strings.TrimSpace(out) != "" {
			continue
		}
		question, opts, allowOther, perr := parseAskUserArgs([]byte(c.Arguments))
		if perr != nil {
			continue // an unreadable ask is not a card
		}
		labels := make([]string, 0, len(opts))
		d := make([]string, 0, len(opts))
		for _, o := range opts {
			labels = append(labels, o.Label)
			d = append(d, o.Description)
		}
		asks = append(asks, &apiv1.PermissionAsk{
			AskId:          c.ID,
			ConversationId: convID,
			Question:       question,
			Options:        labels,
			AllowOther:     allowOther,
		})
		descs = append(descs, d)
	}
	return asks, descs, nil
}

// ResolveConversationModel exposes the three-step model resolution (conversation > messaging_link
// > tenant_default) to the messaging bridge's /status and /model commands (Messaging epic, task 6).
// The bridge lives in another package and cannot call the unexported resolveConversationModel.
func (s *Service) ResolveConversationModel(ctx context.Context, convID string) (ref, source string, err error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return "", "", connect.NewError(connect.CodeInternal, err)
	}
	if convID == "" {
		return "", "", connect.NewError(connect.CodeInvalidArgument, errEmptyChannelConv)
	}
	if s.pool == nil {
		return "", "", connect.NewError(connect.CodeInternal, errors.New("no pool"))
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return "", "", connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	row, err := db.GetConversation(ctx, ttx.Tx, tenantID, convID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return "", "", connect.NewError(connect.CodeNotFound, errors.New("conversation not found"))
		}
		return "", "", connect.NewError(connect.CodeInternal, err)
	}
	return resolveConversationModel(ctx, ttx.Tx, tenantID, convID, row.ModelRef)
}
