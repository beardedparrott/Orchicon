// notifier.go — the notifier core (plan §3.4/§5): a second subscriber on orchicon.events.>,
// independent of the webhook dispatcher. Handle does the per-event pipeline (decode → enrich →
// classify → prefs → authorize → hold/send); FlushDue is the periodic sweep that releases held
// rows as digests or individual alerts. The claim on messaging_alert_events happens BEFORE the
// send, so a crash between claim and send loses at most one alert rather than double-sending,
// and a NATS redelivery is always a no-op.
package notifier

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/eventbus"
	"github.com/beardedparrott/orchicon/internal/messaging"
)

// Options carries everything New needs. Zero durations fall back to the defaults.
type Options struct {
	Sub            eventbus.Subscriber // nil ⇒ Run warns and returns (webhooks disabled)
	Store          Store
	Sender         Sender
	Enricher       Enricher
	Authz          Authorizer
	Signer         *messaging.ButtonSigner
	Actions        ActionDeps
	ConsoleBaseURL string
	// Now overrides the clock (tests pin a fake). Default time.Now.
	Now func() time.Time
	// FlushInterval is the FlushDue ticker cadence (default 15s).
	FlushInterval time.Duration
	// BurstWindow is the burst counting window (default 2m); BurstMax the collapse threshold
	// (default 5: more than BurstMax alerts in the window ⇒ one digest).
	BurstWindow time.Duration
	BurstMax    int
	// IdeaCoalesce is how long idea-spawn events wait before their coalesced message (default 60s).
	IdeaCoalesce time.Duration
	Log          *slog.Logger
}

// Notifier is the alert pipeline. One instance per process.
type Notifier struct {
	opts        Options
	log         *slog.Logger
	mu          sync.Mutex
	tenantsSeen map[string]struct{}
}

// New builds the notifier with defaults filled in.
func New(o Options) *Notifier {
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.FlushInterval <= 0 {
		o.FlushInterval = 15 * time.Second
	}
	if o.BurstWindow <= 0 {
		o.BurstWindow = 2 * time.Minute
	}
	if o.BurstMax <= 0 {
		o.BurstMax = 5
	}
	if o.IdeaCoalesce <= 0 {
		o.IdeaCoalesce = 60 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Notifier{opts: o, log: o.Log, tenantsSeen: map[string]struct{}{}}
}

var _ Sender = (*messaging.Bridge)(nil)
var _ messaging.AlertActionHandler = (*Notifier)(nil)

// Run subscribes and blocks until ctx is done. A nil subscriber is the "webhooks disabled" case:
// Warn and return nil (the same shape as the webhook dispatcher's Run).
func (n *Notifier) Run(ctx context.Context) error {
	if n.opts.Sub == nil {
		n.log.Warn("messaging notifier: NATS subscriber unavailable (alerts disabled)")
		return nil
	}
	ch, err := n.opts.Sub.Subscribe(ctx, "orchicon.events.>", 0)
	if err != nil {
		return fmt.Errorf("notifier: subscribe: %w", err)
	}
	ticker := time.NewTicker(n.opts.FlushInterval)
	defer ticker.Stop()
	n.log.Info("messaging notifier started")
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-ch:
			if !ok {
				return nil
			}
			n.Handle(ctx, msg)
		case <-ticker.C:
			if err := n.FlushDue(context.WithoutCancel(ctx)); err != nil {
				n.log.Warn("messaging notifier: flush failed", "error", err)
			}
		}
	}
}

// Handle runs the per-event pipeline. It never returns an error to the caller: every failure is a
// log line — a dropped alert is recoverable, a crashed subscriber is not.
func (n *Notifier) Handle(ctx context.Context, msg eventbus.EventMsg) {
	// 1. Cheap reject BEFORE any DB: unknown type, malformed payload, no tenant.
	ev, ok := decode(msg)
	if !ok || ev.TenantID == "" {
		return
	}
	if _, mapped := MappedEventTypes[ev.Type]; !mapped {
		return
	}
	n.noteTenant(ev.TenantID)

	// 2. Enrich + classify. Fail closed on an unresolvable project (decision 6).
	if n.opts.Enricher != nil {
		if err := n.opts.Enricher.Enrich(ctx, &ev); err != nil {
			n.log.Warn("messaging notifier: enrich failed", "event", ev.ID, "error", err)
			return
		}
	}
	class, ok := classify(ev)
	if !ok || ev.ProjectID == "" {
		return
	}

	// 3. Fan out over the tenant's active links.
	links, err := n.opts.Store.ActiveLinks(ctx, ev.TenantID)
	if err != nil {
		n.log.Warn("messaging notifier: active links failed", "tenant", ev.TenantID, "error", err)
		return
	}
	for _, link := range links {
		n.deliver(ctx, link, ev, class)
	}
}

// deliver applies one link's prefs, quiet hours and burst rules to one event.
func (n *Notifier) deliver(ctx context.Context, link db.MessagingLinkRow, ev Event, class Class) {
	// 4. Prefs + authorization.
	prefs := ParsePrefs(link.AlertPrefs)
	if !prefs.Wants(class, ev.ProjectID) {
		return
	}
	if n.opts.Authz != nil && !n.opts.Authz.CanRead(ctx, ev.TenantID, link.OrchiconUserID, ev.ProjectID, class) {
		return
	}

	// 5. Render the alert once; it persists into the row so a flush renders it identically.
	alert := buildAlert(ev, class, n.opts.ConsoleBaseURL)
	now := n.opts.Now()

	// 6. Hold decision: quiet hours beat bursts beat immediate; ideas coalesce on their own clock.
	row := db.MessagingAlertEventRow{
		TenantID: ev.TenantID, LinkID: link.ID, EventID: ev.ID, Class: string(class),
		ProjectID: ev.ProjectID, Alert: mustMarshal(alert), CreatedAt: now,
	}
	qh := QuietHours{Start: link.QuietHoursStart, End: link.QuietHoursEnd, TZ: link.QuietHoursTZ}
	if inside, end, ok := qh.Window(now); ok && inside {
		row.State, row.HoldReason = "held", "quiet"
		row.FlushAt = &end
	} else if class == ClassAutomation && ev.Type == "work_item.created" {
		flush := now.Add(n.opts.IdeaCoalesce)
		row.State, row.HoldReason = "held", "ideas"
		row.FlushAt = &flush
	} else {
		window, werr := n.opts.Store.Window(ctx, ev.TenantID, link.ID, now.Add(-n.opts.BurstWindow))
		if werr != nil {
			n.log.Warn("messaging notifier: burst window failed", "link", link.ID, "error", werr)
			return
		}
		if len(window) == 0 {
			row.State = "sent"
		} else {
			flush := window[0].CreatedAt.Add(n.opts.BurstWindow)
			row.State, row.HoldReason = "held", "burst"
			row.FlushAt = &flush
		}
	}

	// 7. Claim BEFORE the send (redelivery ⇒ nothing; crash ⇒ at most one lost alert).
	inserted, err := n.opts.Store.Claim(ctx, row)
	if err != nil {
		n.log.Warn("messaging notifier: claim failed", "link", link.ID, "event", ev.ID, "error", err)
		return
	}
	if !inserted {
		return // redelivery: never double-send
	}

	// 8. Immediate sends. Held rows leave through FlushDue.
	if row.State == "sent" {
		canRetry := n.canRetry(ctx, link, alert)
		buttons := buttonsFor(alert, link, canRetry, n.opts.Signer)
		if _, err := n.opts.Sender.EnqueueAlert(ctx, link, "alert:"+ev.ID, renderAlert(alert), buttons); err != nil {
			n.log.Warn("messaging notifier: enqueue failed", "link", link.ID, "event", ev.ID, "error", err)
		}
	}
}

// FlushDue releases every held row whose flush_at has passed: quiet rows become ONE digest,
// idea rows ONE coalesced message per project, burst rows a digest when the window total exceeds
// BurstMax (else each row goes out as its normal alert with buttons).
func (n *Notifier) FlushDue(ctx context.Context) error {
	tenants, err := n.opts.Store.Tenants(ctx)
	if err != nil {
		return err
	}
	now := n.opts.Now()
	for _, tenantID := range tenants {
		rows, err := n.opts.Store.Due(ctx, tenantID, now)
		if err != nil {
			n.log.Warn("messaging notifier: due listing failed", "tenant", tenantID, "error", err)
			continue
		}
		n.flushRows(ctx, tenantID, rows, now)
	}
	return nil
}

func (n *Notifier) flushRows(ctx context.Context, tenantID string, rows []db.MessagingAlertEventRow, now time.Time) {
	if len(rows) == 0 {
		return
	}
	// Group by link, preserving created_at order within each reason.
	byLink := map[string][]db.MessagingAlertEventRow{}
	var linkOrder []string
	for _, r := range rows {
		if _, seen := byLink[r.LinkID]; !seen {
			linkOrder = append(linkOrder, r.LinkID)
		}
		byLink[r.LinkID] = append(byLink[r.LinkID], r)
	}
	for _, linkID := range linkOrder {
		link, err := n.opts.Store.GetLink(ctx, tenantID, linkID)
		if err != nil || link.RevokedAt != nil {
			// Revoked or gone: drop the holds rather than leak them into a future window.
			var ids []string
			for _, r := range byLink[linkID] {
				ids = append(ids, r.EventID)
			}
			_ = n.opts.Store.MarkFlushed(ctx, tenantID, linkID, ids)
			continue
		}
		n.flushLink(ctx, link, byLink[linkID], now)
	}
}

func (n *Notifier) flushLink(ctx context.Context, link db.MessagingLinkRow, rows []db.MessagingAlertEventRow, now time.Time) {
	groups := map[string][]db.MessagingAlertEventRow{}
	var order []string
	for _, r := range rows {
		if _, seen := groups[r.HoldReason]; !seen {
			order = append(order, r.HoldReason)
		}
		groups[r.HoldReason] = append(groups[r.HoldReason], r)
	}
	for _, reason := range order {
		group := groups[reason]
		flushAt := now
		if group[0].FlushAt != nil {
			flushAt = *group[0].FlushAt
		}
		switch reason {
		case "quiet":
			// ONE digest, always — even for a single held row. Approvals ride first with ❗.
			alerts := alertsOf(group)
			source := "alert-digest:quiet:" + strconv.FormatInt(flushAt.Unix(), 10)
			n.enqueue(ctx, link, source, renderDigest("While you were away:", alerts), nil)
		case "ideas":
			// ONE coalesced message per project.
			byProject := map[string][]db.MessagingAlertEventRow{}
			var projOrder []string
			for _, r := range group {
				if _, seen := byProject[r.ProjectID]; !seen {
					projOrder = append(projOrder, r.ProjectID)
				}
				byProject[r.ProjectID] = append(byProject[r.ProjectID], r)
			}
			for _, pid := range projOrder {
				prows := byProject[pid]
				var ideas []IdeaRef
				projectName := ""
				for _, r := range prows {
					a := unmarshalAlert(r.Alert)
					if a.Title != "" {
						ideas = append(ideas, IdeaRef{ID: a.WorkItemID, Title: a.Title})
					}
					if projectName == "" {
						projectName = a.ProjectName
					}
				}
				msg := Alert{ProjectID: pid, ProjectName: projectName, Ideas: ideas,
					Link: consoleLink(n.opts.ConsoleBaseURL, "/idea-cloud")}
				buttons := buttonsFor(msg, link, false, n.opts.Signer)
				n.enqueue(ctx, link, "alert-ideas:"+prows[0].EventID, renderIdeas(projectName, ideas, msg.Link), buttons)
			}
		case "burst":
			// More than BurstMax alerts in the window ⇒ ONE digest; else each row individually.
			total := len(group)
			if window, werr := n.opts.Store.Window(ctx, link.TenantID, link.ID, flushAt.Add(-n.opts.BurstWindow)); werr == nil {
				total = len(window)
			}
			if total > n.opts.BurstMax {
				source := "alert-digest:burst:" + strconv.FormatInt(flushAt.Unix(), 10)
				n.enqueue(ctx, link, source, renderDigest(fmt.Sprintf("Burst: %d alerts", total), alertsOf(group)), nil)
			} else {
				for _, r := range group {
					a := unmarshalAlert(r.Alert)
					canRetry := n.canRetry(ctx, link, a)
					n.enqueue(ctx, link, "alert:"+r.EventID, renderAlert(a), buttonsFor(a, link, canRetry, n.opts.Signer))
				}
			}
		default:
			// A held row with no recognisable reason can never flush: mark it out of the way.
			var ids []string
			for _, r := range group {
				ids = append(ids, r.EventID)
			}
			_ = n.opts.Store.MarkFlushed(ctx, link.TenantID, link.ID, ids)
			continue
		}
		var ids []string
		for _, r := range group {
			ids = append(ids, r.EventID)
		}
		if err := n.opts.Store.MarkFlushed(ctx, link.TenantID, link.ID, ids); err != nil {
			n.log.Warn("messaging notifier: mark flushed failed", "link", link.ID, "error", err)
		}
	}
}

// enqueue sends one message and logs a failure. MarkFlushed runs after this returns, so a failed
// enqueue retries on the next sweep (the delivery table's unique index keeps it single).
func (n *Notifier) enqueue(ctx context.Context, link db.MessagingLinkRow, sourceID, text string, buttons []channels.Button) {
	inserted, err := n.opts.Sender.EnqueueAlert(ctx, link, sourceID, text, buttons)
	if err != nil {
		n.log.Warn("messaging notifier: flush enqueue failed", "link", link.ID, "source", sourceID, "error", err)
		return
	}
	if !inserted {
		n.log.Debug("messaging notifier: flush enqueue deduped", "link", link.ID, "source", sourceID)
	}
}

func alertsOf(rows []db.MessagingAlertEventRow) []Alert {
	out := make([]Alert, 0, len(rows))
	for _, r := range rows {
		out = append(out, unmarshalAlert(r.Alert))
	}
	return out
}

func mustMarshal(a Alert) []byte {
	raw, err := json.Marshal(a)
	if err != nil {
		return []byte("{}")
	}
	return raw
}

func (n *Notifier) noteTenant(tenantID string) {
	n.mu.Lock()
	n.tenantsSeen[tenantID] = struct{}{}
	n.mu.Unlock()
}
