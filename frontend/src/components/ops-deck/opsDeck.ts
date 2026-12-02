// opsDeck.ts — the pure, React-free helpers behind the Ops Deck page.
//
// EVERYTHING HERE IS PURE so it can be unit-tested in the node environment with no
// DOM and no network. The components import from this file instead of growing
// inline copies of the same ordering/formatting logic, which is what keeps the
// page's behaviour testable and the lane/rail/queue components presentational.
//
// LIVENESS RULE (feature D3, guarded by opsDeckStatic.test.ts): nothing in this
// file — and nothing in VitalsStrip / RunLane / IncomingRail / AttentionQueue —
// polls. The page owns the one snapshot query and the one event stream.
import type {
  OpsAttention,
  OpsCrumb,
  OpsIncoming,
  OpsLane,
  OpsStepBead,
} from "@/api/gen/orchicon/api/v1/workflow_service_pb";

import { WorkerExecution } from "@/api/gen/orchicon/api/v1/execution_pb";
import {
  EXEC_STATUS_LABELS,
  STEP_KIND_LABELS,
  type HeadsUpTileData,
} from "@/components/workflow-runs/headsUp";

// --- look-ahead window ------------------------------------------------------

export type Ahead = "6h" | "24h" | "7d";

/** The look-ahead window in seconds, as the RPC's int64 field expects. */
export const AHEAD_SECONDS: Record<Ahead, number> = {
  "6h": 21_600,
  "24h": 86_400,
  "7d": 604_800,
};

export const AHEAD_OPTIONS: Ahead[] = ["6h", "24h", "7d"];

/**
 * parseAheadParam coerces one raw search-param value to a known window.
 *
 * It accepts ONLY an exact match, and everything else — undefined, an array, a
 * number, "7D", " 7d" — falls back to the 24 h default. That is the same
 * coercion `parseViewParam` (workflow-runs/headsUp.ts:23) applies to the
 * heads-up view param: a URL the operator hand-edited must never break the page.
 */
export function parseAheadParam(v: unknown): Ahead {
  return v === "6h" || v === "7d" ? v : "24h";
}

/** The validated shape of this page's search params. */
export interface OpsDeckSearch {
  project: string;
  ahead: Ahead;
}

/** parseOpsDeckSearch validates the raw search object; garbage defaults. */
export function parseOpsDeckSearch(s: Record<string, unknown>): OpsDeckSearch {
  return {
    project: typeof s.project === "string" ? s.project : "",
    ahead: parseAheadParam(s.ahead),
  };
}

// --- time -------------------------------------------------------------------

/**
 * relativeTime renders an incoming item's moment as a compact relative time.
 *
 * "now" covers anything at or before the present (an item that just became due
 * reads better as "now" than as "-1m"), then +Nm under an hour, +Nh under 48
 * hours, and +Nd beyond that — floored, so "+3d" never rounds up into a claim
 * the schedule does not make.
 */
export function relativeTime(at: Date | undefined, now: Date): string {
  if (!at) return "now";
  const deltaMs = at.getTime() - now.getTime();
  const sec = Math.floor(deltaMs / 1000);
  if (sec <= 60) return "now";
  const min = Math.floor(sec / 60);
  if (min < 60) return `+${min}m`;
  const hours = Math.floor(min / 60);
  if (hours < 48) return `+${hours}h`;
  return `+${Math.floor(hours / 24)}d`;
}

/** sortIncoming orders rows soonest-first defensively (the server already does). */
export function sortIncoming(rows: OpsIncoming[]): OpsIncoming[] {
  return [...rows].sort((a, b) => (a.at?.toDate().getTime() ?? 0) - (b.at?.toDate().getTime() ?? 0));
}

/** sortedBeads orders a lane's beads by the workflow's queue (DAG) index. */
export function sortedBeads(steps: OpsStepBead[]): OpsStepBead[] {
  return [...steps].sort((a, b) => a.queueIndex - b.queueIndex);
}

// --- beads ------------------------------------------------------------------

export interface BeadGlyph {
  glyph: string;
  label: string;
  tone: string;
}

// StepRunStatus (workflow_pb.ts): 1 pending, 2 ready, 3 running, 4 succeeded,
// 5 failed, 6 skipped, 7 blocked, 8 approval_pending.
const BEAD_GLYPHS: Record<number, BeadGlyph> = {
  4: { glyph: "●", label: "done", tone: "text-emerald-600 dark:text-emerald-400" },
  3: { glyph: "◉", label: "running", tone: "text-primary" },
  1: { glyph: "○", label: "upcoming", tone: "text-muted-foreground" },
  2: { glyph: "○", label: "upcoming", tone: "text-muted-foreground" },
  5: { glyph: "✕", label: "failed", tone: "text-rose-600 dark:text-rose-400" },
  8: { glyph: "◈", label: "approval", tone: "text-amber-600 dark:text-amber-400" },
  7: { glyph: "⏸", label: "paused", tone: "text-amber-600 dark:text-amber-400" },
  6: { glyph: "○", label: "skipped", tone: "text-muted-foreground/60" },
};

/**
 * beadGlyph maps a StepRunStatus number to its glyph, human label and tone.
 *
 * `loopOutcome` is accepted because a loop step's outcome changes what the bead
 * means even when the status is settled (a loop that exhausted its attempts is a
 * failure to the operator, not a success); an unrecognised status degrades to the
 * upcoming bead rather than rendering nothing.
 */
export function beadGlyph(status: number, loopOutcome?: string): BeadGlyph {
  const base = BEAD_GLYPHS[status] ?? BEAD_GLYPHS[1];
  if (loopOutcome && /exhaust|abort|fail/i.test(loopOutcome) && base.glyph === "●") {
    return { ...base, label: `${base.label} (loop ${loopOutcome})` };
  }
  return base;
}

// --- executions -------------------------------------------------------------

// EXEC_STATUS_LABELS (workflow-runs/headsUp.ts:79) maps NUMBER -> name. The snapshot's
// OpsActiveExecution.status is the DB string (internal/workflow/ops_assembly.go), while
// ExecStatusBadge takes the number, so the UI has to invert that table in one place.
const EXEC_STATUS_BY_LABEL: Record<string, number> = Object.fromEntries(
  Object.entries(EXEC_STATUS_LABELS).map(([num, label]) => [label, Number(num)]),
);

/** execStatusNum maps an execution status string back to its enum number. */
export function execStatusNum(s: string): number {
  return EXEC_STATUS_BY_LABEL[s] ?? 0;
}

// --- breadcrumbs ------------------------------------------------------------

export interface CrumbTarget {
  to: "/projects/$id" | "/work-items/$id";
  params: { id: string };
}

/**
 * crumbTo resolves a snapshot crumb to the route it links to.
 *
 * The root crumb is always the project (`kind === "project"`), and every crumb
 * below it — feature, task, sub-task — is a work item, which is why the two
 * routes are the only targets. A crumb with an empty id is still routed: the
 * server sends ids for every entity it emits, and a hover discrepancy would be
 * worse than a 404.
 */
export function crumbTo(c: OpsCrumb): CrumbTarget {
  return c.kind === "project"
    ? { to: "/projects/$id", params: { id: c.id } }
    : { to: "/work-items/$id", params: { id: c.id } };
}

export interface EllipsisCrumb {
  ellipsis: true;
  title: string;
  key: string;
}

export type CrumbSegment = OpsCrumb | EllipsisCrumb;

/**
 * collapseCrumbs shortens a deep breadcrumb so a lane's header stays one line.
 *
 * With more than `max` crumbs it keeps the root (the project — the anchor the
 * operator scans for) and the last `max - 2` (the leaf, which names what is
 * actually running), and replaces everything between with one ellipsis segment
 * carrying the full path in its `title`. Under the limit nothing is dropped.
 */
export function collapseCrumbs(crumbs: OpsCrumb[], max = 3): CrumbSegment[] {
  if (crumbs.length <= max) return crumbs;
  const fullPath = crumbs.map((c) => c.title).join(" › ");
  const tail = crumbs.slice(crumbs.length - (max - 2));
  return [
    crumbs[0],
    { ellipsis: true, title: fullPath, key: `ellipsis-${crumbs[1]?.id ?? ""}` },
    ...tail,
  ];
}

export function isEllipsis(seg: CrumbSegment): seg is EllipsisCrumb {
  return (seg as EllipsisCrumb).ellipsis === true;
}

// --- project accent ---------------------------------------------------------

// A fixed palette of LITERAL Tailwind classes. They must stay literal (no string
// concatenation, no dynamic lookup into a map built from an opaque value) or the
// JIT compiler cannot see them and the accent bar renders transparent. The hues
// are the ones nav-config.ts already uses, so the page introduces no new colour
// vocabulary and works in both themes.
const ACCENT_CLASSES = [
  "bg-cyan-500",
  "bg-indigo-500",
  "bg-emerald-500",
  "bg-amber-500",
  "bg-fuchsia-500",
  "bg-sky-500",
  "bg-rose-500",
  "bg-teal-500",
] as const;

/**
 * projectAccent maps a project id to a stable accent-bar colour class.
 *
 * The mapping is a 32-bit FNV-1a hash of the id modulo the palette length: the
 * same project always gets the same colour, on every load and on every machine,
 * which is what lets the operator learn "cyan is Orchicon" by sight. An empty id
 * (an unfiled run) maps to index 0. Determinism is asserted in opsDeck.test.ts,
 * because a random or index-based colour would defeat the whole point.
 */
export function projectAccent(projectId: string): string {
  if (!projectId) return ACCENT_CLASSES[0];
  let hash = 0x811c9dc5;
  for (let i = 0; i < projectId.length; i++) {
    hash ^= projectId.charCodeAt(i);
    // FNV prime 16777619, kept in 32-bit unsigned range.
    hash = Math.imul(hash, 0x01000193) >>> 0;
  }
  return ACCENT_CLASSES[hash % ACCENT_CLASSES.length];
}

// --- sparkline --------------------------------------------------------------

/**
 * sparklinePoints turns a bucket series into an SVG `<polyline points>` string.
 *
 * `values` is oldest-first (the snapshot's tokens_per_bucket). An all-zero series
 * returns a flat baseline rather than an empty string, so the chart reads as "no
 * spend yet" instead of looking broken, and a single-value series renders at the
 * left edge instead of dividing by zero.
 */
export function sparklinePoints(values: number[], w = 120, h = 24): string {
  if (values.length === 0) return `0,${h} ${w},${h}`;
  const max = Math.max(...values, 0);
  if (max <= 0) return `0,${h} ${w},${h}`;
  const stepX = values.length > 1 ? w / (values.length - 1) : 0;
  return values
    .map((v, i) => `${(i * stepX).toFixed(2)},${(h - (v / max) * h).toFixed(2)}`)
    .join(" ");
}

// --- filtering --------------------------------------------------------------

export type LaneFilter = "all" | "working" | "needs";

/**
 * filterLanes narrows the lanes to the vitals strip's clicked metric.
 *
 * `working` means an execution is live on the lane. `needs` means the lane is
 * blocked (`blockageKind` set, e.g. a failing step) OR some needs-you row points
 * at this run — the same union the "Needs you" count is derived from, so the
 * number in the strip and the number of lanes it reveals agree.
 */
export function filterLanes(
  lanes: OpsLane[],
  filter: LaneFilter,
  attention: OpsAttention[] = [],
): OpsLane[] {
  if (filter === "all") return lanes;
  if (filter === "working") return lanes.filter((l) => l.active.length > 0);
  return lanes.filter(
    (l) =>
      l.blockageKind !== "" ||
      attention.some((a) => a.workflowRunId === l.run?.id),
  );
}

/**
 * attentionOnTop states the needs-you band's ONE placement rule.
 *
 * When any row is severity 3 or higher (the band is shouting: something is
 * waiting on the operator right now) it renders ABOVE the lanes; otherwise it
 * renders BELOW them, where it stays visible without pushing live operations off
 * the first screen. One rule, chosen so the band only ever interrupts the view
 * when the interruption is the point.
 */
export function attentionOnTop(attention: OpsAttention[]): boolean {
  return attention.some((a) => a.severity >= 3);
}

/** pendingStepApprovalFor returns a run's first step-approval row (the `a` key). */
export function pendingStepApprovalFor(
  runId: string,
  attention: OpsAttention[],
): OpsAttention | undefined {
  return attention.find((a) => a.kind === "step_approval" && a.workflowRunId === runId);
}

// --- change detection -------------------------------------------------------

/**
 * laneSignature fingerprints what the operator would visually notice about a
 * lane, so the page can flash exactly the lanes that changed between snapshots.
 *
 * It is deliberately narrow: run status plus every bead's status. Cost and token
 * counters tick constantly and are not "changes" worth a highlight, and including
 * them would flash every lane on every poll.
 */
export function laneSignature(lane: OpsLane): string {
  const statuses = sortedBeads(lane.steps)
    .map((s) => s.status)
    .join(",");
  return `${lane.run?.status ?? 0}|${statuses}`;
}

// --- keyboard ---------------------------------------------------------------

export type OpsKeyAction =
  | "next"
  | "prev"
  | "toggle"
  | "open"
  | "approve"
  | "message"
  | "pause"
  | "filter"
  | "escape"
  | null;

const KEY_ACTIONS: Record<string, OpsKeyAction> = {
  j: "next",
  k: "prev",
  Enter: "toggle",
  o: "open",
  a: "approve",
  m: "message",
  p: "pause",
  f: "filter",
  Escape: "escape",
};

interface KeyEventLike {
  key: string;
  target?: EventTarget | null;
  ctrlKey?: boolean;
  metaKey?: boolean;
  altKey?: boolean;
}

/**
 * opsKeyAction maps a keydown to an Ops Deck action, or null.
 *
 * Bare letters are shortcuts ONLY when the operator is not typing: a key event
 * whose target is an input, textarea, select or contenteditable belongs to that
 * control, and stealing `j`/`a`/`p` there would corrupt the operator's
 * message-to-worker text mid-sentence. Modifier chords are left alone for the
 * browser (Ctrl+P, Cmd+A), for the same reason.
 */
export function opsKeyAction(e: KeyEventLike): OpsKeyAction {
  if (e.ctrlKey || e.metaKey || e.altKey) return null;
  const target = e.target as (HTMLElement & { isContentEditable?: boolean }) | null;
  if (target) {
    const tag = target.tagName?.toUpperCase();
    if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return null;
    if (target.isContentEditable === true) return null;
  }
  return KEY_ACTIONS[e.key] ?? null;
}

// --- quick-look (the lane's own live popup) ----------------------------------

/**
 * quickLookTile builds the HeadsUpTileData the live popup (HeadsUpExpandedModal)
 * needs, straight from the SNAPSHOT — so a lane can open the popup for its running
 * worker without first being expanded.
 *
 * WHY THIS EXISTS. The popup used to be reachable only through the expanded Heads-Up
 * grid: the running bead set the open step, but the only thing that rendered the
 * popup was the grid, which mounts only while the lane is expanded. On a collapsed
 * lane — the default — clicking the bead (or the worker pill, which was not even a
 * button) did nothing. The popup only reads the execution id/status/worker and the
 * step's name/kind label, all of which the snapshot already carries.
 *
 * `execIndex` picks which active execution (parallel steps can have several); the
 * step name is that execution's running bead when it can be paired by position,
 * else the worker name.
 */
export function quickLookTile(lane: OpsLane, execIndex = 0): HeadsUpTileData | null {
  const active = lane.active[execIndex];
  if (!active || !active.executionId) return null;
  const running = sortedBeads(lane.steps).filter((b) => b.status === 3);
  const bead = running[execIndex] ?? running[0];
  const kind = bead?.kind ?? 1;
  return {
    stepId: bead?.stepId ?? active.stepRunId,
    stepName: bead?.name || active.workerName || "Running step",
    stepKind: kind,
    stepKindLabel: STEP_KIND_LABELS[kind] ?? "step",
    queueIndex: bead?.queueIndex ?? 0,
    depth: 0,
    stepRun: null,
    execution: new WorkerExecution({
      id: active.executionId,
      workerId: active.workerId,
      workerName: active.workerName,
      workerVersion: active.workerVersion,
      status: execStatusNum(active.status),
      startedAt: active.startedAt,
    }),
    isActive: true,
    isUpcoming: false,
    upcomingReason: "",
  };
}

/**
 * quickLookOpen reports whether a live popup (HeadsUpExpandedModal, portaled into
 * <body>) is open. While one is, the page's shortcuts stand down ENTIRELY — Escape
 * included: the popup closes itself on Escape, and the page used to ALSO treat that
 * same Escape as "collapse the expanded lane", so closing the popup threw the operator
 * out of the run they were looking at. The popup lives in a lane's local state and is
 * portaled out of the page's tree, so the DOM is the one place both can see it.
 */
export function quickLookOpen(doc: Pick<Document, "querySelector"> | undefined): boolean {
  return !!doc?.querySelector('[data-testid="heads-up-modal"]');
}

// --- "doing now" ---------------------------------------------------------------

export interface DoingNow {
  /** Up to 3 recent text lines, oldest first. */
  lines: string[];
  /** The tool the worker is in right now, "" when none. */
  tool: string;
}

/** A pulse `activity` of the form "▸ <tool>" names a tool, not something the worker said. */
const TOOL_ACTIVITY = /^▸\s+(.+)$/;

/**
 * doingNow decides what a lane's "doing now" block shows, from freshest to stalest:
 *   1. the pulse's recent_text lines + current_tool (the live state, server-coalesced);
 *   2. the pulse's single `activity` (an older server, or a window with no text yet) —
 *      split into a tool tag when it is "▸ <tool>" rather than shown as the only line;
 *   3. the snapshot's durable last text block (≤5 s stale).
 *
 * WHY: the lane used to render only `activity`, one truncated line, and the server
 * overwrites `activity` with "▸ <tool>" on every tool call — so a tool-heavy worker
 * read "doing now: ▸ bash" and nothing else. The operator asked for "a tiny bit more
 * of the stream": the last few things the worker SAID, with the tool as a tag.
 */
export function doingNow(
  liveLines: readonly string[] | undefined,
  liveTool: string | undefined,
  liveActivity: string | undefined,
  snapshotActivity: string | undefined,
): DoingNow {
  const tool = (liveTool ?? "").trim();
  const lines = (liveLines ?? []).map((l) => l.trim()).filter(Boolean).slice(-3);
  if (lines.length > 0) return { lines, tool };
  const act = (liveActivity ?? "").trim();
  const m = TOOL_ACTIVITY.exec(act);
  const fallback = (snapshotActivity ?? "").trim();
  if (m) return { lines: fallback ? [fallback] : [], tool: tool || m[1] };
  if (act) return { lines: [act], tool };
  return { lines: fallback ? [fallback] : [], tool };
}
