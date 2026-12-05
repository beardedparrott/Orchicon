// @vitest-environment jsdom
// workspaceLayout.test.ts — the reducer, the clamp, and the persisted shape.
//
// WHY THIS FILE CARRIES SO MUCH WEIGHT: every rule AC1 names (toggle, reorder, resize with clamping,
// persistence, the fill pane, the narrow fallback, auto-open that does NOT close another pane) is a
// rule about STATE. Expressing them here means they are checked without a DOM, a timer or a click,
// and the component tests only have to prove the wiring.
//
// RE-EXPRESSED FROM THE DELETED workbenchState.test.ts: the auto-open claim, the garbage-value
// normalisation and the persisted keys all had coverage there. Nothing was dropped — see the
// "the old rail's coverage" describes at the bottom.

import { beforeEach, describe, expect, it } from "vitest";

import {
  DEFAULT_LAYOUT,
  MIN_CHAT_WIDTH,
  MIN_PANE_WIDTH,
  PANE_IDS,
  PANE_LABELS,
  SEPARATOR_PX,
  WORKSPACE_LAYOUT_KEY,
  claimDesignerAutoOpen,
  clampPaneWidth,
  effectiveWidths,
  fillPane,
  layoutReducer,
  maxWidthFor,
  minWidthFor,
  normaliseLayout,
  readLayout,
  resizeTarget,
  separatorPairs,
  showPaneAction,
  visiblePanes,
  writeLayout,
  type WorkspaceLayout,
} from "./workspaceLayout";

/** layout — the default with `overrides` merged, for the cases that need a specific shape. */
function layout(overrides: Partial<WorkspaceLayout> = {}): WorkspaceLayout {
  return { ...DEFAULT_LAYOUT, ...overrides };
}

/** openOf — a layout with exactly these panes open. */
function openOf(...ids: (keyof WorkspaceLayout["open"])[]): WorkspaceLayout {
  const open = { files: false, chat: false, diffs: false, designer: false, conversations: false };
  for (const id of ids) open[id] = true;
  return layout({ open });
}

beforeEach(() => {
  localStorage.clear();
});

describe("the pane set", () => {
  it("is the five panes the AC names, in activity-bar order", () => {
    expect(PANE_IDS).toEqual(["files", "chat", "diffs", "designer", "conversations"]);
    expect(PANE_LABELS.files).toBe("File View");
    expect(PANE_LABELS.chat).toBe("Chat");
    expect(PANE_LABELS.diffs).toBe("Diff View");
    expect(PANE_LABELS.designer).toBe("Designer");
    expect(PANE_LABELS.conversations).toBe("Conversations");
  });

  it("has a minimum for every pane, with chat wider than the rest", () => {
    expect(MIN_PANE_WIDTH).toBe(240);
    expect(MIN_CHAT_WIDTH).toBe(320);
    expect(minWidthFor("chat")).toBe(MIN_CHAT_WIDTH);
    for (const id of ["files", "diffs", "designer", "conversations"] as const) {
      expect(minWidthFor(id), id).toBe(MIN_PANE_WIDTH);
    }
  });
});

describe("toggle / open / close", () => {
  it("toggles a pane open and back closed", () => {
    const opened = layoutReducer(DEFAULT_LAYOUT, { type: "toggle", id: "files" });
    expect(opened.open.files).toBe(true);
    expect(layoutReducer(opened, { type: "toggle", id: "files" }).open.files).toBe(false);
  });

  it("leaves chat and conversations open by default", () => {
    expect(visiblePanes(DEFAULT_LAYOUT)).toEqual(["chat", "conversations"]);
  });

  it("ALLOWS closing the last pane — the empty state is a real state", () => {
    let l = openOf("chat", "conversations");
    l = layoutReducer(l, { type: "close", id: "chat" });
    l = layoutReducer(l, { type: "close", id: "conversations" });
    expect(visiblePanes(l)).toEqual([]);
    expect(fillPane(l)).toBeNull();
  });

  it("is a no-op on an already-open or already-closed pane (same object, so no extra write)", () => {
    const l = openOf("chat");
    expect(layoutReducer(l, { type: "open", id: "chat" })).toBe(l);
    expect(layoutReducer(l, { type: "close", id: "files" })).toBe(l);
    expect(layoutReducer(l, { type: "toggle", id: "chat" })).not.toBe(l);
  });

  it("moves the narrow active pane to another when the active one is closed", () => {
    // Otherwise the operator closes a pane on a phone and stares at an empty row with no way back.
    const l = layoutReducer(openOf("chat", "files"), { type: "close", id: "chat" });
    expect(l.active).not.toBe("chat");
    expect(l.open.chat).toBe(false);
  });
});

describe("move — keyboard reordering between VISIBLE panes", () => {
  it("swaps a pane with its visible neighbour", () => {
    const l = layoutReducer(openOf("files", "chat", "conversations"), {
      type: "move",
      id: "chat",
      dir: -1,
    });
    expect(visiblePanes(l)).toEqual(["chat", "files", "conversations"]);
  });

  it("is a no-op at either end of the visible order", () => {
    const l = openOf("files", "chat");
    expect(layoutReducer(l, { type: "move", id: "files", dir: -1 })).toBe(l);
    expect(layoutReducer(l, { type: "move", id: "chat", dir: 1 })).toBe(l);
  });

  it("ignores a closed pane", () => {
    const l = openOf("chat");
    expect(layoutReducer(l, { type: "move", id: "files", dir: 1 })).toBe(l);
  });
});

describe("reorder — a drag-and-drop", () => {
  it("moves the dragged pane to the dropped index", () => {
    const l = layoutReducer(openOf("files", "chat", "conversations"), {
      type: "reorder",
      id: "files",
      toIndex: 2,
    });
    expect(visiblePanes(l)).toEqual(["chat", "conversations", "files"]);
  });

  it("clamps an out-of-range index to the ends instead of losing the pane", () => {
    // High index → the dragged pane lands LAST; negative → FIRST. Either way every pane survives.
    const high = layoutReducer(openOf("files", "chat", "conversations"), { type: "reorder", id: "files", toIndex: 99 });
    expect(visiblePanes(high)).toEqual(["chat", "conversations", "files"]);
    const low = layoutReducer(openOf("files", "chat", "conversations"), { type: "reorder", id: "chat", toIndex: -5 });
    expect(visiblePanes(low)).toEqual(["chat", "files", "conversations"]);
    // The full order is still five panes — a clamp must never drop one.
    expect(high.order).toHaveLength(PANE_IDS.length);
  });

  it("is a no-op when dropped where it already is", () => {
    const l = openOf("files", "chat");
    expect(layoutReducer(l, { type: "reorder", id: "files", toIndex: 0 })).toBe(l);
  });
});

describe("fill pane and resize clamping", () => {
  it("is chat while chat is open, so chat is the pane you widen", () => {
    expect(fillPane(openOf("files", "chat", "designer"))).toBe("chat");
  });

  it("falls back to the LAST visible pane when chat is closed", () => {
    expect(fillPane(openOf("files", "diffs", "designer"))).toBe("designer");
  });

  it("resizes the non-fill neighbour, growing it when dragged right", () => {
    // files|chat|designer with chat filling: the separator left of chat drives `files` (+1).
    const l = openOf("files", "chat", "designer");
    expect(resizeTarget(l, "files", "chat")).toEqual({ id: "files", sign: 1 });
    const grown = layoutReducer(l, { type: "resize", id: "files", width: 400, containerWidth: 1400 });
    expect(grown.widths.files).toBe(400);
    // At 1200 there is only 1200 - 800 - 8 = 392 of room, and the clamp takes it — the pane never
    // grows past what the other two can spare.
    expect(
      layoutReducer(l, { type: "resize", id: "files", width: 400, containerWidth: 1200 }).widths.files,
    ).toBe(392);
  });

  it("shrinks the right pane when the LEFT pane is the fill pane", () => {
    const l = openOf("chat", "conversations");
    expect(resizeTarget(l, "chat", "conversations")).toEqual({ id: "conversations", sign: -1 });
  });

  it("clamps to the pane's own minimum, and never below it", () => {
    const l = openOf("files", "chat");
    expect(layoutReducer(l, { type: "resize", id: "files", width: 1, containerWidth: 1200 }).widths.files).toBe(
      MIN_PANE_WIDTH,
    );
    expect(clampPaneWidth(l, "chat", 0, 1200)).toBe(MIN_CHAT_WIDTH);
  });

  it("clamps to the room left after the other panes keep their minimums", () => {
    // files + chat + conversations in 900px: chat must keep 320 and conversations keeps its width,
    // so files cannot take everything.
    const l = openOf("files", "chat", "conversations");
    const max = maxWidthFor(l, "files", 900);
    expect(max).toBeLessThan(900);
    expect(clampPaneWidth(l, "files", 5000, 900)).toBe(max);
    expect(max).toBeGreaterThanOrEqual(MIN_PANE_WIDTH);
  });

  it("is unbounded before the row has been measured (containerWidth 0)", () => {
    const l = openOf("files", "chat");
    expect(maxWidthFor(l, "files", 0)).toBe(Number.POSITIVE_INFINITY);
    expect(layoutReducer(l, { type: "resize", id: "files", width: 500, containerWidth: 0 }).widths.files).toBe(500);
  });
});

describe("separatorPairs — one handle per gap in the row that is DRAWN", () => {
  it("pairs each pane with its right neighbour, in render order", () => {
    expect(separatorPairs(["files", "chat", "conversations"])).toEqual([
      { leftId: "files", rightId: "chat", index: 1 },
      { leftId: "chat", rightId: "conversations", index: 2 },
    ]);
  });

  it("has no handle for a single pane, or for none", () => {
    expect(separatorPairs([])).toEqual([]);
    expect(separatorPairs(["chat"])).toEqual([]);
  });

  it("FOLLOWS A REORDER: the pairs are the row's adjacencies, not the bar's", () => {
    // THE REGRESSION THIS GUARDS. A route that names a pair at a call site — ("chat",
    // "conversations") — keeps rendering that handle after the operator swaps the two panes, so the
    // handle sits between panes that are no longer adjacent; and once either pane leaves the row the
    // helper returns null and the handle DISAPPEARS. With chat moved first, every handle went.
    const l = openOf("files", "chat", "conversations");
    const swapped = layoutReducer(l, { type: "move", id: "chat", dir: 1 });
    const after = visiblePanes(swapped);
    expect(after).toEqual(["files", "conversations", "chat"]);

    const pairs = separatorPairs(after);
    // One handle per gap — exactly right, whatever the order now says.
    expect(pairs).toHaveLength(after.length - 1);
    for (const pair of pairs) {
      expect(after.indexOf(pair.rightId) - after.indexOf(pair.leftId)).toBe(1);
    }
    // The pair the old hardcoded call site would have rendered is no longer a real adjacency.
    expect(pairs.some((p) => p.leftId === "chat" && p.rightId === "conversations")).toBe(false);
  });

  it("drops the handle of a pane that closed, keeping the gap it leaves", () => {
    const l = openOf("files", "chat", "conversations");
    const closed = layoutReducer(l, { type: "close", id: "chat" });
    expect(separatorPairs(visiblePanes(closed))).toEqual([
      { leftId: "files", rightId: "conversations", index: 1 },
    ]);
  });

  it("is empty in narrow mode, where the row is one pane wide", () => {
    // Four panes open, one drawn: there is no on-screen gap for a handle to sit in.
    const l = openOf("files", "chat", "conversations");
    expect(separatorPairs([l.active])).toEqual([]);
  });

  it("indexes from 1, so cssOrder 2i-1 lands a handle immediately before its pane", () => {
    const pairs = separatorPairs(["files", "chat", "diffs", "designer"]);
    expect(pairs.map((p) => p.index * 2 - 1)).toEqual([1, 3, 5]);
  });
});

describe("showPaneAction — a click that is visible on a phone", () => {
  it("only opens above 768px, where every open pane is on screen at once", () => {
    expect(showPaneAction("designer", false)).toEqual({ type: "open", id: "designer" });
  });

  it("ACTIVATES below 768px, where the row draws the active pane alone", () => {
    // A bare `open` here opens a pane the narrow row is not drawing: the bar lights up, nothing
    // changes on screen, and the click reads as dead.
    expect(showPaneAction("designer", true)).toEqual({ type: "setActive", id: "designer" });
    const l = layoutReducer(openOf("chat"), showPaneAction("files", true));
    expect(l.active).toBe("files");
    expect(l.open.files).toBe(true);
  });
});

describe("effectiveWidths — shrinking at render time, never in state", () => {
  it("passes the widths straight through when they fit", () => {
    const l = openOf("files", "chat", "conversations");
    expect(effectiveWidths(l, 2000)).toEqual({ files: 320, conversations: 288 });
  });

  it("shrinks proportionally when the row is too narrow", () => {
    const l = openOf("files", "chat", "conversations");
    const eff = effectiveWidths(l, 700);
    expect(eff.files!).toBeLessThan(320);
    expect(eff.files!).toBeGreaterThanOrEqual(MIN_PANE_WIDTH);
    // The operator's own state is untouched — resizing a window back up restores it.
    expect(l.widths.files).toBe(320);
  });

  it("never shrinks the fill pane (it has no fixed width to shrink)", () => {
    const l = openOf("chat", "conversations");
    // 800 = 320 chat + 288 conversations + 4 separator: everything fits, so nothing is shrunk.
    expect(effectiveWidths(l, 800)).toEqual({ conversations: 288 });
    expect(effectiveWidths(l, 800).chat).toBeUndefined();
  });

  it("floors a shrink at the pane's minimum rather than squeezing it away", () => {
    // 400px cannot hold a 320px chat and a 288px pane, so conversations goes to its floor — the
    // row overflows and the row's overflow-hidden is what clips it, not a 0-width pane.
    const l = openOf("chat", "conversations");
    expect(effectiveWidths(l, 400)).toEqual({ conversations: MIN_PANE_WIDTH });
  });
});

describe("setActive — the narrow (<768px) fallback", () => {
  it("selects a pane AND opens it", () => {
    const l = layoutReducer(DEFAULT_LAYOUT, { type: "setActive", id: "files" });
    expect(l.active).toBe("files");
    expect(l.open.files).toBe(true);
  });

  it("is a no-op when that pane is already active and open", () => {
    const l = layoutReducer(DEFAULT_LAYOUT, { type: "setActive", id: "chat" });
    expect(l).toBe(DEFAULT_LAYOUT);
  });
});

describe("autoOpenDesigner — the AC1 rule", () => {
  it("opens the Designer WITHOUT closing files, diffs or chat", () => {
    const l = openOf("files", "chat", "diffs");
    const next = layoutReducer(l, { type: "autoOpenDesigner", narrow: false });
    expect(next.open.designer).toBe(true);
    expect(next.open.files).toBe(true);
    expect(next.open.chat).toBe(true);
    expect(next.open.diffs).toBe(true);
  });

  it("also makes it the active pane on a narrow screen", () => {
    const next = layoutReducer(openOf("chat"), { type: "autoOpenDesigner", narrow: true });
    expect(next.active).toBe("designer");
    expect(next.open.designer).toBe(true);
  });

  it("leaves the layout alone when it is already open (same object)", () => {
    const l = openOf("chat", "designer");
    expect(layoutReducer(l, { type: "autoOpenDesigner", narrow: false })).toBe(l);
  });
});

describe("claimDesignerAutoOpen — once per asset, not once ever", () => {
  it("opens the Designer for an asset that has not been claimed", () => {
    const r = claimDesignerAutoOpen(openOf("chat"), { key: "a:1" }, null, false);
    expect(r.layout.open.designer).toBe(true);
    expect(r.claimed).toBe("a:1");
  });

  it("DOES NOT FIGHT THE OPERATOR: a closed Designer stays closed for the same asset", () => {
    const r = claimDesignerAutoOpen(openOf("chat"), { key: "a:1" }, null, false);
    const closed = layoutReducer(r.layout, { type: "close", id: "designer" });
    const again = claimDesignerAutoOpen(closed, { key: "a:1" }, r.claimed, false);
    expect(again.layout.open.designer).toBe(false);
    // The same object back: a spent claim must not produce a new layout and rewrite localStorage.
    expect(again.layout).toBe(closed);
  });

  it("re-arms on a DIFFERENT asset, which is the next turn", () => {
    const r = claimDesignerAutoOpen(openOf("chat"), { key: "a:2" }, "a:1", false);
    expect(r.layout.open.designer).toBe(true);
    expect(r.claimed).toBe("a:2");
  });

  it("is a no-op with no asset, keeping the existing claim", () => {
    const l = openOf("chat");
    const r = claimDesignerAutoOpen(l, null, "a:1", false);
    expect(r).toEqual({ layout: l, claimed: "a:1" });
  });
});

describe("persistence", () => {
  it("is the key the acceptance criteria name", () => {
    expect(WORKSPACE_LAYOUT_KEY).toBe("ask-orchicon:workspaceLayout");
  });

  it("round-trips order, open, widths and active as ONE object", () => {
    const l = layout({
      order: ["chat", "files", "diffs", "designer", "conversations"],
      open: { files: true, chat: true, diffs: false, designer: true, conversations: false },
      widths: { files: 400 },
      active: "diffs",
    });
    writeLayout(l);
    expect(readLayout()).toEqual(l);
    // ONE key, so the four fields can never come from different generations.
    expect(Object.keys(localStorage)).toEqual([WORKSPACE_LAYOUT_KEY]);
  });

  it("falls back to the default on missing, corrupt or unusable storage", () => {
    expect(readLayout()).toEqual(DEFAULT_LAYOUT);
    localStorage.setItem(WORKSPACE_LAYOUT_KEY, "{not json");
    expect(readLayout()).toEqual(DEFAULT_LAYOUT);
    const throwing: Pick<Storage, "getItem"> = {
      getItem: () => {
        throw new Error("disabled");
      },
    };
    expect(readLayout(throwing)).toEqual(DEFAULT_LAYOUT);
    // A full store must not break the workspace on write either.
    const full: Pick<Storage, "setItem"> = {
      setItem: () => {
        throw new Error("quota");
      },
    };
    expect(() => writeLayout(DEFAULT_LAYOUT, full)).not.toThrow();
  });

  it("ignores the OLD rail keys entirely — they describe a layout that no longer exists", () => {
    localStorage.setItem("ask-orchicon:workbenchTab", "diffs");
    localStorage.setItem("ask-orchicon:workbenchOpen", "true");
    expect(readLayout()).toEqual(DEFAULT_LAYOUT);
  });
});

describe("normaliseLayout — garbage tolerance", () => {
  it("drops unknown ids and appends missing ones", () => {
    const n = normaliseLayout({ order: ["chat", "nonsense", "files"] });
    expect(n.order).toEqual(["chat", "files", "diffs", "designer", "conversations"]);
  });

  it("removes duplicates, keeping the first", () => {
    expect(normaliseLayout({ order: ["chat", "chat", "files"] }).order).toEqual([
      "chat",
      "files",
      "diffs",
      "designer",
      "conversations",
    ]);
  });

  it("treats only a literal true as open, and drops an unusable width", () => {
    const n = normaliseLayout({
      open: { chat: "yes", files: true, diffs: 1, designer: true },
      widths: { chat: 0, files: Number.NaN, diffs: Infinity, designer: 500 },
    });
    expect(n.open.chat).toBe(false);
    expect(n.open.files).toBe(true);
    expect(n.open.diffs).toBe(false);
    expect(n.open.designer).toBe(true);
    expect(n.widths).toEqual({ designer: 500 });
  });

  it("rejects a width below the pane's minimum", () => {
    expect(normaliseLayout({ widths: { files: 10, chat: 10 } }).widths).toEqual({});
    expect(normaliseLayout({ widths: { chat: MIN_CHAT_WIDTH } }).widths).toEqual({
      chat: MIN_CHAT_WIDTH,
    });
  });

  it("falls back for an unknown or absent active pane", () => {
    expect(normaliseLayout({ active: "nonsense" }).active).toBe(DEFAULT_LAYOUT.active);
    expect(normaliseLayout(undefined).active).toBe(DEFAULT_LAYOUT.active);
    // `null` is only reachable from a CORRUPTED value (readLayout returns DEFAULT_LAYOUT when there
    // is no raw string at all), so it normalises to "all panes closed" like any empty object.
    expect(normaliseLayout(null)).toEqual(normaliseLayout({}));
    expect(visiblePanes(normaliseLayout(null))).toEqual([]);
    // A non-object yields "nothing open" rather than DEFAULT's two open panes: showing an empty
    // workspace is recoverable, restoring two panes the operator never asked for is not.
    const s = normaliseLayout("a string");
    expect(s.order).toEqual([...PANE_IDS]);
    expect(s.active).toBe(DEFAULT_LAYOUT.active);
    expect(visiblePanes(s)).toEqual([]);
  });
});

describe("the old rail's coverage, re-expressed", () => {
  it("SEPARATOR_PX is subtracted from the fill pane's share", () => {
    expect(SEPARATOR_PX).toBe(4);
    // Two panes in a 1000px row: files gets 1000 - 4 - chat's minimum at most.
    const l = openOf("files", "chat");
    expect(maxWidthFor(l, "files", 1000)).toBe(1000 - SEPARATOR_PX - MIN_CHAT_WIDTH);
  });

  it("a persisted layout survives a reload with its panes, order and widths", () => {
    const l = layoutReducer(openOf("files", "chat"), {
      type: "resize",
      id: "files",
      width: 380,
      containerWidth: 1400,
    });
    writeLayout(l);
    const reloaded = readLayout();
    expect(reloaded.open.files).toBe(true);
    expect(reloaded.widths.files).toBe(380);
    expect(visiblePanes(reloaded)).toEqual(["files", "chat"]);
  });
});