// @vitest-environment jsdom
// -workspace-row-separators.test.tsx — the row AS RENDERED: one resize handle per gap, always.
//
// WHY THIS FILE EXISTS ALONGSIDE THE PURE-FUNCTION TESTS: `separatorPairs` is trivially correct in
// isolation, and that is exactly the trap. The AC1 defect PR review rejected was NOT in the pure
// layer — it was in the ROUTE, which rendered four HANDNAMED pairs:
//
//     separatorBetween(visible[0] ?? "files", "chat")   // -> null once chat is first
//     separatorBetween("chat", "conversations")         // -> a gap chat no longer borders
//     separatorBetween("conversations", "designer")
//     separatorBetween("designer", "diffs")
//
// The helper began `const i = visible.indexOf(rightId); if (i <= 0) return null;`, so ONE reorder —
// chat moved to the row's first position — made every handle return null and the row lost resizing
// entirely. A reducer unit test cannot see that: only a test that composes a row from the same
// pieces the route uses and then REORDERS IT can. This file does that.
//
// It mirrors the route's own three steps — visible -> the panes the row draws -> separatorPairs ->
// one <PaneSeparator> per gap — using the REAL WorkspacePane/PaneSeparator components, so a
// regression in the composition shows up as the wrong number of handles in the DOM. The route itself
// cannot be rendered by this repo's test setup (providers + sockets), so `-workspace-layout-wiring.test.ts`
// pins that the route really does compose the row this way and that no call site names a pair; this
// file proves the composition behaves. Together they make "separators survive a reorder" a checked
// claim rather than an asserted one.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useState } from "react";
// `act` comes from testing-library, NOT from react: React's own export warns
// "The current testing environment is not configured to support act(...)" unless the caller also
// sets globalThis.IS_REACT_ACT_ENVIRONMENT, which the rest of this repo deliberately does not do.
// RTL's export wraps the flag itself, so a drag here is flushed without the noise.
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";

import { PaneSeparator, WorkspacePane } from "./WorkspacePane";
import {
  DEFAULT_LAYOUT,
  PANE_LABELS,
  fillPane,
  layoutReducer,
  minWidthFor,
  resizeTarget,
  separatorPairs,
  visiblePanes,
  type LayoutAction,
  type PaneId,
  type WorkspaceLayout,
} from "./workspaceLayout";

afterEach(cleanup);

beforeEach(() => {
  // jsdom implements neither, and the separator captures the pointer so a drag survives crossing
  // another pane.
  Element.prototype.setPointerCapture = vi.fn();
  Element.prototype.releasePointerCapture = vi.fn();
});

const ROW_WIDTH = 1400;

/**
 * WorkspaceRow — the row the route draws, reduced by the REAL layoutReducer.
 *
 * The composition is deliberately the route's: derive the panes being drawn, derive the gaps
 * between them, map each gap to ONE <PaneSeparator>. No pane is named at any call site — that is the
 * property under test.
 */
function WorkspaceRow({
  seed = DEFAULT_LAYOUT,
  narrow = false,
}: {
  seed?: WorkspaceLayout;
  narrow?: boolean;
}) {
  const [layout, setLayout] = useState<WorkspaceLayout>(seed);
  const act = (action: LayoutAction) => setLayout((cur) => layoutReducer(cur, action));

  const visible = visiblePanes(layout);
  // Below 768px the row is ONE pane wide, so there is no on-screen gap for a handle to sit in.
  const panes: PaneId[] = narrow ? (layout.open[layout.active] ? [layout.active] : []) : visible;
  const pairs = separatorPairs(panes);
  // The REAL fill rule, not a reimplementation of it: the one open pane that absorbs the leftover
  // width. Getting it wrong inverts every separator's sign.
  const fill = fillPane(layout);

  return (
    <div data-testid="workspace-row" style={{ display: "flex", width: ROW_WIDTH }}>
      {pairs.map((pair) => {
        const target = resizeTarget(layout, pair.leftId, pair.rightId);
        const current = layout.widths[target.id] ?? minWidthFor(target.id);
        return (
          <PaneSeparator
            key={`sep-${pair.leftId}-${pair.rightId}`}
            cssOrder={pair.index * 2 - 1}
            label={`Resize ${PANE_LABELS[target.id]}`}
            value={current}
            min={minWidthFor(target.id)}
            max={ROW_WIDTH}
            onResize={(width) =>
              act({ type: "resize", id: target.id, width, containerWidth: ROW_WIDTH })
            }
            startWidth={current}
            sign={target.sign}
          />
        );
      })}
      {panes.map((id) => {
        const i = visible.indexOf(id);
        return (
          <WorkspacePane
            key={id}
            id={id}
            title={PANE_LABELS[id]}
            cssOrder={i * 2}
            width={id === fill ? undefined : layout.widths[id]}
            minWidth={minWidthFor(id)}
            canMoveLeft={i > 0}
            canMoveRight={i >= 0 && i < visible.length - 1}
            onMove={(dir) => act({ type: "move", id, dir })}
            onClose={() => act({ type: "close", id })}
            onDropPane={(dragged) => act({ type: "reorder", id: dragged, toIndex: i })}
            draggable={!narrow}
          >
            <div data-testid={`body-${id}`} />
          </WorkspacePane>
        );
      })}
    </div>
  );
}

/**
 * openLayout — a layout with EXACTLY these panes open, as a reachable reducer state.
 *
 * Built from an all-closed baseline rather than DEFAULT_LAYOUT: the default has Chat and
 * Conversations open, so inheriting it would silently add panes to the fixture and change how many
 * gaps the row has to fill.
 */
function openLayout(...ids: PaneId[]): WorkspaceLayout {
  const open = { files: false, chat: false, diffs: false, designer: false, conversations: false };
  for (const id of ids) open[id] = true;
  return { ...DEFAULT_LAYOUT, open, active: ids[0] ?? DEFAULT_LAYOUT.active };
}

/** handleLabels — the resize handles on screen, in DOM order. */
function handleLabels(): string[] {
  return screen.getAllByRole("separator").map((el) => el.getAttribute("aria-label") ?? "");
}

/** handleValues — each handle's aria-valuenow, in DOM order. */
function handleValues(): number[] {
  return screen.getAllByRole("separator").map((el) => Number(el.getAttribute("aria-valuenow")));
}

/**
 * pointer — a native pointer event carrying the coordinates React reads off it.
 *
 * WHY NOT fireEvent.pointerDown: jsdom has no PointerEvent with a usable clientX, so the event
 * arrives with `clientX: undefined`, the separator computes `startWidth + sign * NaN`, the reducer's
 * clamp sees a non-finite width and returns the FLOOR — every drag in this file silently lands on
 * 240 and the test proves nothing. Assigning the property on a plain Event is what WorkspacePane.test.tsx
 * does, and it is the only form that reaches the handler with real coordinates here.
 */
function pointer(el: Element, type: string, clientX: number, pointerId = 1) {
  const e = new Event(type, { bubbles: true, cancelable: true }) as Event & Record<string, unknown>;
  e.clientX = clientX;
  e.pointerId = pointerId;
  el.dispatchEvent(e);
}

/**
 * dragTo — press on a handle, move it to an absolute X, release there.
 *
 * Wrapped in `act()` because this row REDUCES: without it React's state update is not flushed before
 * the next assertion, so the read-back aria-valuenow is the OLD value and a working drag looks
 * exactly like a dead one. (WorkspacePane.test.tsx gets away without it because its onResize is a
 * spy that needs no re-render.)
 */
function dragTo(sep: Element, fromX: number, toX: number) {
  act(() => {
    pointer(sep, "pointerdown", fromX);
    pointer(sep, "pointermove", toX);
    pointer(sep, "pointerup", toX);
  });
}

describe("the rendered row — separators track the row, not the call site", () => {
  it("renders one handle per gap between the panes it draws", () => {
    render(<WorkspaceRow seed={openLayout("files", "chat", "conversations")} />);
    expect(visiblePanes(openLayout("files", "chat", "conversations"))).toHaveLength(3);
    // Three panes, two gaps. The first gap drives File View (grow right); the second drives
    // Conversations, because Chat is the fill pane and so is the one that gives way.
    expect(handleLabels()).toEqual(["Resize File View", "Resize Conversations"]);
  });

  it("REORDING KEEPS EVERY HANDLE — the AC1 regression", () => {
    // Moving Chat to the FIRST position is the exact reorder that killed all four hardcoded pairs:
    // `visible.indexOf("chat")` became 0 and the old helper bailed with null.
    const seed = openLayout("files", "chat", "conversations");
    render(<WorkspaceRow seed={seed} />);
    expect(handleLabels()).toEqual(["Resize File View", "Resize Conversations"]);

    fireEvent.click(screen.getByTestId("pane-move-left-chat"));
    // Chat is now first, so the two gaps are (chat, files) and (files, conversations). File View
    // sits BETWEEN them and is the only fixed pane — Chat is the fill pane — so both handles drive
    // File View, one shrinking it and the other growing it.
    expect(handleLabels()).toEqual(["Resize File View", "Resize File View"]);
    expect(screen.getAllByRole("separator")).toHaveLength(2);
    // And each still resizes its OWN pane the right way: gap 1 drives File View with sign -1
    // (it is the fill pane's right neighbour), so dragging right SHRINKS it.
    const first = screen.getAllByRole("separator")[0]!;
    dragTo(first, 400, 440);
    // Sign -1 because Chat is the fill pane and this handle sits to its RIGHT: dragging right takes
    // width away from File View rather than adding it.
    expect(handleValues()[0]).toBe(seed.widths.files! - 40);
    // The second gap drives File View with sign +1 (File View is not the fill pane), so dragging
    // right GROWS the same pane. Measured against the value the first drag left behind, because
    // startWidth is read at render time and the first drag already moved the pane.
    const second = screen.getAllByRole("separator")[1]!;
    const beforeSecond = handleValues()[1]!;
    dragTo(second, 600, 640);
    expect(handleValues()[1]).toBe(beforeSecond + 40);
  });

  it("CLOSING A PANE CLOSES ITS HANDLE, and the gap left behind gets one", () => {
    render(<WorkspaceRow seed={openLayout("files", "chat", "designer", "conversations")} />);
    expect(screen.getAllByRole("separator")).toHaveLength(3);

    fireEvent.click(screen.getByTestId("pane-close-chat"));
    // Four panes -> three: the handle that bordered the closed pane is gone and the two remaining
    // gaps each have one. A row that kept a handle per pane, or one that named pairs, would leave a
    // stale handle here pointing at a pane that is no longer on screen.
    expect(screen.queryByTestId("workspace-pane-chat")).toBeNull();
    expect(screen.getAllByRole("separator")).toHaveLength(2);
    // With Chat closed the fill pane is the LAST visible pane (Conversations), so the first gap
    // drives File View and the second drives Designer.
    expect(handleLabels()).toEqual(["Resize File View", "Resize Designer"]);
  });

  it("DRAWS NO HANDLE when the row is one pane wide (narrow fallback)", () => {
    render(<WorkspaceRow seed={openLayout("files", "chat", "conversations")} narrow />);
    // Three panes open, one drawn: there is no on-screen gap for a handle to sit in, so the row has
    // a single child and no separator at all.
    expect(screen.getByTestId("workspace-row").children).toHaveLength(1);
    expect(screen.queryByRole("separator")).toBeNull();
  });

  it("a drag on a handle resizes the pane that handle borders", () => {
    render(<WorkspaceRow seed={openLayout("files", "chat")} />);
    expect(handleValues()).toEqual([320]);
    dragTo(screen.getByRole("separator"), 500, 580);
    // Dragging right GROWS the left pane of the gap (File View) — resizeTarget's sign convention.
    expect(handleValues()[0]).toBe(400);
    // Keyboard does the same thing, one KEY_STEP at a time.
    fireEvent.keyDown(screen.getByRole("separator"), { key: "Home" });
    expect(handleValues()[0]).toBe(240);
  });

  it("every handle is a labelled, focusable separator with a value range", () => {
    render(<WorkspaceRow seed={openLayout("files", "chat", "conversations")} />);
    for (const sep of screen.getAllByRole("separator")) {
      expect(sep.getAttribute("aria-orientation")).toBe("vertical");
      expect(sep.getAttribute("aria-label")?.startsWith("Resize ")).toBe(true);
      expect(sep.getAttribute("tabindex")).toBe("0");
      expect(sep.getAttribute("aria-valuemin")).not.toBeNull();
      expect(sep.getAttribute("aria-valuemax")).not.toBeNull();
    }
  });
});