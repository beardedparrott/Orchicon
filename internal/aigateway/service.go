// Package aigateway implements the AIGatewayService Connect handler (docs/07_API_Specification.md
// §3.10.
package aigateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/adapter"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/eventbus"
	"github.com/beardedparrott/orchicon/internal/speed"
	"github.com/beardedparrott/orchicon/internal/telemetry"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
)

// Service implements the AIGatewayService Connect handler
// (apiv1connect.AIGatewayServiceHandler).
type Service struct {
	pool          *db.Pool
	log           *slog.Logger
	subscriber    eventbus.Subscriber
	metrics       *usageMetrics
	providers     []*apiv1.AIProvider
	registry      adapter.ProviderRegistry
	discoverer    *ModelDiscoverer
	mcpDiscoverer *MCPDiscoverer
	// discovererMu guards the lazy re-resolution of the pair above (discoverer_lazy.go). It is held
	// across the factory call so two concurrent model-tier requests cannot both probe.
	discovererMu sync.Mutex
	// discovererFactory resolves the pair on first need, when boot could not. nil means "no late
	// resolution available", which is the headless/test case.
	discovererFactory DiscovererFactory
	// adapterKinds returns the adapter kinds registered with the Dispatcher.
	adapterKinds func() []string
	// chatKinds returns the adapter kinds whose bridge implements the ChatTurnClient (Ask chat)
	// capability.
	chatKinds func() []string
	apiv1connect.UnimplementedAIGatewayServiceHandler
}

var _ apiv1connect.AIGatewayServiceHandler = (*Service)(nil)

// NewService constructs an AIGatewayService handler.
func NewService(pool *db.Pool, log *slog.Logger, sub eventbus.Subscriber, discoverer *ModelDiscoverer, mcpDiscoverer *MCPDiscoverer, registry adapter.ProviderRegistry, adapterKinds func() []string, chatKinds func() []string) *Service {
	if registry == nil {
		registry = adapter.NewBuiltinProviderCatalog()
	}
	return &Service{
		pool:          pool,
		log:           log,
		subscriber:    sub,
		metrics:       newUsageMetrics(log),
		providers:     defaultProviders(),
		registry:      registry,
		discoverer:    discoverer,
		mcpDiscoverer: mcpDiscoverer,
		adapterKinds:  adapterKinds,
		chatKinds:     chatKinds,
	}
}

// SetChatKinds wires the Dispatcher's Ask-capable adapter kinds
// D1) into ListAdapterKinds. Nil falls back to the default adapter kind.
func (s *Service) SetChatKinds(fn func() []string) {
	s.chatKinds = fn
}

// ListAdapterKinds returns the adapter kinds currently registered with the Dispatcher
// D1).
func (s *Service) ListAdapterKinds(ctx context.Context, req *connect.Request[apiv1.ListAdapterKindsRequest]) (*connect.Response[apiv1.ListAdapterKindsResponse], error) {
	kinds := []string{adapter.DefaultAdapterKind}
	if s.adapterKinds != nil {
		if k := s.adapterKinds(); len(k) > 0 {
			kinds = k
		}
	}
	chatKinds := []string{adapter.DefaultAdapterKind}
	if s.chatKinds != nil {
		if k := s.chatKinds(); len(k) > 0 {
			chatKinds = k
		}
	}
	// Sourcing kinds: the adapter kinds whose MODEL tier resolves from the providers-sourcing path
	// rather than opencode-CLI discovery.
	sourcing := adapter.CatalogSourcedAdapterKinds()
	return connect.NewResponse(&apiv1.ListAdapterKindsResponse{
		AdapterKinds:    kinds,
		AskCapableKinds: chatKinds,
		SourcingKinds:   sourcing,
	}), nil
}

// ListProviders returns the LLM providers known to the gateway (docs/07 §3.10).
func (s *Service) ListProviders(ctx context.Context, req *connect.Request[apiv1.ListProvidersRequest]) (*connect.Response[apiv1.ListProvidersResponse], error) {
	if req.Msg.Adapter != nil && *req.Msg.Adapter != "" {
		return connect.NewResponse(&apiv1.ListProvidersResponse{Providers: s.providersForAdapter(*req.Msg.Adapter)}), nil
	}
	return connect.NewResponse(&apiv1.ListProvidersResponse{Providers: s.providers}), nil
}

// providersForAdapter builds the adapter-scoped provider list from the registry's per-adapter
// provider names.
func (s *Service) providersForAdapter(adapterKind string) []*apiv1.AIProvider {
	names := s.registry.Providers(adapterKind)
	byID := make(map[string]*apiv1.AIProvider, len(s.providers))
	for _, p := range s.providers {
		byID[p.Id] = p
	}
	out := make([]*apiv1.AIProvider, 0, len(names))
	for _, name := range names {
		if p, ok := byID[name]; ok {
			out = append(out, p)
			continue
		}
		out = append(out, &apiv1.AIProvider{Id: name, Name: name, Enabled: true})
	}
	return out
}

// ListOpenCodeModels enumerates all models available via the `opencode` CLI by shelling out to
// `opencode models --verbose` (docs/04 §6).
func (s *Service) ListOpenCodeModels(ctx context.Context, req *connect.Request[apiv1.ListOpenCodeModelsRequest]) (*connect.Response[apiv1.ListOpenCodeModelsResponse], error) {
	// RESOLVE ON DEMAND, which is the whole of "selecting the opencode adapter finds opencode".
	discoverer, _ := s.ensureDiscoverers()
	if discoverer == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("model discovery is not configured (set ORCHICON_OPENCODE_BIN or install opencode on PATH)"))
	}
	provider := ""
	if req.Msg.Provider != nil {
		provider = *req.Msg.Provider
	}
	adapterKind := ""
	if req.Msg.Adapter != nil {
		adapterKind = *req.Msg.Adapter
	}
	models, err := discoverer.ListModels(ctx, provider)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("list opencode models: %w", err))
	}
	// Scope the result to the adapter's provider list when a filter is set.
	if adapterKind != "" {
		providers := s.registry.Providers(adapterKind)
		if len(providers) == 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument,
				fmt.Errorf("unknown adapter kind %q — register an adapter of that kind, or use adapter/provider/model with a known adapter", adapterKind))
		}
		allowed := make(map[string]struct{}, len(providers))
		for _, p := range providers {
			allowed[p] = struct{}{}
		}
		filtered := make([]*apiv1.OpenCodeModel, 0, len(models))
		for _, m := range models {
			if _, ok := allowed[m.ProviderId]; ok {
				filtered = append(filtered, m)
			}
		}
		models = filtered
	}
	return connect.NewResponse(&apiv1.ListOpenCodeModelsResponse{Models: models}), nil
}

// ListOpenCodeMCPs enumerates MCP servers configured in opencode
// by shelling out to `opencode mcp list`.
func (s *Service) ListOpenCodeMCPs(ctx context.Context, req *connect.Request[apiv1.ListOpenCodeMCPsRequest]) (*connect.Response[apiv1.ListOpenCodeMCPsResponse], error) {
	_, mcpDiscoverer := s.ensureDiscoverers()
	if mcpDiscoverer == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("MCP discovery is not configured"))
	}
	servers, err := mcpDiscoverer.ListMCPs(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("list opencode MCPs: %w", err))
	}
	return connect.NewResponse(&apiv1.ListOpenCodeMCPsResponse{Servers: servers}), nil
}

// GetUsage returns usage records matching the tenant-scoped filter.
func (s *Service) GetUsage(ctx context.Context, req *connect.Request[apiv1.GetUsageRequest]) (*connect.Response[apiv1.GetUsageResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	pageSize := req.Msg.PageSize
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 100
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	records, err := db.ListUsageRecords(ctx, ttx.Tx, db.ListUsageRecordsFilter{
		TenantID:    tenantID,
		ProjectID:   req.Msg.ProjectId,
		TaskID:      req.Msg.TaskId,
		ExecutionID: req.Msg.ExecutionId,
		Provider:    req.Msg.Provider,
		Model:       req.Msg.Model,
		SessionID:   req.Msg.SessionId,
		StartTime:   tsToTime(req.Msg.Start),
		EndTime:     tsToTime(req.Msg.End),
		PageSize:    pageSize,
		AfterID:     req.Msg.PageToken,
	})
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := make([]*apiv1.UsageRecord, 0, len(records))
	for i := range records {
		out = append(out, usageRowToProto(&records[i]))
	}
	resp := &apiv1.GetUsageResponse{Records: out}
	// A FULL page might have a successor — hand back the cursor for the client to probe.
	if len(records) == int(pageSize) && len(records) > 0 {
		resp.NextPageToken = records[len(records)-1].ID
	}
	return connect.NewResponse(resp), nil
}

// GetCost returns a cost roll-up at the requested drill-down level
// (docs/10 §11: Tenant → Project → Task → Execution).
func (s *Service) GetCost(ctx context.Context, req *connect.Request[apiv1.GetCostRequest]) (*connect.Response[apiv1.GetCostResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	level := rollupToLevel(req.Msg.Rollup)
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	start, end := tsToTime(req.Msg.Start), tsToTime(req.Msg.End)
	rows, err := db.GetCostRollup(ctx, ttx.Tx, tenantID, level, req.Msg.ProjectId, req.Msg.TaskId, req.Msg.ExecutionId, start, end)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	summaries := make([]*apiv1.CostSummary, 0, len(rows))
	for i := range rows {
		summaries = append(summaries, costRowToProto(&rows[i], string(level), "", start, end))
	}
	// Enrich execution-level summaries with human-readable names.
	if level == db.RollupExecution {
		execIDs := make([]string, 0, len(rows))
		for i := range rows {
			if rows[i].GroupKey != "" {
				execIDs = append(execIDs, rows[i].GroupKey)
			}
		}
		if names, err := db.ResolveExecutionDisplayNames(ctx, ttx.Tx, tenantID, execIDs); err == nil {
			for i := range summaries {
				if info, ok := names[summaries[i].GroupKey]; ok {
					if info.WorkerName != "" {
						summaries[i].DisplayName = info.WorkerName
						if info.TaskTitle != "" {
							summaries[i].DisplayName += " · " + info.TaskTitle
						}
					} else if info.TaskTitle != "" {
						summaries[i].DisplayName = info.TaskTitle
					}
				}
			}
		} else {
			s.log.Warn("resolve execution display names", "error", err)
		}
	}
	totalRow, err := db.GetCostTotal(ctx, ttx.Tx, tenantID, req.Msg.ProjectId, req.Msg.TaskId, req.Msg.ExecutionId, start, end)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&apiv1.GetCostResponse{
		Summaries: summaries,
		Total:     costRowToProto(&totalRow, "total", "", start, end),
	}), nil
}

// GetWorkflowCosts returns cost broken down by workflow (aggregated across
// all runs), with per-run and per-worker detail (Cost Explorer "By Workflow").
func (s *Service) GetWorkflowCosts(ctx context.Context, req *connect.Request[apiv1.GetWorkflowCostsRequest]) (*connect.Response[apiv1.GetWorkflowCostsResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	start, end := tsToTime(req.Msg.Start), tsToTime(req.Msg.End)

	// Top level: cost grouped by workflow (all runs aggregated).
	aggregates, err := db.GetWorkflowAggregateCosts(ctx, ttx.Tx, tenantID, "", "", "", start, end)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := make([]*apiv1.WorkflowCostAggregate, 0, len(aggregates))
	for i := range aggregates {
		wf := &apiv1.WorkflowCostAggregate{
			WorkflowId:       aggregates[i].WorkflowID,
			WorkflowName:     aggregates[i].WorkflowName,
			TotalCostUsd:     aggregates[i].TotalCostUSD,
			TotalTokens:      aggregates[i].TotalTokens,
			PromptTokens:     aggregates[i].PromptTokens,
			CacheReadTokens:  aggregates[i].CacheReadTokens,
			CacheWriteTokens: aggregates[i].CacheWriteTokens,
			ReasoningTokens:  aggregates[i].ReasoningTokens,
			RunCount:         aggregates[i].RunCount,
			ExecutionCount:   aggregates[i].ExecutionCount,
			FinishedAt:       optTimestamp(aggregates[i].FinishedAt),
		}
		// Mid level: individual runs for this workflow.
		runs, err := db.GetWorkflowRunCosts(ctx, ttx.Tx, tenantID, aggregates[i].WorkflowID, start, end)
		if err != nil {
			s.log.Warn("workflow run costs", "workflow_id", aggregates[i].WorkflowID, "error", err)
		} else {
			for j := range runs {
				run := &apiv1.WorkflowRunCost{
					WorkflowRunId:    runs[j].WorkflowRunID,
					TotalCostUsd:     runs[j].TotalCostUSD,
					TotalTokens:      runs[j].TotalTokens,
					PromptTokens:     runs[j].PromptTokens,
					CacheReadTokens:  runs[j].CacheReadTokens,
					CacheWriteTokens: runs[j].CacheWriteTokens,
					ReasoningTokens:  runs[j].ReasoningTokens,
					ExecutionCount:   runs[j].ExecutionCount,
					RunStatus:        runs[j].RunStatus,
					WorkItemId:       runs[j].WorkItemID,
					WorkItemName:     runs[j].WorkItemName,
					FinishedAt:       optTimestamp(runs[j].FinishedAt),
				}
				// Leaf level: per-worker cost summary within this run.
				workers, err := db.GetWorkflowWorkerCosts(ctx, ttx.Tx, tenantID, runs[j].WorkflowRunID)
				if err != nil {
					s.log.Warn("workflow worker costs", "workflow_run_id", runs[j].WorkflowRunID, "error", err)
				} else {
					for k := range workers {
						run.Workers = append(run.Workers, &apiv1.WorkflowWorkerCost{
							WorkerId:         workers[k].WorkerID,
							WorkerName:       workers[k].WorkerName,
							TotalCostUsd:     workers[k].TotalCostUSD,
							TotalTokens:      workers[k].TotalTokens,
							PromptTokens:     workers[k].PromptTokens,
							CompletionTokens: workers[k].CompletionTokens,
							CacheReadTokens:  workers[k].CacheReadTokens,
							CacheWriteTokens: workers[k].CacheWriteTokens,
							ReasoningTokens:  workers[k].ReasoningTokens,
							ExecutionCount:   workers[k].ExecutionCount,
						})
					}
				}
				wf.Runs = append(wf.Runs, run)
			}
		}
		out = append(out, wf)
	}
	return connect.NewResponse(&apiv1.GetWorkflowCostsResponse{Workflows: out}), nil
}

// StreamUsageEvents is the server-stream RPC that fans out live usage/cost
// events from NATS to connected clients (docs/07 §4, docs/08 §5.2).
func (s *Service) StreamUsageEvents(ctx context.Context, req *connect.Request[apiv1.StreamUsageEventsRequest], stream *connect.ServerStream[apiv1.StreamUsageEventsResponse]) error {
	if s.subscriber == nil {
		return connect.NewError(connect.CodeUnavailable, errors.New("event streaming is unavailable (NATS subscriber not connected)"))
	}
	filter := "orchicon.events.usage.>"
	var fromSeq uint64
	if req.Msg.FromSequence != nil && *req.Msg.FromSequence > 0 {
		fromSeq = uint64(*req.Msg.FromSequence)
	}
	ch, err := s.subscriber.Subscribe(ctx, filter, fromSeq)
	if err != nil {
		return connect.NewError(connect.CodeInternal, fmt.Errorf("subscribe to usage events: %w", err))
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-ch:
			if !ok {
				return nil
			}
			evt, err := parseUsageEvent(msg.Data)
			if err != nil {
				s.log.Warn("failed to parse usage event", "subject", msg.Subject, "error", err)
				continue
			}
			if req.Msg.ExecutionId != "" && evt.ExecutionId != req.Msg.ExecutionId {
				continue
			}
			if req.Msg.ProjectId != "" && evt.ProjectId != req.Msg.ProjectId {
				continue
			}
			if err := stream.Send(&apiv1.StreamUsageEventsResponse{
				Event:    evt,
				Sequence: int64(msg.Seq),
			}); err != nil {
				return err
			}
		}
	}
}

// requireTenant resolves the tenant from the request context.
func requireTenant(ctx context.Context) (string, error) {
	id := tenant.FromContext(ctx)
	if id == "" {
		return "", errors.New("no tenant in context")
	}
	return id, nil
}

func rollupToLevel(r apiv1.UsageRollup) db.CostRollupLevel {
	switch r {
	case apiv1.UsageRollup_USAGE_ROLLUP_TENANT:
		return db.RollupTenant
	case apiv1.UsageRollup_USAGE_ROLLUP_PROJECT:
		return db.RollupProject
	case apiv1.UsageRollup_USAGE_ROLLUP_TASK:
		return db.RollupTask
	case apiv1.UsageRollup_USAGE_ROLLUP_EXECUTION:
		return db.RollupExecution
	case apiv1.UsageRollup_USAGE_ROLLUP_MODEL:
		return db.RollupModel
	default:
		return db.RollupTenant
	}
}

// usageMetrics holds the OTel instruments for the dual-write: token and cost counters that mirror
// each usage_records Postgres row to VictoriaMetrics via the OTel collector (docs/08 §5.2).
type usageMetrics struct {
	log        *slog.Logger
	tokens     otelmetric.Int64Counter
	cost       otelmetric.Float64Counter
	executions otelmetric.Int64Counter

	// prefix-cache session metrics (D3: emitted once at
	// session terminal from live per-turn usage.
	prefixHit  otelmetric.Int64Counter
	prefixMiss otelmetric.Int64Counter
	prefixRate otelmetric.Float64Gauge

	// speed metrics (child 2 of speed telemetry): per-turn completion time and the two token
	// rates, as histograms so a dashboard can chart p95 as well as the mean. A NULL measurement is
	// not recorded at all — a 0 in a histogram would drag every quantile down and read as
	// "instant", which is the one thing these columns must never mean.
	completionTimeMS otelmetric.Float64Histogram
	decodeTPS        otelmetric.Float64Histogram
	prefillTPS       otelmetric.Float64Histogram

	initOnce sync.Once
}

func newUsageMetrics(log *slog.Logger) *usageMetrics {
	return &usageMetrics{log: log}
}

func (m *usageMetrics) ensure() {
	m.initOnce.Do(func() {
		// NOTE: no units on these instruments — the Prometheus exporter appends "_<unit>" to metric names
		// (orchicon_tokens_consumed → orchicon_tokens_consumed_tokens).
		if t, err := telemetry.Meter().Int64Counter(
			"orchicon_tokens_consumed",
			otelmetric.WithDescription("Total tokens consumed per LLM call, split by token_class (prompt/cache_read/cache_write/completion) (docs/08 §5.2)"),
		); err == nil {
			m.tokens = t
		}
		if c, err := telemetry.Meter().Float64Counter(
			"orchicon_cost_usd",
			otelmetric.WithDescription("USD cost per LLM call, split by token_class; per-class cost is a pricing-weighted allocation of a single provider-reported total, not an audited invoice (docs/08 §5.2)"),
		); err == nil {
			m.cost = c
		}
		if e, err := telemetry.Meter().Int64Counter(
			"orchicon_executions_total",
			otelmetric.WithDescription("Total worker executions by outcome"),
		); err == nil {
			m.executions = e
		}
		if ph, err := telemetry.Meter().Int64Counter(
			"orchicon_prefix_cache_hit_total",
			otelmetric.WithDescription("Total prefix-cache hits per session "),
		); err == nil {
			m.prefixHit = ph
		}
		if pm, err := telemetry.Meter().Int64Counter(
			"orchicon_prefix_cache_miss_total",
			otelmetric.WithDescription("Total prefix-cache miss-writes per session "),
		); err == nil {
			m.prefixMiss = pm
		}
		if pr, err := telemetry.Meter().Float64Gauge(
			"orchicon_prefix_cache_hit_rate",
			otelmetric.WithDescription("Session prefix-cache hit rate (hits / turns) "),
		); err == nil {
			m.prefixRate = pr
		}
		if ct, err := telemetry.Meter().Float64Histogram(
			"orchicon_turn_completion_time",
			otelmetric.WithDescription("Wall-clock completion time per model request, in milliseconds (usage_records.duration_ms)"),
		); err == nil {
			m.completionTimeMS = ct
		}
		if dt, err := telemetry.Meter().Float64Histogram(
			"orchicon_decode_tokens_per_second",
			otelmetric.WithDescription("Decode rate per model request, completion tokens over the streaming decode window"),
		); err == nil {
			m.decodeTPS = dt
		}
		if pt, err := telemetry.Meter().Float64Histogram(
			"orchicon_prefill_tokens_per_second",
			otelmetric.WithDescription("Prefill rate per model request, non-cached prompt tokens over time-to-first-token"),
		); err == nil {
			m.prefillTPS = pt
		}
	})
}

// emit records a usage sample to the OTel metrics pipeline (the VictoriaMetrics half of the
// dual-write).
func (m *usageMetrics) emit(ctx context.Context, r *db.UsageRecordRow, modelCost ...*apiv1.ModelCost) {
	if m == nil {
		return
	}
	m.ensure()
	attrs := []attribute.KeyValue{
		attribute.String("tenant", r.TenantID),
		attribute.String("project", r.ProjectID),
		attribute.String("worker", r.WorkerID),
		attribute.String("provider", r.Provider),
		attribute.String("model", r.Model),
	}
	// Adapter parity attributes: identify the adapter kind that drove the model call and (for Ask
	// sessions) the conversation.
	if r.AdapterKind != "" {
		attrs = append(attrs, attribute.String("adapter_kind", r.AdapterKind))
	}
	if r.SessionID != "" {
		attrs = append(attrs, attribute.String("session", r.SessionID))
	}
	tokens := bucketTokens(r)
	if m.tokens != nil {
		for i, class := range usageBucketClasses {
			if tokens[i] <= 0 {
				continue
			}
			m.tokens.Add(ctx, tokens[i], otelmetric.WithAttributes(withTokenClass(attrs, class)...))
		}
	}
	if m.cost != nil {
		var prices [4]float64
		if len(modelCost) > 0 && modelCost[0] != nil {
			prices = bucketPricePerToken(modelCost[0])
		} else {
			prices = defaultPriceMultipliers
		}
		shares := splitCostByWeight(r.CostUSD, tokens[:], prices[:])
		for i, class := range usageBucketClasses {
			if shares[i] <= 0 {
				continue
			}
			m.cost.Add(ctx, shares[i], otelmetric.WithAttributes(withTokenClass(attrs, class)...))
		}
	}
	m.emitSpeed(ctx, attrs, r)
}

// emitSpeed records the per-turn speed figures. Each histogram sees ONLY the rows that measured that
// figure, so the sample count of a histogram is its own — an adapter that cannot observe a prefill
// rate simply never records one, rather than recording zeros that would sit at the bottom of every
// quantile.
func (m *usageMetrics) emitSpeed(ctx context.Context, attrs []attribute.KeyValue, r *db.UsageRecordRow) {
	if m == nil {
		return
	}
	if r.DurationMs != nil && m.completionTimeMS != nil {
		m.completionTimeMS.Record(ctx, float64(*r.DurationMs), otelmetric.WithAttributes(attrs...))
	}
	// The rates come from speed.Compute, the same function the API aggregates: the dashboard and the
	// Telemetry table cannot disagree about what "decode tok/s" means.
	support, _ := adapter.TimingSupportFor(r.AdapterKind)
	res := speed.Compute(speed.Input{
		Durations: speed.Durations{
			DurationMs: r.DurationMs,
			TTFTMs:     r.TTFTMs,
			DecodeMs:   r.DecodeMs,
		},
		PromptTokens:     r.PromptTokens,
		CacheReadTokens:  r.CacheReadTokens,
		CacheWriteTokens: r.CacheWriteTokens,
		CompletionTokens: r.CompletionTokens,
		PerRequest:       support.PerRequest,
	})
	if res.DecodeTPS != nil && m.decodeTPS != nil {
		m.decodeTPS.Record(ctx, *res.DecodeTPS, otelmetric.WithAttributes(attrs...))
	}
	if res.PrefillTPS != nil && m.prefillTPS != nil {
		m.prefillTPS.Record(ctx, *res.PrefillTPS, otelmetric.WithAttributes(attrs...))
	}
}
