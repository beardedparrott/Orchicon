// ExecutionSpeedCard — per-execution completion time and decode/prefill speed on the execution page
// (child 3 of speed telemetry, AC1).
//
// TWO FIGURES, TWO SCOPES, BOTH FROM THE SHARED HELPER. "This execution" is GetSpeedSummary scoped to
// the execution id; the worker/model average is the SAME RPC scoped to the execution's worker, grouped
// by worker × adapter × model. Both go through `useSpeedSummary` (src/api/aigateway.ts) and render
// through `SpeedFigure` → `formatSpeedSegments` (src/lib/speed-format.ts) — the same aggregation
// helper and the same formatter the Ask composer, the Telemetry Speed tab and both Ops Deck clients
// use. There is deliberately no second speed calculation anywhere in this file.
//
// THE DEGRADATION STATES ARE THE CRITERION, AND THE FORMATTER OWNS ALL OF THEM:
//   - nothing measured → "speed —" (an em dash, never `0 tok/s`);
//   - partial (an adapter that can time a completion but not a rate, e.g. agy) → only the segments
//     that were measured, the rest absent rather than zeroed;
//   - thin (fewer than 3 samples) → the count is styled and titled as indicative;
//   - loading → "speed …", NOT the unset dash, because a read still in flight is not "no data".

import { useSpeedSummary } from "@/api/aigateway";
import { SpeedGroupBy } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";
import type { SpeedSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";
import { SPEED_LOADING } from "@/lib/speed-format";
import { SpeedFigure } from "@/components/speed/SpeedFigure";

export function ExecutionSpeedCard({
  executionId,
  workerId,
}: {
  executionId?: string;
  workerId?: string;
}) {
  // THIS execution. SpeedGroupBy.ALL folds every row of the scope into one summary — the same fold the
  // Ops Deck snapshot uses, so the two surfaces print the same number for the same execution.
  const own = useSpeedSummary({
    executionId: executionId ?? "",
    groupBy: SpeedGroupBy.ALL,
  });
  // THE WORKER/MODEL AVERAGE for the worker that ran this execution. Scoped by worker id, so it is the
  // worker's figure rather than the whole tenant's; it still needs an execution context to be
  // meaningful, which is why it is shown as a labelled second row and not folded into the first.
  const worker = useSpeedSummary(
    {
      workerId: workerId ?? "",
      groupBy: SpeedGroupBy.WORKER_ADAPTER_MODEL,
    },
    // An execution with no worker id has no worker scope to resolve, so the read is NOT issued at all
    // rather than issued with an empty scope that would answer with the whole tenant's average.
    Boolean(workerId),
  );

  const loading = own.isPending && !own.data;

  return (
    <div
      data-testid="execution-speed-card"
      className="mt-3 border-t pt-2"
      aria-busy={loading || undefined}
    >
      <div className="text-xs font-medium text-muted-foreground">Speed</div>

      {loading ? (
        <div className="mt-1 font-mono text-[11px] text-muted-foreground">
          {SPEED_LOADING}
        </div>
      ) : (
        <>
          <div className="mt-1 flex min-w-0 flex-wrap items-baseline gap-x-2 font-mono text-[11px] text-muted-foreground">
            <span className="shrink-0">this execution</span>
            <SpeedFigure
              summary={own.data?.groups?.[0]}
              testId="execution-speed-own"
              title="averaged over this execution's usage rows"
            />
          </div>
          {workerId ? (
            <div className="mt-1 flex min-w-0 flex-wrap items-baseline gap-x-2 font-mono text-[11px] text-muted-foreground">
              <span className="shrink-0">worker avg</span>
              <SpeedFigure
                summary={pickWorkerModel(worker.data?.groups)}
                testId="execution-speed-worker"
                title="this worker × adapter × model, across all its executions"
              />
            </div>
          ) : null}
        </>
      )}
    </div>
  );
}

/**
 * pickWorkerModel chooses the row a worker-scoped read should show: the first group is the one the
 * server ordered by recency of use, which is the execution's own adapter × model in every case the
 * server can attribute it. A read that returns nothing renders unset — never a fabricated 0.
 */
function pickWorkerModel(
  groups?: SpeedSummary[] | undefined,
): SpeedSummary | undefined {
  return groups && groups.length > 0 ? groups[0] : undefined;
}
