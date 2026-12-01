// VitalsStrip — the five numbers at the top of the Ops Deck, plus a token sparkline.
//
// PRESENTATIONAL ONLY (feature D3, guarded by opsDeckStatic.test.ts): no
// `useStream*`, no `setInterval`, no `refetchInterval`. Every value arrives as a
// prop from the page's ONE snapshot; this component is a readout, not a source.
//
// Clicking a count narrows the lanes to that metric (`onFilter`) — the filter is
// page state, so the same click also explains itself when a lane list is short.
import { ArrowDownRight, ArrowUpRight } from "lucide-react";

import type { OpsVitals } from "@/api/gen/orchicon/api/v1/workflow_service_pb";
import { cn } from "@/lib/utils";
import { sparklinePoints, type LaneFilter } from "./opsDeck";

export interface VitalsStripProps {
  vitals: OpsVitals | undefined;
  /** Raw token buckets, oldest-first, for the sparkline (OpsVitals.tokensPerBucket). */
  tokenBuckets: number[];
  filter: LaneFilter;
  onFilter: (f: LaneFilter) => void;
  /** True when the operator asked for less motion (no transitions, no glow). */
  reducedMotion: boolean;
}

interface MetricProps {
  label: string;
  value: string;
  /** Which lane filter this count selects; omitted when the metric filters nothing. */
  filter?: LaneFilter;
  active?: boolean;
  onFilter: (f: LaneFilter) => void;
  tone?: string;
  testId: string;
  children?: React.ReactNode;
}

function Metric({ label, value, filter, active, onFilter, tone, testId, children }: MetricProps) {
  const inner = (
    <>
      <span className="text-[10px] font-medium uppercase tracking-[0.14em] text-muted-foreground">
        {label}
      </span>
      <span
        className={cn(
          "font-mono text-xl tabular-nums leading-tight",
          tone ?? "text-foreground",
        )}
      >
        {value}
      </span>
      {children}
    </>
  );
  if (!filter) {
    return (
      <div className="flex flex-col gap-1 px-3 py-2" data-testid={testId}>
        {inner}
      </div>
    );
  }
  return (
    <button
      type="button"
      onClick={() => onFilter(active ? "all" : filter)}
      aria-pressed={active}
      aria-label={`Filter lanes: ${label}`}
      data-testid={testId}
      className={cn(
        "flex flex-col items-start gap-1 rounded-md px-3 py-2 text-left transition-colors hover:bg-accent/60",
        "focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring",
        active && "bg-accent/70 ring-1 ring-inset ring-primary/40",
      )}
    >
      {inner}
    </button>
  );
}

export function VitalsStrip({
  vitals,
  tokenBuckets,
  filter,
  onFilter,
  reducedMotion,
}: VitalsStripProps) {
  const runs = vitals?.liveRuns ?? 0;
  const workers = vitals?.executingWorkers ?? 0;
  const queued = vitals?.queued ?? 0;
  const needs = vitals?.needsAttention ?? 0;
  const costLastHour = Number(vitals?.spendUsdLastHour ?? 0);

  return (
    <section
      aria-label="Operations vitals"
      className="glass-panel flex flex-wrap items-stretch gap-1 rounded-lg border p-1"
      data-testid="ops-vitals"
    >
      <Metric testId="vital-live-runs" label="Live runs" value={String(runs)} filter="working" active={filter === "working"} onFilter={onFilter} />
      <Metric testId="vital-workers" label="Workers" value={String(workers)} onFilter={onFilter} />
      <Metric testId="vital-queued" label="Queued" value={String(queued)} onFilter={onFilter} tone="text-sky-700 dark:text-sky-400" />
      <Metric
        testId="vital-needs-you"
        label="Needs you"
        value={String(needs)}
        filter="needs"
        active={filter === "needs"}
        onFilter={onFilter}
        tone={needs > 0 ? "text-amber-700 dark:text-amber-400" : "text-foreground"}
      />
      <Metric
        testId="vital-cost"
        label="Spend · last 60 min"
        value={`$${costLastHour.toFixed(2)}`}
        onFilter={onFilter}
      />
      <div className="flex flex-1 items-center justify-end gap-2 px-3 py-2">
        <span className="text-[10px] font-medium uppercase tracking-[0.14em] text-muted-foreground">
          Tokens · last 60 min
        </span>
        <Sparkline values={tokenBuckets} reducedMotion={reducedMotion} />
      </div>
    </section>
  );
}

function Sparkline({ values, reducedMotion }: { values: number[]; reducedMotion: boolean }) {
  const total = values.reduce((a, b) => a + b, 0);
  const points = sparklinePoints(values, 120, 24);
  const last = values[values.length - 1] ?? 0;
  const prev = values[values.length - 2] ?? 0;
  const rising = last > prev;
  return (
    <div className="flex items-center gap-1.5" data-testid="vital-token-sparkline">
      <svg
        role="img"
        aria-label={`Token usage across the last ${values.length} buckets`}
        viewBox="0 0 120 24"
        width="120"
        height="24"
        className={cn("text-primary", reducedMotion ? "" : "transition-opacity")}
        preserveAspectRatio="none"
      >
        <polyline
          points={points}
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinejoin="round"
          strokeLinecap="round"
          vectorEffect="non-scaling-stroke"
        />
      </svg>
      <span className="font-mono text-[11px] tabular-nums text-muted-foreground" title={`${total} tokens total`}>
        {total.toLocaleString()}
      </span>
      {rising ? (
        <ArrowUpRight aria-label="rising" className="size-3 text-amber-600 dark:text-amber-400" />
      ) : (
        <ArrowDownRight aria-label="falling" className="size-3 text-muted-foreground" />
      )}
    </div>
  );
}
