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

/**
 * A fixture covering every element the selection box must hug: a path, a group, a link
 * container and a text element, plus the rect/ellipse the other tests use.
 *
 * Refs, in document order of element children: a=0, b=1, p=2, grp=3 (its rect 3/0),
 * lk=4 (its rect 4/0), t=5.
 */
const SEL_FIXTURE = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><rect id="a" x="10" y="10" width="20" height="20" fill="#ff0000"/><ellipse id="b" cx="70" cy="70" rx="10" ry="5" fill="none"/><path id="p" d="M10 10 L30 30" fill="none" stroke="red"/><g id="grp"><rect x="1" y="1" width="5" height="5"/></g><a id="lk"><rect x="60" y="1" width="5" height="5"/></a><text id="t" x="12" y="34" font-size="16">Text</text></svg>`;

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
    // Opacity writes the element's own STYLE, which is the surface that wins the cascade
    // against an inline style or a stylesheet rule.
    expect(lastOut().doc.documentElement.querySelector("#a")!.getAttribute("style")).toContain(
      "opacity: 0.5",
    );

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

// ---------------------------------------------------------------------------
// Selection handles for <path>/<g>/<a>/<text>, text editing/resizing, the Layers
// panel and the always-on colour picker. The selectors below are the same ones the
// operator sees; nothing reaches into component internals.
// ---------------------------------------------------------------------------

/** Click a shape by element id: a pointer-down on it and an up at the same point. */
function selectAt(id: string, x: number, y: number): void {
  const el = canvas().querySelector(`#${id}`);
  expect(el, `the inline canvas should contain #${id}`).toBeTruthy();
  fireEvent.pointerDown(el!, { clientX: x, clientY: y });
  fireEvent.pointerUp(viewport(), { clientX: x, clientY: y });
}

describe("SvgDesigner — selection handles for path, g, a and text", () => {
  it("renders the box, all 8 handles and the rotate handle around each of them", () => {
    render(<Harness initial={SEL_FIXTURE} />);
    // The coordinates only place the click; the hit test resolves the ref from the
    // event TARGET, so what matters is which element receives the pointer-down.
    const cases: Array<[string, number, number]> = [
      ["p", 20, 20],
      ["grp", 3, 3],
      ["lk", 62, 3],
      ["t", 14, 30],
    ];
    for (const [id, x, y] of cases) {
      selectAt(id, x, y);
      expect(screen.queryByTestId("designer-svg-selection-box"), `selection box for #${id}`).not.toBeNull();
      for (const h of ["nw", "n", "ne", "e", "se", "s", "sw", "w"]) {
        expect(screen.queryByTestId(`designer-svg-handle-${h}`), `handle ${h} for #${id}`).not.toBeNull();
      }
      expect(screen.queryByTestId("designer-svg-handle-rotate"), `rotate handle for #${id}`).not.toBeNull();
      expect(screen.getByTestId("designer-svg-inspector")).toBeTruthy();
    }
  });

  it("prefers the live getBBox() over the attribute estimate when the element is rendered", () => {
    // jsdom has no getBBox; stubbing SVGElement.prototype stands in for a browser's
    // layout engine. The stub returns a box that DISAGREES with the path's attributes on
    // purpose, so the assertion proves which source the overlay actually used: a path's
    // attribute box would be (10,10,20,20), the measured one is (5,5,40,40).
    const proto = SVGElement.prototype as unknown as { getBBox?: () => DOMRect };
    proto.getBBox = () => new DOMRect(5, 5, 40, 40);
    try {
      render(<Harness initial={SEL_FIXTURE} />);
      selectAt("p", 20, 20);
      const box = screen.getByTestId("designer-svg-selection-box");
      expect(box.getAttribute("x")).toBe("5");
      expect(box.getAttribute("y")).toBe("5");
      expect(box.getAttribute("width")).toBe("40");
      expect(box.getAttribute("height")).toBe("40");
      // The handles hug the measured box too: the north handle sits at its top-middle.
      const north = screen.getByTestId("designer-svg-handle-n");
      expect(Number(north.getAttribute("x")) + Number(north.getAttribute("width")) / 2).toBe(25);
      expect(Number(north.getAttribute("y")) + Number(north.getAttribute("height")) / 2).toBe(5);
    } finally {
      delete proto.getBBox;
    }
  });
});

describe("SvgDesigner — <text> insert, inline edit and resize", () => {
  it("selects a freshly inserted <text> immediately, without a second click", () => {
    render(<Harness initial={FIXTURE} />);
    fireEvent.click(tool("text"));
    fireEvent.pointerDown(viewport(), { clientX: 12, clientY: 34 });
    fireEvent.pointerUp(viewport(), { clientX: 12, clientY: 34 });

    // Appended after the fixture's two shapes, so it is ref 2 — and SELECTED.
    expect(findElement(lastOut(), "2").localName).toBe("text");
    expect(findElement(lastOut(), "2").textContent).toBe("Text");
    expect(screen.queryByTestId("designer-svg-selection-box")).not.toBeNull();
    expect(screen.getByTestId("designer-svg-inspector").getAttribute("data-tag")).toBe("text");
  });

  it("edits text content inline on a double-click, committing on Enter", () => {
    render(<Harness initial={SEL_FIXTURE} />);
    selectAt("t", 14, 30);

    fireEvent.doubleClick(canvas().querySelector("#t")!);
    const editor = screen.getByTestId("designer-svg-text-editor") as HTMLInputElement;
    expect(editor.value).toBe("Text");

    fireEvent.change(editor, { target: { value: "Hello" } });
    fireEvent.keyDown(editor, { key: "Enter" });

    expect(findElement(lastOut(), "5").textContent).toBe("Hello");
    expect(canvas().querySelector("#t")!.textContent).toBe("Hello");
    // The editor is gone once committed.
    expect(screen.queryByTestId("designer-svg-text-editor")).toBeNull();
  });

  it("cancels the inline editor on Escape, leaving the document untouched", () => {
    render(<Harness initial={SEL_FIXTURE} />);
    selectAt("t", 14, 30);

    fireEvent.doubleClick(canvas().querySelector("#t")!);
    const editor = screen.getByTestId("designer-svg-text-editor") as HTMLInputElement;
    fireEvent.change(editor, { target: { value: "Discarded" } });
    const before = changes.mock.calls.length;
    fireEvent.keyDown(editor, { key: "Escape" });

    expect(screen.queryByTestId("designer-svg-text-editor")).toBeNull();
    // THE DOCUMENT IS UNTOUCHED — asserted by "no further change events", not by reading the
    // last one. `lastOut()` would throw when nothing has been emitted at all, and SELECTING a
    // shape is now a pure select that emits nothing: a zero-length move is not an edit, so
    // clicking to select no longer writes the document. Asserting the COUNT is both stronger
    // (it covers the no-writes-yet case) and correct regardless of how selection works.
    expect(changes).toHaveBeenCalledTimes(before);
    if (before > 0) {
      expect(findElement(lastOut(), "5").textContent).toBe("Text");
    }
  });

  it("ignores a double-click on a shape that is not text", () => {
    render(<Harness initial={SEL_FIXTURE} />);
    selectAt("a", 15, 15);
    fireEvent.doubleClick(canvas().querySelector("#a")!);
    expect(screen.queryByTestId("designer-svg-text-editor")).toBeNull();
  });

  it("edits text content and font-size in the inspector", () => {
    render(<Harness initial={SEL_FIXTURE} />);
    selectAt("t", 14, 30);

    fireEvent.change(field("content"), { target: { value: "Renamed" } });
    fireEvent.blur(field("content"));
    expect(findElement(lastOut(), "5").textContent).toBe("Renamed");

    fireEvent.change(field("font-size"), { target: { value: "24" } });
    fireEvent.blur(field("font-size"));
    expect(attr("5", "font-size")).toBe("24");
  });

  it("resizes <text> by its font size, anchored at the corner that did not move", () => {
    render(<Harness initial={SEL_FIXTURE} />);
    selectAt("t", 14, 30);

    // The handle coordinates are read from the DOM rather than hard-coded: the text's
    // attribute box is an estimate (38.4 x 16 for "Text" at font-size 16) and the exact
    // floats are not the point — the point is that a +10/+10 se drag scales the font.
    const se = screen.getByTestId("designer-svg-handle-se");
    const cx = Number(se.getAttribute("x")) + Number(se.getAttribute("width")) / 2;
    const cy = Number(se.getAttribute("y")) + Number(se.getAttribute("height")) / 2;
    fireEvent.pointerDown(se, { clientX: cx, clientY: cy });
    fireEvent.pointerMove(viewport(), { clientX: cx + 10, clientY: cy + 10 });
    fireEvent.pointerUp(viewport(), { clientX: cx + 10, clientY: cy + 10 });

    // Height 16 -> 26 is a factor of 26/16, so font-size 16 -> 26; the text's x is the
    // box's left edge (it did not move), and y tracks the anchored baseline.
    expect(attr("5", "font-size")).toBe("26");
    expect(attr("5", "x")).toBe("12");
    expect(attr("5", "y")).toBe("42");
    // No transform: text is resized by writing its own attributes.
    expect(findElement(lastOut(), "5").hasAttribute("transform")).toBe(false);
  });
});

describe("SvgDesigner — the Layers panel", () => {
  it("lists the selectable elements and selects from a row", () => {
    render(<Harness initial={FIXTURE} />);
    expect(screen.getByTestId("designer-svg-layers")).toBeTruthy();
    expect(screen.getByTestId("designer-svg-layer-select-0")).toBeTruthy();
    expect(screen.getByTestId("designer-svg-layer-select-1")).toBeTruthy();

    fireEvent.click(screen.getByTestId("designer-svg-layer-select-1"));
    expect(screen.getByTestId("designer-svg-inspector").getAttribute("data-tag")).toBe("ellipse");
    expect(field("rx").value).toBe("10");
  });

  it("reorders, hides, duplicates and deletes from the panel", () => {
    render(<Harness initial={FIXTURE} />);
    const order = (): string[] =>
      Array.from(canvas().children[0].children).map((el) => el.getAttribute("id") ?? "");
    expect(order()).toEqual(["a", "b"]);

    // Forward: #a (ref 0) moves after #b, which becomes ref 1.
    fireEvent.click(screen.getByTestId("designer-svg-layer-forward-0"));
    expect(order()).toEqual(["b", "a"]);

    // Hide #a, now ref 1: the attribute is written and the row reflects it.
    fireEvent.click(screen.getByTestId("designer-svg-layer-visibility-1"));
    expect(canvas().querySelector("#a")!.getAttribute("visibility")).toBe("hidden");
    expect(screen.getByTestId("designer-svg-layer-1").getAttribute("data-hidden")).toBe("true");
    // Showing it again removes the attribute entirely.
    fireEvent.click(screen.getByTestId("designer-svg-layer-visibility-1"));
    expect(canvas().querySelector("#a")!.hasAttribute("visibility")).toBe(false);

    // Duplicate #a: the clone lands right after it (ref 2), carries no id, and is selected.
    fireEvent.click(screen.getByTestId("designer-svg-layer-duplicate-1"));
    expect(order().length).toBe(3);
    expect(attr("2", "width")).toBe("20");
    expect(findElement(lastOut(), "2").getAttribute("id")).toBeNull();
    expect(screen.getByTestId("designer-svg-inspector")).toBeTruthy();

    // Delete the clone: it leaves the canvas and the selection clears with it.
    fireEvent.click(screen.getByTestId("designer-svg-layer-delete-2"));
    expect(order().length).toBe(2);
    expect(screen.queryByTestId("designer-svg-inspector")).toBeNull();
  });

  it("collapses to a rail and expands again", () => {
    render(<Harness initial={FIXTURE} />);
    fireEvent.click(screen.getByTestId("designer-svg-layers-toggle"));
    expect(screen.getByTestId("designer-svg-layers").getAttribute("data-open")).toBe("false");
    expect(screen.queryByTestId("designer-svg-layers-list")).toBeNull();

    fireEvent.click(screen.getByTestId("designer-svg-layers-toggle"));
    expect(screen.getByTestId("designer-svg-layers").getAttribute("data-open")).toBe("true");
    expect(screen.getByTestId("designer-svg-layers-list")).toBeTruthy();
  });
});

describe("SvgDesigner — the inspector's paint and stroke controls", () => {
  it("shows a usable colour picker for fill and stroke whatever the current value", () => {
    render(<Harness initial={SEL_FIXTURE} />);
    const fillPicker = (): HTMLInputElement =>
      screen.getByTestId("designer-svg-insp-fill-color") as HTMLInputElement;

    // A plain hex: the picker shows it exactly.
    selectAt("a", 15, 15);
    expect(fillPicker().value).toBe("#ff0000");
    expect(fillPicker().getAttribute("type")).toBe("color");

    // Clearing the fill removes the attribute — the picker is STILL there, on its
    // fallback value. That is the point of the always-on picker.
    fireEvent.change(field("fill"), { target: { value: "" } });
    fireEvent.blur(field("fill"));
    expect(findElement(lastOut(), "0").hasAttribute("fill")).toBe(false);
    expect(fillPicker().value).toBe("#000000");

    // "none" and a named colour also keep a usable picker: the path's fill is "none"
    // (fallback swatch) and its stroke is the named colour "red" (#ff0000).
    selectAt("p", 20, 20);
    expect(fillPicker().value).toBe("#000000");
    expect((screen.getByTestId("designer-svg-insp-stroke-color") as HTMLInputElement).value).toBe("#ff0000");

    // Changing the picker writes a hex paint.
    fireEvent.change(fillPicker(), { target: { value: "#00ff00" } });
    expect(attr("2", "fill")).toBe("#00ff00");
  });

  it("offers rx, stroke-dasharray and stroke-linecap controls", () => {
    render(<Harness initial={SEL_FIXTURE} />);
    selectAt("b", 70, 70);

    fireEvent.change(field("rx"), { target: { value: "15" } });
    fireEvent.blur(field("rx"));
    expect(attr("1", "rx")).toBe("15");

    // A dasharray is a LIST, so it commits as written rather than as a number.
    fireEvent.change(field("stroke-dasharray"), { target: { value: "4 2" } });
    fireEvent.blur(field("stroke-dasharray"));
    expect(attr("1", "stroke-dasharray")).toBe("4 2");

    fireEvent.change(screen.getByTestId("designer-svg-insp-stroke-linecap"), { target: { value: "round" } });
    expect(attr("1", "stroke-linecap")).toBe("round");
  });
});

// ---- in-file search (AC3) ---------------------------------------------------

describe("SvgDesigner — in-file search (AC3)", () => {
  const sourceTextarea = (): HTMLTextAreaElement =>
    screen.getByTestId("designer-svg-source") as HTMLTextAreaElement;

  it("Ctrl+F from INSIDE the source textarea opens the bar (D13)", () => {
    render(<Harness initial={FIXTURE} />);
    const ta = sourceTextarea();
    // Dispatched ON the textarea: without the find check running FIRST (before the
    // text-field bail-out), this chord would be swallowed and the bar never open.
    fireEvent.keyDown(ta, { key: "f", ctrlKey: true });
    expect(screen.getByTestId("find-in-file-bar")).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByTestId("find-in-file-input"));
  });

  it("typing counts matches and Enter selects the next one, wrapping", () => {
    render(<Harness initial={FIXTURE} />);
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    const input = screen.getByTestId("find-in-file-input");
    // FIXTURE has exactly two `id=` occurrences: id="a" then id="b".
    const first = FIXTURE.indexOf("id=");
    const second = FIXTURE.lastIndexOf("id=");
    expect(first).toBeGreaterThanOrEqual(0);
    expect(second).toBeGreaterThan(first);

    fireEvent.change(input, { target: { value: "id=" } });
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("1 / 2");

    const ta = sourceTextarea();
    // First match active: a real selection covering the query.
    expect(ta.selectionStart).toBe(first);
    expect(ta.selectionEnd).toBe(first + "id=".length);

    // Next -> second match.
    fireEvent.keyDown(input, { key: "Enter" });
    expect(ta.selectionStart).toBe(second);
    expect(ta.selectionEnd).toBe(second + "id=".length);

    // Wrap forward -> back to the first.
    fireEvent.keyDown(input, { key: "Enter" });
    expect(ta.selectionStart).toBe(first);

    // Shift+Enter from the first wraps backward to the last.
    fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
    expect(ta.selectionStart).toBe(second);
  });

  it("opening find from the preview layout switches to split (textarea visible)", () => {
    render(<Harness initial={FIXTURE} />);
    fireEvent.click(screen.getByTestId("designer-svg-layout-preview"));
    expect(screen.queryByTestId("designer-svg-source")).toBeNull();
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    expect(sourceTextarea()).toBeTruthy();
  });

  it("Esc closes the bar and the Find button returns", () => {
    render(<Harness initial={FIXTURE} />);
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    fireEvent.keyDown(screen.getByTestId("find-in-file-input"), { key: "Escape" });
    expect(screen.queryByTestId("find-in-file-bar")).toBeNull();
    expect(screen.getByTestId("find-in-file-open")).toBeTruthy();
  });
});
