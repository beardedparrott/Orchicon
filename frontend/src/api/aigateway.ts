// AI Gateway query hooks (TanStack Query + Connect-ES, docs/07 §3.10,
// docs/01 §2: AI Gateway embedded in the control plane binary). Cost
// attribution rolls up Tenant → Project → Task → Execution (docs/10 §11
// cost explorer). Usage records are dual-written to Postgres (source
// of truth) + VictoriaMetrics (OTel metrics) — this client reads Postgres.

import { useQuery } from "@tanstack/react-query";

import { aiGatewayClient } from "@/api/clients";
import type { AIProvider } from "@/api/gen/orchicon/api/v1/ai_gateway_pb";
import type { OpenCodeMCP } from "@/api/gen/orchicon/api/v1/ai_gateway_pb";
import type { OpenCodeModel } from "@/api/gen/orchicon/api/v1/ai_gateway_pb";
import type { UsageRecord } from "@/api/gen/orchicon/api/v1/ai_gateway_pb";
import type { CostSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_pb";
import type { UsageRollup } from "@/api/gen/orchicon/api/v1/ai_gateway_pb";
import type { WorkflowCostAggregate } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";
import { Timestamp } from "@bufbuild/protobuf";

export const usageKeys = {
  all: ["usage"] as const,
  providers: ["usage", "providers"] as const,
  models: ["usage", "models"] as const,
  mcps: ["usage", "mcps"] as const,
  records: (projectId?: string, executionId?: string, taskId?: string) =>
    ["usage", "records", projectId, executionId, taskId] as const,
  cost: (rollup?: UsageRollup, projectId?: string, taskId?: string) =>
    ["usage", "cost", rollup, projectId, taskId] as const,
  // speed: the averaged speed figures over a window. Every scope field is in the key, because two
  // queries that differ ONLY in scope (a conversation's speed vs a whole project's) are different
  // answers and must not share a cache entry.
  speed: (opts?: {
    projectId?: string;
    sessionId?: string;
    executionId?: string;
    taskId?: string;
    modelRef?: string;
  workerId?: string;
    groupBy?: number;
    start?: Date;
    end?: Date;
  }) =>
    [
      "usage",
      "speed",
      opts?.projectId ?? "",
      opts?.sessionId ?? "",
      opts?.executionId ?? "",
      opts?.taskId ?? "",
      opts?.modelRef ?? "",
      opts?.workerId ?? "",
      opts?.groupBy ?? 0,
      opts?.start?.getTime() ?? 0,
      opts?.end?.getTime() ?? 0,
    ] as const,
};

export function useListOpenCodeModels(adapter?: string, provider?: string, enabled = true) {
  return useQuery({
    queryKey: [...usageKeys.models, adapter ?? "", provider ?? ""],
    queryFn: async () => {
      const res = await aiGatewayClient.listOpenCodeModels({
        adapter: adapter ?? "",
        provider: provider ?? "",
      });
      return (res.models ?? []) as OpenCodeModel[];
    },
    staleTime: 5 * 60 * 1000, // 5 min cache — models don't change often
    enabled,
  });
}

export function useListOpenCodeMCPs() {
  return useQuery({
    queryKey: usageKeys.mcps,
    queryFn: async () => {
      const res = await aiGatewayClient.listOpenCodeMCPs({});
      return (res.servers ?? []) as OpenCodeMCP[];
    },
    staleTime: 5 * 60 * 1000,
  });
}

export function useListAdapterKinds() {
  return useQuery({
    queryKey: ["adapter-kinds"],
    queryFn: async () => {
      const res = await aiGatewayClient.listAdapterKinds({});
      return {
        kinds: (res.adapterKinds ?? []) as string[],
        askCapableKinds: (res.askCapableKinds ?? []) as string[],
        // Model-tier classification, answered by the server
        // (internal/adapter.CatalogSourcedAdapterKinds): the kinds whose models
        // resolve from the providers SOURCING view rather than opencode-CLI
        // discovery. Reading it (instead of mirroring a constant here) is what
        // keeps the GUI and the TUI from diverging.
        sourcingKinds: (res.sourcingKinds ?? []) as string[],
      };
    },
    staleTime: 5 * 60 * 1000,
  });
}

// useListProviders reads the gateway's provider set, optionally scoped to one
// adapter kind (claude → ["anthropic"], from the ProviderRegistry). `enabled`
// lets a picker that only needs this set for SOME adapters avoid the RPC
// entirely for the others.
export function useListProviders(adapter?: string, enabled = true) {
  return useQuery({
    queryKey: adapter ? [...usageKeys.providers, adapter] : usageKeys.providers,
    queryFn: async () => {
      const res = await aiGatewayClient.listProviders({ adapter: adapter ?? "" });
      return (res.providers ?? []) as AIProvider[];
    },
    enabled,
  });
}

export function useGetUsage(opts?: {
  projectId?: string;
  taskId?: string;
  executionId?: string;
  provider?: string;
  model?: string;
  // fetchAll walks the server's next_page_token cursor (the RPC emits it on
  // full pages) until termination, so totals computed from the result cover
  // EVERY record, not just the first page. The single-page default keeps the
  // existing panel behavior (recent rows) for consumers that don't sum.
  fetchAll?: boolean;
}, enabled = true) {
  return useQuery({
    queryKey: usageKeys.records(opts?.projectId, opts?.executionId, opts?.taskId),
    queryFn: async () => {
      return await fetchAllUsageRecords({
        projectId: opts?.projectId ?? "",
        taskId: opts?.taskId ?? "",
        executionId: opts?.executionId ?? "",
        provider: opts?.provider ?? "",
        model: opts?.model ?? "",
        fetchAll: opts?.fetchAll ?? false,
      });
    },
    enabled,
  });
}

/**
 * useSpeedSummary reads the averaged speed figures (completion time, decode and prefill tok/s) over a
 * window, grouped by the caller's dimension. Each figure arrives with its OWN sample count, and unset
 * means "not measured" — the formatter (lib/speed-format.ts) is the only thing allowed to decide how
 * that looks, so this hook never substitutes a 0.
 *
 * Scope is one of sessionId / executionId / taskId / projectId, exactly as GetUsage scopes; an empty
 * scope plus no window lets the server default to its recent window.
 */
export function useSpeedSummary(
  opts?: {
    projectId?: string;
    sessionId?: string;
    executionId?: string;
    taskId?: string;
    modelRef?: string;
    /** The worker whose executions to average — the execution page's second figure. Distinct scope
     *  from executionId, so it is its own cache key: two reads that differ only in scope are two
     *  different answers (see usageKeys.speed). */
    workerId?: string;
    groupBy?: number;
    /** Window bounds as `Date`s; the hook converts them to the proto `Timestamp` (the house pattern is
     *  src/api/telemetry.ts's windowTs), because a bare ISO string is not a Timestamp on the wire. */
    start?: Date;
    end?: Date;
  },
  enabled = true,
) {
  return useQuery({
    queryKey: usageKeys.speed(opts),
    queryFn: async () =>
      await aiGatewayClient.getSpeedSummary({
        projectId: opts?.projectId ?? "",
        sessionId: opts?.sessionId ?? "",
        executionId: opts?.executionId ?? "",
        taskId: opts?.taskId ?? "",
        modelRef: opts?.modelRef ?? "",
        workerId: opts?.workerId ?? "",
        groupBy: opts?.groupBy ?? 0,
        start: opts?.start ? Timestamp.fromDate(opts.start) : undefined,
        end: opts?.end ? Timestamp.fromDate(opts.end) : undefined,
      }),
    enabled,
  });
}

export async function fetchAllUsageRecords(opts: {
  projectId?: string;
  taskId?: string;
  executionId?: string;
  provider?: string;
  model?: string;
  sessionId?: string;
  fetchAll?: boolean;
}): Promise<UsageRecord[]> {
  const base = {
    projectId: opts?.projectId ?? "",
    taskId: opts?.taskId ?? "",
    executionId: opts?.executionId ?? "",
    provider: opts?.provider ?? "",
    model: opts?.model ?? "",
    sessionId: opts?.sessionId ?? "",
  };
  // Single-page mode (the default) reproduces the pre-cursor behavior
  // exactly: one request, pageSize 100, recent rows for list consumers.
  if (!opts?.fetchAll) {
    const res = await aiGatewayClient.getUsage({ ...base, pageSize: 100 });
    return (res.records ?? []) as UsageRecord[];
  }
  // fetchAll drives the GetUsage cursor to termination (the server clamps
  // pageSize to ≤200 and hands back the last row's id as next_page_token on
  // a FULL page only). The hard page cap guards against a server that keeps
  // minting tokens — termination must never depend on the remote behaving:
  // 63 pages of 200 = up to 12,600 records, far beyond any lifetime a
  // single tenant's credits view should aggregate.
  const first = await aiGatewayClient.getUsage({ ...base, pageSize: 200 });
  const records = [...(first.records ?? [])] as UsageRecord[];
  let token = first.nextPageToken;
  for (let page = 0; token && page < 63; page++) {
    const next = await aiGatewayClient.getUsage({ ...base, pageSize: 200, pageToken: token });
    records.push(...((next.records ?? []) as UsageRecord[]));
    token = next.nextPageToken;
  }
  return records;
}

export function useGetWorkflowCosts() {
  return useQuery({
    queryKey: ["usage", "workflow-costs"],
    queryFn: async () => {
      const res = await aiGatewayClient.getWorkflowCosts({});
      return (res.workflows ?? []) as WorkflowCostAggregate[];
    },
  });
}

export function useGetCost(opts: {
  rollup?: UsageRollup;
  projectId?: string;
  taskId?: string;
  executionId?: string;
}) {
  return useQuery({
    queryKey: usageKeys.cost(opts?.rollup, opts?.projectId, opts?.taskId),
    queryFn: async () => {
      const res = await aiGatewayClient.getCost({
        rollup: opts?.rollup ?? 0,
        projectId: opts?.projectId ?? "",
        taskId: opts?.taskId ?? "",
        executionId: opts?.executionId ?? "",
      });
      return {
        summaries: (res.summaries ?? []) as CostSummary[],
        total: res.total as CostSummary | undefined,
      };
    },
  });
}
