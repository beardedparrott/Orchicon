// @vitest-environment jsdom
// SvgDesigner.test.tsx — the interactive canvas, driven the way an operator drives it:
// pointer events on the inline render, not by calling the component's internals.
//
// THE POINTEREVENT POLYFILL IS NOT OPTIONAL. jsdom has no PointerEvent, so
// testing-library falls back to a bare `Event` — which has NO clientX/clientY and no
// pointerId. Every coordinate assertion below would then silently read `undefined` and
// the drag math would compute with NaN while still "passing" any assertion that only
// checks a node exists. The polyfill is installed in `beforeAll` and removed in
// `afterAll`, because leaking it would change how every other file in the run behaves.
//
// COORDINATES ARE USER UNITS. jsdom lays nothing out, so getBoundingClientRect is all
// zeros and `canvasScale` falls back to `zoom` (1). With a `viewBox="0 0 100 100"`
// fixture, one client pixel is one user unit — which is what makes `clientX: 25` mean
// "user x 25" here.

import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useRef, useState } from "react";

import { findElement, parseSvg, type ParsedSvg } from "@/lib/designer/svgDoc";

import { SvgDesigner } from "./SvgDesigner";

/**
 * A stand-in for jsdom's missing PointerEvent, carrying the fields the canvas reads.
 *
 * `pointerId` is widened onto the init object because lib.dom's `MouseEventInit` does not
 * declare it (it lives on `PointerEventInit`, which jsdom never ships a constructor for) —
 * and `tsc -b`, which covers test files, rejects reading it from the narrow type.
 */
class PointerEventPolyfill extends MouseEvent {
  pointerId: number;
  constructor(type: string, init: MouseEventInit & { pointerId?: number } = {}) {
    super(type, init);
    this.pointerId = init.pointerId ?? 1;
  }
}

const changes = vi.fn();

/**
 * Harness — the parent that a real designer is.
 *
 * It holds the source and feeds the component's own output back in, which is the only way
 * undo, the inspector and the "Code and Preview cannot disagree" guarantee are actually
 * exercised rather than stubbed out.
 */
function Harness({ initial }: { initial: string }) {
  const [source, setSource] = useState(initial);
  const last = useRef("");
  return (
    <div>
      <SvgDesigner
        source={source}
        onChange={(next) => {
          last.current = next;
          changes(next);
          setSource(next);
        }}
      />
      <output data-testid="harness-source">{last.current}</output>
    </div>
  );
}

const FIXTURE = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><rect id="a" x="10" y="10" width="20" height="20" fill="#ff0000"/><ellipse id="b" cx="70" cy="70" rx="10" ry="5"/></svg>`;

/** Ref in the fixture: #a is the root's first child, so it addresses "0". */
const RECT = "0";

beforeAll(() => {
  (window as unknown as { PointerEvent: unknown }).PointerEvent = PointerEventPolyfill;
  (globalThis as unknown as { PointerEvent: unknown }).PointerEvent = PointerEventPolyfill;
});

afterAll(() => {
  delete (window as unknown as { PointerEvent?: unknown }).PointerEvent;
  delete (globalThis as unknown as { PointerEvent?: unknown }).PointerEvent;
});

beforeEach(() => {
  changes.mockClear();
});

afterEach(cleanup);

/**
 * The document the last edit produced, PARSED rather than string-matched.
 *
 * Assertions go through findElement because serialization legitimately rewrites quoting
 * and self-closing tags; a whole-output string match would fail on a change that is
 * correct and pass on one that is not.
 */
function lastOut(): ParsedSvg {
  const calls = changes.mock.calls;
  const source = calls[calls.length - 1][0] as string;
  return parseSvg(source);
}

const attr = (ref: string, name: string): string | null => findElement(lastOut(), ref).getAttribute(name);

/** The rendered canvas host, and the fixture shapes inside it. */
const canvas = (): HTMLElement => screen.getByTestId("designer-svg-canvas");
const inlineRect = (): Element | null => canvas().querySelector("#a");
const viewport = (): HTMLElement => screen.getByTestId("designer-svg-viewport");
const tool = (name: string): HTMLElement => screen.getByTestId(`designer-svg-tool-${name}`);
const field = (id: string): HTMLInputElement =>
  screen.getByTestId(`designer-svg-insp-${id}`) as HTMLInputElement;

/** Click a shape to select it: a pointer-down and an up at the same point. */
function select(id: string): void {
  const el = canvas().querySelector(`#${id}`)!;
  expect(el, `the inline canvas should contain #${id}`).toBeTruthy();
  fireEvent.pointerDown(el, { clientX: 15, clientY: 15 });
  fireEvent.pointerUp(viewport(), { clientX: 15, clientY: 15 });
}

describe("SvgDesigner — the interactive canvas", () => {
  it("renders the six tools and an inline canvas holding the source's shapes", () => {
    render(<Harness initial={FIXTURE} />);

    for (const name of ["select", "rect", "ellipse", "line", "text", "pan"]) {
      expect(tool(name), `tool ${name} is missing`).toBeTruthy();
    }
    // THE INLINE RENDER: the shape is a real element, not pixels inside an <img>.
    const rect = inlineRect();
    expect(rect).not.toBeNull();
    expect(rect!.getAttribute("fill")).toBe("#ff0000");
    // The read-only preview this replaced is gone, and Pan stays usable even though the
    // document could be broken — a camera does not edit.
    expect(screen.queryByTestId("designer-svg-preview")).toBeNull();
    expect((tool("pan") as HTMLButtonElement).disabled).toBe(false);
  });

  it("selects a shape: a bounding box, eight resize handles, a rotate handle, and its fill", () => {
    render(<Harness initial={FIXTURE} />);
    select("a");

    expect(screen.queryByTestId("designer-svg-selection-box")).not.toBeNull();
    for (const h of ["nw", "n", "ne", "e", "se", "s", "sw", "w"]) {
      expect(screen.queryByTestId(`designer-svg-handle-${h}`), `handle ${h} is missing`).not.toBeNull();
    }
    expect(screen.queryByTestId("designer-svg-handle-rotate")).not.toBeNull();
    expect(screen.queryByTestId("designer-svg-inspector")).not.toBeNull();
    expect(field("fill").value).toBe("#ff0000");
  });

  it("moves a shape with one history entry per DRAG, not per pointer move", () => {
    render(<Harness initial={FIXTURE} />);
    const rect = inlineRect()!;
    fireEvent.pointerDown(rect, { clientX: 15, clientY: 15 });
    fireEvent.pointerMove(viewport(), { clientX: 20, clientY: 25 });
    fireEvent.pointerMove(viewport(), { clientX: 25, clientY: 35 });
    fireEvent.pointerUp(viewport(), { clientX: 25, clientY: 35 });

    // A drag commits ONCE on release — the discipline lib/designer/history exists for.
    expect(changes).toHaveBeenCalledTimes(1);
    // From (15,15) to (25,35) is +10,+20, so the shape carries that as a translation.
    expect(attr(RECT, "transform")).toContain("translate(10 20)");
  });

  it("resizes from the se handle, leaving the opposite corner where it was", () => {
    render(<Harness initial={FIXTURE} />);
    select("a");

    const se = screen.getByTestId("designer-svg-handle-se");
    // The box is (10,10)-(30,30), so the se handle sits at (30,30).
    fireEvent.pointerDown(se, { clientX: 30, clientY: 30 });
    fireEvent.pointerMove(viewport(), { clientX: 40, clientY: 50 });
    fireEvent.pointerUp(viewport(), { clientX: 40, clientY: 50 });

    // Dragging +10,+20 grows the box to 30x40 and the anchored nw corner does not move.
    expect(attr(RECT, "x")).toBe("10");
    expect(attr(RECT, "y")).toBe("10");
    expect(attr(RECT, "width")).toBe("30");
    expect(attr(RECT, "height")).toBe("40");
  });

  it("rotates from the rotate handle", () => {
    render(<Harness initial={FIXTURE} />);
    select("a");

    // The handle sits a stem above the box's top edge: (20, 10 - 20).
    const handle = screen.getByTestId("designer-svg-handle-rotate");
    expect(handle.getAttribute("cx")).toBe("20");
    expect(handle.getAttribute("cy")).toBe("-10");
    // Swinging to (50,20) turns the pointer from straight up to straight east: 90 degrees.
    fireEvent.pointerDown(handle, { clientX: 20, clientY: -10 });
    fireEvent.pointerMove(viewport(), { clientX: 50, clientY: 20 });
    fireEvent.pointerUp(viewport(), { clientX: 50, clientY: 20 });

    // Rotated about the box's own centre, which is what makes the shape stay put.
    expect(attr(RECT, "transform")).toContain("rotate(90 20 20)");
  });

  it("draws a rect by dragging, selects it, and returns to the Select tool", () => {
    render(<Harness initial={FIXTURE} />);
    fireEvent.click(tool("rect"));

    fireEvent.pointerDown(viewport(), { clientX: 50, clientY: 10 });
    fireEvent.pointerMove(viewport(), { clientX: 80, clientY: 30 });
    fireEvent.pointerUp(viewport(), { clientX: 80, clientY: 30 });

    // Appended after the fixture's two shapes, so it is ref 2.
    expect(attr("2", "x")).toBe("50");
    expect(attr("2", "y")).toBe("10");
    expect(attr("2", "width")).toBe("30");
    expect(attr("2", "height")).toBe("20");
    // Back to Select, and the new shape is the selected one.
    expect(tool("rect").getAttribute("data-active")).toBe("false");
    expect(screen.queryByTestId("designer-svg-selection-box")).not.toBeNull();
    expect(field("width").value).toBe("30");
  });

  it("draws an ellipse by dragging", () => {
    render(<Harness initial={FIXTURE} />);
    fireEvent.click(tool("ellipse"));
    fireEvent.pointerDown(viewport(), { clientX: 50, clientY: 50 });
    fireEvent.pointerUp(viewport(), { clientX: 70, clientY: 60 });

    expect(attr("2", "cx")).toBe("60");
    expect(attr("2", "cy")).toBe("55");
    expect(attr("2", "rx")).toBe("10");
    expect(attr("2", "ry")).toBe("5");
  });

  it("draws a line by dragging", () => {
    render(<Harness initial={FIXTURE} />);
    fireEvent.click(tool("line"));
    fireEvent.pointerDown(viewport(), { clientX: 5, clientY: 5 });
    fireEvent.pointerUp(viewport(), { clientX: 45, clientY: 25 });

    expect(attr("2", "x1")).toBe("5");
    expect(attr("2", "y1")).toBe("5");
    expect(attr("2", "x2")).toBe("45");
    expect(attr("2", "y2")).toBe("25");
  });

  it("places text with a click rather than a drag", () => {
    render(<Harness initial={FIXTURE} />);
    fireEvent.click(tool("text"));
    fireEvent.pointerDown(viewport(), { clientX: 12, clientY: 34 });
    fireEvent.pointerUp(viewport(), { clientX: 12, clientY: 34 });

    expect(attr("2", "x")).toBe("12");
    expect(attr("2", "y")).toBe("34");
    expect(findElement(lastOut(), "2").textContent).toBe("Text");
  });

  it("edits the selected element through the inspector", () => {
    render(<Harness initial={FIXTURE} />);
    select("a");

    // Paint commits on Enter or blur, so half-typed CSS keywords never reach the document.
    fireEvent.change(field("fill"), { target: { value: "#00ff00" } });
    fireEvent.blur(field("fill"));
    expect(attr(RECT, "fill")).toBe("#00ff00");

    fireEvent.change(field("stroke-width"), { target: { value: "3" } });
    fireEvent.blur(field("stroke-width"));
    expect(attr(RECT, "stroke-width")).toBe("3");

    fireEvent.change(field("opacity"), { target: { value: "0.5" } });
    fireEvent.blur(field("opacity"));
    expect(attr(RECT, "opacity")).toBe("0.5");

    // Geometry fields go through setElementBounds, so x/y/w/h all stay consistent.
    fireEvent.change(field("x"), { target: { value: "25" } });
    fireEvent.blur(field("x"));
    expect(attr(RECT, "x")).toBe("25");
    expect(attr(RECT, "width")).toBe("20");

    fireEvent.change(field("width"), { target: { value: "40" } });
    fireEvent.blur(field("width"));
    expect(attr(RECT, "width")).toBe("40");
  });

  it("clearing a paint field removes the attribute instead of writing an empty one", () => {
    render(<Harness initial={FIXTURE} />);
    select("a");

    fireEvent.change(field("fill"), { target: { value: "" } });
    fireEvent.blur(field("fill"));

    // An explicit fill="" is a different thing from no fill at all: the second inherits,
    // the first paints nothing and the next reader has to interpret it.
    expect(findElement(lastOut(), RECT).hasAttribute("fill")).toBe(false);
  });

  it("reorders with Bring Forward and Send Backward, following the element to its new ref", () => {
    render(<Harness initial={FIXTURE} />);
    select("a");

    const order = (): string[] =>
      Array.from(canvas().children[0].children).map((el) => el.getAttribute("id") ?? "");
    expect(order()).toEqual(["a", "b"]);

    fireEvent.click(screen.getByTestId("designer-svg-bring-forward"));
    expect(order()).toEqual(["b", "a"]);

    fireEvent.click(screen.getByTestId("designer-svg-send-backward"));
    expect(order()).toEqual(["a", "b"]);

    // The selection follows the element across the reorder rather than being dropped.
    expect(field("fill").value).toBe("#ff0000");
  });

  it("removes the selection with Delete or Backspace, but not from inside a field", () => {
    render(<Harness initial={FIXTURE} />);

    fireEvent.keyDown(viewport(), { key: "Delete" });
    expect(changes).not.toHaveBeenCalled();

    select("a");
    fireEvent.keyDown(viewport(), { key: "Backspace" });
    expect(canvas().querySelector("#a")).toBeNull();
    // Undoing puts it back, which also proves the deletion went through the history.
    fireEvent.keyDown(viewport(), { key: "z", ctrlKey: true });
    expect(canvas().querySelector("#a")).not.toBeNull();

    // THE GUARD: a Backspace typed in the inspector deletes a character, not the shape.
    select("a");
    const before = changes.mock.calls.length;
    fireEvent.keyDown(field("fill"), { key: "Backspace" });
    expect(changes).toHaveBeenCalledTimes(before);
    expect(canvas().querySelector("#a")).not.toBeNull();

    // So does one in the source pane.
    fireEvent.keyDown(screen.getByTestId("designer-svg-source"), { key: "Delete" });
    expect(changes).toHaveBeenCalledTimes(before);
  });

  it("undoes and redoes through the shared history, on Ctrl or Cmd", () => {
    render(<Harness initial={FIXTURE} />);
    const vp = viewport();
    const src = (): HTMLTextAreaElement => screen.getByTestId("designer-svg-source") as HTMLTextAreaElement;

    // An inspector edit and a TYPED edit must share one stack: if they did not, Ctrl+Z
    // would undo the canvas but silently leave the source pane holding the old text.
    select("a");
    fireEvent.change(field("fill"), { target: { value: "#0000ff" } });
    fireEvent.blur(field("fill"));
    expect(inlineRect()!.getAttribute("fill")).toBe("#0000ff");

    fireEvent.change(src(), { target: { value: FIXTURE.replace("#ff0000", "#ff8800") } });
    expect(inlineRect()!.getAttribute("fill")).toBe("#ff8800");

    fireEvent.keyDown(vp, { key: "z", ctrlKey: true });
    expect(inlineRect()!.getAttribute("fill")).toBe("#0000ff");
    fireEvent.keyDown(vp, { key: "z", ctrlKey: true });
    expect(inlineRect()!.getAttribute("fill")).toBe("#ff0000");

    // Cmd, as on macOS: metaKey has to reach the same undo, and Shift+Z is the redo.
    fireEvent.keyDown(vp, { key: "z", metaKey: true, shiftKey: true });
    expect(inlineRect()!.getAttribute("fill")).toBe("#0000ff");
    // Ctrl+Y is the other spelling of redo.
    fireEvent.keyDown(vp, { key: "y", ctrlKey: true });
    expect(inlineRect()!.getAttribute("fill")).toBe("#ff8800");

    // Past the end of the stack, redo is a no-op and its button disables itself.
    fireEvent.keyDown(vp, { key: "z", ctrlKey: true, shiftKey: true });
    expect(inlineRect()!.getAttribute("fill")).toBe("#ff8800");
    expect((screen.getByTestId("designer-svg-redo") as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByTestId("designer-svg-undo") as HTMLButtonElement).disabled).toBe(false);
    expect(screen.queryByTestId("designer-svg-error")).toBeNull();

    // The buttons drive the same stack as the keys.
    fireEvent.click(screen.getByTestId("designer-svg-undo"));
    expect(inlineRect()!.getAttribute("fill")).toBe("#0000ff");
    expect((screen.getByTestId("designer-svg-redo") as HTMLButtonElement).disabled).toBe(false);
  });

  it("keeps Code and Preview in step, and the layout buttons show the right panes", () => {
    render(<Harness initial={FIXTURE} />);
    const textarea = screen.getByTestId("designer-svg-source") as HTMLTextAreaElement;

    // Canvas -> Code: a shape edited on the canvas is visible in the source.
    select("a");
    fireEvent.change(field("fill"), { target: { value: "#0000ff" } });
    fireEvent.blur(field("fill"));
    expect(textarea.value).toContain("#0000ff");

    // Code -> Canvas: typing in the source re-renders the inline canvas.
    fireEvent.change(textarea, { target: { value: FIXTURE.replace("#ff0000", "#00ff00") } });
    expect(inlineRect()!.getAttribute("fill")).toBe("#00ff00");

    fireEvent.click(screen.getByTestId("designer-svg-layout-code"));
    expect(screen.getByTestId("designer-svg-source")).toBeTruthy();
    expect(screen.queryByTestId("designer-svg-canvas")).toBeNull();

    fireEvent.click(screen.getByTestId("designer-svg-layout-preview"));
    expect(screen.queryByTestId("designer-svg-source")).toBeNull();
    expect(screen.getByTestId("designer-svg-canvas")).toBeTruthy();

    fireEvent.click(screen.getByTestId("designer-svg-layout-split"));
    expect(screen.getByTestId("designer-svg-source")).toBeTruthy();
    expect(screen.getByTestId("designer-svg-canvas")).toBeTruthy();
  });

  it("survives a parse error: keeps the last good render, alerts, and disables editing", () => {
    render(<Harness initial={FIXTURE} />);
    expect(screen.queryByTestId("designer-svg-error")).toBeNull();

    // A truncated tag, typed the way a half-written one arrives in the pane.
    fireEvent.change(screen.getByTestId("designer-svg-source"), { target: { value: "<svg><rect" } });

    expect(screen.getByTestId("designer-svg-error").getAttribute("role")).toBe("alert");
    // THE POINT OF THE LAST-GOOD RENDER: the operator is mid-typing, not destroying work.
    expect(inlineRect()).not.toBeNull();
    // Drawing needs a parseable tree to insert into; the camera does not.
    for (const name of ["rect", "ellipse", "line", "text"]) {
      expect((tool(name) as HTMLButtonElement).disabled, `${name} should be inert`).toBe(true);
    }
    expect((tool("pan") as HTMLButtonElement).disabled).toBe(false);

    // Restoring valid source clears the banner and re-enables the tools.
    fireEvent.change(screen.getByTestId("designer-svg-source"), { target: { value: FIXTURE } });
    expect(screen.queryByTestId("designer-svg-error")).toBeNull();
    expect((tool("rect") as HTMLButtonElement).disabled).toBe(false);
  });

  it("neuters script and event handlers in the render without shifting element indices", () => {
    const hostile = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><rect id="a" x="10" y="10" width="20" height="20" onclick="steal()"/><script>steal()</script><ellipse id="b" cx="70" cy="70" rx="10" ry="5"/></svg>`;
    render(<Harness initial={hostile} />);

    const root = canvas().children[0];
    // No handler survives, so a click cannot run markup from the document.
    expect(root.querySelector("#a")!.getAttribute("onclick")).toBeNull();
    expect(root.querySelector("script")!.textContent).toBe("");

    // THE REASON IT IS NEUTERED AND NOT REMOVED: an SvgRef is an element-child index, so
    // dropping the <script> would shift #b to index 1 and the hit test would select a
    // different shape than the one under the pointer.
    expect(root.children.length).toBe(3);
    select("b");
    // The inspector reads the ELLIPSE's box (cx-rx, cy-ry = 60,65 at 20x10) — not the
    // rect's, which is what an index shifted by the removed <script> would give.
    expect(field("x").value).toBe("60");
    expect(field("y").value).toBe("65");
    expect(field("width").value).toBe("20");
    expect(field("height").value).toBe("10");

    // The operator's own source is untouched: only the render is sanitized.
    expect((screen.getByTestId("designer-svg-source") as HTMLTextAreaElement).value).toBe(hostile);
  });
});