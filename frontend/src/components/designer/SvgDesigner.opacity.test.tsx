// @vitest-environment jsdom
// Opacity must reach the RENDERED canvas, not just the source text.
//
// THE REPORTED BUG: "it doesn't look like opacity controls are working. It didn't change
// the transparency at all on the object I had selected."
//
// The existing inspector test asserts `expect(attr(RECT, "opacity")).toBe("0.5")` — an
// assertion on the SOURCE STRING the editor emitted. That passes while the canvas shows
// nothing, because it never looks at what was mounted. These tests assert the INLINE
// element the operator actually sees, which is the only place the symptom lives.

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";

import { SvgDesigner } from "./SvgDesigner";

afterEach(cleanup);

const SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><rect id="a" x="10" y="10" width="20" height="20" fill="#ff0000"/></svg>`;

function Harness() {
  const [source, setSource] = useState(SVG);
  return <SvgDesigner source={source} onChange={setSource} />;
}

const canvas = () => screen.getByTestId("designer-svg-canvas");
const inlineRect = () => canvas().querySelector("#a");
const field = (id: string) => screen.getByTestId(`designer-svg-insp-${id}`) as HTMLInputElement;

/** Select #a by clicking it, which is how the operator opens the inspector. */
function selectRect() {
  const el = inlineRect()!;
  fireEvent.pointerDown(el, { clientX: 15, clientY: 15 });
  fireEvent.pointerUp(screen.getByTestId("designer-svg-viewport"), { clientX: 15, clientY: 15 });
}

describe("SvgDesigner — opacity reaches the rendered shape", () => {
  it("applies opacity to the INLINE element, not just the source", async () => {
    render(<Harness />);
    selectRect();
    await waitFor(() => expect(field("opacity")).toBeTruthy());

    fireEvent.change(field("opacity"), { target: { value: "0.5" } });
    fireEvent.blur(field("opacity"));

    // THE ASSERTION THE BUG ESCAPED: the mounted element, after the edit.
    await waitFor(() => {
      const el = inlineRect();
      expect(el, "the inline canvas should still contain #a").toBeTruthy();
      // THE COMPUTED VALUE, because the element's own style now carries the property and
      // the shape's appearance is what the operator is judging.
      expect(getComputedStyle(el!).opacity).toBe("0.5");
    });
  });

  it("applies 0 as fully transparent rather than dropping the attribute", async () => {
    // 0 is the value an operator is most likely to test, and `""` vs `"0"` is exactly the
    // kind of thing a truthiness check gets wrong.
    render(<Harness />);
    selectRect();
    await waitFor(() => expect(field("opacity")).toBeTruthy());

    fireEvent.change(field("opacity"), { target: { value: "0" } });
    fireEvent.blur(field("opacity"));

    await waitFor(() => expect(getComputedStyle(inlineRect()!).opacity).toBe("0"));
  });

  it("repaints the canvas on every opacity change, so the shape fades as it is typed", async () => {
    render(<Harness />);
    selectRect();
    await waitFor(() => expect(field("opacity")).toBeTruthy());

    // A number input fires change per value the spinner lands on; each must reach the DOM.
    for (const v of ["0.8", "0.6", "0.4", "0.2"]) {
      fireEvent.change(field("opacity"), { target: { value: v } });
      fireEvent.blur(field("opacity"));
      // eslint-disable-next-line no-await-in-loop
      await waitFor(() => expect(getComputedStyle(inlineRect()!).opacity).toBe(v));
    }
  });
});

describe("SvgDesigner — opacity is a 0..1 scale that SVG honours", () => {
  it("clamps an out-of-range value instead of writing one the renderer ignores", async () => {
    // THE SILENT NO-OP: opacity="15" is invalid per spec and renderers drop it, so the
    // shape does not change at all — indistinguishable from a broken control.
    render(<Harness />);
    selectRect();
    await waitFor(() => expect(field("opacity")).toBeTruthy());

    fireEvent.change(field("opacity"), { target: { value: "15" } });
    fireEvent.blur(field("opacity"));

    await waitFor(() => {
      const v = Number(getComputedStyle(inlineRect()!).opacity);
      // 15 > 1 reads as a percentage, so it becomes 0.15 — and whatever it is, the browser
      // must agree it is a real opacity.
      expect(v).not.toBe(1);
      expect(v).toBeGreaterThanOrEqual(0);
      expect(v).toBeLessThanOrEqual(1);
    });
  });

  it("reads a whole number above 1 as a percentage", async () => {
    render(<Harness />);
    selectRect();
    await waitFor(() => expect(field("opacity")).toBeTruthy());

    fireEvent.change(field("opacity"), { target: { value: "50" } });
    fireEvent.blur(field("opacity"));

    await waitFor(() => expect(getComputedStyle(inlineRect()!).opacity).toBe("0.5"));
  });

  it("offers a 0..1 range with a visible step, so the control moves", async () => {
    render(<Harness />);
    selectRect();
    await waitFor(() => expect(field("opacity")).toBeTruthy());
    const input = field("opacity");
    expect(input.getAttribute("min")).toBe("0");
    expect(input.getAttribute("max")).toBe("1");
    // A bare number input steps by 1, which for opacity jumps 0 -> 1 in a single click.
    expect(input.getAttribute("step")).toBe("0.1");
  });
});
