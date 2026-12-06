// @vitest-environment jsdom
// WorkspacePane.test.tsx — the pane chrome and its resize separator.
//
// WHAT IS WORTH PINNING HERE: the two things a screenshot cannot show.
//   1. THE SIZING CONTRACT — a fixed pane carries its px width and `flex: 0 0 auto`, while the fill
//      pane carries NO width and `flex: 1 1 0`. Getting that backwards makes every pane collapse to
//      its content and the layout silently stops being resizable.
//   2. THE SEPARATOR'S KEYBOARD AND DRAG BEHAVIOUR — `role="separator"` with aria-value* is the only
//      thing a keyboard operator and a screen reader have, and the sign convention (drag right =
//      grow the LEFT pane) is the rule most likely to be inverted by a refactor.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import { PaneSeparator, WorkspacePane, PANE_DRAG_MIME } from "./WorkspacePane";
import type { PaneSeparatorProps } from "./WorkspacePane";
import { MIN_CHAT_WIDTH, MIN_PANE_WIDTH, SEPARATOR_PX } from "./workspaceLayout";

afterEach(cleanup);

/** pointer — dispatch a pointer event with the coordinates React reads off it. */
function pointer(el: Element, type: string, clientX: number, pointerId = 1) {
  const e = new Event(type, { bubbles: true, cancelable: true }) as Event & Record<string, unknown>;
  e.clientX = clientX;
  e.pointerId = pointerId;
  el.dispatchEvent(e);
}

/** separatorProps — a separator driving a pane, with the callback spied on. */
function separatorProps(overrides: Partial<PaneSeparatorProps> = {}): PaneSeparatorProps {
  return {
    cssOrder: 1,
    label: "Resize File View",
    value: 320,
    min: MIN_PANE_WIDTH,
    max: 900,
    onResize: vi.fn(),
    startWidth: 320,
    sign: 1,
    ...overrides,
  };
}

/** renderSeparator — a separator in the DOM, with setPointerCapture stubbed for jsdom. */
function renderSeparator(overrides: Partial<PaneSeparatorProps> = {}) {
  const props = separatorProps(overrides);
  render(<PaneSeparator {...props} />);
  return { props, el: screen.getByTestId("pane-separator") };
}

/** pane — a rendered WorkspacePane with every callback spied on. */
function renderPane(overrides: Partial<React.ComponentProps<typeof WorkspacePane>> = {}) {
  const props = {
    id: "files" as const,
    title: "File View",
    cssOrder: 0,
    width: 320,
    minWidth: MIN_PANE_WIDTH,
    canMoveLeft: false,
    canMoveRight: true,
    onMove: vi.fn(),
    onClose: vi.fn(),
    onDropPane: vi.fn(),
    draggable: true,
    children: <div data-testid="pane-body">tree</div>,
    ...overrides,
  };
  render(<WorkspacePane {...props}>{props.children}</WorkspacePane>);
  return { props, el: screen.getByTestId("workspace-pane-files") };
}

beforeEach(() => {
  // jsdom implements neither, and the separator captures the pointer so a drag survives crossing
  // another pane. Without these the drag path throws before it can be tested.
  Element.prototype.setPointerCapture = vi.fn();
  Element.prototype.releasePointerCapture = vi.fn();
});

describe("WorkspacePane — chrome", () => {
  it("shows its title, a drag grip, both move buttons and a close button", () => {
    renderPane({ canMoveLeft: true });
    expect(screen.getByRole("heading", { name: "File View" })).toBeTruthy();
    expect(screen.getByTestId("pane-drag-files")).toBeTruthy();
    expect(screen.getByTestId("pane-move-left-files")).toBeTruthy();
    expect(screen.getByTestId("pane-move-right-files")).toBeTruthy();
    expect(screen.getByTestId("pane-close-files")).toBeTruthy();
    // The close button is NAMED by the title, so "Close File View" is unambiguous to a screen reader.
    expect(screen.getByLabelText("Close File View")).toBeTruthy();
  });

  it("disables a move button at the end of the order", () => {
    renderPane({ canMoveLeft: false, canMoveRight: false });
    expect((screen.getByTestId("pane-move-left-files") as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByTestId("pane-move-right-files") as HTMLButtonElement).disabled).toBe(true);
  });

  it("calls onMove with the direction, and onClose on the × button", () => {
    const { props } = renderPane({ canMoveLeft: true, canMoveRight: true });
    fireEvent.click(screen.getByTestId("pane-move-left-files"));
    fireEvent.click(screen.getByTestId("pane-move-right-files"));
    expect(props.onMove).toHaveBeenNthCalledWith(1, -1);
    expect(props.onMove).toHaveBeenNthCalledWith(2, 1);
    fireEvent.click(screen.getByTestId("pane-close-files"));
    expect(props.onClose).toHaveBeenCalledTimes(1);
  });

  it("HIDES the grip and the move buttons on a narrow screen", () => {
    // Below 768px there is one full-width pane: there is nothing to place, and a drag that does
    // nothing is worse than no control at all. The close button stays.
    renderPane({ draggable: false });
    expect(screen.queryByTestId("pane-drag-files")).toBeNull();
    expect(screen.queryByTestId("pane-move-left-files")).toBeNull();
    expect(screen.queryByTestId("pane-move-right-files")).toBeNull();
    expect(screen.getByTestId("pane-close-files")).toBeTruthy();
  });

  it("renders its children in the body", () => {
    renderPane();
    expect(screen.getByTestId("pane-body")).toBeTruthy();
  });
});

describe("WorkspacePane — sizing", () => {
  it("a fixed pane carries its px width and refuses to flex", () => {
    const { el } = renderPane({ width: 400, minWidth: MIN_PANE_WIDTH, cssOrder: 4 });
    expect(el.style.width).toBe("400px");
    expect(el.style.minWidth).toBe(`${MIN_PANE_WIDTH}px`);
    expect(el.style.flex).toBe("0 0 auto");
    // CSS `order` places the pane WITHOUT moving it in the DOM — see the file header.
    expect(el.style.order).toBe("4");
  });

  it("the FILL pane carries no width and takes the leftover space", () => {
    const { el } = renderPane({ width: undefined, minWidth: MIN_CHAT_WIDTH });
    expect(el.style.width).toBe("");
    // jsdom re-serialises the unitless `0` basis as `0px`; it is the same declaration.
    expect(el.style.flex.replace(/\s+/g, " ")).toBe("1 1 0px");
    expect(el.style.minWidth).toBe(`${MIN_CHAT_WIDTH}px`);
  });
});

describe("WorkspacePane — drag to reorder", () => {
  it("sets the pane mime on dragStart", () => {
    renderPane();
    const grip = screen.getByTestId("pane-drag-files");
    expect(grip.getAttribute("draggable")).toBe("true");
    const store: Record<string, string> = {};
    fireEvent.dragStart(grip, {
      dataTransfer: {
        setData: (mime: string, value: string) => {
          store[mime] = value;
        },
        effectAllowed: "",
        types: [],
      },
    });
    expect(store[PANE_DRAG_MIME]).toBe("files");
  });

  it("accepts a pane dropped on it and ignores a foreign drag", () => {
    const { props, el: pane } = renderPane();

    fireEvent.drop(pane, {
      dataTransfer: {
        getData: (mime: string) => (mime === PANE_DRAG_MIME ? "designer" : ""),
        types: [PANE_DRAG_MIME],
      },
    });
    expect(props.onDropPane).toHaveBeenCalledWith("designer");

    // An image dragged out of the file tree must NOT reorder anything.
    fireEvent.drop(pane, { dataTransfer: { getData: () => "", types: ["Files"] } });
    expect(props.onDropPane).toHaveBeenCalledTimes(1);
  });

  it("only advertises a drop while a pane drag is over it", () => {
    const { el } = renderPane();
    const paneDrag = fireEvent.dragOver(el, {
      dataTransfer: { types: [PANE_DRAG_MIME] },
    });
    expect(paneDrag).toBe(false); // preventDefault ran, so the browser knows it is a drop target
    const foreign = fireEvent.dragOver(el, { dataTransfer: { types: ["text/plain"] } });
    expect(foreign).toBe(true); // not prevented: the operator may still be dragging text
  });
});

describe("PaneSeparator — accessibility", () => {
  it("is a vertical separator carrying its own value, and is focusable", () => {
    const { el } = renderSeparator({ value: 350, min: 240, max: 900 });
    expect(el.getAttribute("role")).toBe("separator");
    expect(el.getAttribute("aria-orientation")).toBe("vertical");
    expect(el.getAttribute("aria-label")).toBe("Resize File View");
    // Without aria-value* a separator is decoration; with them it is a control.
    expect(el.getAttribute("aria-valuenow")).toBe("350");
    expect(el.getAttribute("aria-valuemin")).toBe("240");
    expect(el.getAttribute("aria-valuemax")).toBe("900");
    expect(el.getAttribute("tabindex")).toBe("0");
    expect(el.style.width).toBe(`${SEPARATOR_PX}px`);
  });

  it("omits aria-valuemax when the ceiling is unbounded", () => {
    // An unmeasured row has no ceiling; claiming `Infinity` would be a lie a screen reader reads out.
    const { el } = renderSeparator({ max: Number.POSITIVE_INFINITY });
    expect(el.getAttribute("aria-valuemax")).toBeNull();
  });
});

describe("PaneSeparator — keyboard", () => {
  it("ArrowRight grows the pane when the sign is +1, shrinks it when -1", () => {
    const grow = renderSeparator({ sign: 1 });
    fireEvent.keyDown(grow.el, { key: "ArrowRight" });
    expect(grow.props.onResize).toHaveBeenCalledWith(320 + 16);

    // A fresh document, so the second separator is the only one in it.
    cleanup();
    const shrink = renderSeparator({ sign: -1 });
    fireEvent.keyDown(shrink.el, { key: "ArrowRight" });
    expect(shrink.props.onResize).toHaveBeenCalledWith(320 - 16);
  });

  it("ArrowLeft is the inverse of ArrowRight", () => {
    const { props, el } = renderSeparator({ sign: 1 });
    fireEvent.keyDown(el, { key: "ArrowLeft" });
    expect(props.onResize).toHaveBeenCalledWith(320 - 16);
  });

  it("Home and End jump to the ceiling and floor", () => {
    const { props, el } = renderSeparator({ min: 240, max: 900 });
    fireEvent.keyDown(el, { key: "End" });
    expect(props.onResize).toHaveBeenCalledWith(900);
    fireEvent.keyDown(el, { key: "Home" });
    expect(props.onResize).toHaveBeenCalledWith(240);
  });
});

describe("PaneSeparator — pointer drag", () => {
  it("drags from the START width, in the direction the sign says", () => {
    const { props, el } = renderSeparator({ sign: 1, startWidth: 320 });
    pointer(el, "pointerdown", 500);
    pointer(el, "pointermove", 560);
    // Absolute from the start width, not accumulated: +60px from 500 is 380, not 320+60 twice.
    expect(props.onResize).toHaveBeenCalledWith(380);
  });

  it("shrinks with a negative sign", () => {
    const { props, el } = renderSeparator({ sign: -1, startWidth: 400 });
    pointer(el, "pointerdown", 500);
    pointer(el, "pointermove", 440);
    expect(props.onResize).toHaveBeenCalledWith(460);
  });

  it("ignores a move that never began with a pointerdown", () => {
    const { props, el } = renderSeparator();
    pointer(el, "pointermove", 600);
    expect(props.onResize).not.toHaveBeenCalled();
  });

  it("does not compound deltas across consecutive pointermove frames when startWidth updates", () => {
    const onResize = vi.fn();
    const { rerender } = render(
      <PaneSeparator
        label="Resize File View"
        value={320}
        min={240}
        max={900}
        startWidth={320}
        sign={1}
        cssOrder={1}
        onResize={onResize}
      />,
    );
    const el = screen.getByRole("separator", { name: "Resize File View" });
    pointer(el, "pointerdown", 500);
    pointer(el, "pointermove", 520);
    expect(onResize).toHaveBeenLastCalledWith(340);

    // Simulate parent updating startWidth after the first move.
    rerender(
      <PaneSeparator
        label="Resize File View"
        value={340}
        min={240}
        max={900}
        startWidth={340}
        sign={1}
        cssOrder={1}
        onResize={onResize}
      />,
    );
    pointer(el, "pointermove", 530);
    // Must be 320 + (530 - 500) = 350, NOT 340 + 30 = 370.
    expect(onResize).toHaveBeenLastCalledWith(350);
  });

  it("stops dragging on pointerup and releases the capture", () => {
    const { props, el } = renderSeparator();
    pointer(el, "pointerdown", 500);
    pointer(el, "pointerup", 560);
    const callsAfterUp = (props.onResize as ReturnType<typeof vi.fn>).mock.calls.length;
    pointer(el, "pointermove", 700);
    expect((props.onResize as ReturnType<typeof vi.fn>).mock.calls.length).toBe(callsAfterUp);
    expect(Element.prototype.releasePointerCapture).toHaveBeenCalled();
  });
});