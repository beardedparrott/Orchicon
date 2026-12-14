package modelcatalog

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

type fakeGW struct {
	kindsCalls, provCalls, modelsCalls int
	err                                 error
}

func (f *fakeGW) ListAdapterKinds(context.Context, *connect.Request[apiv1.ListAdapterKindsRequest]) (*connect.Response[apiv1.ListAdapterKindsResponse], error) {
	f.kindsCalls++
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&apiv1.ListAdapterKindsResponse{
		AdapterKinds:    []string{"opencode", "claude", "codex"},
		AskCapableKinds: []string{"opencode", "claude"},
	}), nil
}

func (f *fakeGW) ListProviders(context.Context, *connect.Request[apiv1.ListProvidersRequest]) (*connect.Response[apiv1.ListProvidersResponse], error) {
	f.provCalls++
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&apiv1.ListProvidersResponse{
		Providers: []*apiv1.AIProvider{{Id: "opencode-go", Name: "OpenCode Go", Custom: true}},
	}), nil
}

func (f *fakeGW) ListOpenCodeModels(context.Context, *connect.Request[apiv1.ListOpenCodeModelsRequest]) (*connect.Response[apiv1.ListOpenCodeModelsResponse], error) {
	f.modelsCalls++
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&apiv1.ListOpenCodeModelsResponse{
		Models: []*apiv1.OpenCodeModel{{Id: "m1", Name: "M One"}},
	}), nil
}

type fakeProv struct {
	provCalls, modelsCalls int
	err                     error
	degraded                bool
}

func (f *fakeProv) ListProviders(context.Context, *connect.Request[apiv1.ProviderListRequest]) (*connect.Response[apiv1.ProviderListResponse], error) {
	f.provCalls++
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&apiv1.ProviderListResponse{
		Providers: []*apiv1.ProviderEntry{
			{Id: "anthropic", DisplayName: "Anthropic", Enabled: true},
			{Id: "disabled-one", DisplayName: "Disabled", Enabled: false},
		},
	}), nil
}

func (f *fakeProv) ListProviderModels(context.Context, *connect.Request[apiv1.ProviderModelsRequest]) (*connect.Response[apiv1.ProviderModelsResponse], error) {
	f.modelsCalls++
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&apiv1.ProviderModelsResponse{
		Models: []*apiv1.ProviderModel{
			{Id: "claude-x", Visible: true, Context: 200000},
			{Id: "hidden-model", Visible: false},
		},
		Degraded: f.degraded,
	}), nil
}

// testCatalog builds a catalog with a fake clock the test advances.
func testCatalog(t *testing.T, gw Gateway, prov Providers) (*Catalog, func(time.Duration)) {
	t.Helper()
	now := time.Unix(1700000000, 0)
	advance := func(d time.Duration) { now = now.Add(d) }
	c := New(gw, prov, Options{Now: func() time.Time { return now }})
	return c, advance
}

func TestCacheHitAndExpiry(t *testing.T) {
	gw := &fakeGW{}
	prov := &fakeProv{}
	c, advance := testCatalog(t, gw, prov)
	ctx := tenant.WithID(context.Background(), "tnt_a")

	if _, _, err := c.ListAdapters(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListProviders(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.ListModels(ctx, "claude", "anthropic"); err != nil {
		t.Fatal(err)
	}
	if gw.kindsCalls != 1 || gw.provCalls != 1 || prov.modelsCalls != 1 {
		t.Fatalf("first pass calls: kinds=%d gwProvs=%d provModels=%d", gw.kindsCalls, gw.provCalls, prov.modelsCalls)
	}

	// Second pass within TTL: no new calls.
	if _, _, err := c.ListAdapters(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListProviders(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.ListModels(ctx, "claude", "anthropic"); err != nil {
		t.Fatal(err)
	}
	if gw.kindsCalls != 1 || gw.provCalls != 1 || prov.modelsCalls != 1 {
		t.Fatalf("cached pass made calls: kinds=%d gwProvs=%d provModels=%d", gw.kindsCalls, gw.provCalls, prov.modelsCalls)
	}

	// After 5m1s: miss.
	advance(5*time.Minute + time.Second)
	if _, _, err := c.ListAdapters(ctx); err != nil {
		t.Fatal(err)
	}
	if gw.kindsCalls != 2 {
		t.Fatalf("expected refetch after TTL, kindsCalls=%d", gw.kindsCalls)
	}
}

func TestRefreshForcesRefetch(t *testing.T) {
	gw := &fakeGW{}
	c, _ := testCatalog(t, gw, &fakeProv{})
	ctx := tenant.WithID(context.Background(), "tnt_a")
	c.ListAdapters(ctx)
	c.ListAdapters(ctx)
	if gw.kindsCalls != 1 {
		t.Fatalf("want 1, got %d", gw.kindsCalls)
	}
	c.Refresh(ctx, "", "")
	c.ListAdapters(ctx)
	if gw.kindsCalls != 2 {
		t.Fatalf("refresh should force refetch, kindsCalls=%d", gw.kindsCalls)
	}
}

func TestTenantIsolation(t *testing.T) {
	gw := &fakeGW{}
	c, _ := testCatalog(t, gw, &fakeProv{})
	ctxA := tenant.WithID(context.Background(), "tnt_a")
	ctxB := tenant.WithID(context.Background(), "tnt_b")
	c.ListProviders(ctxA, "claude")
	c.ListProviders(ctxB, "claude")
	if gw.provCalls != 2 {
		t.Fatalf("cache must be keyed by tenant, got %d calls", gw.provCalls)
	}
	c.ListProviders(ctxA, "claude")
	if gw.provCalls != 2 {
		t.Fatalf("tenant A entry should be a hit, got %d calls", gw.provCalls)
	}
}

func TestErrorsNotCached(t *testing.T) {
	prov := &fakeProv{}
	c, _ := testCatalog(t, &fakeGW{}, prov)
	ctx := tenant.WithID(context.Background(), "tnt_a")
	prov.err = errors.New("boom")
	if _, _, err := c.ListModels(ctx, "claude", "anthropic"); err == nil {
		t.Fatal("want error")
	}
	if prov.modelsCalls != 1 {
		t.Fatalf("want 1, got %d", prov.modelsCalls)
	}
	prov.err = nil
	if _, _, err := c.ListModels(ctx, "claude", "anthropic"); err != nil {
		t.Fatal(err)
	}
	if prov.modelsCalls != 2 {
		t.Fatalf("errors must not be cached, got %d calls", prov.modelsCalls)
	}
}

func TestDegradedAndFilters(t *testing.T) {
	prov := &fakeProv{degraded: true}
	c, _ := testCatalog(t, &fakeGW{}, prov)
	ctx := tenant.WithID(context.Background(), "tnt_a")
	models, degraded, err := c.ListModels(ctx, "claude", "anthropic")
	if err != nil {
		t.Fatal(err)
	}
	if !degraded {
		t.Fatal("degraded flag must propagate")
	}
	ids := ModelIDs(models)
	if len(ids) != 1 || ids[0] != "claude-x" {
		t.Fatalf("invisible models must be dropped, got %v", ids)
	}
	provs, err := c.ListProviders(ctx, NativeAdapterKind)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range provs {
		if p.ID == "disabled-one" {
			t.Fatal("disabled providers must be dropped")
		}
	}
}

func TestCachedFlag(t *testing.T) {
	c, advance := testCatalog(t, &fakeGW{}, &fakeProv{})
	ctx := tenant.WithID(context.Background(), "tnt_a")
	if c.Cached(ctx, "claude", "anthropic") {
		t.Fatal("cold cache must not be Cached")
	}
	c.ListModels(ctx, "claude", "anthropic")
	if !c.Cached(ctx, "claude", "anthropic") {
		t.Fatal("warm entry must be Cached")
	}
	advance(5*time.Minute + time.Second)
	if c.Cached(ctx, "claude", "anthropic") {
		t.Fatal("expired entry must not be Cached")
	}
}

func TestNilServiceErrors(t *testing.T) {
	c := New(nil, nil, Options{})
	ctx := context.Background()
	if _, _, err := c.ListAdapters(ctx); err == nil || err.Error() != "no AI gateway" {
		t.Fatalf("want 'no AI gateway', got %v", err)
	}
	if _, err := c.ListProviders(ctx, NativeAdapterKind); err == nil || err.Error() != "no provider client" {
		t.Fatalf("want 'no provider client', got %v", err)
	}
}