package slacktest

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
	"github.com/beardedparrott/orchicon/internal/channels/slack"
)

// TestSlackConnectorContract runs the FULL shared connector contract against the REAL Slack
// connector pointed at the fake server (AC1/AC2). Every subtest builds a fresh pair; after the
// run every factory server must have acked every envelope it sent.
func TestSlackConnectorContract(t *testing.T) {
	var servers []*Server
	factory := func(t *testing.T) (channels.Connector, channeltest.Platform) {
		conn, plat := Factory(t)
		servers = append(servers, plat.(*Platform).S)
		return conn, plat
	}
	channeltest.RunConnectorContract(t, factory)
	// Grace window: a subtest may end (and StopAll close the socket) within the instant the
	// connector acked the last envelope but before the fake's reader recorded it.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		allClear := true
		for _, s := range servers {
			if len(s.Unacked()) != 0 {
				allClear = false
				break
			}
		}
		if allClear {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for i, s := range servers {
		if un := s.Unacked(); len(un) != 0 {
			t.Errorf("factory %d: envelopes never acked: %v", i, un)
		}
	}
}

// TestReconnectDialsNewSocket proves the Manager-driven reconnect dials a SECOND socket after
// ForceDisconnect (a fresh apps.connections.open + a fresh websocket).
func TestReconnectDialsNewSocket(t *testing.T) {
	s := New(t)
	conn, plat := newConnector(t, s)
	rec := newSink()
	mgr := startManaged(t, conn, rec)
	defer mgr.StopAll()

	if !s.WaitConns(2 * time.Second) {
		t.Fatal("first socket never connected")
	}
	before := s.AppConnectionsOpenCalls()
	plat.ForceDisconnect()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := mgr.Status("contract-slack"); ok && st.Restarts >= 1 && st.State == channels.StateConnected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := s.AppConnectionsOpenCalls(); got <= before {
		t.Errorf("apps.connections.open calls = %d, want > %d after reconnect", got, before)
	}
	if s.Connections() < 2 {
		t.Errorf("websocket connections = %d, want >= 2", s.Connections())
	}
}

// TestEveryEnvelopeAcked injects one envelope of every kind and asserts each gets an ack with
// its envelope_id, and that nothing is left unacked (AC2).
func TestEveryEnvelopeAcked(t *testing.T) {
	s := New(t)
	conn, _ := newConnector(t, s)
	rec := newSink()
	mgr := startManaged(t, conn, rec)
	defer mgr.StopAll()
	if !s.WaitConns(2 * time.Second) {
		t.Fatal("socket never connected")
	}

	ids := map[string]string{}
	ids["im"] = s.InjectIM("U1", "D1", "hello", "1700000000.000001")
	ids["channel-dropped"] = s.InjectChannelMessage("channel", "C1", "chatter", "1700000000.000002")
	ids["slash"] = s.InjectSlash("U1", "D1", "status", "")
	ids["action"] = s.InjectBlockAction("U1", "D1", "btn", "payload-1", "1700000000.000001")
	ids["suggestion"] = s.InjectSuggestion("U1", "sel", "qu")

	for name, id := range ids {
		if _, ok := s.WaitAck(2*time.Second, id); !ok {
			t.Errorf("envelope %q (%s) was never acked", name, id)
		}
	}
	// Give a moment for any late ack, then assert nothing is unacked.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if len(s.Unacked()) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if un := s.Unacked(); len(un) != 0 {
		t.Errorf("unacked envelopes remain: %v", un)
	}
}

// TestSlashCommandImmediateAckThenAsyncRouterReply proves the ordering: the ack (with the
// ephemeral payload) is recorded BEFORE the blocked sink is released, and the router reply
// (a chat.postMessage through the connector) happens only after.
func TestSlashCommandImmediateAckThenAsyncRouterReply(t *testing.T) {
	s := New(t)
	conn, _ := newConnector(t, s)
	release := make(chan struct{})
	var ackAt, postAt time.Time
	rec := channels.SinkFunc(func(_ context.Context, ev channels.InboundEvent) error {
		<-release // block the router until the test says so
		if _, err := conn.Send(context.Background(), channels.OutMsg{
			ChatRef: ev.ChatRef, Text: "router reply",
		}); err != nil {
			t.Errorf("router reply send: %v", err)
		}
		return nil
	})
	mgr := startManagedWithSink(t, conn, rec)
	defer mgr.StopAll()
	if !s.WaitConns(2 * time.Second) {
		t.Fatal("socket never connected")
	}

	envID := s.InjectSlash("U1", "D42", "status", "")
	ack, ok := s.WaitAck(2*time.Second, envID)
	if !ok {
		t.Fatal("slash command never acked")
	}
	ackAt = ack.At
	if !strings.Contains(string(ack.Payload), "ephemeral") && !strings.Contains(string(ack.Payload), "response_type") {
		t.Errorf("ack payload lacks the ephemeral response_type: %s", ack.Payload)
	}

	// The ack must be recorded BEFORE the sink is released (the router reply can only
	// happen after the release, and the release happens after we observed the ack).
	for _, c := range s.Calls() {
		if c.Method == "chat.postMessage" {
			t.Fatal("chat.postMessage happened before the router was released — ack ordering broken")
		}
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, c := range s.Calls() {
			if c.Method == "chat.postMessage" {
				postAt = time.Now()
			}
		}
		if !postAt.IsZero() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if postAt.IsZero() {
		t.Fatal("router reply was never posted")
	}
	if postAt.Before(ackAt) {
		t.Error("router reply posted before the ack")
	}
}

// TestSuggestionAck proves block_suggestion acks carry the Suggest func's options, or an empty
// list when none is configured (plan D6).
func TestSuggestionAck(t *testing.T) {
	t.Run("with suggestions", func(t *testing.T) {
		s := New(t)
		conn, err := slack.New(channels.ConnectionConfig{
			ID: "sugg", Kind: channels.KindSlack,
			Credentials: map[string]string{"app_token": AppToken, "bot_token": BotToken},
		}, slack.Options{APIURL: s.URL, Suggest: func(_ context.Context, _, _, _ string) []slack.SuggestOption {
			return []slack.SuggestOption{{Text: "Model A", Value: "a"}, {Text: "Model B", Value: "b"}}
		}})
		if err != nil {
			t.Fatal(err)
		}
		rec := newSink()
		mgr := startManagedWithSink(t, conn, rec)
		defer mgr.StopAll()
		if !s.WaitConns(2 * time.Second) {
			t.Fatal("socket never connected")
		}
		envID := s.InjectSuggestion("U1", "sel", "qu")
		ack, ok := s.WaitAck(2*time.Second, envID)
		if !ok {
			t.Fatal("suggestion never acked")
		}
		var payload struct {
			Options []map[string]any `json:"options"`
		}
		if err := json.Unmarshal(ack.Payload, &payload); err != nil {
			t.Fatalf("ack payload: %v (%s)", err, ack.Payload)
		}
		if len(payload.Options) != 2 {
			t.Errorf("options = %d, want 2", len(payload.Options))
		}
	})
	t.Run("nil suggest gives empty list", func(t *testing.T) {
		s := New(t)
		conn, _ := newConnector(t, s)
		rec := newSink()
		mgr := startManagedWithSink(t, conn, rec)
		defer mgr.StopAll()
		if !s.WaitConns(2 * time.Second) {
			t.Fatal("socket never connected")
		}
		envID := s.InjectSuggestion("U1", "sel", "qu")
		ack, ok := s.WaitAck(2*time.Second, envID)
		if !ok {
			t.Fatal("suggestion never acked")
		}
		var payload struct {
			Options []map[string]any `json:"options"`
		}
		if err := json.Unmarshal(ack.Payload, &payload); err != nil {
			t.Fatalf("ack payload: %v", err)
		}
		if payload.Options == nil || len(payload.Options) != 0 {
			t.Errorf("options = %v, want an empty list", payload.Options)
		}
	})
}

// TestRateLimitedMapsRetryAfter proves a 429 from the Web API surfaces as a channels
// RateLimitedError carrying Retry-After.
func TestRateLimitedMapsRetryAfter(t *testing.T) {
	s := New(t, WithRateLimit("chat.postMessage", 1, 3*time.Second))
	conn, _ := newConnector(t, s)
	_, err := conn.Send(context.Background(), channels.OutMsg{ChatRef: "D1", Text: "hi"})
	if err == nil {
		t.Fatal("first send should have been rate limited")
	}
	d, ok := channels.RetryAfterOf(err)
	if !ok || d != 4*time.Second {
		t.Errorf("RetryAfterOf(err) = %v, %v; want 4s, true (fake sends Retry-After=ceil+1)", d, ok)
	}
	// The second call goes through.
	if _, err := conn.Send(context.Background(), channels.OutMsg{ChatRef: "D1", Text: "hi"}); err != nil {
		t.Errorf("second send: %v", err)
	}
}

// TestRegisterCommandsDrift proves the drift check: the shared command set produces no warning
// and records the set; an arbitrary set warns but still records and returns nil.
func TestRegisterCommandsDrift(t *testing.T) {
	s := New(t)

	var buf bytes.Buffer
	quiet := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	conn2, err := slack.New(channels.ConnectionConfig{
		ID: "drift", Kind: channels.KindSlack,
		Credentials: map[string]string{"app_token": AppToken, "bot_token": BotToken},
	}, slack.Options{APIURL: s.URL, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := conn2.RegisterCommands(ctx, slack.ManifestCommands()); err != nil {
		t.Fatalf("RegisterCommands(commandTable) = %v, want nil", err)
	}
	if got := strings.Contains(buf.String(), "differs from the app manifest"); got {
		t.Errorf("no-drift case warned: %s", buf.String())
	}
	buf.Reset()
	arbitrary := []channels.CommandSpec{{Name: "status", Description: "s", Usage: "/status"}}
	if err := conn2.RegisterCommands(ctx, arbitrary); err != nil {
		t.Fatalf("RegisterCommands(drift) = %v, want nil", err)
	}
	if got := conn2.Commands(); len(got) != 1 || got[0].Name != "status" {
		t.Errorf("Commands() = %+v, want the recorded drift set", got)
	}
	if !strings.Contains(buf.String(), "differs from the app manifest") {
		t.Errorf("drift case did not warn: %s", buf.String())
	}
}

// --- helpers -------------------------------------------------------------------

func newConnector(t *testing.T, s *Server) (*slack.Connector, *Platform) {
	t.Helper()
	conn, err := slack.New(channels.ConnectionConfig{
		ID:          "contract-slack",
		Kind:        channels.KindSlack,
		Credentials: map[string]string{"app_token": AppToken, "bot_token": BotToken},
	}, slack.Options{APIURL: s.URL})
	if err != nil {
		t.Fatalf("slack.New: %v", err)
	}
	return conn, &Platform{S: s, Conn: conn}
}

func newSink() *blockingSink { return &blockingSink{cond: make(chan struct{})} }

type blockingSink struct {
	mu   sync.Mutex
	evs  []channels.InboundEvent
	cond chan struct{}
}

func (r *blockingSink) Deliver(_ context.Context, ev channels.InboundEvent) error {
	r.mu.Lock()
	r.evs = append(r.evs, ev)
	old := r.cond
	r.cond = make(chan struct{})
	r.mu.Unlock()
	close(old)
	return nil
}

func startManaged(t *testing.T, conn channels.Connector, rec channels.Sink) *channels.Manager {
	return startManagedWithSink(t, conn, rec)
}

func startManagedWithSink(t *testing.T, conn channels.Connector, rec channels.Sink) *channels.Manager {
	t.Helper()
	reg := channels.NewRegistry()
	reg.Register(conn.Kind(), func(channels.ConnectionConfig, *slog.Logger) (channels.Connector, error) {
		return conn, nil
	})
	mgr := channels.NewManager(reg, channels.ManagerOptions{
		Backoff: channels.Backoff{Initial: 10 * time.Millisecond, Max: 50 * time.Millisecond},
		SinkFor: func(channels.ConnectionConfig) channels.Sink { return rec },
	})
	mgr.Sync(context.Background(), channels.ConnectionConfig{
		ID: "contract-" + conn.Kind(), TenantID: "tnt_slack", Kind: conn.Kind(),
	}, true)
	return mgr
}
