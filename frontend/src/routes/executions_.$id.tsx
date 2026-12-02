// Execution detail page — the live execution view (docs/10, docs/07
// §3.8, docs/04 §4). Streams telemetry/tool-call/health events in real
// time, provides manual controls (pause/resume/cancel), and
// shows Tier 2 per-tool-call approval requests (docs/05 §7.1).
//
// Layout: a two-column workspace on lg+ — the chat-style runtime session
// on the left, a context sidebar on the right (OpenChamber-style:
// context % bar, message counts, last assistant message, raw event
// timeline). Stacks to a single column on mobile. The legacy admin-panel
// stack of cards was replaced because it buried the live session under
// metadata — the new layout makes the live chat the primary surface
// and the context sidebar the secondary reference.
import { createRoute, useNavigate } from "@tanstack/react-router";
import { useCallback, useEffect, useRef, useState } from "react";
import { Pause, Play, Square, Trash2, ArrowLeft, PanelLeft, PanelLeftClose, PanelRight, PanelRightClose } from "lucide-react";

import {
  useGetExecution,
  useStreamExecutionEvents,
  usePauseExecution,
  useResumeExecution,
  useCancelExecution,
  useDeleteExecution,
  useListPendingApprovals,
  useApproveToolCall,
} from "@/api/executions";
import { executionKeys } from "@/api/executions";
import { useGetUsage } from "@/api/aigateway";
import { usageKeys } from "@/api/aigateway";
import { useGetWorkItem } from "@/api/workItems";
import { useDebouncedInvalidation } from "@/lib/useDebouncedInvalidation";
import { executionStreamEnabled } from "@/lib/debouncedInvalidation";
import type { StreamStatus } from "@/api/useStream";
import { Markdown } from "@/components/markdown";
import { isNoticeMessage, stripNoticePrefix } from "@/lib/verifyNotice";
import { SessionChatPane } from "@/components/executions/SessionChatPane";
import { WorkerSummaryCard } from "@/components/executions/WorkerSummaryCard";
import { ExecutionContextSidebar } from "@/components/executions/ExecutionContextSidebar";
import { DiffSidebar, type DiffTab } from "@/components/diffs/DiffSidebar";
import {
  FILE_RAIL_ARIA_KEYSHORTCUTS,
  FILE_RAIL_CHORD_HINT,
  FileRail,
  isFileRailChord,
  type FileRailTab,
} from "@/components/files";
import { usePersistentState } from "@/lib/diff/usePersistentState";
import { RAIL_DEFAULT_WIDTH } from "@/lib/diff/railResize";
import { PrLinkChip } from "@/components/work-items/work-item-card";
import { worktreeTileItems } from "@/components/WorktreeTiles";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { isTerminalExecutionStatus } from "@/lib/pr";
import { Route as rootRoute } from "@/routes/__root";

export const Route = createRoute({
  getParentRoute: () => rootRoute,
  path: "/executions/$id",
  component: ExecutionDetailPage,
});

function ExecutionDetailPage() {
  const { id } = Route.useParams();

  // Stream status is mirrored into state so useGetExecution's pollMs can
  // depend on it (the stream hook itself needs isTerminal from exec, which
  // comes from useGetExecution — a cross-hook cycle broken by this state).
  // Declared before useGetExecution so its pollMs option can read it.
  const [streamStatus, setStreamStatus] = useState<StreamStatus>("idle");

  const { data: exec, isLoading, error } = useGetExecution(id, {
    // Pause the 1s detail poll while the event stream is healthy in this
    // tab — the stream is the liveness source then, and the poll's HTTP
    // slot is freed for the heavy transcript fetch. Resumes automatically
    // when the stream drops (closed/error/reconnecting).
    pollMs: streamStatus === "open" ? 0 : 1_000,
  });
  const { data: usage } = useGetUsage({ executionId: id });
  // The bound work item's declared context window (adapter parity): a
  // native-engine execution's model may not appear in opencode model
  // discovery (custom local providers), so the sidebar's window resolver
  // gets an explicit fallback from the work item that scheduled this run.
  const { data: workItem } = useGetWorkItem(exec?.taskId ?? "");
  const declaredContextWindow =
    workItem?.contextWindow && Number(workItem.contextWindow) > 0
      ? Number(workItem.contextWindow)
      : undefined;
  const pauseExec = usePauseExecution();
  const resumeExec = useResumeExecution();
  const cancelExec = useCancelExecution();
  const deleteExec = useDeleteExecution();

  const navigate = useNavigate();

  // Diff sidebar state — persisted per execution so it survives navigation
  // within the session (per acceptance criteria). Closed is the default for
  // first-time users (usePersistentState reads the localStorage default).
  const [diffOpen, setDiffOpen] = usePersistentState(`execution:${id}:open`, false);
  const [diffTab, setDiffTab] = usePersistentState<DiffTab>(`execution:${id}:tab`, "diff");
  const [diffPath, setDiffPath] = usePersistentState(`execution:${id}:selectedPath`, "");
  // Rail width — persisted per EXECUTION (its own key, so two execution pages
  // and the Ask page cannot overwrite each other's width). `diffRowRef` is the
  // flex row the rail is the first child of; the rail clamps against that row's
  // measured width so the chat column beside it is never squeezed out.
  const [railWidth, setRailWidth] = usePersistentState<number>(
    `execution:${id}:railWidth`,
    RAIL_DEFAULT_WIDTH,
  );
  const diffRowRef = useRef<HTMLDivElement>(null);
  const toggleDiffSidebar = useCallback(() => {
    setDiffOpen((prev) => !prev);
  }, [setDiffOpen]);

  // File rail — the right-side file browser, under the SAME per-execution
  // namespacing as the diff rail but its own keys, so two execution pages (and
  // the Ask page) can never overwrite each other's open/tab/path/width.
  const [fileOpen, setFileOpen] = usePersistentState(`execution:${id}:fileOpen`, false);
  const [fileTab, setFileTab] = usePersistentState<FileRailTab>(`execution:${id}:fileTab`, "tree");
  const [filePath, setFilePath] = usePersistentState(`execution:${id}:fileSelectedPath`, "");
  const [fileRailWidth, setFileRailWidth] = usePersistentState<number>(
    `execution:${id}:fileRailWidth`,
    RAIL_DEFAULT_WIDTH,
  );
  // THE EXECUTION'S OWN PROJECT (`WorkerExecution.project_id`). "" while the
  // detail query is still loading and for a run whose project is unset — the
  // graceful fallback: the toggle is disabled, the chord is a no-op, and the
  // persisted `fileOpen` is held so the rail appears once a project resolves.
  const fileProjectId = exec?.projectId ?? "";
  // FileRail's root listing polls every 5 s with no enabled flag, so it is
  // mounted only while it can actually be shown (not merely "open").
  const fileVisible = fileOpen && !!fileProjectId;
  const toggleFileRail = useCallback(() => {
    if (!fileProjectId) return;
    setFileOpen((prev) => !prev);
  }, [fileProjectId, setFileOpen]);

  // MOD+SHIFT+E TOGGLES THE FILE RAIL — the same chord and the same predicate as
  // the Ask page (see `components/files/fileRailChord.ts` for the collision
  // audit: not Mod+F, not Escape, never a bare printable key). This effect sits
  // ABOVE the page's loading/error early returns so the hook order is stable.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented || !isFileRailChord(e)) return;
      e.preventDefault();
      toggleFileRail();
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [toggleFileRail]);

  // Live event stream (docs/10 §4). Subscribes to
  // StreamExecutionEvents filtered to this execution. onEvent
  // invalidates the detail query so the sidebar's status/cost/duration
  // refreshes as the adapter reports, AND the session transcript so the
  // chat shows the newest recorded parts (including the final message once
  // the execution completes and the runner flushes the transcript), AND
  // the usage records so the Context card + token bars go live too (their
  // query has no refetch interval of its own — it would otherwise sit
  // stale until a manual refresh).
  //
  // Invalidations are coalesced behind a trailing debounce so a
  // token-frequency burst collapses to one batch (not N synchronous
  // refetches that saturate the per-origin HTTP/1.1 connection budget),
  // and the stream is gated by liveness so terminal executions never hold
  // a connection.
  // THE SESSION KEY IS DELIBERATELY ABSENT from this burst.
  //
  // It used to be invalidated here, and that single entry is what took the plane down on a
  // live run: `session` is the FULL transcript (limit=10000 — 399 kB on a real 175k-part
  // execution), it is a SHARED query key, and this fires on every event burst (a 500 ms
  // trailing debounce). So for the whole length of a run every mounted consumer of that key
  // — the context sidebar, and every Heads-Up tile that used to read it — re-fetched the
  // largest response in the app, twice a second. The API saturated, the SPA chunk queued
  // behind it, and the page hung until the run went terminal and the burst stopped, which is
  // exactly the "hangs and then frees up on its own" the operator reported.
  //
  // Nothing here needs it refreshed on this cadence: a live execution's text arrives on the
  // event stream (which is what `events` below feeds the transcript view), the durable
  // transcript has its OWN lightweight tail poll (useGetExecutionTodos, 2s), and the chat
  // pane refetches explicitly when it sends. A caller that genuinely wants the whole
  // transcript on demand still gets it — that is what the hook is for; it just is not
  // dragged along by a token-frequency burst any more.
  const scheduleInvalidation = useDebouncedInvalidation([
    executionKeys.detail(id),
    executionKeys.todos(id),
    usageKeys.records(undefined, id),
  ]);
  // Liveness gate: terminal executions (7/8/9/10) never hold a stream
  // connection. Computed from the fetched exec (may be undefined while
  // loading — the gate then stays closed until data arrives).
  const isTerminal =
    exec?.status === 7 ||
    exec?.status === 8 ||
    exec?.status === 9 ||
    exec?.status === 10;
  const { events, status } = useStreamExecutionEvents({
    executionId: id,
    enabled: executionStreamEnabled(id, isTerminal),
    onEvent: scheduleInvalidation,
  });
  useEffect(() => setStreamStatus(status), [status]);

  // Tier 2 pending approvals (docs/05 §7.1) — skip 5s polling on terminal executions.
  const { data: pendingApprovals } = useListPendingApprovals(id, { enabled: !isTerminal });

  if (isLoading) {
    return (
      <div className="flex h-64 items-center justify-center text-sm text-muted-foreground">
        Loading…
      </div>
    );
  }
  if (error) {
    return (
      <p className="text-sm text-destructive">
        Failed to load execution: {String(error)}
      </p>
    );
  }
  if (!exec) return null;

  const isRunning = exec.status === 2 || exec.status === 3;
  const isPaused = exec.status === 6;
  const isFailed = exec.status === 10 || exec.status === 8;
  return (
    <div className="space-y-4">
      {/* Compact top action bar — back to list, ID, status pill,
          and the lifecycle actions (pause/resume/cancel/
          delete) as icon buttons. On phones the icon-only buttons
          collapse into a wrap-friendly row; on desktop they sit in
          a single line. */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex min-w-0 items-center gap-2">
          <Button
            variant="ghost"
            size="sm"
            onClick={() => navigate({ to: "/executions" })}
            className="shrink-0"
          >
            <ArrowLeft aria-hidden="true" className="h-4 w-4" />
            <span className="ml-1 hidden sm:inline">Back</span>
          </Button>
          <Button
            variant="ghost"
            size="sm"
            onClick={toggleDiffSidebar}
            className="shrink-0"
            aria-expanded={diffOpen}
            aria-label="Toggle diff sidebar"
            data-testid="execution-diff-sidebar-trigger"
          >
            {diffOpen ? (
              <PanelLeftClose aria-hidden="true" className="h-4 w-4" />
            ) : (
              <PanelLeft aria-hidden="true" className="h-4 w-4" />
            )}
            <span className="ml-1 hidden sm:inline">Diff</span>
          </Button>
          {/* The file rail's toggle, beside the diff rail's. Disabled rather than
              hidden when the execution has no project, so the affordance stays
              discoverable and its title says what is missing. */}
          <Button
            variant="ghost"
            size="sm"
            onClick={toggleFileRail}
            disabled={!fileProjectId}
            className="shrink-0"
            aria-expanded={fileVisible}
            aria-label="Toggle file rail"
            aria-keyshortcuts={FILE_RAIL_ARIA_KEYSHORTCUTS}
            title={
              fileProjectId
                ? `Files (${FILE_RAIL_CHORD_HINT})`
                : "No project for this execution"
            }
            data-testid="execution-file-rail-trigger"
          >
            {fileVisible ? (
              <PanelRightClose aria-hidden="true" className="h-4 w-4" />
            ) : (
              <PanelRight aria-hidden="true" className="h-4 w-4" />
            )}
            <span className="ml-1 hidden sm:inline">Files</span>
          </Button>
          <h1 className="text-base font-semibold tracking-tight sm:text-lg">
            Execution
          </h1>
          <span className="hidden truncate font-mono text-xs text-muted-foreground sm:inline">
            {exec.id}
          </span>
          <ExecutionLiveBadge status={exec.status} isLive={status === "open"} />
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {isRunning && (
            <IconAction
              icon={Pause}
              label="Pause"
              onClick={() => pauseExec.mutate(id)}
              disabled={pauseExec.isPending}
            />
          )}
          {isPaused && (
            <IconAction
              icon={Play}
              label="Resume"
              onClick={() => resumeExec.mutate(id)}
              disabled={resumeExec.isPending}
            />
          )}
          {!isTerminal && (
            <IconAction
              icon={Square}
              label="Cancel"
              variant="destructive"
              onClick={() => cancelExec.mutate({ id })}
              disabled={cancelExec.isPending}
            />
          )}
          <IconAction
            icon={Trash2}
            label="Delete"
            variant="outline"
            onClick={() => {
              if (
                window.confirm(
                  "Delete this execution? It will be force-stopped if running.",
                )
              ) {
                deleteExec.mutate(id, {
                  onSuccess: () => navigate({ to: "/executions" }),
                });
              }
            }}
            disabled={deleteExec.isPending}
          />
        </div>
      </div>

      {/* Two-column workspace: live chat on the left, context sidebar
          on the right. Stacks on screens narrower than lg. */}
      <div className="grid gap-4 lg:grid-cols-[1fr_320px]">
        <div className="space-y-4 min-w-0">
          {/* Left diff rail — slide-out file-edit + diff side-by-side view.
              Rendered as a flex sibling so the live session chat stays fully
              visible and interactive alongside it (chat column is flex-1
              min-w-0). Distinct from ExecutionContextSidebar on the right.

              THE ROW IS AUTO-HEIGHT ON PURPOSE, and the custom property is what
              gives the file rail a definite height on it: this row's ancestors are all
              auto-height (no `h-dvh` here, unlike the Ask page), so a percentage
              height on the rail would resolve against an indefinite parent and the
              rail's full tree would define the row. The property mirrors
              SessionChatPane's own budget — `h-[calc(100vh-260px)]` with
              `min-h-[420px]` (SessionChatPane.tsx:868) — so the rail beside it is
              exactly as tall as the transcript pane and its tree scrolls inside
              that height. The row itself stays auto-height with NO overflow, so the
              transcript keeps its single scroller (SessionChatPane's own) and the
              chat column never grows a second one. */}
          <div ref={diffRowRef} className="flex items-stretch min-h-0 gap-3 min-w-0 [--file-rail-height:max(420px,calc(100dvh_-_260px))]">
            <DiffSidebar
              open={diffOpen}
              onClose={() => setDiffOpen(false)}
              ownerKind="execution"
              ownerId={exec.id}
              isLive={isRunning}
              title="Diff"
              tab={diffTab}
              onTabChange={setDiffTab}
              selectedPath={diffPath}
              onSelectPath={setDiffPath}
              containerRef={diffRowRef}
              width={railWidth}
              onWidthChange={setRailWidth}
              // The file rail's stored width whenever it is open inline beside
              // this rail: the shared two-rail clamp needs both widths to keep
              // the chat column between them at MIN_CHAT_WIDTH.
              pairedWidth={fileVisible ? fileRailWidth : null}
            />
            <div className="flex flex-1 min-w-0 flex-col space-y-4">
          {/* Failure card: pulled out of the sidebar so the operator
              sees the error first when something breaks.

              A NOTICE IS NOT A FAILURE. The verification notice ("the platform could not confirm this step
              mechanically…") rides the SAME error_message slot as a real failure — that is deliberate on the
              server side, where it is advisory — but rendering it under a red ERROR heading tells the operator
              something failed on a step that SUCCEEDED. The platform already marks advisory text with the
              notice prefix; this renders it as what it is. */}
          {exec.errorMessage && (
            isNoticeMessage(exec.errorMessage) ? (
              <div role="status" className="rounded-xl border border-sky-500/40 bg-sky-50 p-4 dark:bg-sky-950/20">
                <div className="mb-1 text-xs font-semibold uppercase tracking-wider text-sky-700 dark:text-sky-300">
                  Note
                </div>
                <Markdown className="text-sm text-sky-900/90 dark:text-sky-100/90">
                  {stripNoticePrefix(exec.errorMessage)}
                </Markdown>
              </div>
            ) : (
              <div className="rounded-xl border border-destructive/50 bg-destructive/10 p-4">
                <div className="mb-1 text-xs font-semibold uppercase tracking-wider text-destructive">
                  Error
                </div>
                <Markdown className="text-destructive">{exec.errorMessage}</Markdown>
              </div>
            )
          )}
          {isFailed && !exec.errorMessage && (
            <div className="rounded-xl border border-destructive/50 bg-destructive/10 p-4 text-sm italic text-muted-foreground">
              Execution failed with no additional details.
            </div>
          )}

          {/* Tier 2 pending approval requests (docs/05 §7.1) */}
          {pendingApprovals && pendingApprovals.length > 0 && (
            <ApprovalDialog approvals={pendingApprovals} />
          )}

          {/* Worker summary — first-class at-a-glance verification that the
              worker passed its ORCHICON WORKER SUMMARY. Rendered ABOVE the
              session panes so it shows regardless of whether the event
              stream or session transcript is present (a native-bridge run
              has Conversation == [] and sparse events, so the summary would
              otherwise sit unseen in Output). */}
          <WorkerSummaryCard output={exec.output} />

          {/* Live chat — the primary surface (Ask-Orchicon-grade session
              view; user messages right, assistant left, composer that
              nudges the live session without creating work). */}
          <SessionChatPane
            executionId={exec.id}
            events={events}
            streamStatus={status}
            storedOutput={exec.output}
            workerName={exec.workerName || exec.workerId}
            systemPrompt={exec.systemPrompt}
            isRunning={isRunning}
            isTerminal={isTerminal}
          />

          {/* Execution context — kept as a footer card with the
              structured metadata (worker, adapter, task, workflow)
              since that data doesn't fit naturally in the sidebar. */}
          <ExecutionContextFooter exec={exec} />
            </div>
            {/* Right file rail — the chat column's NEXT sibling (so its
                previousElementSibling is the chat), sharing `diffRowRef` with the
                diff rail. Each rail passes the other's width, so the shared
                two-rail clamp keeps the chat column at MIN_CHAT_WIDTH. */}
            {fileVisible && (
              <FileRail
                projectId={fileProjectId}
                open={fileVisible}
                onClose={() => setFileOpen(false)}
                tab={fileTab}
                onTabChange={setFileTab}
                selectedPath={filePath}
                onSelectPath={setFilePath}
                side="right"
                containerRef={diffRowRef}
                width={fileRailWidth}
                onWidthChange={setFileRailWidth}
                pairedWidth={diffOpen ? railWidth : null}
              />
            )}
          </div>
        </div>

        <ExecutionContextSidebar
          exec={exec}
          events={events}
          usage={usage ?? []}
          contextWindow={declaredContextWindow}
          streamStatus={status}
          executionId={exec.id}
        />
      </div>
    </div>
  );
}

function IconAction({
  icon: Icon,
  label,
  onClick,
  disabled,
  variant = "outline",
}: {
  icon: typeof Pause;
  label: string;
  onClick: () => void;
  disabled?: boolean;
  variant?: "outline" | "destructive";
}) {
  return (
    <Button
      variant={variant}
      size="sm"
      onClick={onClick}
      disabled={disabled}
      title={label}
      aria-label={label}
      className="gap-1"
    >
      <Icon className="h-4 w-4" />
      <span className="hidden sm:inline">{label}</span>
    </Button>
  );
}

function ExecutionLiveBadge({
  status,
  isLive,
}: {
  status: number;
  isLive: boolean;
}) {
  const labels: Record<number, string> = {
    1: "Dispatching",
    2: "Running",
    3: "Healthy",
    4: "Stalled",
    5: "Unhealthy",
    6: "Terminating",
    7: "Terminated",
    8: "Failed to start",
    9: "Succeeded",
    10: "Failed",
  };
  const styles: Record<number, string> = {
    1: "bg-blue-100 text-blue-800 dark:bg-blue-950 dark:text-blue-200",
    2: "bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-200",
    3: "bg-emerald-100 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-200",
    4: "bg-yellow-100 text-yellow-800 dark:bg-yellow-950 dark:text-yellow-200",
    5: "bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200",
    6: "bg-orange-100 text-orange-800 dark:bg-orange-950 dark:text-orange-200",
    7: "bg-zinc-100 text-zinc-800 dark:bg-zinc-900 dark:text-zinc-200",
    8: "bg-red-200 text-red-900 dark:bg-red-900 dark:text-red-200",
    9: "bg-emerald-100 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-200",
    10: "bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200",
  };
  const showPulse = isLive && (status === 2 || status === 3);
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 rounded-full px-2 py-0.5 text-xs font-medium",
        styles[status] ?? "bg-muted text-muted-foreground",
      )}
    >
      <span
        className={cn(
          "inline-block h-1.5 w-1.5 rounded-full",
          showPulse ? "bg-emerald-500 animate-pulse" : "bg-current",
        )}
      />
      {labels[status] ?? "unknown"}
    </span>
  );
}

function ExecutionContextFooter({
  exec,
}: {
  exec: import("@/api/gen/orchicon/api/v1/execution_pb").WorkerExecution;
}) {
  const items = [
    {
      label: "Worker",
      value: `${exec.workerName || exec.workerId} v${exec.workerVersion}${exec.iteration > 0 ? ` (loop #${exec.iteration})` : ""}`,
    },
    { label: "Adapter", value: exec.adapterId || "—" },
    { label: "Task", value: exec.taskId },
    {
      label: "Workflow",
      value: exec.workflowRunId
        ? `${exec.workflowName || exec.workflowRunId}${exec.workflowStepId ? ` · step ${exec.workflowStepId}` : ""}`
        : "—",
    },
    ...worktreeTileItems(exec.worktreeStatus, exec.worktreeBranch, exec.worktreePath),
  ];
  return (
    <div className="rounded-2xl glass-panel p-4">
      <div className="mb-3 flex items-center justify-between gap-2">
        <h3 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
          Execution context
        </h3>
        <span className="flex shrink-0 items-center gap-2">
          <PrLinkChip
            run={{
              prUrl: exec.prUrl || undefined,
              prState: exec.prState || undefined,
              completed: isTerminalExecutionStatus(exec.status),
            }}
          />
          <span className="font-mono text-[10px] text-muted-foreground/70 sm:hidden">
            {exec.id}
          </span>
        </span>
      </div>
      <dl className="grid grid-cols-1 gap-3 text-sm sm:grid-cols-2">
        {items.map((item) => (
          <div key={item.label}>
            <dt className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
              {item.label}
            </dt>
            <dd className="mt-0.5 break-all font-mono text-xs">{item.value}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

// ApprovalDialog renders pending Tier 2 tool-call approval requests
// (docs/05 §7.1, docs/07 §3.8). The human approves or denies each
// request; the decision is routed to the adapter via the Execute
// bistream.
function ApprovalDialog({
  approvals,
}: {
  approvals: import("@/api/gen/orchicon/api/v1/execution_pb").ApprovalRequest[];
}) {
  const approveToolCall = useApproveToolCall();
  return (
    <div className="rounded-xl border border-amber-300 bg-amber-50 p-4 dark:bg-amber-950/30">
      <div className="mb-1 text-xs font-semibold uppercase tracking-wider text-amber-800 dark:text-amber-200">
        Pending Tool-Call Approvals
      </div>
      <p className="mb-3 text-xs text-amber-700 dark:text-amber-300">
        Tier 2 per-tool-call gating (docs/05 §7.1). The worker's
        gated_tools requires human approval for these calls.
      </p>
      <div className="space-y-2">
        {approvals.map((req) => (
          <div
            key={req.requestId}
            className="rounded-md border border-amber-200 bg-amber-100/40 p-3 dark:border-amber-800 dark:bg-amber-950/40"
          >
            <div className="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between">
              <div className="min-w-0 flex-1">
                <p className="text-sm font-medium">{req.toolCategory}</p>
                {req.detail && req.detail.length > 0 && (
                  <pre className="mt-1 max-h-32 overflow-auto rounded bg-background/60 p-2 text-xs">
                    {formatPayload(req.detail)}
                  </pre>
                )}
              </div>
              <div className="flex shrink-0 gap-2">
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() =>
                    approveToolCall.mutate({
                      requestId: req.requestId,
                      approved: true,
                    })
                  }
                  disabled={approveToolCall.isPending}
                >
                  Approve
                </Button>
                <Button
                  size="sm"
                  variant="destructive"
                  onClick={() =>
                    approveToolCall.mutate({
                      requestId: req.requestId,
                      approved: false,
                    })
                  }
                  disabled={approveToolCall.isPending}
                >
                  Deny
                </Button>
              </div>
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

function formatPayload(data: Uint8Array): string {
  try {
    const text = new TextDecoder().decode(data);
    try {
      return JSON.stringify(JSON.parse(text), null, 2);
    } catch {
      return text;
    }
  } catch {
    return `${data.length} bytes`;
  }
}