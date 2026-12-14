// Package modelcatalog is the SERVER-SIDE model catalog: the same branching
// rule internal/tui/modelpick uses to list adapter kinds, providers and models,
// but callable in-process from the messaging layer. It must NOT import
// internal/tui/... (guarded by imports_test.go); internal/channels is plane-free
// so the same rule applies here.
package modelcatalog

import (
	"context"
	"errors"
	"sync"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/adapter"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// NativeAdapterKind is the adapter kind whose models resolve from the providers
// service rather than CLI discovery. Same value as modelpick.NativeAdapterKind.
const NativeAdapterKind = "orchicon"

var catalogSourcedKinds = func() map[string]bool {
	set := make(map[string]bool)
	for _, k := range adapter.CatalogSourcedAdapterKinds() {
		set[k] = true
	}
	return set
}()

// UsesCatalogSourcing reports whether an adapter kind's model tier comes from the
// providers sourcing view (vendored catalog ⊕ probe ⊕ manual) rather than
// opencode-CLI discovery. Same rule as modelpick.UsesCatalogSourcing.
func UsesCatalogSourcing(kind string) bool { return catalogSourcedKinds[kind] }

// Gateway is the AI-gateway slice the catalog needs. *aigateway.Service satisfies it.
type Gateway interface {
	ListAdapterKinds(context.Context, *connect.Request[apiv1.ListAdapterKindsRequest]) (*connect.Response[apiv1.ListAdapterKindsResponse], error)
	ListProviders(context.Context, *connect.Request[apiv1.ListProvidersRequest]) (*connect.Response[apiv1.ListProvidersResponse], error)
	ListOpenCodeModels(context.Context, *connect.Request[apiv1.ListOpenCodeModelsRequest]) (*connect.Response[apiv1.ListOpenCodeModelsResponse], error)
}

// Providers is the providers-service slice the catalog needs. *providers.Handler satisfies it.
type Providers interface {
	ListProviders(context.Context, *connect.Request[apiv1.ProviderListRequest]) (*connect.Response[apiv1.ProviderListResponse], error)
	ListProviderModels(context.Context, *connect.Request[apiv1.ProviderModelsRequest]) (*connect.Response[apiv1.ProviderModelsResponse], error)
}

// Provider is one provider row, post-filter (disabled providers never appear).
type Provider struct {
	ID     string
	Label  string
	Custom bool
}

// Model is one model row, post-filter (invisible models never appear).
type Model struct {
	ID            string
	Label         string
	ContextTokens int64
	Reasoning     bool
	WarnNoContext bool
	Source        string
}

// Options configures New. Zero values get defaults.
type Options struct {
	// TTL is the cache lifetime per (tenant, adapter, provider). Default 5 minutes.
	TTL time.Duration
	// Now overrides the clock (tests). Default time.Now.
	Now func() time.Time
	// DiscoveryTimeout bounds the opencode-CLI model lookup. Default 45s (TUI parity).
	DiscoveryTimeout time.Duration
}

// Catalog caches adapter/provider/model listings for a short while.
type Catalog struct {
	gw   Gateway
	prov Providers
	opt  Options

	mu    sync.Mutex
	cache map[cacheKey]cacheEntry
}

type cacheEntry struct {
	val      any
	degraded bool
	at       time.Time
}

type cacheKey struct {
	tenantID, adapter, provider string
}

// New builds a Catalog. gw/prov may each be nil only if the corresponding call
// path is never taken; the errors mirror modelpick's wording so FriendlyErr
// behaves the same for both.
func New(gw Gateway, prov Providers, o Options) *Catalog {
	if o.TTL <= 0 {
		o.TTL = 5 * time.Minute
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.DiscoveryTimeout <= 0 {
		o.DiscoveryTimeout = 45 * time.Second
	}
	return &Catalog{gw: gw, prov: prov, opt: o, cache: map[cacheKey]cacheEntry{}}
}

func (c *Catalog) now() time.Time { return c.opt.Now() }

// getCtx is get with the request context (tenant-scoped key).
func (c *Catalog) getCtx(ctx context.Context, adapter, provider string) (cacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[cacheKey{tenant.FromContext(ctx), adapter, provider}]
	return e, ok
}

func (c *Catalog) put(ctx context.Context, adapter, provider string, val any, degraded bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache[cacheKey{tenant.FromContext(ctx), adapter, provider}] = cacheEntry{val: val, degraded: degraded, at: c.now()}
}

// Refresh drops cache entries. provider=="" drops every entry for the adapter
// (adapter=="" drops everything).
func (c *Catalog) Refresh(ctx context.Context, adapter, provider string) {
	tid := tenant.FromContext(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.cache {
		if k.tenantID != tid {
			continue
		}
		if adapter != "" && k.adapter != adapter {
			continue
		}
		if provider != "" && k.provider != provider {
			continue
		}
		delete(c.cache, k)
	}
}

// Cached reports whether a warm, unexpired entry exists for the model list.
// It drives the "Looking up models…" placeholder for CLI-discovery adapters.
func (c *Catalog) Cached(ctx context.Context, adapter, provider string) bool {
	e, ok := c.getCtx(ctx, adapter, provider)
	return ok && c.now().Sub(e.at) < c.opt.TTL
}

// ListAdapters returns the registered adapter kinds and the Ask-capable subset.
func (c *Catalog) ListAdapters(ctx context.Context) (kinds []string, askCapable []string, err error) {
	if c.gw == nil {
		return nil, nil, errors.New("no AI gateway")
	}
	if e, ok := c.getCtx(ctx, "", ""); ok && c.now().Sub(e.at) < c.opt.TTL {
		v := e.val.(adaptersVal)
		return v.kinds, v.askCapable, nil
	}
	resp, err := c.gw.ListAdapterKinds(ctx, connect.NewRequest(&apiv1.ListAdapterKindsRequest{}))
	if err != nil {
		return nil, nil, err
	}
	kinds, askCapable = resp.Msg.GetAdapterKinds(), resp.Msg.GetAskCapableKinds()
	c.put(ctx, "", "", adaptersVal{kinds, askCapable}, false)
	return kinds, askCapable, nil
}

type adaptersVal struct {
	kinds, askCapable []string
}

// ListProviders returns one adapter's provider tier, with the same branching as
// modelpick.FetchProviders: the merged Providers view for the native adapter
// kind (disabled providers dropped), the adapter-scoped gateway set otherwise.
func (c *Catalog) ListProviders(ctx context.Context, adapter string) ([]Provider, error) {
	if e, ok := c.getCtx(ctx, adapter, ""); ok && c.now().Sub(e.at) < c.opt.TTL {
		return e.val.([]Provider), nil
	}
	var out []Provider
	if adapter == NativeAdapterKind {
		if c.prov == nil {
			return nil, errors.New("no provider client")
		}
		resp, err := c.prov.ListProviders(ctx, connect.NewRequest(&apiv1.ProviderListRequest{}))
		if err != nil {
			return nil, err
		}
		for _, p := range resp.Msg.GetProviders() {
			if !p.GetEnabled() {
				continue
			}
			label := p.GetDisplayName()
			if label == "" {
				label = p.GetId()
			}
			out = append(out, Provider{ID: p.GetId(), Label: label, Custom: p.GetIsCustom()})
		}
	} else {
		if c.gw == nil {
			return nil, errors.New("no AI gateway")
		}
		kind := adapter
		resp, err := c.gw.ListProviders(ctx, connect.NewRequest(&apiv1.ListProvidersRequest{Adapter: &kind}))
		if err != nil {
			return nil, err
		}
		for _, p := range resp.Msg.GetProviders() {
			label := p.GetName()
			if label == "" {
				label = p.GetId()
			}
			out = append(out, Provider{ID: p.GetId(), Label: label, Custom: p.GetCustom()})
		}
	}
	c.put(ctx, adapter, "", out, false)
	return out, nil
}

// ListModels returns one provider's model list for the chosen adapter, with the
// same branching as modelpick.FetchModels: the providers SOURCING view
// (invisible models dropped, degraded flag surfaced) for catalog-sourced kinds,
// opencode-CLI discovery otherwise.
func (c *Catalog) ListModels(ctx context.Context, adapter, provider string) (models []Model, degraded bool, err error) {
	if e, ok := c.getCtx(ctx, adapter, provider); ok && c.now().Sub(e.at) < c.opt.TTL {
		v := e.val.(modelsVal)
		return v.models, v.degraded, nil
	}
	if UsesCatalogSourcing(adapter) {
		if c.prov == nil {
			return nil, false, errors.New("no provider client")
		}
		resp, err := c.prov.ListProviderModels(ctx, connect.NewRequest(&apiv1.ProviderModelsRequest{ProviderId: provider}))
		if err != nil {
			return nil, false, err
		}
		out := make([]Model, 0, len(resp.Msg.GetModels()))
		for _, m := range resp.Msg.GetModels() {
			if !m.GetVisible() {
				continue
			}
			out = append(out, Model{
				ID:            m.GetId(),
				Label:         m.GetId(),
				ContextTokens: m.GetContext(),
				Reasoning:     m.GetReasoning(),
				WarnNoContext: m.GetWarnNoContext(),
				Source:        m.GetSource(),
			})
		}
		degraded = resp.Msg.GetDegraded()
		c.put(ctx, adapter, provider, modelsVal{out, degraded}, degraded)
		return out, degraded, nil
	}
	if c.gw == nil {
		return nil, false, errors.New("no AI gateway")
	}
	lctx := ctx
	if c.opt.DiscoveryTimeout > 0 {
		var cancel context.CancelFunc
		lctx, cancel = context.WithTimeout(ctx, c.opt.DiscoveryTimeout)
		defer cancel()
	}
	providerFilter, kind := provider, adapter
	resp, err := c.gw.ListOpenCodeModels(lctx, connect.NewRequest(&apiv1.ListOpenCodeModelsRequest{
		Provider: &providerFilter,
		Adapter:  &kind,
	}))
	if err != nil {
		return nil, false, err
	}
	out := make([]Model, 0, len(resp.Msg.GetModels()))
	for _, m := range resp.Msg.GetModels() {
		label := m.GetName()
		if label == "" {
			label = m.GetId()
		}
		ctxTokens := m.GetLimits().GetContext()
		out = append(out, Model{
			ID:            m.GetId(),
			Label:         label,
			ContextTokens: ctxTokens,
			Reasoning:     m.GetCapabilities().GetReasoning(),
			WarnNoContext: ctxTokens <= 0,
		})
	}
	c.put(ctx, adapter, provider, modelsVal{out, false}, false)
	return out, false, nil
}

type modelsVal struct {
	models   []Model
	degraded bool
}

// FindModel returns the model with the given id, if present.
func (c *Catalog) FindModel(ctx context.Context, adapter, provider, model string) (Model, bool, error) {
	models, _, err := c.ListModels(ctx, adapter, provider)
	if err != nil {
		return Model{}, false, err
	}
	for _, m := range models {
		if m.ID == model {
			return m, true, nil
		}
	}
	return Model{}, false, nil
}

// ModelIDs is a convenience for tests and callers that only need ids.
func ModelIDs(models []Model) []string {
	out := make([]string, len(models))
	for i, m := range models {
		out[i] = m.ID
	}
	return out
}