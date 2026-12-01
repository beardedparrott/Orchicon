// RunLane — one live run, rendered as a HUD lane.
//
// PRESENTATIONAL ONLY (feature D3, guarded by opsDeckStatic.test.ts): no
// `useStream*`, no `setInterval`, no `refetchInterval`. The lane renders the
// snapshot it was handed; the page's single snapshot query is what makes it live.
// The one thing a lane owns is its own OPEN MODAL (HeadsUpExpandedModal), which is
// mounted only while a bead is clicked and holds the only per-step stream.
//
// What a lane shows, top to bottom:
//   - project accent bar (deterministic per project id — see projectAccent)
//   - breadcrumb: project › … › work item (`OpsCrumbs`)
//   - bead chain in DAG/queue order (● done · ◉ running · ○ upcoming · ✕ failed ·
//     ◈ approval · ⏸ paused), the running bead gently pulsing unless the operator
//     asked for reduced motion
//   - active worker chip `name vN` + ExecStatusBadge + LiveDuration
//   - the "doing now" line (active[].lastActivity) and cost/tokens
//   - a blockage pill when the run is blocked
//   - actions: Pause/Resume · Message · Expand · Open run
import { ArrowUpRight, MessageSquare, Pause, Play, X } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { useState } from "react";

import type {
  OpsActiveExecution,
  OpsLane,
} from "@/api/gen/orchicon/api/v1/workflow_service_pb";
import { ExecStatusBadge } from "@/components/workflow-runs/status";
import { Button } from "@/components/ui/button";
import { LiveDuration } from "@/components/ui/live-duration";
import { cn } from "@/lib/utils";
import { OpsCrumbs } from "./OpsCrumbs";
import {
  beadGlyph,
  execStatusNum,
  projectAccent,
  sortedBeads,
} from "./opsDeck";
import { LaneExpanded } from "./LaneExpanded";

export interface RunLaneProps {
  lane: OpsLane;
  /** True when this lane is the keyboard focus (`j`/`k`). */
  focused: boolean;
  /** True when the lane's signature changed since the previous snapshot. */
  changed: boolean;
  reducedMotion: boolean;
  /** Inline HeadsUpGrid expanded for this lane. */
  expanded: boolean;
  onFocus: () => void;
  onToggleExpand: () => void;
  onMessage: () => void;
  onPauseResume: () => void;
  /** Pause/resume is a confirmation action; the page owns the confirm dialog. */
  busy?: boolean;
  /** Disabled reason for Message, or null when a live execution exists. */
  messageDisabledReason: string | null;
  /**
   * LIVE "doing now" text for this lane's active execution, from the page's single
   * OpsPulse stream — the activity line the worker is producing THIS second.
   *
   * The lane does not subscribe for it (opsDeckStatic.test.ts guarantees that); the
   * page owns the one stream and hands each lane its own slice. Empty/undefined
   * falls back to the snapshot's `lastActivity`, which is ≤5 s stale and only the
   * last DURABLE text block — the reason this prop exists.
   */
  liveActivity?: string;
}

export function RunLane({
  lane,
  focused,
  changed,
  reducedMotion,
  expanded,
  onFocus,
  onToggleExpand,
  onMessage,
  onPauseResume,
  busy,
  messageDisabledReason,
  liveActivity,
}: RunLaneProps) {
  const run = lane.run;
  const runId = run?.id ?? "";
  const [openStepId, setOpenStepId] = useState<string | undefined>(undefined);
  const beads = sortedBeads(lane.steps);
  const active = lane.active[0];
  const paused = run?.status === 6; // WorkflowRunStatus.PAUSED
  const accent = projectAccent(lane.projectId || "");
  // The live pulse wins when it has text for this execution; the snapshot is the
  // fallback, not the other way round — a pulse is fresher by construction.
  const doingNow = liveActivity && liveActivity !== "" ? liveActivity : active?.lastActivity || "";

  return (
    <li
      data-testid="ops-lane"
      data-run-id={runId}
      data-project-id={lane.projectId}
      tabIndex={focused ? 0 : -1}
      aria-current={focused ? "true" : undefined}
      onFocus={onFocus}
      onClick={onFocus}
      className={cn(
        "glass-panel group relative flex gap-3 overflow-hidden rounded-lg border p-3 transition-colors",
        focused && "ring-2 ring-primary/70 ring-offset-1 ring-offset-background",
        changed && !reducedMotion && "ops-lane-changed",
        lane.blockageKind !== "" && "border-amber-500/40",
      )}
    >
      {/* Project accent bar — colour is a stable hash of the project id, documented
          on projectAccent; it is the operator's visual index of "which project". */}
      <span aria-hidden="true" className={cn("w-1 shrink-0 self-stretch rounded-full", accent)} />

      <div className="min-w-0 flex-1 space-y-1.5">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <OpsCrumbs
            crumbs={lane.breadcrumb}
            fallback={<span className="text-xs text-muted-foreground">{lane.projectName || "Unfiled"}</span>}
          />
          <span className="shrink-0 text-[11px] font-medium uppercase tracking-[0.12em] text-muted-foreground">
            {lane.workflowName}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
          <ol aria-label="Step beads" className="flex items-center gap-0.5">
            {beads.map((b) => {
              const g = beadGlyph(b.status, b.loopOutcome);
              const running = b.status === 3;
              return (
                <li key={b.stepId}>
                  {running && active ? (
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation();
                        setOpenStepId(b.stepId);
                      }}
                      title={`${b.name} — ${g.label} (click to open)`}
                      aria-label={`Open running step ${b.name}`}
                      className={cn(
                        "rounded px-0.5 text-sm leading-none focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring",
                        g.tone,
                        !reducedMotion && "ops-running-glow ops-bead-pulse",
                      )}
                    >
                      {g.glyph}
                    </button>
                  ) : (
                    <span
                      title={`${b.name} — ${g.label}`}
                      aria-label={`${b.name}: ${g.label}`}
                      className={cn("px-0.5 text-sm leading-none", g.tone)}
                    >
                      {g.glyph}
                    </span>
                  )}
                </li>
              );
            })}
          </ol>

          {active ? <WorkerChip active={active} /> : null}

          <span className="font-mono text-[11px] tabular-nums text-muted-foreground">
            ${Number(lane.costUsd ?? 0).toFixed(2)} · {Number(lane.totalTokens ?? 0).toLocaleString()} tok
          </span>

          {lane.blockageKind !== "" ? (
            <span
              data-testid="ops-blockage-pill"
              className="rounded-full border border-amber-500/50 bg-amber-500/10 px-2 py-0.5 text-[11px] text-amber-800 dark:text-amber-300"
            >
              {lane.blockageKind.replace(/_/g, " ")}
              {lane.blockageDetail ? ` — ${lane.blockageDetail}` : ""}
            </span>
          ) : null}
        </div>

        {doingNow ? (
          <p className="truncate text-xs text-muted-foreground" title={doingNow} data-testid="ops-doing-now">
            <span className="text-muted-foreground/70">doing now:</span> {doingNow}
          </p>
        ) : null}

        <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
          <Button
            size="sm"
            variant="ghost"
            onClick={(e) => {
              e.stopPropagation();
              onPauseResume();
            }}
            disabled={busy || !runId}
            aria-label={paused ? `Resume run ${runId}` : `Pause run ${runId}`}
            data-testid="ops-lane-pause"
          >
            {paused ? <Play className="size-3.5" /> : <Pause className="size-3.5" />}
            {paused ? "Resume" : "Pause"}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            onClick={(e) => {
              e.stopPropagation();
              onMessage();
            }}
            disabled={messageDisabledReason !== null}
            title={messageDisabledReason ?? "Message the active worker"}
            aria-label={`Message the worker on run ${runId}`}
            data-testid="ops-lane-message"
          >
            <MessageSquare className="size-3.5" />
            Message
          </Button>
          <Button
            size="sm"
            variant="ghost"
            onClick={(e) => {
              e.stopPropagation();
              onToggleExpand();
            }}
            aria-expanded={expanded}
            aria-label={expanded ? `Collapse run ${runId}` : `Expand run ${runId}`}
            data-testid="ops-lane-expand"
          >
            {expanded ? <X className="size-3.5" /> : <ArrowUpRight className="size-3.5" />}
            {expanded ? "Collapse" : "Expand"}
          </Button>
          <Button size="sm" variant="ghost" asChild aria-label={`Open run ${runId}`}>
            <Link
              to="/workflows/$id/runs/$runId"
              params={{ id: run?.workflowId ?? "", runId }}
              data-testid="ops-lane-open"
            >
              Open run
            </Link>
          </Button>
        </div>

        {/* Fetched only while expanded: a collapsed lane costs no extra query. */}
        {expanded && runId ? <LaneExpanded lane={lane} runId={runId} openStepId={openStepId} onOpenStep={setOpenStepId} /> : null}
      </div>
    </li>
  );
}

function WorkerChip({ active }: { active: OpsActiveExecution }) {
  const statusNum = execStatusNum(active.status);
  return (
    <span className="flex items-center gap-1.5" data-testid="ops-worker-chip">
      <span className="rounded-full border bg-background/60 px-2 py-0.5 font-mono text-[11px]">
        {active.workerName || "unknown worker"}
        {active.workerVersion > 0 ? ` v${active.workerVersion}` : ""}
      </span>
      <ExecStatusBadge status={statusNum} />
      {active.startedAt ? (
        <span className="font-mono text-[11px] tabular-nums text-muted-foreground">
          <LiveDuration startedAt={active.startedAt} />
        </span>
      ) : null}
    </span>
  );
}
