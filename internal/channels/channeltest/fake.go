// Package channeltest is the offline connector test harness (Messaging epic, task 1).
//
// RunConnectorContract exercises the FULL shared contract — DM guard, Manager reconnect,
// SplitText, buttons, files — against any connector. Today it runs against FakeConnector; the
// later connector tasks (Slack, Discord, Telegram) run it against their real connector plus a
// fake platform server, which proves every connector honours the same contract.
package channeltest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// Platform is the test-side driver of a platform. FakeConnector implements it in memory; a real
// connector's test implements it over its fake platform HTTP/WS server (tasks 7/8/…).
type Platform interface {
	// Inject delivers an inbound event as if the platform had produced it.
	Inject(ev channels.InboundEvent)
	// ForceDisconnect drops the live session; the connector's Start must return an error.
	ForceDisconnect()
	// Sent returns the outbound messages, in order.
	Sent() []channels.OutMsg
	// Edits returns the edits, in order.
	Edits() []Edited
	// Uploads returns the uploads, in order.
	Uploads() []Uploaded
	// PutFile makes a file downloadable and returns its ref.
	PutFile(name, mime string, data []byte) channels.FileRef
	// Commands returns the last RegisterCommands set.
	Commands() []channels.CommandSpec
	// ClickButton emits an EventButton with the button's payload, in a DM.
	ClickButton(chatRef string, b channels.Button)
}

// Edited is one recorded Edit call.
type Edited struct {
	Ref channels.PlatformMsgRef
	Msg channels.OutMsg
}

// Uploaded is one recorded UploadFile call.
type Uploaded struct {
	ChatRef string
	Name    string
	MIME    string
	Data    []byte
}

// Factory builds a connector and its platform driver.
type Factory func(t *testing.T) (channels.Connector, Platform)

// ErrDisconnected is what Start returns after ForceDisconnect.
var ErrDisconnected = errors.New("channeltest: platform connection dropped")

// DefaultLimits is the FakeConnector's limits: small enough that splitting is exercised.
var DefaultLimits = channels.Limits{
	MaxTextLen:       200,
	CanEdit:          true,
	SupportsThreads:  true,
	MaxButtonsPerMsg: 5,
	MaxFileBytes:     1 << 20,
}

// --- FakeConnector ---------------------------------------------------------------

// FakeConnector is an in-memory Connector + Platform. It injects inbound events, records outbound
// calls, enforces its Limits, and survives restarts: the inbound channel outlives Start calls, so
// events injected after a reconnect are delivered by the NEW Start.
type FakeConnector struct {
	kind   string
	limits channels.Limits

	mu      sync.Mutex
	inbound chan channels.InboundEvent
	drop    chan struct{} // closed on ForceDisconnect; replaced so a reconnect can drop again
	sent    []channels.OutMsg
	edits   []Edited
	uploads []Uploaded
	files   map[string]fakeFile
	cmds    []channels.CommandSpec
	nextID  int
	// nextClick makes every ClickButton event unique: platforms reuse click ids and the old
	// "click-<len(payload)>" collided between same-length payloads.
	nextClick int

	// Failure injection (Messaging epic, task 3 — delivery retry/dead-letter tests). sendErrs is
	// consumed one entry per Send attempt BEFORE recording (a nil entry = succeed); sendErrAll is
	// sticky. sendTimes records every Send attempt for retry-gap assertions.
	sendErrs    []error
	sendErrAll  error
	sendTimes   []time.Time
	failSendErr bool

	// callLog is an append-only record of every outbound call ("send", "edit", "upload:<name>"),
	// used by task 4/11 to prove files are uploaded AFTER the reply text. It survives everything
	// else on this struct and is never mutated under the failure-injection paths.
	callLog []string
}

type fakeFile struct {
	name, mime string
	data       []byte
}

// NewFakeConnector returns a fresh fake with the given limits.
func NewFakeConnector(l channels.Limits) *FakeConnector {
	if l.MaxTextLen == 0 {
		l = DefaultLimits
	}
	return &FakeConnector{
		kind:    "fake",
		limits:  l,
		inbound: make(chan channels.InboundEvent, 256),
		drop:    make(chan struct{}),
		files:   map[string]fakeFile{},
	}
}

// FakeFactory is the Factory for a default FakeConnector.
func FakeFactory(t *testing.T) (channels.Connector, Platform) {
	f := NewFakeConnector(DefaultLimits)
	return f, f
}

// Kind implements channels.Connector.
func (f *FakeConnector) Kind() string { return f.kind }

// Start blocks until ctx is cancelled (returns nil) or the platform drops (returns
// ErrDisconnected). The drop channel is re-read every iteration, so a fresh Start after a
// reconnect watches the NEW session.
func (f *FakeConnector) Start(ctx context.Context, sink channels.Sink) error {
	for {
		f.mu.Lock()
		drop := f.drop
		f.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-drop:
			return ErrDisconnected
		case ev := <-f.inbound:
			if err := sink.Deliver(ctx, ev); err != nil {
				return err
			}
		}
	}
}

// Send implements channels.Connector: splits over MaxTextLen, records one OutMsg per chunk
// (buttons on the last), validates buttons and the per-message button cap.
func (f *FakeConnector) Send(_ context.Context, m channels.OutMsg) (channels.PlatformMsgRef, error) {
	f.mu.Lock()
	f.sendTimes = append(f.sendTimes, time.Now())
	f.callLog = append(f.callLog, "send")
	var sendErr error
	if len(f.sendErrs) > 0 {
		sendErr = f.sendErrs[0]
		f.sendErrs = f.sendErrs[1:]
	} else if f.sendErrAll != nil {
		sendErr = f.sendErrAll
	}
	f.mu.Unlock()
	if sendErr != nil {
		f.mu.Lock()
		f.failSendErr = true
		f.mu.Unlock()
		return channels.PlatformMsgRef{}, sendErr
	}
	if len(m.Buttons) > f.limits.MaxButtonsPerMsg {
		return channels.PlatformMsgRef{}, fmt.Errorf("channeltest: %d buttons exceed the limit %d", len(m.Buttons), f.limits.MaxButtonsPerMsg)
	}
	for _, b := range m.Buttons {
		if err := b.Validate(); err != nil {
			return channels.PlatformMsgRef{}, err
		}
	}
	chunks := channels.SplitText(m.Text, f.limits.MaxTextLen)
	if len(chunks) == 0 {
		chunks = []string{""}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	last := channels.PlatformMsgRef{ChatRef: m.ChatRef, ThreadRef: m.ThreadRef, MessageID: fmt.Sprintf("fake-%d", f.nextID)}
	for i, c := range chunks {
		out := channels.OutMsg{ChatRef: m.ChatRef, ThreadRef: m.ThreadRef, Text: c}
		if i == len(chunks)-1 {
			out.Buttons = m.Buttons
		}
		f.sent = append(f.sent, out)
	}
	return last, nil
}

// Edit implements channels.Connector. An unknown ref is an error; !CanEdit is ErrNotSupported.
func (f *FakeConnector) Edit(_ context.Context, ref channels.PlatformMsgRef, m channels.OutMsg) error {
	if !f.limits.CanEdit {
		return channels.ErrNotSupported
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sendErrs) > 0 {
		sendErr := f.sendErrs[0]
		f.sendErrs = f.sendErrs[1:]
		if sendErr != nil {
			return sendErr
		}
	}
	for _, s := range f.sent {
		if s.ChatRef == ref.ChatRef && ref.MessageID != "" {
			f.edits = append(f.edits, Edited{Ref: ref, Msg: m})
			f.callLog = append(f.callLog, "edit")
			return nil
		}
	}
	return fmt.Errorf("channeltest: unknown message ref %q", ref.MessageID)
}

// UploadFile implements channels.Connector, enforcing MaxFileBytes.
func (f *FakeConnector) UploadFile(_ context.Context, chatRef, name, mime string, r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if f.limits.MaxFileBytes > 0 && int64(len(data)) > f.limits.MaxFileBytes {
		return fmt.Errorf("channeltest: file of %d bytes exceeds the limit %d", len(data), f.limits.MaxFileBytes)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads = append(f.uploads, Uploaded{ChatRef: chatRef, Name: name, MIME: mime, Data: data})
	f.callLog = append(f.callLog, "upload:"+name)
	return nil
}

// DownloadFile implements channels.Connector. An unknown ref is an error.
func (f *FakeConnector) DownloadFile(_ context.Context, ref channels.FileRef) (io.ReadCloser, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[ref.ID]
	if !ok {
		return nil, "", fmt.Errorf("channeltest: unknown file %q", ref.ID)
	}
	return io.NopCloser(bytes.NewReader(file.data)), file.mime, nil
}

// RegisterCommands implements channels.Connector.
func (f *FakeConnector) RegisterCommands(_ context.Context, cmds []channels.CommandSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append([]channels.CommandSpec(nil), cmds...)
	return nil
}

// Limits implements channels.Connector.
func (f *FakeConnector) Limits() channels.Limits { return f.limits }

// --- Platform driver -------------------------------------------------------------

// Inject implements Platform. The channel is buffered (256) and survives restarts.
func (f *FakeConnector) Inject(ev channels.InboundEvent) {
	f.inbound <- ev
}

// ForceDisconnect implements Platform: closes the live session's drop channel and installs a fresh
// one, so the reconnecting Start watches a live session again.
func (f *FakeConnector) ForceDisconnect() {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.drop)
	f.drop = make(chan struct{})
}

// Sent implements Platform.
func (f *FakeConnector) Sent() []channels.OutMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]channels.OutMsg(nil), f.sent...)
}

// Edits implements Platform.
func (f *FakeConnector) Edits() []Edited {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Edited(nil), f.edits...)
}

// Uploads implements Platform.
func (f *FakeConnector) Uploads() []Uploaded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Uploaded(nil), f.uploads...)
}

// CallLog implements Platform: the append-only record of outbound calls in order
// ("send", "edit", "upload:<name>"), so a test can pin that files went up AFTER the text.
func (f *FakeConnector) CallLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.callLog...)
}

// PutFile implements Platform.
func (f *FakeConnector) PutFile(name, mime string, data []byte) channels.FileRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	ref := channels.FileRef{ID: fmt.Sprintf("fakefile-%d", f.nextID), Name: name, MIME: mime, Size: int64(len(data))}
	f.files[ref.ID] = fakeFile{name: name, mime: mime, data: data}
	return ref
}

// Commands implements Platform.
func (f *FakeConnector) Commands() []channels.CommandSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]channels.CommandSpec(nil), f.cmds...)
}

// ClickButton implements Platform: emits an EventButton with the button's payload, in a DM, as
// the default platform user.
func (f *FakeConnector) ClickButton(chatRef string, b channels.Button) {
	f.ClickButtonAs(chatRef, "platform-user-1", b)
}

// ClickButtonAs emits an EventButton as the given platform user — the "a different user clicks
// someone else's card" test path. Not on the Platform interface (other connectors' contract
// tests would have to implement it); tests that hold a *FakeConnector use it directly.
func (f *FakeConnector) ClickButtonAs(chatRef, platformUserID string, b channels.Button) {
	f.mu.Lock()
	f.nextClick++
	msgID := fmt.Sprintf("click-%d", f.nextClick)
	f.mu.Unlock()
	f.inbound <- channels.InboundEvent{
		Kind:           channels.EventButton,
		PlatformUserID: platformUserID,
		ChatRef:        chatRef,
		ChatKind:       channels.ChatDM,
		MessageID:      msgID,
		ButtonPayload:  b.Payload,
	}
}

// --- Failure injection (tests in other packages use these; Messaging epic task 3) ------------

// FailSends configures the next N Send/Edit calls to fail with the given errors, in order. A nil
// entry means that call succeeds.
func (f *FakeConnector) FailSends(errs ...error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendErrs = append(f.sendErrs, errs...)
}

// FailAllSends makes every future Send fail with err until FailAllSends(nil) clears it.
func (f *FakeConnector) FailAllSends(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendErrAll = err
}

// SendAttempts returns the time of every Send attempt, in order — a retry test measures the gap
// between attempts to assert the platform's Retry-After was honoured.
func (f *FakeConnector) SendAttempts() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.sendTimes...)
}
