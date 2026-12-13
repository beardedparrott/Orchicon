package channels

import (
	"context"
	"log/slog"
	"sort"
	"sync"
)

// ConnectionConfig is everything a connector needs to start: the persisted row's identity plus
// its credentials. Credentials are KEY -> PLAINTEXT, in memory only, resolved from the tenant
// secrets store at start time — they are never logged or persisted by this package.
type ConnectionConfig struct {
	ID          string
	TenantID    string
	Kind        string
	DisplayName string
	Credentials map[string]string
}

// Factory builds one connector from a config.
type Factory func(cfg ConnectionConfig, log *slog.Logger) (Connector, error)

// Registry maps a connection kind to its connector factory.
type Registry struct {
	mu sync.RWMutex
	m  map[string]Factory
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{m: map[string]Factory{}}
}

// Register adds a factory for a kind. It panics on a duplicate kind — that is a programming
// error, not a runtime condition.
func (r *Registry) Register(kind string, f Factory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.m[kind]; dup {
		panic("channels: duplicate connector factory for kind " + kind)
	}
	r.m[kind] = f
}

// ErrUnknownKind is wrapped by New when no factory is registered for the requested kind.
type ErrUnknownKind struct{ Kind string }

func (e *ErrUnknownKind) Error() string {
	return "channels: no connector registered for kind " + e.Kind
}

// IsUnknownKind reports whether err wraps an ErrUnknownKind.
func IsUnknownKind(err error) bool {
	_, ok := err.(*ErrUnknownKind)
	return ok
}

// New builds a connector for the config's kind.
func (r *Registry) New(cfg ConnectionConfig, log *slog.Logger) (Connector, error) {
	r.mu.RLock()
	f, ok := r.m[cfg.Kind]
	r.mu.RUnlock()
	if !ok {
		return nil, &ErrUnknownKind{Kind: cfg.Kind}
	}
	if log == nil {
		log = slog.Default()
	}
	return f(cfg, log)
}

// Kinds lists the registered kinds, sorted.
func (r *Registry) Kinds() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.m))
	for k := range r.m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// LogSink is a Sink that debug-logs what arrived (kind, connection, message id) and never the
// text. It is the default sink until the bridge (epic task 3) replaces it.
func LogSink(log *slog.Logger) Sink {
	if log == nil {
		log = slog.Default()
	}
	return SinkFunc(func(_ context.Context, ev InboundEvent) error {
		log.Debug("channels: inbound event",
			"connection", ev.ConnectionID,
			"kind", string(ev.Kind),
			"chat_ref", ev.ChatRef,
			"message_id", ev.MessageID)
		return nil
	})
}
