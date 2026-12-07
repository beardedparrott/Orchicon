// speed-table.tsx — the Speed tab: per-worker × model × adapter averages with sample counts (AC4).
//
// WHY ONE ROW PER WORKER × ADAPTER × MODEL, AND NOT PER MODEL. The same model runs at a different
// speed on a different adapter (an OpenCode-backed turn and a native-backed turn are not the same
// pipeline), and a slow worker is a slow worker regardless of what it was asked. Grouping by model
// alone would average those together and produce a number that describes neither.
//
// THE SAMPLE COUNT IS A COLUMN, NOT A TOOLTIP. An average over one turn is not a speed — it is one
// turn — so a thin row is styled and titled, and the per-figure counts (duration / decode / prefill)
// are on the title: the three figures of one group are measurable for DIFFERENT subsets of its rows,
// which is exactly why the server returns three counts and not one.
//
// UNSET IS AN EM DASH IN EVERY CELL. A group whose timing columns are all NULL is still a row (the
// server returns it, with zero counts) because "this worker has never been measured" is information;
// rendering it as 0 would claim it answered instantly.
//
// Child 3 (execution page + Ops Deck) reuses the SAME helper (AIGatewayService.GetSpeedSummary) and
// the SAME formatter (lib/speed-format.ts) — the TUI's own telemetry table is deliberately deferred
// to child 3, so this panel is the only speed table in the product today.

import { useMemo } from "react";

import { useSpeedSummary } from "@/api/aigateway";
import { SpeedGroupBy } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";
import type { SpeedSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";
import type { TelemetryFilters } from "@/api/telemetry";
import { TelemetryState, isPermissionDenied } from "@/components/telemetry/states";
import { fmtAvgDuration, fmtCount, fmtLabel, fmtRate } from "@/lib/speed-format";
import { LOW_SAMPLE_THRESHOLD } from "@/lib/speed-format";
import { cn } from "@/lib/utils";

/** A row as the table reads it: the labels and the formatted cells, computed once. */
interface SpeedRow {
  key: string;
  worker: string;
  adapter: string;
  model: string;
  avgCompletion: string;
  /**
   * Time to first token, averaged over EVERY adapter kind — unlike decode/prefill, which are only
   * available for the per-request kinds. An adapter that can measure a first token but not a rate
   * (antigravity) has this column and two em dashes.
   */
  ttft: string;
  decode: string;
  prefill: string;
  samples: number;
  thin: boolean;
  /** Per-figure counts, for the tooltip that explains a thin or partial row. */
  counts: string;
}

/** speedRows is the pure mapping the test exercises without a query in flight. */
export function speedRows(groups: SpeedSummary[] | undefined): SpeedRow[] {
  return (groups ?? []).map((g, i) => {
    const worker = g.workerName || g.workerId || "Ask (no worker)";
    const model = [g.provider, g.model].filter(Boolean).join("/");
    const samples = g.samples ?? 0;
    return {
      key: `${g.workerId}|${g.adapterKind}|${g.provider}|${g.model}|${i}`,
      worker: worker,
      adapter: fmtLabel(g.adapterKind),
      model: fmtLabel(model),
      avgCompletion: fmtAvgDuration(g.avgDurationMs ?? undefined),
      ttft: fmtAvgDuration(g.avgTtftMs ?? undefined),
      decode: fmtRate(g.avgDecodeTps ?? undefined),
      prefill: fmtRate(g.avgPrefillTps ?? undefined),
      samples: samples,
      thin: samples > 0 && samples < LOW_SAMPLE_THRESHOLD,
      counts: `measured rows — completion ${fmtCount(g.durationSamples)}, decode ${fmtCount(
        g.decodeSamples,
      )}, prefill ${fmtCount(g.prefillSamples)}, ttft ${fmtCount(g.ttftSamples)}`,
    };
  });
}

/** SpeedTable is the presentational half, so the cell rules can be tested without a query in flight. */
export function SpeedTable({ rows, truncated = false }: { rows: SpeedRow[]; truncated?: boolean }) {
  return (
    <div className="min-w-0 overflow-x-auto">
      <table className="w-full text-left text-sm" data-testid="speed-table">
        <caption className="sr-only">
          Average completion time, time to first token, and decode / prefill token rates per worker,
          adapter and model for this window, with the number of measured turns behind each figure.
        </caption>
        <thead>
          <tr className="text-[11px] uppercase text-muted-foreground">
            {[
              "Worker",
              "Adapter",
              "Model",
              "Avg completion",
              "TTFT",
              "Decode",
              "Prefill",
              "Samples",
            ].map(
              (h) => (
                <th key={h} scope="col" className="py-1 pr-3 font-medium">
                  {h}
                </th>
              ),
            )}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr
              key={r.key}
              data-testid="speed-row"
              className={cn("border-t border-border/40 align-top", r.thin && "bg-amber-500/5")}
              title={r.counts}
            >
              <td className="py-1 pr-3 font-medium">{r.worker}</td>
              <td className="py-1 pr-3 font-mono text-xs">{r.adapter}</td>
              <td className="py-1 pr-3 font-mono text-xs">{r.model}</td>
              <td className="py-1 pr-3 font-mono text-xs">{r.avgCompletion}</td>
              <td className="py-1 pr-3 font-mono text-xs" data-testid="speed-ttft">
                {r.ttft}
              </td>
              <td className="py-1 pr-3 font-mono text-xs" data-testid="speed-decode">
                {r.decode}
              </td>
              <td className="py-1 pr-3 font-mono text-xs" data-testid="speed-prefill">
                {r.prefill}
              </td>
              <td
                className="py-1 font-mono text-xs"
                data-testid="speed-samples"
                title={
                  r.thin
                    ? `fewer than ${LOW_SAMPLE_THRESHOLD} measured turns — indicative only`
                    : undefined
                }
              >
                {/* The count is the honesty of the row: an average without it is a claim the data
                    cannot support, so it is never omitted, only styled when thin. */}
                <span className={cn(r.thin && "text-amber-600 dark:text-amber-400")}>
                  {fmtCount(r.samples)}
                </span>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {truncated && (
        <p className="pt-2 text-xs text-muted-foreground" data-testid="speed-truncated">
          Showing the newest 5,000 turns in this window — widen the range to include more.
        </p>
      )}
    </div>
  );
}

export function SpeedPanel({ filters }: { filters: TelemetryFilters }) {
  const { data, isLoading, error, refetch } = useSpeedSummary({
    projectId: filters.projectId,
    groupBy: SpeedGroupBy.WORKER_ADAPTER_MODEL,
    start: filters.start,
    end: filters.end,
  });

  const rows = useMemo(() => speedRows(data?.groups), [data]);
  const truncated = data?.truncated ?? false;

  const kind = isLoading
    ? "loading"
    : isPermissionDenied(error)
      ? "denied"
      : error
        ? "error"
        : rows.length === 0
          ? "empty"
          : "ready";

  return (
    <TelemetryState
      kind={kind}
      signal="speed data"
      error={error}
      onRetry={refetch}
      hint="Send a few turns to a conversation, or widen the time range."
    >
      <SpeedTable rows={rows} truncated={truncated} />
    </TelemetryState>
  );
}

