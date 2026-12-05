// workspaceLayout — the multi-pane Ask workspace: what is open, in what order, and how wide.
//
// WHY PURE AND REACT-FREE: this is the state machine behind the whole workspace, and every rule in it
// (a fill pane, a clamp, a reorder that must not remount a DOM node) is a rule that is cheap to state
// and expensive to rediscover through a click. Keeping it free of React means the reducer is a table
// in workspaceLayout.test.ts rather than a story in a component test.
//
// WHY ONE PERSISTED OBJECT AND NOT FIVE KEYS: `order`, `open`, `widths` and `active` are read together
// by the renderer, and five keys can be written from five generations of state — a half-persisted
// layout renders a pane at the width of the pane that used to be there. One key cannot disagree
// with itself.
//
// WHY THERE IS NO MIGRATION FROM `ask-orchicon:workbench*`: those keys described ONE tab strip with a
// side, which cannot express "Designer and File View side by side". They are simply no longer read.
// DECISION (revisitable): a migration that opened Designer+Files from a persisted Files rail is
// possible, but it buys one operator a saved click and costs a version check on every load.
//
// THE TUI IS DELIBERATELY EXCLUDED. `internal/tui/**` keeps its own tab/rail model on purpose: a
// terminal has no drag-and-drop and no pixel widths, so a "pane" there is a full-screen view and the
// whole layout below would reduce to a tab list with extra steps. This file is GUI-only; see also the
// header of ActivityBar.tsx.

/** The five panes of the Ask workspace. Ids are stable — they are the persisted keys. */
export type PaneId = "files" | "chat" | "diffs" | "designer" | "conversations";

/**
 * PANE_IDS — the panes in ACTIVITY-BAR order.
 *
 * This is the order the bar renders in, which is deliberately NOT the default pane order: an operator
 * scans the bar top-to-bottom by frequency, and reaches for File View and Chat first.
 */
export const PANE_IDS: readonly PaneId[] = [
  "files",
  "chat",
  "diffs",
  "designer",
  "conversations",
] as const;

/** PANE_LABELS — the operator-facing name of each pane, as the bar and pane headers show it. */
export const PANE_LABELS: Record<PaneId, string> = {
  files: "File View",
  chat: "Chat",
  diffs: "Diff View",
  designer: "Designer",
  conversations: "Conversations",
};

/** MIN_PANE_WIDTH — the narrowest a non-chat pane may be dragged to. */
export const MIN_PANE_WIDTH = 240;

/**
 * MIN_CHAT_WIDTH — wider than the others, because the chat column is prose.
 * 320 is where a message wraps into a two-word column and stops being readable.
 */
export const MIN_CHAT_WIDTH = 320;

/** SEPARATOR_PX — the drag handle's thickness. It is subtracted from the fill pane's share. */
export const SEPARATOR_PX = 4;

/** WORKSPACE_LAYOUT_KEY — the single persisted key for the whole layout. */
export const WORKSPACE_LAYOUT_KEY = "ask-orchicon:workspaceLayout";

/** The persisted shape. `active` is the single pane shown below 768px. */
export interface WorkspaceLayout {
  /** Left-to-right order of ALL five panes; open panes render in this order. */
  order: PaneId[];
  /** Which panes are open. Closing the last one is allowed (the empty state). */
  open: Record<PaneId, boolean>;
  /** Fixed pixel widths. The fill pane's entry is ignored while it is the fill pane. */
  widths: Partial<Record<PaneId, number>>;
  /** The pane shown in narrow (<768px) mode. */
  active: PaneId;
}

/**
 * DEFAULT_LAYOUT — what a first-time operator gets.
 *
 * Chat and Conversations open, the rest closed: the page is a chat first, and the file tree, diff
 * list and Designer are all things an operator asks for. A fresh `order` is PANE_IDS.
 */
export const DEFAULT_LAYOUT: WorkspaceLayout = {
  order: [...PANE_IDS],
  open: {
    files: false,
    chat: true,
    diffs: false,
    designer: false,
    conversations: true,
  },
  widths: { files: 320, diffs: 420, designer: 480, conversations: 288 },
  active: "chat",
};

/** minWidthFor — the floor for a pane. Chat is the exception (see MIN_CHAT_WIDTH). */
export function minWidthFor(id: PaneId): number {
  return id === "chat" ? MIN_CHAT_WIDTH : MIN_PANE_WIDTH;
}

/** isPaneId — the type guard every normaliser path goes through. */
export function isPaneId(v: unknown): v is PaneId {
  return typeof v === "string" && (PANE_IDS as readonly string[]).includes(v);
}

/**
 * normaliseLayout — a persisted value (or anything else) → a valid layout.
 *
 * GARBAGE-TOLERANT BY DESIGN: localStorage outlives the code that wrote it, so a value written by an
 * older build, a hand-edited key, or a truncated write all have to produce a usable layout rather
 * than a crash. The rules:
 *   - unknown ids are DROPPED from order/open/widths (they name panes that do not exist);
 *   - ids missing from `order` are APPENDED in PANE_IDS order (a new pane must still render);
 *   - duplicates are REMOVED, keeping the first (a pane cannot appear twice in one row);
 *   - widths must be finite numbers ≥ their minimum (a `0`-width pane is invisible);
 *   - `active` must be a known id, else DEFAULT's.
 */
export function normaliseLayout(raw: unknown): WorkspaceLayout {
  const src = (raw ?? {}) as Partial<WorkspaceLayout>;

  // order: keep known, unique ids in the order they were persisted…
  const order: PaneId[] = [];
  if (Array.isArray(src.order)) {
    for (const id of src.order) {
      if (isPaneId(id) && !order.includes(id)) order.push(id);
    }
  }
  // …then append any that are missing, so a pane added since the write still renders.
  for (const id of PANE_IDS) {
    if (!order.includes(id)) order.push(id);
  }

  const open = {} as Record<PaneId, boolean>;
  const srcOpen = (src.open ?? {}) as Partial<Record<PaneId, unknown>>;
  for (const id of PANE_IDS) open[id] = srcOpen[id] === true;

  const widths: Partial<Record<PaneId, number>> = {};
  const srcWidths = (src.widths ?? {}) as Partial<Record<PaneId, unknown>>;
  for (const id of PANE_IDS) {
    const w = srcWidths[id];
    if (typeof w === "number" && Number.isFinite(w) && w >= minWidthFor(id)) widths[id] = w;
  }

  const active = isPaneId(src.active) ? src.active : DEFAULT_LAYOUT.active;
  return { order, open, widths, active };
}

/** readLayout — the persisted layout, or DEFAULT_LAYOUT when there is none or it is unusable. */
export function readLayout(storage?: Pick<Storage, "getItem"> | null): WorkspaceLayout {
  try {
    const s = storage === undefined ? globalThis.localStorage : storage;
    const raw = s?.getItem(WORKSPACE_LAYOUT_KEY);
    if (!raw) return DEFAULT_LAYOUT;
    return normaliseLayout(JSON.parse(raw));
  } catch {
    // A disabled store or corrupt JSON both mean "start fresh" — never a crash on load.
    return DEFAULT_LAYOUT;
  }
}

/** writeLayout — persist a layout. Never throws: a full store must not break the workspace. */
export function writeLayout(
  layout: WorkspaceLayout,
  storage?: Pick<Storage, "setItem"> | null,
): void {
  try {
    const s = storage === undefined ? globalThis.localStorage : storage;
    s?.setItem(WORKSPACE_LAYOUT_KEY, JSON.stringify(layout));
  } catch {
    /* quota or disabled storage — the layout still works for this session */
  }
}

/** visiblePanes — the open panes, in render order. */
export function visiblePanes(layout: WorkspaceLayout): PaneId[] {
  return layout.order.filter((id) => layout.open[id]);
}

/** One gap in the row: the two ADJACENT panes a resize handle sits between. */
export interface SeparatorPair {
  leftId: PaneId;
  rightId: PaneId;
  /** The RIGHT pane's index in the list it was derived from (see below). */
  index: number;
}

/**
 * separatorPairs — every gap between two adjacent panes of a rendered row.
 *
 * WHY IT TAKES A LIST AND NOT A LAYOUT: "adjacent" is a property of the row that is actually drawn,
 * not of the layout. Above 768px that is every open pane (visiblePanes); below it the row shows ONE
 * pane, so there are no gaps to fill even though four panes are open. Passing the list the renderer
 * mounted is what keeps a separator from being drawn for a pane that is not on screen.
 *
 * WHY THE ROUTE MUST NOT NAME PAIRS ITSELF: which two panes are adjacent depends on `order` AND on
 * which panes are open, and both change while the page is up. A hardcoded pair — ("chat",
 * "conversations") — renders a handle in a gap a reorder moved, or none at all once the right pane
 * leaves the row, and a handle whose left pane is no longer next to it resizes a pane the operator
 * is not looking at. Deriving the pairs here is the only way reordering cannot lose a resize handle.
 *
 * `index` is what the CSS `order` comes from: a pane sits at 2×index and the handle immediately
 * before it at 2×index-1 (see WorkspacePane.tsx).
 */
export function separatorPairs(panes: readonly PaneId[]): SeparatorPair[] {
  const pairs: SeparatorPair[] = [];
  for (let i = 1; i < panes.length; i += 1) {
    pairs.push({ leftId: panes[i - 1]!, rightId: panes[i]!, index: i });
  }
  return pairs;
}

/**
 * fillPane — the one open pane that absorbs the leftover width.
 *
 * Chat when it is open, because a chat column is the thing an operator wants to be able to widen;
 * otherwise the LAST visible pane, so the panes keep their fixed widths from the left edge and the
 * slack lands on the right (which is where a file tree or a diff list naturally sits).
 */
export function fillPane(layout: WorkspaceLayout): PaneId | null {
  const vis = visiblePanes(layout);
  if (vis.length === 0) return null;
  if (layout.open.chat) return "chat";
  return vis[vis.length - 1] ?? null;
}

/**
 * showPaneAction — the action that puts a pane in FRONT of the operator.
 *
 * WHY `open` IS NOT ENOUGH ON ITS OWN: below 768px the row draws exactly one pane — `active` — so
 * `{ type: "open" }` can open a pane the operator never sees: the bar lights up, the row does not
 * change, and the click reads as dead. `setActive` opens AND shows, which is what a click means on a
 * phone. Above 768px every open pane is on screen at once, so `open` is right and `setActive` would
 * wrongly move the operator's focus to the pane they clicked while another keeps the width.
 *
 * Every "show me this pane" call site in the route goes through here, so the narrow rule cannot be
 * forgotten at one of them (the auto-open effect uses `autoOpenDesigner` instead: it must also carry
 * the once-per-asset claim).
 */
export function showPaneAction(id: PaneId, narrow: boolean): LayoutAction {
  return narrow ? { type: "setActive", id } : { type: "open", id };
}

/** maxWidthFor — the widest a pane may become without starving another open pane. */
export function maxWidthFor(
  layout: WorkspaceLayout,
  id: PaneId,
  containerWidth: number,
): number {
  // Unmeasured (0) means "no constraint yet" — the reducer clamps to the floor only.
  if (!Number.isFinite(containerWidth) || containerWidth <= 0) return Number.POSITIVE_INFINITY;
  const vis = visiblePanes(layout);
  if (vis.length === 0) return Number.POSITIVE_INFINITY;

  let used = 0;
  for (const other of vis) {
    if (other === id) continue;
    used += other === fillPane(layout) ? minWidthFor(other) : fixedWidth(layout, other);
  }
  const available = containerWidth - used - SEPARATOR_PX * Math.max(0, vis.length - 1);
  return Math.max(minWidthFor(id), available);
}

/** fixedWidth — a pane's effective fixed width, falling back to its minimum. */
function fixedWidth(layout: WorkspaceLayout, id: PaneId): number {
  const w = layout.widths[id];
  return typeof w === "number" && Number.isFinite(w) ? w : minWidthFor(id);
}

/** clampPaneWidth — a requested width, bounded by this pane's floor and ceiling. */
export function clampPaneWidth(
  layout: WorkspaceLayout,
  id: PaneId,
  width: number,
  containerWidth: number,
): number {
  const min = minWidthFor(id);
  const max = maxWidthFor(layout, id, containerWidth);
  if (!Number.isFinite(width)) return min;
  return Math.min(Math.max(width, min), max);
}

/**
 * resizeTarget — which pane a separator between two adjacent panes actually drives.
 *
 * THE RULE: a separator moves the non-fill neighbour, because the fill pane has no fixed width to
 * change. When the left pane is NOT the fill pane, dragging right grows it (`sign: +1`). Otherwise
 * the right pane is driven and dragging right SHRINKS it (`sign: -1`) — the sign is what tells the
 * drag handler whether to add or subtract the pointer delta.
 */
export function resizeTarget(
  layout: WorkspaceLayout,
  leftId: PaneId,
  rightId: PaneId,
): { id: PaneId; sign: 1 | -1 } {
  const fill = fillPane(layout);
  if (leftId !== fill) return { id: leftId, sign: 1 };
  return { id: rightId, sign: -1 };
}

/**
 * effectiveWidths — the fixed widths for THIS container, shrunk when it is too small.
 *
 * THE RENDERER USES THIS, NOT STATE: when the window is narrower than the sum of the fixed widths,
 * something has to give, and it gives here rather than by mutating `widths`. So resizing a window
 * down and back up restores the operator's widths instead of leaving whatever the drag left behind.
 * Proportional shrinking, floored at each pane's minimum.
 */
export function effectiveWidths(
  layout: WorkspaceLayout,
  containerWidth: number,
): Partial<Record<PaneId, number>> {
  const fill = fillPane(layout);
  const vis = visiblePanes(layout);
  const out: Partial<Record<PaneId, number>> = {};

  const fixed = vis.filter((id) => id !== fill);
  if (fixed.length === 0) return out;

  const budget =
    Number.isFinite(containerWidth) && containerWidth > 0
      ? containerWidth - SEPARATOR_PX * Math.max(0, vis.length - 1) - minWidthFor(fill ?? "files")
      : Number.POSITIVE_INFINITY;

  const wanted = fixed.reduce((sum, id) => sum + fixedWidth(layout, id), 0);
  if (!Number.isFinite(budget) || wanted <= budget) {
    for (const id of fixed) out[id] = fixedWidth(layout, id);
    return out;
  }

  // Over budget: shrink proportionally, then floor at the minimums. The floor can still overflow on
  // a very narrow container, which is what the row's own `overflow-hidden` is for.
  const share = budget / wanted;
  for (const id of fixed) {
    out[id] = Math.max(minWidthFor(id), Math.floor(fixedWidth(layout, id) * share));
  }
  return out;
}

/** A layout action. Every one is a value, so a test can assert on what was asked for. */
export type LayoutAction =
  | { type: "toggle"; id: PaneId }
  | { type: "open"; id: PaneId }
  | { type: "close"; id: PaneId }
  | { type: "move"; id: PaneId; dir: -1 | 1 }
  | { type: "reorder"; id: PaneId; toIndex: number }
  | { type: "resize"; id: PaneId; width: number; containerWidth: number }
  | { type: "setActive"; id: PaneId }
  | { type: "autoOpenDesigner"; narrow: boolean };

/**
 * layoutReducer — the only writer of a layout.
 *
 * IT RETURNS THE SAME OBJECT WHEN NOTHING CHANGED, and that is load-bearing: the route persists on
 * every dispatch, and a new object identity for a no-op would write localStorage on every unrelated
 * click.
 */
export function layoutReducer(layout: WorkspaceLayout, action: LayoutAction): WorkspaceLayout {
  switch (action.type) {
    case "toggle":
      return layout.open[action.id]
        ? layoutReducer(layout, { type: "close", id: action.id })
        : layoutReducer(layout, { type: "open", id: action.id });

    case "open": {
      if (layout.open[action.id]) return layout;
      return { ...layout, open: { ...layout.open, [action.id]: true } };
    }

    case "close": {
      if (!layout.open[action.id]) return layout;
      const open = { ...layout.open, [action.id]: false };
      // Narrow mode shows exactly one pane, so closing the active one has to move the pointer to
      // another — otherwise the operator closes a pane and sees an empty row with no way back.
      const next =
        layout.active === action.id ? visiblePanes({ ...layout, open })[0] ?? layout.active : layout.active;
      return { ...layout, open, active: next };
    }

    case "move": {
      // `move` swaps with the neighbouring VISIBLE pane, because that is what the operator sees: a
      // hidden pane between two visible ones makes a "move left" look like it did nothing.
      const vis = visiblePanes(layout);
      const i = vis.indexOf(action.id);
      if (i === -1) return layout;
      const j = i + action.dir;
      if (j < 0 || j >= vis.length) return layout;
      return { ...layout, order: swapInOrder(layout.order, vis[i]!, vis[j]!) };
    }

    case "reorder": {
      const vis = visiblePanes(layout);
      const from = vis.indexOf(action.id);
      if (from === -1) return layout;
      const to = Math.max(0, Math.min(vis.length - 1, action.toIndex));
      if (to === from) return layout;
      const moved = [...vis];
      moved.splice(to, 0, moved.splice(from, 1)[0]!);
      // Only the VISIBLE panes move relative to each other; the closed ones keep their slots so a
      // pane the operator reopens lands where the bar's order says it should.
      const order = [...layout.order];
      let slot = 0;
      for (let i = 0; i < order.length; i += 1) {
        if (!layout.open[order[i]!]) continue;
        order[i] = moved[slot++]!;
      }
      return { ...layout, order };
    }

    case "resize": {
      const width = clampPaneWidth(layout, action.id, action.width, action.containerWidth);
      if (layout.widths[action.id] === width) return layout;
      return { ...layout, widths: { ...layout.widths, [action.id]: width } };
    }

    case "setActive": {
      if (layout.active === action.id && layout.open[action.id]) return layout;
      // Selecting a closed pane on a narrow screen OPENS it: the bar's job is to show something.
      return {
        ...layout,
        active: action.id,
        open: { ...layout.open, [action.id]: true },
      };
    }

    case "autoOpenDesigner": {
      // THE AC1 RULE: opening the Designer NEVER closes another pane. It is a pane joining the row,
      // not a tab replacing one.
      if (layout.open.designer && (!action.narrow || layout.active === "designer")) return layout;
      return {
        ...layout,
        open: { ...layout.open, designer: true },
        active: action.narrow ? "designer" : layout.active,
      };
    }
  }
}

/** swapInOrder — exchange two ids' positions in a full order, leaving everything else alone. */
function swapInOrder(order: PaneId[], a: PaneId, b: PaneId): PaneId[] {
  const ia = order.indexOf(a);
  const ib = order.indexOf(b);
  if (ia === -1 || ib === -1) return order;
  const next = [...order];
  next[ia] = b;
  next[ib] = a;
  return next;
}

/**
 * claimDesignerAutoOpen — open the Designer for an asset the operator has NOT already dismissed.
 *
 * THE ONCE-PER-ASSET CLAIM: an auto-open that fires on every render would fight the operator, who
 * closes the Designer to look at the file and is then thrown back into it. The claim remembers the
 * asset the auto-open was already spent on; a DIFFERENT asset (the next turn) arms it again.
 */
export function claimDesignerAutoOpen(
  layout: WorkspaceLayout,
  asset: { key: string } | null,
  claimed: string | null,
  narrow: boolean,
): { layout: WorkspaceLayout; claimed: string | null } {
  if (!asset) return { layout, claimed };
  if (claimed === asset.key) return { layout, claimed };
  const next = layoutReducer(layout, { type: "autoOpenDesigner", narrow });
  return { layout: next, claimed: asset.key };
}