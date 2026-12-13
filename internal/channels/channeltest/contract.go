package channeltest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// RunConnectorContract runs the FULL connector contract against a factory. Every subtest builds a
// fresh connector + platform pair. Inbound subtests run the connector through the REAL
// channels.Manager, so the DM guard, the ConnectionID stamp and the reconnect logic under test
// are the shared ones, not test doubles.
//
// Subtest names are fixed (AC1 greps them):
//
//	DMInbound, NonDMDropped, SendEditRoundTrip, UploadDownloadRoundTrip,
//	ButtonsRoundTrip, SplitOverMaxTextLen, ReconnectAfterDisconnect, RegisterCommands
func RunConnectorContract(t *testing.T, factory Factory) {
	t.Helper()
	if factory == nil {
		t.Fatal("channeltest: nil factory")
	}

	t.Run("DMInbound", func(t *testing.T) {
		conn, plat := factory(t)
		rec := newRecorder()
		mgr := startManaged(t, conn, rec)
		defer mgr.StopAll()

		plat.Inject(channels.InboundEvent{
			Kind: channels.EventMessage, PlatformUserID: "U123", ChatRef: "D1",
			ChatKind: channels.ChatDM, MessageID: "m1", Text: "hello dm",
		})
		ev := rec.waitFor(t, "dm message")
		if ev.Text != "hello dm" || ev.ChatKind != channels.ChatDM {
			t.Fatalf("event = %+v, want text %q in a DM", ev, "hello dm")
		}
		if ev.ConnectionID == "" {
			t.Error("ConnectionID was not stamped by the Manager")
		}
		if ev.PlatformUserID != "U123" || ev.MessageID != "m1" {
			t.Errorf("event identity lost: %+v", ev)
		}
	})

	t.Run("NonDMDropped", func(t *testing.T) {
		conn, plat := factory(t)
		rec := newRecorder()
		mgr := startManaged(t, conn, rec)
		defer mgr.StopAll()

		plat.Inject(channels.InboundEvent{
			Kind: channels.EventMessage, ChatRef: "G1", ChatKind: channels.ChatGroup,
			MessageID: "g1", Text: "group chatter",
		})
		plat.Inject(channels.InboundEvent{
			Kind: channels.EventMessage, ChatRef: "C1", ChatKind: channels.ChatChannel,
			MessageID: "c1", Text: "channel chatter",
		})
		plat.Inject(channels.InboundEvent{
			Kind: channels.EventMessage, ChatRef: "D2", ChatKind: channels.ChatDM,
			MessageID: "sentinel", Text: "dm sentinel",
		})
		// Wait for the sentinel: it can only arrive AFTER both non-DM events were processed.
		ev := rec.waitFor(t, "dm sentinel")
		if ev.Text != "dm sentinel" {
			t.Fatalf("sentinel = %q, want %q", ev.Text, "dm sentinel")
		}
		for _, got := range rec.all() {
			if got.ChatKind != channels.ChatDM {
				t.Errorf("non-DM event reached the sink: %+v", got)
			}
		}
	})

	t.Run("SendEditRoundTrip", func(t *testing.T) {
		conn, plat := factory(t)
		ctx := context.Background()
		ref, err := conn.Send(ctx, channels.OutMsg{ChatRef: "D1", Text: "first message"})
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if ref.ChatRef != "D1" || ref.MessageID == "" {
			t.Errorf("ref = %+v, want ChatRef D1 and a non-empty MessageID", ref)
		}
		sent := plat.Sent()
		if len(sent) == 0 || !strings.Contains(strings.Join(joinTexts(sent), ""), "first message") {
			t.Errorf("Sent() = %+v, want the text recorded", sent)
		}
		if conn.Limits().CanEdit {
			edited := channels.OutMsg{ChatRef: "D1", Text: "edited message"}
			if err := conn.Edit(ctx, ref, edited); err != nil {
				t.Fatalf("Edit: %v", err)
			}
			edits := plat.Edits()
			if len(edits) == 0 || edits[len(edits)-1].Msg.Text != "edited message" {
				t.Errorf("Edits() = %+v, want the edit recorded", edits)
			}
		} else {
			err := conn.Edit(ctx, ref, channels.OutMsg{ChatRef: "D1", Text: "x"})
			if !errors.Is(err, channels.ErrNotSupported) {
				t.Errorf("Edit on a !CanEdit connector = %v, want ErrNotSupported", err)
			}
		}
	})

	t.Run("UploadDownloadRoundTrip", func(t *testing.T) {
		conn, plat := factory(t)
		ctx := context.Background()
		data := []byte("file bytes — round trip me")
		if err := conn.UploadFile(ctx, "D1", "notes.txt", "text/plain", bytes.NewReader(data)); err != nil {
			t.Fatalf("UploadFile: %v", err)
		}
		uploads := plat.Uploads()
		if len(uploads) == 0 {
			t.Fatal("no upload recorded")
		}
		u := uploads[len(uploads)-1]
		if u.ChatRef != "D1" || u.Name != "notes.txt" || u.MIME != "text/plain" || !bytes.Equal(u.Data, data) {
			t.Errorf("upload = %+v, want the exact bytes", u)
		}
		put := plat.PutFile("report.pdf", "application/pdf", []byte("%PDF-1.4 fake"))
		rc, mime, err := conn.DownloadFile(ctx, put)
		if err != nil {
			t.Fatalf("DownloadFile: %v", err)
		}
		defer rc.Close()
		got, err := io.ReadAll(rc)
		if err != nil {
			t.Fatalf("read download: %v", err)
		}
		if mime != "application/pdf" || !bytes.Equal(got, []byte("%PDF-1.4 fake")) {
			t.Errorf("download = %q (%s), want the exact bytes and mime", got, mime)
		}
	})

	t.Run("ButtonsRoundTrip", func(t *testing.T) {
		conn, plat := factory(t)
		ctx := context.Background()
		big := channels.Button{ID: "big", Label: "Big", Style: channels.ButtonPrimary,
			Payload: bytes.Repeat([]byte("p"), channels.MaxButtonPayload)}
		small := channels.Button{ID: "small", Label: "Small", Style: channels.ButtonDefault,
			Payload: []byte("act:small")}
		if len(small.Payload) > 0 {
			_, err := conn.Send(ctx, channels.OutMsg{ChatRef: "D1", Text: "buttons", Buttons: []channels.Button{small, big}})
			if err != nil {
				t.Fatalf("Send with buttons: %v", err)
			}
			sent := plat.Sent()
			last := sent[len(sent)-1]
			if len(last.Buttons) != 2 {
				t.Fatalf("buttons not recorded intact: %+v", last.Buttons)
			}
			if !bytes.Equal(last.Buttons[1].Payload, big.Payload) {
				t.Error("2048-byte payload not byte-identical")
			}
		}
		// An oversized payload is rejected.
		tooBig := channels.Button{ID: "x", Label: "X", Payload: bytes.Repeat([]byte("p"), channels.MaxButtonPayload+1)}
		if _, err := conn.Send(ctx, channels.OutMsg{ChatRef: "D1", Text: "t", Buttons: []channels.Button{tooBig}}); err == nil {
			t.Error("a 2049-byte payload was accepted, want rejection")
		}
		// A click comes back as an EventButton with the byte-identical payload.
		rec := newRecorder()
		mgr := startManaged(t, conn, rec)
		defer mgr.StopAll()
		plat.ClickButton("D1", channels.Button{ID: "big", Label: "Big", Payload: []byte("click-payload")})
		ev := rec.waitFor(t, "button click")
		if ev.Kind != channels.EventButton || !bytes.Equal(ev.ButtonPayload, []byte("click-payload")) {
			t.Errorf("click event = %+v, want EventButton with the payload", ev)
		}
	})

	t.Run("SplitOverMaxTextLen", func(t *testing.T) {
		conn, plat := factory(t)
		ctx := context.Background()
		maxLen := conn.Limits().MaxTextLen
		// At least 3×MaxTextLen of text, with a fenced block appended. Padding guarantees the
		// slice never runs past the end.
		unit := "line of text that repeats to force several chunks.\n"
		text := strings.Repeat(unit, 3*maxLen/len(unit)+3)
		for len(text) < 3*maxLen {
			text += unit
		}
		if _, err := conn.Send(ctx, channels.OutMsg{ChatRef: "D1", Text: text + "```go\nfmt.Println(\"fenced\")\n```\n"}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		sent := plat.Sent()
		if len(sent) <= 1 {
			t.Fatalf("text over MaxTextLen produced %d messages, want >1", len(sent))
		}
		for i, s := range sent {
			if len(s.Text) > maxLen {
				t.Errorf("chunk %d is %d bytes, want <= %d", i, len(s.Text), maxLen)
			}
			if n := strings.Count(s.Text, "```"); n%2 != 0 {
				t.Errorf("chunk %d has an unbalanced fence (%d)", i, n)
			}
		}
	})

	t.Run("ReconnectAfterDisconnect", func(t *testing.T) {
		conn, plat := factory(t)
		rec := newRecorder()
		mgr := startManaged(t, conn, rec)
		defer mgr.StopAll()

		// Wait until connected, then drop the session.
		waitForStatus(t, mgr, conn, channels.StateConnected)
		plat.ForceDisconnect()

		// The Manager must reconnect: restarts >= 1 and back to connected.
		id := "contract-" + conn.Kind()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			st, ok := mgr.Status(id)
			if ok && st.Restarts >= 1 && st.State == channels.StateConnected {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		st, ok := mgr.Status(id)
		if !ok || st.Restarts < 1 || st.State != channels.StateConnected {
			t.Fatalf("after ForceDisconnect: status = %+v (ok=%v), want restarts >= 1 and connected", st, ok)
		}

		// The NEW Start must deliver events injected after the reconnect.
		plat.Inject(channels.InboundEvent{
			Kind: channels.EventMessage, ChatRef: "D9", ChatKind: channels.ChatDM,
			MessageID: "after-reconnect", Text: "still here",
		})
		ev := rec.waitFor(t, "post-reconnect event")
		if ev.Text != "still here" {
			t.Errorf("post-reconnect event = %+v", ev)
		}
	})

	t.Run("RegisterCommands", func(t *testing.T) {
		conn, plat := factory(t)
		cmds := []channels.CommandSpec{
			{Name: "status", Description: "show status", Usage: "/status"},
			{Name: "restart", Description: "restart a run", Usage: "/restart <id>"},
			{Name: "mute", Description: "quiet hours", Usage: "/mute <duration>"},
		}
		if err := conn.RegisterCommands(context.Background(), cmds); err != nil {
			t.Fatalf("RegisterCommands: %v", err)
		}
		got := plat.Commands()
		if len(got) != len(cmds) {
			t.Fatalf("Commands() = %+v, want %+v", got, cmds)
		}
		for i := range cmds {
			if got[i] != cmds[i] {
				t.Errorf("command %d = %+v, want %+v", i, got[i], cmds[i])
			}
		}
	})
}

// --- helpers ---------------------------------------------------------------------

// recorder is a thread-safe recording Sink.
type recorder struct {
	mu   sync.Mutex
	evs  []channels.InboundEvent
	cond chan struct{} // signalled on every delivery (closed-channel broadcast style)
}

func newRecorder() *recorder {
	return &recorder{cond: make(chan struct{})}
}

func (r *recorder) Deliver(_ context.Context, ev channels.InboundEvent) error {
	r.mu.Lock()
	r.evs = append(r.evs, ev)
	old := r.cond
	r.cond = make(chan struct{})
	close(old)
	r.mu.Unlock()
	return nil
}

func (r *recorder) all() []channels.InboundEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]channels.InboundEvent(nil), r.evs...)
}

// waitFor blocks up to 2s until at least one event arrived and returns the newest. No bare sleeps.
func (r *recorder) waitFor(t *testing.T, label string) channels.InboundEvent {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		r.mu.Lock()
		evs := r.evs
		cond := r.cond
		r.mu.Unlock()
		if len(evs) > 0 {
			return evs[len(evs)-1]
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", label)
		}
		select {
		case <-cond:
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// startManaged runs the connector through a real channels.Manager with a recording sink.
func startManaged(t *testing.T, conn channels.Connector, rec *recorder) *channels.Manager {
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
		ID: "contract-" + conn.Kind(), TenantID: "tnt_contract", Kind: conn.Kind(),
	}, true)
	return mgr
}

func waitForStatus(t *testing.T, mgr *channels.Manager, conn channels.Connector, want channels.State) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := mgr.Status("contract-" + conn.Kind()); ok && st.State == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("connector never reached state %q", want)
}

func joinTexts(msgs []channels.OutMsg) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Text)
	}
	return out
}