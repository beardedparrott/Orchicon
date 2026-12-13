package channels

import (
	"context"
	"log/slog"
	"math/rand"
	"sync"
	"time"
)

// State is a connector's lifecycle state.
type State string

const (
	StateStopped      State = "stopped"
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
	StateError        State = "error"
)

// Status is the per-connector runtime status the Manager exposes (and persists).
type Status struct {
	ConnectionID string
	TenantID     string
	State        State
	LastError    string
	LastEventAt  time.Time
	// Since is when the current state was entered.
	Since    time.Time
	Restarts int
}

// Backoff configures the reconnect delay: Initial doubling up to Max, with ±20% jitter.
type Backoff struct {
	Initial time.Duration
	Max     time.Duration
}

func (b Backoff) withDefaults() Backoff {
	if b.Initial <= 0 {
		b.Initial = time.Second
	}
	if b.Max <= 0 {
		b.Max = 5 * time.Minute
	}
	if b.Max < b.Initial {
		b.Max = b.Initial
	}
	return b
}

// delay returns the (jittered) delay for attempt n (0-based). A run that lasted longer than Max
// resets the sequence — the caller passes the reset attempt count.
func (b Backoff) delay(attempt int) time.Duration {
	d := b.Initial
	for i := 0; i < attempt; i++ {
		d *= 2
		if d >= b.Max {
			d = b.Max
			break
		}
	}
	if d > b.Max {
		d = b.Max
	}
	// ±20% jitter.
	jitter := float64(d) * 0.2 * (2*rand.Float64() - 1)
	out := time.Duration(float64(d) + jitter)
	if out < time.Millisecond {
		out = time.Millisecond
	}
	return out
}

// ManagerOptions configures a Manager.
type ManagerOptions struct {
	Backoff Backoff
	// SinkFor returns the sink a connector's inbound events are delivered to. The Manager wraps
	// it in DMOnly and stamps ConnectionID before the connector ever sees it.
	SinkFor func(cfg ConnectionConfig) Sink
	// OnStatus is called (outside the lock) after every status transition. The persistence hook
	// (messaging.PersistStatus) writes the connection row here.
	OnStatus func(Status)
	// Commands is the slash-command set registered with each connector once it is live. Nil means
	// BaseCommands() (currently just /link — Messaging epic 2/11; task 6 appends /help).
	Commands []CommandSpec
	Log      *slog.Logger
}

// Manager starts and stops connectors for each enabled config row, reconnects with backoff, and
// exposes per-connector status.
type Manager struct {
	reg    *Registry
	opts   ManagerOptions
	log    *slog.Logger
	mu     sync.Mutex
	conns  map[string]*managedConn
	status map[string]Status
}

// managedConn is one running (or stopped) connection.
type managedConn struct {
	cfg    ConnectionConfig
	cancel context.CancelFunc
	done   chan struct{}
	conn   Connector
}

// NewManager returns a Manager. The registry may be empty (kinds get registered by later epic
// tasks); an enabled connection of an unregistered kind reports StateError with
// "no connector registered for kind …", which is the honest status.
func NewManager(reg *Registry, opts ManagerOptions) *Manager {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	return &Manager{
		reg:    reg,
		opts:   opts,
		log:    opts.Log,
		conns:  map[string]*managedConn{},
		status: map[string]Status{},
	}
}

// Sync (re)starts one connection when enabled, or stops it. Idempotent: calling it again with the
// same config does not spawn a second goroutine.
func (m *Manager) Sync(ctx context.Context, cfg ConnectionConfig, enabled bool) {
	if !enabled {
		m.Stop(cfg.ID)
		return
	}
	m.mu.Lock()
	if existing, ok := m.conns[cfg.ID]; ok {
		m.mu.Unlock()
		existing.cancel() // restart with the new config (idempotent per id)
		<-existing.done
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	mc := &managedConn{cfg: cfg, cancel: cancel, done: make(chan struct{})}
	m.conns[cfg.ID] = mc
	m.mu.Unlock()

	go m.run(runCtx, mc)
}

// Stop stops one connection (no-op when it is not running).
func (m *Manager) Stop(id string) {
	m.mu.Lock()
	mc, ok := m.conns[id]
	delete(m.conns, id)
	m.mu.Unlock()
	if !ok {
		return
	}
	mc.cancel()
	<-mc.done
	m.setStatus(id, mc.cfg.TenantID, StateStopped, "", nil)
}

// StopAll stops every running connection.
func (m *Manager) StopAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.conns))
	for id := range m.conns {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Stop(id)
	}
}

// Status returns the current status of one connection.
func (m *Manager) Status(id string) (Status, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.status[id]
	return s, ok
}

// Connector returns the live connector for outbound calls (the bridge, epic task 3).
func (m *Manager) Connector(id string) (Connector, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mc, ok := m.conns[id]
	if !ok || mc.conn == nil {
		return nil, false
	}
	return mc.conn, true
}

// run is the per-connection supervisor loop.
func (m *Manager) run(ctx context.Context, mc *managedConn) {
	defer close(mc.done)
	backoff := m.opts.Backoff.withDefaults()
	attempt := 0
	// lastRunStart tracks how long the previous run lasted, to reset the backoff after a healthy
	// stretch.
	lastRunStart := time.Time{}

	for {
		conn, err := m.reg.New(mc.cfg, m.log)
		if err != nil {
			m.setStatus(mc.cfg.ID, mc.cfg.TenantID, StateError, err.Error(), nil)
			if ctx.Err() != nil {
				return
			}
			// Retry with backoff: a later release can register the kind.
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff.delay(attempt)):
				attempt++
				continue
			}
		}

		mc.setConn(conn)
		// Register the command set once the connector is live (Messaging epic 2/11). A failure is
		// logged, not fatal: the commands are a convenience, the gatekeeper still guards everything.
		if err := conn.RegisterCommands(ctx, m.commandSet()); err != nil {
			m.log.Warn("channels: register commands failed",
				"connection", mc.cfg.ID, "kind", mc.cfg.Kind, "error", err)
		}
		m.setStatus(mc.cfg.ID, mc.cfg.TenantID, StateConnecting, "", nil)
		sink := m.guardedSink(mc.cfg)
		lastRunStart = time.Now()
		// DECISION: the status becomes connected when Start is ENTERED — Start is a blocking run
		// loop, and waiting for a first event would leave an idle bot "connecting" forever. A
		// connector that fails its handshake returns from Start quickly with an error, which flips
		// it to reconnecting.
		m.setStatus(mc.cfg.ID, mc.cfg.TenantID, StateConnected, "", nil)
		err = conn.Start(ctx, sink)

		mc.setConn(nil)
		if ctx.Err() != nil {
			m.setStatus(mc.cfg.ID, mc.cfg.TenantID, StateStopped, "", nil)
			return
		}
		if err == nil {
			// Clean shutdown requested through the connector itself: stop, do not reconnect.
			m.setStatus(mc.cfg.ID, mc.cfg.TenantID, StateStopped, "", nil)
			return
		}
		m.setStatus(mc.cfg.ID, mc.cfg.TenantID, StateReconnecting, err.Error(), nil)
		m.log.Warn("channels: connector dropped, reconnecting",
			"connection", mc.cfg.ID, "kind", mc.cfg.Kind, "error", err)
		// A run that lasted longer than Max resets the backoff (healthy connection that dropped).
		if !lastRunStart.IsZero() && time.Since(lastRunStart) >= backoff.Max {
			attempt = 0
		}
		select {
		case <-ctx.Done():
			m.setStatus(mc.cfg.ID, mc.cfg.TenantID, StateStopped, "", nil)
			return
		case <-time.After(backoff.delay(attempt)):
		}
		attempt++
	}
}

// commandSet returns the configured command set, defaulting to BaseCommands().
func (m *Manager) commandSet() []CommandSpec {
	if len(m.opts.Commands) > 0 {
		return m.opts.Commands
	}
	return BaseCommands()
}

// guardedSink wraps the caller's sink so the DM-only rule holds and ConnectionID is stamped.
func (m *Manager) guardedSink(cfg ConnectionConfig) Sink {
	var base Sink
	if m.opts.SinkFor != nil {
		base = m.opts.SinkFor(cfg)
	}
	if base == nil {
		base = LogSink(m.log)
	}
	stamped := SinkFunc(func(ctx context.Context, ev InboundEvent) error {
		ev.ConnectionID = cfg.ID
		m.mu.Lock()
		st := m.status[cfg.ID]
		st.LastEventAt = time.Now()
		m.status[cfg.ID] = st
		m.mu.Unlock()
		return base.Deliver(ctx, ev)
	})
	return DMOnly(stamped, m.log)
}

// setStatus records a status transition and fires OnStatus outside the lock.
func (m *Manager) setStatus(id, tenantID string, state State, lastErr string, lastEventAt *time.Time) {
	m.mu.Lock()
	st := m.status[id]
	st.ConnectionID = id
	st.TenantID = tenantID
	prev := st.State
	st.State = state
	st.LastError = lastErr
	if state == StateConnected && lastEventAt != nil {
		st.LastEventAt = *lastEventAt
	}
	if state != prev {
		st.Since = time.Now()
		if state == StateReconnecting {
			st.Restarts++
		}
	}
	m.status[id] = st
	onStatus := m.opts.OnStatus
	m.mu.Unlock()
	if onStatus != nil {
		onStatus(st)
	}
}

// setConn stores/replaces the live connector for outbound calls.
func (mc *managedConn) setConn(c Connector) {
	// managedConn instances are only touched by the manager goroutine and Stop/Connector, which
	// read after Sync's memory barrier; the write here is to a fresh struct, so no lock is needed.
	mc.conn = c
}
