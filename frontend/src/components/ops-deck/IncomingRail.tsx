// IncomingRail — what is coming, soonest first.
//
// PRESENTATIONAL ONLY (feature D3, guarded by opsDeckStatic.test.ts): no
// `useStream*`, no `setInterval`, no `refetchInterval`. The look-ahead window is a
// search param the PAGE owns; this rail only reports the current one and asks the
// page to change it.
//
// Kind icons are lucide components, never emoji: emoji render differently on every
// platform and at every theme's font size, which is exactly what a HUD-style rail
// cannot afford.
import { CalendarClock, Hourglass, Repeat } from "lucide-react";
import type { ComponentType } from "react";

import type { OpsIncoming } from "@/api/gen/orchicon/api/v1/workflow_service_pb";
import { cn } from "@/lib/utils";
import { OpsCrumbs } from "./OpsCrumbs";
import { AHEAD_OPTIONS, relativeTime, sortIncoming, type Ahead } from "./opsDeck";

export interface IncomingRailProps {
  incoming: OpsIncoming[];
  ahead: Ahead;
  onAheadChange: (a: Ahead) => void;
  /** Injected so the relative times are deterministic in tests. */
  now: Date;
}

const KIND_ICON: Record<string, ComponentType<{ className?: string }>> = {
  queued: Hourglass,
  scheduled: CalendarClock,
  recurring: Repeat,
};

const KIND_LABEL: Record<string, string> = {
  queued: "queued",
  scheduled: "scheduled",
  recurring: "recurring",
};

const AHEAD_LABEL: Record<Ahead, string> = {
  "6h": "6h",
  "24h": "24h",
  "7d": "7d",
};

export function IncomingRail({ incoming, ahead, onAheadChange, now }: IncomingRailProps) {
  const rows = sortIncoming(incoming);
  return (
    <aside aria-label="Incoming" className="glass-panel rounded-lg border p-3" data-testid="ops-incoming">
      <header className="mb-2 flex items-center justify-between gap-2">
        <h2 className="text-xs font-semibold uppercase tracking-[0.14em] text-muted-foreground">
          Incoming
        </h2>
        <div role="group" aria-label="Look-ahead window" className="flex items-center gap-0.5">
          {AHEAD_OPTIONS.map((opt) => (
            <button
              key={opt}
              type="button"
              onClick={() => onAheadChange(opt)}
              aria-pressed={ahead === opt}
              aria-label={`Look ahead ${opt}`}
              data-testid={`ops-ahead-${opt}`}
              className={cn(
                "rounded px-1.5 py-0.5 font-mono text-[11px] transition-colors",
                "focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring",
                ahead === opt
                  ? "bg-primary text-primary-foreground"
                  : "text-muted-foreground hover:bg-accent/60",
              )}
            >
              {AHEAD_LABEL[opt]}
            </button>
          ))}
        </div>
      </header>

      {rows.length === 0 ? (
        <p className="py-3 text-xs text-muted-foreground">Nothing queued in the next {AHEAD_LABEL[ahead]}.</p>
      ) : (
        <ul className="space-y-2">
          {rows.map((row) => {
            const Icon = KIND_ICON[row.kind] ?? Hourglass;
            return (
              <li
                key={`${row.kind}-${row.workItemId}-${row.at?.seconds ?? 0}`}
                data-testid="ops-incoming-row"
                data-kind={row.kind}
                className="flex items-start gap-2 rounded-md px-1 py-1 hover:bg-accent/40"
              >
                <Icon className="mt-0.5 size-3.5 shrink-0 text-cyan-700 dark:text-cyan-400" />
                <div className="min-w-0 flex-1">
                  <div className="flex items-baseline justify-between gap-2">
                    <span
                      className="font-mono text-[11px] tabular-nums text-muted-foreground"
                      data-testid="ops-incoming-when"
                    >
                      {relativeTime(row.at?.toDate(), now)}
                    </span>
                    <span className="text-[10px] uppercase tracking-wide text-muted-foreground/70">
                      {KIND_LABEL[row.kind] ?? row.kind}
                    </span>
                  </div>
                  <OpsCrumbs crumbs={row.breadcrumb} max={3} className="mt-0.5" />
                  <p className="truncate text-xs text-foreground" title={row.workflowName}>
                    {row.workflowName || "—"}
                  </p>
                  {row.kind === "queued" && row.waitReason ? (
                    <p className="truncate text-[11px] text-muted-foreground" title={row.waitReason}>
                      waiting: {row.waitReason}
                    </p>
                  ) : null}
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </aside>
  );
}
