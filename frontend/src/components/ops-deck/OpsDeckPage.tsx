// OpsDeckPage — the tenant-wide live-operations view (feature: Ops Deck, child 2).
//
// THIS PAGE OWNS ALL OF THE PAGE'S LIVENESS, and that is a deliberate budget
// (feature D3):
//   - ONE snapshot query (`useGetOpsSnapshot`, 5 s poll) — the page's only poll;
//   - ONE tenant-wide workflow-event stream (`useStreamWorkflowEvents` with no
//     workflowId/workflowRunId scope — the request fields are optional scopes), whose
//     events are coalesced into a DEBOUNCED invalidation of the snapshot key, so a
//     burst of step transitions collapses to one refetch;
//   - ONE tenant-wide OpsPulse stream (`useStreamOpsPulse`, feature D4) — the live
//     "doing now" feed. The server coalesces it to at most one pulse per execution
//     per second, and this page coalesces again to at most one store flush per
//     500 ms, so a text-chunk firehose never becomes a render. Its store is held in
//     a ref + a throttled state bump; terminal pulses feed the SAME debounced
//     invalidation as the workflow events;
//   - the lane's own HeadsUpExpandedModal, which is mounted only while a bead is open.
// Every lane/rail/queue/vitals component below is presentational, and
// opsDeckStatic.test.ts fails if anyone gives one of them a timer or a stream.
//
// LAYOUT: vitals strip on top; lanes (main) + incoming rail (right, collapsing below
// under `lg`); the needs-you band at the BOTTOM — moved to the TOP only when a row
// reaches severity 3, i.e. when something is waiting on the operator right now
// (attentionOnTop, documented in opsDeck.ts).
//
// STATES, all required by the feature: loading (skeleton lanes), empty, error (with
// the last good snapshot kept and a stale-since chip), truncated, permission-denied,
// nothing-needs-you, and the populated default.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { Link, useNavigate } from "@tanstack/react-router";

import { useApproveStep } from "@/api/approvals";
import {
  useApproveToolCall,
  useCancelExecution,
  useReleaseStuckExecutions,
  useSendExecutionMessage,
  useStreamOpsPulse,
} from "@/api/executions";
import { useListProjects } from "@/api/projects";
import { useStreamWorkflowEvents } from "@/api/workflowEvents";
import {
  useGetOpsSnapshot,
  usePauseWorkflowRun,
  useResumeWorkflowRun,
  workflowKeys,
} from "@/api/workflows";
import { useDebouncedInvalidation } from "@/lib/useDebouncedInvalidation";
import { usePrefersReducedMotion } from "@/lib/usePrefersReducedMotion";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { AttentionQueue, rowKey } from "./AttentionQueue";
import { ConfirmDialog } from "./ConfirmDialog";
import { IncomingRail } from "./IncomingRail";
import { MessageWorkerDialog } from "./MessageWorkerDialog";
import { RunLane } from "./RunLane";
import { VitalsStrip } from "./VitalsStrip";
import {
  attentionOnTop,
  filterLanes,
  laneSignature,
  opsKeyAction,
  quickLookOpen,
  pendingStepApprovalFor,
  AHEAD_SECONDS,
  type Ahead,
  type LaneFilter,
  type OpsDeckSearch,
} from "./opsDeck";
import type { OpsLane } from "@/api/gen/orchicon/api/v1/workflow_service_pb";

export interface OpsDeckPageProps {
  search: OpsDeckSearch;
  /** Writes the validated search params back to the URL (the route owns that). */
  onSearchChange: (next: Partial<OpsDeckSearch>) => void;
}

export function OpsDeckPage({ search, onSearchChange }: OpsDeckPageProps) {
  const reducedMotion = usePrefersReducedMotion();
  const lookaheadSeconds = AHEAD_SECONDS[search.ahead];

  const snapshotQuery = useGetOpsSnapshot({
    projectId: search.project,
    lookaheadSeconds,
  });
  const snapshot = snapshotQuery.data;

  // --- live invalidation (the page's ONE event stream) -----------------------
  const scheduleSnapshotInvalidation = useDebouncedInvalidation([workflowKeys.opsSnapshotAll()], 400);
  useStreamWorkflowEvents({
    // Tenant-wide: both scopes are left empty on purpose (workflow_service.proto
    // documents them as optional filters), so one stream feeds the whole page.
    onEvent: scheduleSnapshotInvalidation,
  });

  // --- live "doing now" (the page's ONE OpsPulse stream) ---------------------
  // Mounted ONCE here, never per lane: the server sends one coalesced batch for
  // every execution in the tenant, so N lanes cost one stream, not N. The latest
  // pulse per execution lives in a ref inside the hook; the state bump below is
  // what makes React re-read it, and it is throttled by the hook (≤2/s) — a
  // per-pulse render would put the firehose straight into the render loop, which
  // is the Heads-Up-grid failure this feature exists to avoid repeating.
  const pulse = useStreamOpsPulse({
    enabled:
      snapshotQuery.isSuccess ||
      snapshotQuery.isLoading ||
      snapshotQuery.isError,
    // A finished execution is worth one snapshot refetch — the lane disappears,
    // the run's status changes — and it rides the same debounce as the workflow
    // events so a wave of completions costs one request, not one each.
    onTerminal: scheduleSnapshotInvalidation,
  });
  // Read the pulse store through one helper so the render below cannot forget
  // `pulse.version` (the re-read trigger) — a lane reading `getLatest` without
  // it would show the activity text it had on its FIRST render and never update.
  const liveActivityFor = useCallback(
    (lane: OpsLane) => {
      const execID = lane.active[0]?.executionId;
      if (!execID) return "";
      void pulse.version;
      return pulse.getLatest(execID)?.activity ?? "";
    },
    [pulse],
  );
  // The pulse's richer state for the same execution: its last few text lines and the
  // tool it is in now (see doingNow in opsDeck.ts). Same version-read rule as above.
  const livePulseFor = useCallback(
    (lane: OpsLane): { lines: string[]; tool: string } => {
      const execID = lane.active[0]?.executionId;
      if (!execID) return { lines: [], tool: "" };
      void pulse.version;
      const p = pulse.getLatest(execID);
      return { lines: p?.recentText ?? [], tool: p?.currentTool ?? "" };
    },
    [pulse],
  );

  // --- filter / expansion / dialog state -------------------------------------
  const [filter, setFilter] = useState<LaneFilter>("all");
  const [expandedRunId, setExpandedRunId] = useState<string | undefined>(undefined);
  const [focusIndex, setFocusIndex] = useState(0);
  const [messageRunId, setMessageRunId] = useState<string | undefined>(undefined);
  const [confirm, setConfirm] = useState<ConfirmRequest | null>(null);
  const [pendingRow, setPendingRow] = useState<string | undefined>(undefined);

  // --- last good snapshot, for the error state -------------------------------
  // React Query drops `data` on a refetch error only when the query has never
  // succeeded, so `snapshot` is already the last good one; we only need the moment
  // it was generated to say HOW stale it is.
  const lastGoodAt = useRef<Date | undefined>(undefined);
  if (snapshot?.generatedAt) lastGoodAt.current = snapshot.generatedAt.toDate();

  // --- change flashes --------------------------------------------------------
  const [changedRunIds, setChangedRunIds] = useState<Set<string>>(new Set());
  const prevSignatures = useRef<Map<string, string>>(new Map());
  // STABLE EMPTY DEFAULTS. `snapshot?.lanes ?? []` would allocate a fresh array on
  // every render, so the effect below would re-run every render, set state, render
  // again — an infinite loop that looks exactly like a hung test. Memoising on the
  // snapshot field keeps the identity stable across renders that did not refetch.
  const lanes = useMemo(() => snapshot?.lanes ?? [], [snapshot?.lanes]);
  const attention = useMemo(() => snapshot?.attention ?? [], [snapshot?.attention]);
  const incoming = useMemo(() => snapshot?.incoming ?? [], [snapshot?.incoming]);
  useEffect(() => {
    const prev = prevSignatures.current;
    const next = new Map<string, string>();
    const changed = new Set<string>();
    for (const lane of lanes) {
      const id = lane.run?.id ?? "";
      const sig = laneSignature(lane);
      next.set(id, sig);
      const before = prev.get(id);
      if (before !== undefined && before !== sig) changed.add(id);
    }
    prevSignatures.current = next;
    // Only allocate new state when something actually changed — otherwise every
    // snapshot tick would re-render every lane for no visual reason.
    setChangedRunIds((prevSet) =>
      prevSet.size === 0 && changed.size === 0 ? prevSet : changed,
    );
  }, [lanes]);

  // --- lane list -------------------------------------------------------------
  const visibleLanes = useMemo(
    () => filterLanes(lanes, filter, attention),
    [lanes, filter, attention],
  );
  useEffect(() => {
    if (focusIndex >= visibleLanes.length) setFocusIndex(Math.max(0, visibleLanes.length - 1));
  }, [visibleLanes.length, focusIndex]);

  const focusedLane = visibleLanes[focusIndex];
  const focusedRunId = focusedLane?.run?.id ?? "";

  // --- mutations -------------------------------------------------------------
  const pauseRun = usePauseWorkflowRun();
  const resumeRun = useResumeWorkflowRun();
  const approveStep = useApproveStep();
  const approveTool = useApproveToolCall();
  const cancelExecution = useCancelExecution();
  const releaseStuck = useReleaseStuckExecutions();
  const sendMessage = useSendExecutionMessage();

  const togglePauseResume = useCallback(
    (lane: typeof focusedLane) => {
      const run = lane?.run;
      if (!run?.id) return;
      setConfirm({
        kind: "pause-resume",
        runId: run.id,
        paused: run.status === 6,
        title: run.status === 6 ? "Resume this run?" : "Pause this run?",
        body:
          run.status === 6
            ? "The run continues from where it stopped."
            : "Running steps stop at their next checkpoint until you resume.",
        confirmLabel: run.status === 6 ? "Resume" : "Pause",
      });
    },
    [],
  );

  const requestReleaseStuck = useCallback((row: { projectId: string; workflowRunId: string; kind: string; stepRunId?: string; toolApprovalId?: string; executionId?: string; severity?: number; detail?: string }) => {
    setConfirm({
      kind: "release-stuck",
      projectId: row.projectId,
      title: "Release stuck executions?",
      body: "Stuck executions in this project that fail their liveness probe are released. Executions that are genuinely alive are left alone.",
      confirmLabel: "Release",
      row: row as never,
    });
  }, []);

  const runConfirm = useCallback(() => {
    const c = confirm;
    if (!c) return;
    if (c.kind === "pause-resume") {
      if (c.paused) resumeRun.mutate({ runId: c.runId });
      else pauseRun.mutate({ runId: c.runId });
      setConfirm(null);
      return;
    }
    if (c.kind === "release-stuck") {
      setPendingRow(rowKey(c.row));
      releaseStuck.mutate(
        { projectId: c.projectId, reason: "operator released stuck executions from the Ops Deck" },
        { onSettled: () => setPendingRow(undefined) },
      );
      setConfirm(null);
      return;
    }
    if (c.kind === "cancel-execution") {
      setPendingRow(c.rowKey);
      cancelExecution.mutate(
        { id: c.executionId, reason: "operator cancelled from the Ops Deck" },
        { onSettled: () => setPendingRow(undefined) },
      );
      setConfirm(null);
      return;
    }
    if (c.kind === "approve-step") {
      setPendingRow(c.rowKey);
      approveStep.mutate(
        {
          stepRunId: c.stepRunId,
          approved: true,
          reason: "approved from the Ops Deck",
          reviewedBy: "operator",
        },
        { onSettled: () => setPendingRow(undefined) },
      );
      setConfirm(null);
      return;
    }
  }, [confirm, pauseRun, resumeRun, releaseStuck, cancelExecution, approveStep]);

  const decideStep = useCallback(
    (row: { stepRunId: string; kind: string; workflowRunId: string; projectId: string }, approved: boolean) => {
      const key = rowKey(row as never);
      if (!approved) {
        // Rejections are NOT confirmations - they are the operator saying no, which
        // must never be one click away from a mis-focus.
        setPendingRow(key);
        approveStep.mutate(
          { stepRunId: row.stepRunId, approved: false, reason: "rejected from the Ops Deck", reviewedBy: "operator" },
          { onSettled: () => setPendingRow(undefined) },
        );
        return;
      }
      setConfirm({
        kind: "approve-step",
        stepRunId: row.stepRunId,
        rowKey: key,
        title: "Approve this step?",
        body: "The run continues past the approval gate.",
        confirmLabel: "Approve",
      });
    },
    [approveStep],
  );

  const decideTool = useCallback(
    (row: { toolApprovalId: string }, approved: boolean) => {
      approveTool.mutate({ requestId: row.toolApprovalId, approved, reason: approved ? "" : "denied from the Ops Deck" });
    },
    [approveTool],
  );

  const requestCancelExecution = useCallback(
    (row: { executionId: string; kind: string; workflowRunId: string; projectId: string; stepRunId: string; toolApprovalId: string }) => {
      setConfirm({
        kind: "cancel-execution",
        executionId: row.executionId,
        rowKey: rowKey(row as never),
        title: "Cancel this execution?",
        body: "The worker is stopped and its step is marked failed.",
        confirmLabel: "Cancel execution",
        destructive: true,
      });
    },
    [],
  );

  const openMessage = useCallback((lane: typeof focusedLane) => {
    const exec = lane?.active[0];
    if (!exec?.executionId) return;
    setMessageRunId(lane?.run?.id);
  }, []);

  const sendMessageNow = useCallback(
    (message: string) => {
      const lane = lanes.find((l) => l.run?.id === messageRunId);
      const exec = lane?.active[0];
      if (!exec?.executionId) return;
      sendMessage.mutate(
        { executionId: exec.executionId, message },
        { onSuccess: () => setMessageRunId(undefined) },
      );
    },
    [lanes, messageRunId, sendMessage],
  );

  // --- keyboard --------------------------------------------------------------
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const action = opsKeyAction(e);
      if (!action) return;
      // A live popup owns the keyboard outright (it closes itself on Escape).
      if (quickLookOpen(typeof document === "undefined" ? undefined : document)) return;
      if (action === "escape") {
        if (confirm) setConfirm(null);
        else if (messageRunId) setMessageRunId(undefined);
        else setExpandedRunId(undefined);
        return;
      }
      // A dialog owns the keyboard while it is open: only Escape passes through.
      if (confirm || messageRunId) return;
      if (action === "next") {
        e.preventDefault();
        setFocusIndex((i) => Math.min(i + 1, Math.max(0, visibleLanes.length - 1)));
      } else if (action === "prev") {
        e.preventDefault();
        setFocusIndex((i) => Math.max(0, i - 1));
      } else if (action === "toggle") {
        if (!focusedRunId) return;
        e.preventDefault();
        setExpandedRunId((cur) => (cur === focusedRunId ? undefined : focusedRunId));
      } else if (action === "open") {
        if (!focusedLane?.run) return;
        navigateRun(focusedLane.run.workflowId, focusedRunId);
      } else if (action === "approve") {
        const row = pendingStepApprovalFor(focusedRunId, attention);
        if (row) decideStep(row as never, true);
      } else if (action === "message") {
        if (focusedLane) openMessage(focusedLane);
      } else if (action === "pause") {
        togglePauseResume(focusedLane);
      } else if (action === "filter") {
        const order: LaneFilter[] = ["all", "working", "needs"];
        setFilter(order[(order.indexOf(filter) + 1) % order.length]);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [
    confirm,
    messageRunId,
    visibleLanes.length,
    focusedRunId,
    focusedLane,
    attention,
    filter,
    decideStep,
    openMessage,
    togglePauseResume,
  ]);

  const navigate = useNavigate();
  const navigateRun = useCallback(
    (workflowId: string, runId: string) => {
      navigate({ to: "/workflows/$id/runs/$runId", params: { id: workflowId, runId } });
    },
    [navigate],
  );

  // --- derived copy ----------------------------------------------------------
  const permissionDenied =
    snapshotQuery.error instanceof ConnectError && snapshotQuery.error.code === Code.PermissionDenied;
  const errored = snapshotQuery.isError && !permissionDenied;
  const loading = snapshotQuery.isLoading && !snapshot;
  const staleSince = errored && lastGoodAt.current ? formatClock(lastGoodAt.current) : null;

  return (
    <div className="ops-deck-grid space-y-3 p-4" data-testid="ops-deck-page">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="text-lg font-semibold tracking-tight">Ops Deck</h1>
          <p className="text-xs text-muted-foreground">
            Every live run, who is working it, what is coming, and what needs you.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <ProjectFilter
            projectId={search.project}
            onChange={(id) => onSearchChange({ project: id })}
          />
          {staleSince ? (
            <span
              data-testid="ops-stale-chip"
              className="rounded-full border border-amber-500/50 bg-amber-500/10 px-2 py-0.5 font-mono text-[11px] text-amber-800 dark:text-amber-300"
            >
              stale since {staleSince}
            </span>
          ) : null}
        </div>
      </header>

      {permissionDenied ? (
        <p
          data-testid="ops-permission-denied"
          className="glass-panel rounded-lg border border-rose-500/40 p-4 text-sm"
        >
          You need <span className="font-mono">workflow:read</span> to view the Ops Deck.
        </p>
      ) : null}

      {errored ? (
        <div
          data-testid="ops-error"
          className="glass-panel flex flex-wrap items-center gap-2 rounded-lg border border-rose-500/40 p-3 text-sm"
        >
          <span className="text-rose-700 dark:text-rose-300">
            {snapshotQuery.error instanceof Error ? snapshotQuery.error.message : "Could not load the Ops Deck."}
          </span>
          <Button size="sm" variant="ghost" onClick={() => void snapshotQuery.refetch()} aria-label="Retry loading the Ops Deck">
            Retry
          </Button>
          {staleSince ? (
            <span className="text-xs text-muted-foreground">showing the last good snapshot</span>
          ) : null}
        </div>
      ) : null}

      <VitalsStrip
        vitals={snapshot?.vitals}
        tokenBuckets={(snapshot?.vitals?.tokensPerBucket ?? []).map(Number)}
        filter={filter}
        onFilter={setFilter}
        reducedMotion={reducedMotion}
      />

      {snapshot?.truncated ? (
        <p
          data-testid="ops-truncated"
          className="rounded-md border border-amber-500/40 bg-amber-500/10 px-2 py-1 text-xs text-amber-800 dark:text-amber-300"
        >
          Showing first 200 — filter by project.
        </p>
      ) : null}

      <div className="grid grid-cols-1 gap-3 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="space-y-3">
          {attentionOnTop(attention) ? (
            <AttentionQueue
              attention={attention}
              onApproveStep={(row, ok) => decideStep(row as never, ok)}
              onApproveTool={(row, ok) => decideTool(row as never, ok)}
              onCancelExecution={(row) => requestCancelExecution(row as never)}
              onReleaseStuck={(row) => requestReleaseStuck(row as never)}
              pendingRowKey={pendingRow}
            />
          ) : null}

          {loading ? (
            <LoadingLanes />
          ) : visibleLanes.length === 0 ? (
            <EmptyState
              nextIncoming={incoming[0]}
              ahead={search.ahead}
              filtered={filter !== "all" || search.project !== ""}
              onClearFilter={() => {
                setFilter("all");
                onSearchChange({ project: "" });
              }}
            />
          ) : (
            <ul aria-label="Live runs" className="space-y-2" data-testid="ops-lanes">
              {visibleLanes.map((lane, i) => {
                const runId = lane.run?.id ?? "";
                const exec = lane.active[0];
                return (
                  <RunLane
                    key={runId || `lane-${i}`}
                    lane={lane}
                    focused={i === focusIndex}
                    changed={changedRunIds.has(runId)}
                    reducedMotion={reducedMotion}
                    expanded={expandedRunId === runId}
                    onFocus={() => setFocusIndex(i)}
                    onToggleExpand={() => setExpandedRunId((cur) => (cur === runId ? undefined : runId))}
                    onMessage={() => openMessage(lane)}
                    onPauseResume={() => togglePauseResume(lane)}
                    busy={pauseRun.isPending || resumeRun.isPending}
                    messageDisabledReason={
                      exec?.executionId ? null : "No active execution to message on this run."
                    }
                    liveActivity={liveActivityFor(lane)}
                    liveLines={livePulseFor(lane).lines}
                    liveTool={livePulseFor(lane).tool}
                  />
                );
              })}
            </ul>
          )}

          {!attentionOnTop(attention) ? (
            <AttentionQueue
              attention={attention}
              onApproveStep={(row, ok) => decideStep(row as never, ok)}
              onApproveTool={(row, ok) => decideTool(row as never, ok)}
              onCancelExecution={(row) => requestCancelExecution(row as never)}
              onReleaseStuck={(row) => requestReleaseStuck(row as never)}
              pendingRowKey={pendingRow}
            />
          ) : null}
        </div>

        <IncomingRail
          incoming={incoming}
          ahead={search.ahead}
          onAheadChange={(a: Ahead) => onSearchChange({ ahead: a })}
          now={new Date()}
        />
      </div>

      <MessageWorkerDialog
        open={messageRunId !== undefined}
        runId={messageRunId ?? ""}
        workerName={lanes.find((l) => l.run?.id === messageRunId)?.active[0]?.workerName ?? ""}
        onClose={() => setMessageRunId(undefined)}
        onSend={sendMessageNow}
        busy={sendMessage.isPending}
        error={sendMessage.error instanceof Error ? sendMessage.error.message : null}
      />

      <ConfirmDialog
        open={confirm !== null}
        title={confirm?.title ?? ""}
        body={confirm?.body}
        confirmLabel={confirm?.confirmLabel}
        destructive={confirm?.destructive}
        busy={
          pauseRun.isPending ||
          resumeRun.isPending ||
          approveStep.isPending ||
          releaseStuck.isPending ||
          cancelExecution.isPending
        }
        onConfirm={runConfirm}
        onCancel={() => setConfirm(null)}
      />
    </div>
  );
}

// --- small pieces -----------------------------------------------------------

interface ConfirmBase {
  title: string;
  body: string;
  confirmLabel: string;
  /** Destructive confirmations (cancel an execution) render in the danger tone. */
  destructive?: boolean;
}

// One request shape per confirmation, discriminated by `kind`. Every variant keeps
// the EXACT arguments its RPC needs, so the confirm handler never has to re-derive
// an id from a rendered row.
type ConfirmRequest =
  | (ConfirmBase & { kind: "pause-resume"; runId: string; paused: boolean })
  | (ConfirmBase & { kind: "approve-step"; stepRunId: string; rowKey: string })
  | (ConfirmBase & { kind: "release-stuck"; projectId: string; row: never })
  | (ConfirmBase & { kind: "cancel-execution"; executionId: string; rowKey: string });

function LoadingLanes() {
  return (
    <ul aria-label="Loading live runs" aria-busy="true" className="space-y-2" data-testid="ops-loading">
      {[0, 1, 2].map((i) => (
        <li key={i} className="glass-panel animate-pulse rounded-lg border p-3">
          <div className="mb-2 h-3 w-1/3 rounded bg-muted" />
          <div className="mb-2 h-3 w-2/3 rounded bg-muted" />
          <div className="h-3 w-1/2 rounded bg-muted" />
        </li>
      ))}
    </ul>
  );
}

function EmptyState({
  nextIncoming,
  ahead,
  filtered,
  onClearFilter,
}: {
  nextIncoming: { workflowName: string } | undefined;
  ahead: string;
  filtered: boolean;
  onClearFilter: () => void;
}) {
  return (
    <div data-testid="ops-empty" className="glass-panel rounded-lg border p-6 text-center">
      <p className="text-sm font-medium">Nothing in flight.</p>
      {nextIncoming ? (
        <p className="mt-1 text-xs text-muted-foreground">
          Next up in the {ahead} look-ahead: {nextIncoming.workflowName || "a workflow"}.
        </p>
      ) : (
        <p className="mt-1 text-xs text-muted-foreground">
          <Link to="/work-items" className="underline" data-testid="ops-empty-work-items">
            Browse Work Items
          </Link>
        </p>
      )}
      {filtered ? (
        <Button size="sm" variant="ghost" className="mt-2" onClick={onClearFilter} aria-label="Clear filters">
          Clear filters
        </Button>
      ) : null}
    </div>
  );
}

function ProjectFilter({ projectId, onChange }: { projectId: string; onChange: (id: string) => void }) {
  const { data: projects } = useListProjects();
  return (
    <label className="flex items-center gap-1.5 text-xs text-muted-foreground">
      Project
      <select
        value={projectId}
        onChange={(e) => onChange(e.target.value)}
        aria-label="Filter by project"
        data-testid="ops-project-filter"
        className={cn(
          "rounded-md border bg-background px-2 py-1 text-xs",
          "focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring",
        )}
      >
        <option value="">All projects</option>
        {(projects ?? []).map((p) => (
          <option key={p.id} value={p.id}>
            {p.name}
          </option>
        ))}
      </select>
    </label>
  );
}

function formatClock(d: Date): string {
  return d.toLocaleTimeString(undefined, { hour12: false });
}
