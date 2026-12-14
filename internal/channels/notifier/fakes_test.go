// fakes_test.go — the shared in-memory fakes for the notifier's unit tests (plan §6). No DB, no
// NATS, no clock: every AC test drives the real pipeline through these.
package notifier

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/eventbus"
	"github.com/beardedparrott/orchicon/internal/messaging"
)

// memSub is an in-memory eventbus.Subscriber: tests publish, Run consumes.
type memSub struct {
	ch chan eventbus.EventMsg
}

func newMemSub() *memSub { return &memSub{ch: make(chan eventbus.EventMsg, 64)} }

func (m *memSub) Subscribe(_ context.Context, _ string, _ uint64) (<-chan eventbus.EventMsg, error) {
	return m.ch, nil
}

func (m *memSub) publish(t *testing.T, aggregate, eventType, msgID string, payload map[string]any) {
	t.Helper()
	m.ch <- m.build(t, eventType, msgID, payload)
}

// build constructs the EventMsg publish would send, without sending it (direct Handle tests).
func (m *memSub) build(t *testing.T, eventType, msgID string, payload map[string]any) eventbus.EventMsg {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return eventbus.EventMsg{
		Subject: eventbus.SubjectFor("workflow", eventType),
		Seq:     1,
		Data:    raw,
		MsgID:   msgID,
	}
}

// sentMsg is one message the fake sender received.
type sentMsg struct {
	LinkID   string
	SourceID string
	Text     string
	Buttons  []channels.Button
}

// fakeSender records EnqueueAlert calls and dedupes on (link, sourceID) exactly like the real
// delivery table's unique index does.
type fakeSender struct {
	mu   sync.Mutex
	msgs []sentMsg
	seen map[string]struct{}
}

func newFakeSender() *fakeSender { return &fakeSender{seen: map[string]struct{}{}} }

func (f *fakeSender) EnqueueAlert(_ context.Context, link db.MessagingLinkRow, sourceID, text string, buttons []channels.Button) (bool, error) {
	key := link.ID + "|" + sourceID
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, dup := f.seen[key]; dup {
		return false, nil
	}
	f.seen[key] = struct{}{}
	f.msgs = append(f.msgs, sentMsg{LinkID: link.ID, SourceID: sourceID, Text: text, Buttons: buttons})
	return true, nil
}

func (f *fakeSender) sent() []sentMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMsg(nil), f.msgs...)
}

// sentLocked is sent() for callers that already hold f.mu (calling sent() while holding the mutex
// deadlocks — the one bug this fake has caused).
func (f *fakeSender) sentLocked() int { return len(f.msgs) }

// fakeEnricher applies one mutation to every event (tests fill project/work-item fields).
type fakeEnricher struct{ fn func(ev *Event) }

func (f fakeEnricher) Enrich(_ context.Context, ev *Event) error {
	if f.fn != nil {
		f.fn(ev)
	}
	return nil
}

// fakeAuthz allows user|project pairs; the default is allow unless deny lists it.
type fakeAuthz struct {
	mu    sync.Mutex
	deny  map[string]bool
	seenD int
}

func newFakeAuthz() *fakeAuthz { return &fakeAuthz{deny: map[string]bool{}} }

func (f *fakeAuthz) CanRead(_ context.Context, _, userID, projectID string, _ Class) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seenD++
	return !f.deny[userID+"|"+projectID]
}

// fakeTurns records the conversation surface's calls.
type fakeTurns struct {
	mu      sync.Mutex
	seeds   []string
	replies []string
}

func (f *fakeTurns) StartSeededConversation(_ context.Context, _ messaging.LinkInfo, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seeds = append(f.seeds, text)
	return "conv_1", nil
}

func (f *fakeTurns) ReplyText(_ context.Context, _ messaging.LinkInfo, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies = append(f.replies, text)
	return nil
}

func (f *fakeTurns) seedTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seeds...)
}

// fakeClock is the notifier's test clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// memStore is the in-memory Store: PK (link, event) honoured, window/due semantics matching the
// SQL.
type memStore struct {
	mu      sync.Mutex
	links   map[string][]db.MessagingLinkRow // tenant → links
	rows    map[string]db.MessagingAlertEventRow
	linkGet map[string]db.MessagingLinkRow
}

func newMemStore() *memStore {
	return &memStore{links: map[string][]db.MessagingLinkRow{}, rows: map[string]db.MessagingAlertEventRow{}, linkGet: map[string]db.MessagingLinkRow{}}
}

func (s *memStore) addLink(link db.MessagingLinkRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.links[link.TenantID] = append(s.links[link.TenantID], link)
	s.linkGet[link.TenantID+"|"+link.ID] = link
}

func (s *memStore) ActiveLinks(_ context.Context, tenantID string) ([]db.MessagingLinkRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]db.MessagingLinkRow(nil), s.links[tenantID]...), nil
}

func (s *memStore) Claim(_ context.Context, row db.MessagingAlertEventRow) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := row.LinkID + "|" + row.EventID
	if _, exists := s.rows[key]; exists {
		return false, nil // PK conflict = redelivery
	}
	s.rows[key] = row
	return true, nil
}

func (s *memStore) Window(_ context.Context, tenantID, linkID string, since time.Time) ([]db.MessagingAlertEventRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []db.MessagingAlertEventRow
	for _, r := range s.rows {
		if r.TenantID != tenantID || r.LinkID != linkID {
			continue
		}
		if r.HoldReason != "" && r.HoldReason != "burst" {
			continue
		}
		if !r.CreatedAt.After(since.Add(-time.Nanosecond)) {
			continue
		}
		out = append(out, r)
	}
	sortRows(out)
	return out, nil
}

func (s *memStore) Due(_ context.Context, tenantID string, now time.Time) ([]db.MessagingAlertEventRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []db.MessagingAlertEventRow
	for _, r := range s.rows {
		if r.TenantID != tenantID || r.State != "held" || r.FlushAt == nil || r.FlushAt.After(now) {
			continue
		}
		out = append(out, r)
	}
	sortRows(out)
	return out, nil
}

func (s *memStore) MarkFlushed(_ context.Context, _, linkID string, eventIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range eventIDs {
		key := linkID + "|" + id
		if r, ok := s.rows[key]; ok && r.State == "held" {
			r.State = "flushed"
			s.rows[key] = r
		}
	}
	return nil
}

func (s *memStore) GetLink(_ context.Context, tenantID, linkID string) (db.MessagingLinkRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.linkGet[tenantID+"|"+linkID]
	if !ok {
		return db.MessagingLinkRow{}, db.ErrNotFound
	}
	return r, nil
}

func (s *memStore) Tenants(_ context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for t := range s.links {
		out = append(out, t)
	}
	return out, nil
}

func sortRows(rows []db.MessagingAlertEventRow) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && (rows[j].CreatedAt.Before(rows[j-1].CreatedAt) ||
			(rows[j].CreatedAt.Equal(rows[j-1].CreatedAt) && rows[j].EventID < rows[j-1].EventID)); j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}

// testSigner signs the alert buttons the tests verify.
var testSigner = messaging.NewButtonSigner([]byte("notifier-test-key-0123456789abcdef"))

// testLink is the standard linked user of the tests.
func testLink(prefs string, qhStart, qhEnd, qhTZ string) db.MessagingLinkRow {
	return db.MessagingLinkRow{
		ID: "lnk_1", TenantID: "tnt_1", ConnectionID: "conn_1",
		PlatformUserID: "U1", PlatformDMRef: "DM1", OrchiconUserID: "usr_1",
		AlertPrefs: []byte(prefs), QuietHoursStart: qhStart, QuietHoursEnd: qhEnd, QuietHoursTZ: qhTZ,
	}
}

// waitSent polls the sender until it has at least n messages (≤ 2s), then returns them.
func waitSent(t *testing.T, s *fakeSender, n int) []sentMsg {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := s.sent(); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("sender got %d messages, want >= %d", len(s.sent()), n)
	return nil
}
