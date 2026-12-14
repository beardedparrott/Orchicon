package modelcatalog_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"

	"connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/modelcatalog"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"github.com/beardedparrott/orchicon/internal/tui/client"
	"github.com/beardedparrott/orchicon/internal/tui/modelpick"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
)

// fakeGWHandler serves fixed fixtures that include a DISABLED provider and an
// INVISIBLE model, so both projections must drop the same rows.
type fakeGWHandler struct {
	apiv1connect.UnimplementedAIGatewayServiceHandler
}

func (fakeGWHandler) ListAdapterKinds(context.Context, *connect.Request[apiv1.ListAdapterKindsRequest]) (*connect.Response[apiv1.ListAdapterKindsResponse], error) {
	return connect.NewResponse(&apiv1.ListAdapterKindsResponse{
		AdapterKinds:    []string{"claude", "opencode"},
		AskCapableKinds: []string{"claude", "opencode"},
	}), nil
}

func (fakeGWHandler) ListProviders(_ context.Context, req *connect.Request[apiv1.ListProvidersRequest]) (*connect.Response[apiv1.ListProvidersResponse], error) {
	if req.Msg.GetAdapter() != "opencode" {
		return nil, errors.New("unexpected adapter " + req.Msg.GetAdapter())
	}
	return connect.NewResponse(&apiv1.ListProvidersResponse{
		Providers: []*apiv1.AIProvider{
			{Id: "opencode-go", Name: "OpenCode Go"},
			{Id: "opencode-disabled", Name: "Disabled One", Enabled: false}, // gateway set: no enabled filter applied
		},
	}), nil
}

func (fakeGWHandler) ListOpenCodeModels(_ context.Context, req *connect.Request[apiv1.ListOpenCodeModelsRequest]) (*connect.Response[apiv1.ListOpenCodeModelsResponse], error) {
	return connect.NewResponse(&apiv1.ListOpenCodeModelsResponse{
		Models: []*apiv1.OpenCodeModel{
			{Id: "gpt-5", Name: "GPT-5", Limits: &apiv1.ModelLimits{Context: 1_000_000}, Capabilities: &apiv1.ModelCapabilities{Reasoning: true}},
			{Id: "deep-thinker", Limits: &apiv1.ModelLimits{}},
		},
	}), nil
}

type fakeProvHandler struct {
	apiv1connect.UnimplementedProviderServiceHandler
}

func (fakeProvHandler) ListProviders(context.Context, *connect.Request[apiv1.ProviderListRequest]) (*connect.Response[apiv1.ProviderListResponse], error) {
	return connect.NewResponse(&apiv1.ProviderListResponse{
		Providers: []*apiv1.ProviderEntry{
			{Id: "anthropic", DisplayName: "Anthropic", Enabled: true},
			{Id: "off", DisplayName: "Off", Enabled: false}, // disabled provider: BOTH projections drop it
		},
	}), nil
}

func (fakeProvHandler) ListProviderModels(context.Context, *connect.Request[apiv1.ProviderModelsRequest]) (*connect.Response[apiv1.ProviderModelsResponse], error) {
	return connect.NewResponse(&apiv1.ProviderModelsResponse{
		Models: []*apiv1.ProviderModel{
			{Id: "claude-sonnet-4", Context: 200_000, Reasoning: true, Source: "registry:anthropic", Visible: true},
			{Id: "claude-hidden", Visible: false}, // invisible model: BOTH projections drop it
		},
	}), nil
}

func serveBoth(t *testing.T) (*client.Clients, *modelcatalog.Catalog) {
	t.Helper()
	gwH, provH := fakeGWHandler{}, fakeProvHandler{}
	gwPath, gwHandler := apiv1connect.NewAIGatewayServiceHandler(gwH)
	provPath, provHandler := apiv1connect.NewProviderServiceHandler(provH)
	mux := http.NewServeMux()
	mux.Handle(gwPath, gwHandler)
	mux.Handle(provPath, provHandler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cl := &client.Clients{
		AIGateway: apiv1connect.NewAIGatewayServiceClient(srv.Client(), srv.URL),
		Providers: apiv1connect.NewProviderServiceClient(srv.Client(), srv.URL),
	}
	c := modelcatalog.New(
		&inprocGW{gwH},
		&inprocProv{provH},
		modelcatalog.Options{},
	)
	return cl, c
}

// inprocGW adapts the same handler to the in-process Gateway interface.
type inprocGW struct{ h fakeGWHandler }

func (g *inprocGW) ListAdapterKinds(ctx context.Context, req *connect.Request[apiv1.ListAdapterKindsRequest]) (*connect.Response[apiv1.ListAdapterKindsResponse], error) {
	return g.h.ListAdapterKinds(ctx, req)
}
func (g *inprocGW) ListProviders(ctx context.Context, req *connect.Request[apiv1.ListProvidersRequest]) (*connect.Response[apiv1.ListProvidersResponse], error) {
	return g.h.ListProviders(ctx, req)
}
func (g *inprocGW) ListOpenCodeModels(ctx context.Context, req *connect.Request[apiv1.ListOpenCodeModelsRequest]) (*connect.Response[apiv1.ListOpenCodeModelsResponse], error) {
	return g.h.ListOpenCodeModels(ctx, req)
}

type inprocProv struct{ h fakeProvHandler }

func (p *inprocProv) ListProviders(ctx context.Context, req *connect.Request[apiv1.ProviderListRequest]) (*connect.Response[apiv1.ProviderListResponse], error) {
	return p.h.ListProviders(ctx, req)
}
func (p *inprocProv) ListProviderModels(ctx context.Context, req *connect.Request[apiv1.ProviderModelsRequest]) (*connect.Response[apiv1.ProviderModelsResponse], error) {
	return p.h.ListProviderModels(ctx, req)
}

func sortedStrings(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

// TestParityWithModelpick (AC4): for the same fake gateway/provider responses,
// modelcatalog's output equals modelpick's projected PickerOption.Value set for
// one catalog-sourced adapter (claude/anthropic) and one CLI-discovery adapter
// (opencode/opencode-go), with disabled providers and invisible models
// excluded in BOTH.
func TestParityWithModelpick(t *testing.T) {
	cl, c := serveBoth(t)
	ctx := tenant.WithID(context.Background(), "tnt_parity")

	// Providers, native (orchicon): both drop the disabled provider.
	pickProvs, err := modelpick.FetchProviders(ctx, cl, modelpick.NativeAdapterKind)
	if err != nil {
		t.Fatal(err)
	}
	catProvs, err := c.ListProviders(ctx, modelcatalog.NativeAdapterKind)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := sortedStrings(optionValues(pickProvs)), sortedStrings(providerIDs(catProvs)); !equal(got, want) {
		t.Fatalf("native providers parity: modelpick=%v catalog=%v", got, want)
	}
	if len(catProvs) != 1 || catProvs[0].ID != "anthropic" {
		t.Fatalf("disabled provider must be excluded: %v", catProvs)
	}

	// Models, catalog-sourced (claude/anthropic): both drop the invisible model.
	pickModels, _, err := modelpick.FetchModels(ctx, cl, "claude", "anthropic")
	if err != nil {
		t.Fatal(err)
	}
	catModels, _, err := c.ListModels(ctx, "claude", "anthropic")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := sortedStrings(optionValues(pickModels)), sortedStrings(modelcatalog.ModelIDs(catModels)); !equal(got, want) {
		t.Fatalf("catalog-sourced models parity: modelpick=%v catalog=%v", got, want)
	}
	if len(catModels) != 1 || catModels[0].ID != "claude-sonnet-4" {
		t.Fatalf("invisible model must be excluded: %v", catModels)
	}

	// Providers, CLI-discovery adapter (opencode): gateway set, same rows.
	pickProvs, err = modelpick.FetchProviders(ctx, cl, "opencode")
	if err != nil {
		t.Fatal(err)
	}
	catProvs, err = c.ListProviders(ctx, "opencode")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := sortedStrings(optionValues(pickProvs)), sortedStrings(providerIDs(catProvs)); !equal(got, want) {
		t.Fatalf("gateway providers parity: modelpick=%v catalog=%v", got, want)
	}

	// Models, CLI discovery (opencode/opencode-go).
	pickModels, _, err = modelpick.FetchModels(ctx, cl, "opencode", "opencode-go")
	if err != nil {
		t.Fatal(err)
	}
	catModels, _, err = c.ListModels(ctx, "opencode", "opencode-go")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := sortedStrings(optionValues(pickModels)), sortedStrings(modelcatalog.ModelIDs(catModels)); !equal(got, want) {
		t.Fatalf("CLI-discovery models parity: modelpick=%v catalog=%v", got, want)
	}
}

func optionValues(opts []kit2.PickerOption) []string {
	out := make([]string, len(opts))
	for i, o := range opts {
		out[i] = o.Value
	}
	return out
}

func providerIDs(ps []modelcatalog.Provider) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.ID
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestDisplayHelperParity: ModelMeta/FmtTokens/FriendlyErr are byte-equal to
// modelpick's for a table of inputs.
func TestDisplayHelperParity(t *testing.T) {
	type metaCase struct {
		ctx    int64
		reason bool
		warn   bool
		source string
	}
	for _, tc := range []metaCase{
		{0, false, false, ""},
		{200_000, false, false, ""},
		{1_000_000, true, false, "registry:anthropic"},
		{0, false, true, "probe"},
		{0, true, false, "vendored"},
		{500_000, true, false, ""},
	} {
		want := modelpick.ModelMeta(tc.ctx, tc.reason, tc.warn, tc.source)
		if got := modelcatalog.ModelMeta(tc.ctx, tc.reason, tc.warn, tc.source); got != want {
			t.Errorf("ModelMeta(%d,%v,%v,%q) = %q, want %q", tc.ctx, tc.reason, tc.warn, tc.source, got, want)
		}
	}
	for _, n := range []int64{0, 1, 999, 1000, 200_000, 999_999, 1_000_000, 1_500_000} {
		if got, want := modelcatalog.FmtTokens(n), modelpick.FmtTokens(n); got != want {
			t.Errorf("FmtTokens(%d) = %q, want %q", n, got, want)
		}
	}
	for _, err := range []error{
		nil,
		errors.New("rpc error: code Unimplemented"),
		errors.New("model discovery not configured (install opencode on PATH)"),
		errors.New("connection refused"),
	} {
		if got, want := modelcatalog.FriendlyErr(err), modelpick.FriendlyErr(err); got != want {
			t.Errorf("FriendlyErr(%v) = %q, want %q", err, got, want)
		}
	}
}
