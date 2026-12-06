// ask-metrics.ts — the Ask chat box's session stat strip (the data half).
//
// The PURE shape + formatters live in ask-metrics-format.ts (no API imports, so
// they are unit-testable and stay in step with the TUI's equivalent,
// internal/tui/models.go). This module owns the reads and the LIVE refresh.
//
// The numbers come from the usage records the Ask turn path ALREADY writes,
// scoped by session_id (the conversation id) — the read-back path GetUsage
// gained for exactly this. Nothing here recomputes pricing or token counts from
// messages: the recorded row is the authority.
import { useEffect, useMemo, useRef } from "react";

import { useQuery } from "@tanstack/react-query";

import { fetchAllUsageRecords, useListAdapterKinds, useListOpenCodeModels } from "@/api/aigateway";
import { aiGatewayClient } from "@/api/clients";
import { SpeedGroupBy } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";
import { useProviderModels } from "@/api/providers";
import { formatAskMetricsLine, formatAskMetricsStats, summarizeAskMetrics } from "@/lib/ask-metrics-format";
import { parseModelRef } from "@/lib/model-ref";

// Catalog-sourced adapters NEVER resolve models through opencode-CLI discovery (their provider
// namespaces do not exist there), so the context window always comes from the providers sourcing
// view. The server publishes the set in ListAdapterKinds.sourcing_kinds and the TUI mirrors it in
// UsesCatalogSourcing; the web must read the same answer rather than mirror a constant — but
// before the kinds query resolves (or under tests/mocks without sourcingKinds) the fallback keeps
// the known catalog-sourced kinds off the CLI path. A catalog-sourced adapter missing from BOTH
// lists routes to the CLI the way an unknown kind does — visibly wrong (context 0) rather than
// silently stale, so the next kinds sync heals it.
const CATALOG_SOURCED_FALLBACK = new Set(["orchicon", "claude", "antigravity"]);

// isCatalogSourced answers whether the adapter kind resolves models from the providers sourcing
// view rather than opencode-CLI discovery. Exported for the suite: the routing rule is the
// contract, and a source-text pin cannot execute it.
export function isCatalogSourced(adapter: string, sourcingKinds: readonly string[] | undefined): boolean {
  if (sourcingKinds !== undefined) {
    return sourcingKinds.includes(adapter);
  }
  return CATALOG_SOURCED_FALLBACK.has(adapter);
}

// One place to import the shape and the formatters from.
export * from "@/lib/ask-metrics-format";

export const askMetricsKeys = {
  session: (convId: string) => ["ask-metrics", "session", convId] as const,
  speed: (convId: string, modelRef: string) =>
    ["ask-metrics", "speed", convId, modelRef] as const,
};

/** useAskSessionMetrics reads one conversation's usage records (newest first). */
export function useAskSessionMetrics(convId: string | null | undefined) {
  const id = convId ?? "";
  return useQuery({
    queryKey: askMetricsKeys.session(id),
    queryFn: async () => {
      // One Ask conversation can legally exceed ANY single page ( pageSize
      // clamps at 200 server-side): walk the cursor so the strip's token/
      // cache/cost totals cover the whole conversation, not just turn 1–200.
      return await fetchAllUsageRecords({ sessionId: id, fetchAll: true });
    },
    enabled: id !== "",
    staleTime: 0,
  });
}

/**
 * useModelContextWindow resolves a model ref's context window through the SAME
 * per-adapter source the picker uses: the providers sourcing view under the
 * native adapter, opencode-CLI discovery otherwise. Returns 0 when unknown, so
 * the strip shows the bare occupancy rather than a fabricated denominator.
 */
export function useModelContextWindow(modelRef: string): number {
  const parsed = useMemo(() => parseModelRef(modelRef), [modelRef]);
  // Context window: the lookup tier follows the ADAPTER, not the provider — the SAME rule the
  // picker and the TUI use. Catalog-sourced kinds (per the server's sourcing_kinds, with a static
  // fallback for the known kinds before the kinds query resolves) resolve from the providers
  // sourcing view; every other kind resolves through opencode-CLI discovery, which is the
  // authority for its own provider namespace.
  const { data: adapterKindsData } = useListAdapterKinds();
  const catalogSourced = parsed ? isCatalogSourced(parsed.adapter, adapterKindsData?.sourcingKinds) : false;
  const providerId = parsed?.provider ?? "";
  const hasProvider = providerId !== "";

  // The adapter segment picks the source and is NEVER crossed. A catalog-sourced ref
  // reads the providers sourcing view (the catalog substrate); every other kind
  // reads opencode-CLI discovery. A catalog-sourced ref must NOT fall back to the CLI:
  // those adapters exist so the product works WITHOUT opencode installed,
  // and ListOpenCodeModels fails outright when no discoverer is configured — so a
  // cross-source fallback would quietly reintroduce that dependency.
  const providerQ = useProviderModels(catalogSourced && hasProvider ? providerId : "", catalogSourced && hasProvider);
  const cliQ = useListOpenCodeModels(parsed?.adapter, providerId, !catalogSourced && hasProvider);

  return useMemo(() => {
    if (!parsed || !hasProvider) return 0;
    if (catalogSourced) {
      const m = (providerQ.data?.models ?? []).find((x) => x.id === parsed.model);
      return Number(m?.context ?? 0) || 0;
    }
    // CLI discovery is the authority for this adapter: match the bare id, or the
    // legacy 2-segment modelRef.
    const m = (cliQ.data ?? []).find(
      (x) => x.id === parsed.model || x.modelRef === `${providerId}/${parsed.model}`,
    );
    return Number(m?.limits?.context ?? 0) || 0;
  }, [catalogSourced, parsed, hasProvider, providerId, providerQ.data, cliQ.data]);
}

/**
 * useAskMetrics is the composer's strip: the session numbers plus a refetch
 * hook the caller drives on turn completion.
 */
export function useAskMetrics(convId: string | null | undefined, modelRef: string) {
  const q = useAskSessionMetrics(convId);
  const ctxWindow = useModelContextWindow(modelRef);
  const metrics = useMemo(
    () => summarizeAskMetrics(q.data ?? [], modelRef, ctxWindow),
    [q.data, modelRef, ctxWindow],
  );
  return {
    metrics,
    line: formatAskMetricsLine(metrics),
    // The numeric half, rendered beside the model CHIP (which is a control and
    // therefore cannot live inside a flat string).
    stats: formatAskMetricsStats(metrics),
    refetch: q.refetch,
  };
}

/**
 * useAskMetricsLive is useAskMetrics plus the completion-driven refresh: it
 * refetches whenever a streaming turn ENDS (true -> false), so the strip
 * updates as the conversation progresses without polling. A conversation switch
 * also re-reads immediately — a stale chat's numbers must never linger under a
 * new one.
 */
export function useAskMetricsLive(
  convId: string | null | undefined,
  modelRef: string,
  isStreaming: boolean,
) {
  const { metrics, line, stats, refetch } = useAskMetrics(convId, modelRef);
  const wasStreaming = useRef(isStreaming);
  useEffect(() => {
    if (wasStreaming.current && !isStreaming) void refetch();
    wasStreaming.current = isStreaming;
  }, [isStreaming, refetch]);
  const prevConv = useRef(convId);
  useEffect(() => {
    if (prevConv.current !== convId) void refetch();
    prevConv.current = convId;
  }, [convId, refetch]);
  return { metrics, line, stats };
}

/**
 * useAskSpeedLive is the speed half of the composer strip: the recent average speed of the
 * conversation's model ON ITS ADAPTER.
 *
 * Scoped by session (the conversation) + model_ref, grouped by adapter × model — the same scope the
 * token/cost strip reads and the same grouping the TUI asks for, so both clients show the same
 * numbers (AC8). The model ref is passed through verbatim: the SERVER splits it exactly as the usage
 * recorder did when it wrote the rows, which is the only way the two can be guaranteed to agree.
 *
 * staleTime is 0 and the completion/switch refetch effects mirror useAskMetricsLive: a speed figure
 * that lags the conversation is worse than one that refetches.
 */
export function useAskSpeedLive(
  convId: string | null | undefined,
  modelRef: string,
  isStreaming: boolean,
) {
  const id = convId ?? "";
  const q = useQuery({
    queryKey: askMetricsKeys.speed(id, modelRef),
    queryFn: async () =>
      await aiGatewayClient.getSpeedSummary({
        sessionId: id,
        modelRef,
        groupBy: SpeedGroupBy.ADAPTER_MODEL,
      }),
    enabled: id !== "",
    staleTime: 0,
  });
  const refetch = q.refetch;
  const isLoading = q.isLoading;
  const isError = q.isError;
  // The composer wants ONE group (this conversation's model on its adapter); the server returns
  // every group it found, sorted most-samples-first, and a modelRef filter leaves one.
  const summary = q.data?.groups?.[0];
  const wasStreaming = useRef(isStreaming);
  useEffect(() => {
    if (wasStreaming.current && !isStreaming) void refetch();
    wasStreaming.current = isStreaming;
  }, [isStreaming, refetch]);
  const prevConv = useRef(convId);
  useEffect(() => {
    if (prevConv.current !== convId) void refetch();
    prevConv.current = convId;
  }, [convId, refetch]);
  return { summary, isLoading, isError, refetch };
}
