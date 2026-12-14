package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	slackapi "github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// Start runs the Socket Mode connection until ctx is cancelled (nil) or the platform drops
// (non-nil error ⇒ the Manager reconnects with backoff — plan D1).
//
// Every envelope is ACKED FIRST (Slack's 3 s deadline), then dispatched to a worker goroutine
// that calls the Sink — a slow bridge never delays an ack (plan D3).
func (c *Connector) Start(ctx context.Context, sink channels.Sink) error {
	// Publish the sink so SimulateBlockAction can deliver simulated clicks through it.
	c.sinkMu.Lock()
	c.sink = sink
	c.sinkMu.Unlock()
	defer func() {
		c.sinkMu.Lock()
		c.sink = nil
		c.sinkMu.Unlock()
	}()

	// Observe every websocket dial: a SECOND dial inside one Start means slack-go already
	// auto-reconnected after a drop. We do not want that — the Manager owns reconnects
	// (Restarts counter, backoff, status), so we cancel the run and return errDisconnected.
	var dials atomic.Int64
	var redialOnce sync.Once
	redial := make(chan struct{}, 1)
	dialer := &websocket.Dialer{
		Proxy: func(r *http.Request) (*url.URL, error) {
			if dials.Add(1) > 1 {
				redialOnce.Do(func() { redial <- struct{}{} })
			}
			return http.ProxyFromEnvironment(r)
		},
		HandshakeTimeout: 10 * time.Second,
	}
	smc := socketmode.New(c.api,
		socketmode.OptionLog(newSlogAdapter(c.log)),
		socketmode.OptionDialer(dialer),
	)

	// Inbound dispatch worker: acks are already sent by the time events reach here, so a slow
	// Sink only backs up this queue, never the ack path.
	dispatch := make(chan channels.InboundEvent, c.opts.QueueSize)
	dispDone := make(chan struct{})
	go func() {
		defer close(dispDone)
		for ev := range dispatch {
			c.fanout(ev)
			if err := sink.Deliver(ctx, ev); err != nil {
				c.log.Warn("slack: sink delivery failed", "error", err)
			}
		}
	}()

	// RunContext on a child context: it reconnects internally on `disconnect`, so we run it on a
	// cancellable child and return errDisconnected when a drop is signalled, letting the MANAGER
	// own the reconnect (Restarts counter, backoff, status).
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- smc.RunContext(child) }()

	for {
		select {
		case <-ctx.Done():
			cancel()
			<-runDone
			close(dispatch)
			<-dispDone
			return nil
		case <-redial:
			// slack-go is reconnecting on its own; hand the reconnect to the Manager.
			cancel()
			<-runDone
			close(dispatch)
			<-dispDone
			return fmt.Errorf("slack socket: dropped: %w", errDisconnected)
		case err := <-runDone:
			// RunContext returned: socket-level failure it could not recover from.
			close(dispatch)
			<-dispDone
			if ctx.Err() != nil {
				return nil
			}
			if err == nil {
				// Cancelled via child only if someone else did; treat as drop.
				return fmt.Errorf("slack socket: closed: %w", errDisconnected)
			}
			if isSocketAuthError(err) {
				return fmt.Errorf("slack: app token rejected (%s)", err.Error())
			}
			return fmt.Errorf("slack socket: %w: %w", errDisconnected, err)
		case evt := <-smc.Events:
			ackPayload, ev, drop := c.handleEnvelope(evt, smc)
			// ACK FIRST, always — before any dispatch (plan D3).
			if evt.Request != nil && evt.Request.EnvelopeID != "" {
				if ackErr := smc.Ack(*evt.Request, ackPayload); ackErr != nil {
					c.log.Debug("slack: ack failed", "envelope", evt.Request.EnvelopeID, "error", ackErr)
				}
			}
			if drop || ev == nil {
				continue
			}
			// Dispatch on a worker queue so a slow Sink never delays acks. A full queue blocks
			// briefly (backpressure); the ctx check keeps Start responsive.
			select {
			case dispatch <- *ev:
			case <-ctx.Done():
				cancel()
				<-runDone
				close(dispatch)
				<-dispDone
				return nil
			}
		}
	}
}

// handleEnvelope maps one socketmode event to (ack payload, inbound event, drop). Every branch
// produces an ack; drop=true means the event never reaches the Sink (plan D4).
func (c *Connector) handleEnvelope(evt socketmode.Event, smc *socketmode.Client) (any, *channels.InboundEvent, bool) {
	switch evt.Type {
	case socketmode.EventTypeHello:
		return nil, nil, true
	case socketmode.EventTypeDisconnect:
		// Handled by RunContext's reconnect; we surface it via runDone instead.
		return nil, nil, true
	case socketmode.EventTypeEventsAPI:
		// slack-go hands us the ALREADY-PARSED envelope (parseEvent → slackevents.ParseEvent,
		// which returns a VALUE EventsAPIEvent); re-marshalling it would lose the typed event.
		var eaev *slackevents.EventsAPIEvent
		switch d := evt.Data.(type) {
		case *slackevents.EventsAPIEvent:
			eaev = d
		case slackevents.EventsAPIEvent:
			eaev = &d
		}
		if eaev == nil {
			c.log.Debug("slack: events_api payload of unexpected type", "type", fmt.Sprintf("%T", evt.Data))
			return nil, nil, true
		}
		ev := eventsAPIToParsed(eaev)
		if ev == nil {
			return nil, nil, true // non-IM, bot echo, edit — dropped at the source
		}
		return nil, ev, false
	case socketmode.EventTypeSlashCommand:
		sc, ok := evt.Data.(slackapi.SlashCommand)
		if !ok {
			return nil, nil, true
		}
		ev, ack, ok := slashToEvent(sc)
		if !ok {
			return nil, nil, true // command outside a DM
		}
		return ack, ev, false
	case socketmode.EventTypeInteractive:
		// Same slack-go quirk as events_api: unmarshals into a VALUE InteractionCallback.
		var ic slackapi.InteractionCallback
		switch d := evt.Data.(type) {
		case *slackapi.InteractionCallback:
			ic = *d
		case slackapi.InteractionCallback:
			ic = d
		default:
			return nil, nil, true
		}
		if ic.Type == slackapi.InteractionTypeBlockSuggestion {
			return c.suggestionAck(ic), nil, true
		}
		ev, ok := interactionToEvent(ic)
		if !ok {
			return nil, nil, true
		}
		return nil, ev, false
	default:
		return nil, nil, true
	}
}

// suggestionAck answers a block_suggestion envelope (plan D6): the configured Suggest func's
// options, or an empty list when none is configured.
func (c *Connector) suggestionAck(ic slackapi.InteractionCallback) any {
	query := ic.Value
	opts := []map[string]any{}
	if c.opts.Suggest != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		for _, o := range c.opts.Suggest(ctx, ic.User.ID, ic.ActionID, query) {
			opts = append(opts, map[string]any{
				"text":  map[string]any{"type": "plain_text", "text": o.Text},
				"value": o.Value,
			})
		}
	}
	return map[string]any{"options": opts}
}

// eventsAPIPayload extracts the inner event JSON from a RAW events_api envelope. It is kept
// for the unit-level eventsAPIToEvent path; the socket loop uses eventsAPIToParsed instead
// because slack-go delivers the parsed *slackevents.EventsAPIEvent, not raw JSON.
func eventsAPIPayload(evt socketmode.Event) (json.RawMessage, error) {
	switch d := evt.Data.(type) {
	case json.RawMessage:
		return d, nil
	case nil:
		return nil, errors.New("empty payload")
	default:
		return json.Marshal(d)
	}
}

// isSocketAuthError reports whether a socket error means the app token is rejected.
func isSocketAuthError(err error) bool {
	msg := err.Error()
	for _, code := range []string{"invalid_auth", "not_allowed_token_type", "token_revoked", "account_inactive", "missing_scope"} {
		if contains(msg, code) {
			return true
		}
	}
	return false
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

// SimulateBlockAction performs a button press as a platform user without Slack's own click API
// (which does not exist): it builds a real block_actions payload and runs it through the SAME
// parse/dispatch path the socket uses (plan D17). Used by the self-test.
func (c *Connector) SimulateBlockAction(ctx context.Context, userID, channelID, actionID, value string) error {
	ic := slackapi.InteractionCallback{
		Type: slackapi.InteractionTypeBlockActions,
		User: slackapi.User{ID: userID},
		Channel: slackapi.Channel{GroupConversation: slackapi.GroupConversation{
			Conversation: slackapi.Conversation{ID: channelID},
		}},
		MessageTs: "simulate",
		ActionCallback: slackapi.ActionCallbacks{
			BlockActions: []*slackapi.BlockAction{{
				Type:     "button",
				ActionID: actionID,
				ActionTs: fmt.Sprintf("sim-%d", time.Now().UnixNano()),
				Value:    value,
			}},
		},
	}
	ev, ok := interactionToEvent(ic)
	if !ok {
		return fmt.Errorf("slack: simulated action produced no event")
	}
	c.fanout(*ev)
	// Deliver through the Manager-supplied sink too: a simulated click must travel the same
	// path as a real one (gatekeeper → bridge), not just appear on the taps.
	c.sinkMu.Lock()
	s := c.sink
	c.sinkMu.Unlock()
	if s != nil {
		if err := s.Deliver(ctx, *ev); err != nil {
			return fmt.Errorf("slack: simulated action delivery failed: %w", err)
		}
	}
	return nil
}

// slogAdapter bridges *slog.Logger to socketmode's logger interface (stdlib *log.Logger
// implements Output(int, string) error).
type slogAdapter struct{ log *slog.Logger }

func newSlogAdapter(l *slog.Logger) *slogAdapter { return &slogAdapter{log: l} }

// Output implements the socketmode logger interface.
func (a *slogAdapter) Output(_ int, msg string) error {
	a.log.Debug("slack socket: " + msg)
	return nil
}
