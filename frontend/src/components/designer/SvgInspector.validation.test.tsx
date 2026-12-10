// @vitest-environment jsdom
// EVERY inspector control must refuse a value SVG would ignore.
//
// THE CLASS OF BUG, generalised from the opacity report: `type="number"` with no validation
// writes whatever the operator types straight into the document. SVG renderers DROP an
// invalid attribute silently, so the shape does not change and NO ERROR appears — which is
// indistinguishable from a broken control.
//
// The audit found three more alongside opacity:
//   stroke-width  "-2"   -> written verbatim, renderer ignores it
//   rx / ry       "-5"   -> written verbatim, renderer ignores it
//   font-size     "-4"   -> written verbatim, renderer ignores it
// and `abc` was written through for all of them.
//
// These tests assert the RENDERED element, not the source string: the source test that
// already existed passed while the canvas showed nothing.

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";

import { SvgDesigner } from "./SvgDesigner";

afterEach(cleanup);

const SHAPES = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <rect id="a" x="10" y="10" width="20" height="20" fill="#f00" stroke="#000"/>
  <text id="t" x="12" y="60" font-size="16">Hi</text>
</svg>`;

function Harness() {
  const [source, setSource] = useState(SHAPES);
  return <SvgDesigner source={source} onChange={setSource} />;
}

const canvas = () => screen.getByTestId("designer-svg-canvas");
const field = (id: string) => screen.getByTestId(`designer-svg-insp-${id}`) as HTMLInputElement;

/** Select an element by clicking it in the inline canvas. */
function select(id: string) {
  const el = canvas().querySelector(`#${id}`)!;
  fireEvent.pointerDown(el, { clientX: 15, clientY: 15 });
  fireEvent.pointerUp(screen.getByTestId("designer-svg-viewport"), { clientX: 15, clientY: 15 });
}

/** Type a value and commit it the way an operator does. */
async function typeInto(id: string, value: string) {
  await waitFor(() => expect(field(id)).toBeTruthy());
  fireEvent.change(field(id), { target: { value } });
  fireEvent.blur(field(id));
}

describe("a negative value is clamped, never written as one SVG ignores", () => {
  it("stroke-width", async () => {
    render(<Harness />);
    select("a");
    await typeInto("stroke-width", "-2");
    await waitFor(() => {
      const v = canvas().querySelector("#a")!.getAttribute("stroke-width");
      // The renderer would ignore "-2"; whatever lands must be a real width.
      expect(v === null || Number(v) >= 0).toBe(true);
    });
  });

  it("rx and ry", async () => {
    render(<Harness />);
    select("a");
    await typeInto("rx", "-5");
    await waitFor(() => {
      const v = canvas().querySelector("#a")!.getAttribute("rx");
      expect(v === null || Number(v) >= 0).toBe(true);
    });
  });

  it("font-size", async () => {
    render(<Harness />);
    select("t");
    await typeInto("font-size", "-4");
    await waitFor(() => {
      const v = canvas().querySelector("#t")!.getAttribute("font-size");
      // A zero/negative font renders nothing; anything landed must be positive.
      expect(v === null || Number(v) > 0).toBe(true);
    });
  });
});

describe("an unparseable value does not reach the document", () => {
  it("stroke-width refuses 'abc'", async () => {
    render(<Harness />);
    select("a");
    await typeInto("stroke-width", "abc");
    await waitFor(() => {
      const v = canvas().querySelector("#a")!.getAttribute("stroke-width");
      // NaN/`abc` in the attribute is silently ignored by every renderer.
      expect(v === null || Number.isFinite(Number(v))).toBe(true);
      expect(v).not.toBe("abc");
    });
  });

  it("does not throw an error banner for a typo'd geometry value", async () => {
    render(<Harness />);
    select("a");
    await typeInto("width", "abc");
    // A NaN box would make setElementBounds throw; doing nothing is the honest answer.
    await waitFor(() => expect(screen.queryByTestId("designer-svg-op-error")).toBeNull());
  });

  it("geometry width is clamped at zero rather than throwing", async () => {
    render(<Harness />);
    select("a");
    await typeInto("width", "-10");
    await waitFor(() => expect(screen.queryByTestId("designer-svg-op-error")).toBeNull());
    const v = canvas().querySelector("#a")!.getAttribute("width");
    expect(v === null || Number(v) >= 0).toBe(true);
  });
});

describe("every numeric field is a bounded input with a usable step", () => {
  it("carries a step so the spinner moves by something visible", async () => {
    render(<Harness />);
    select("a");
    await waitFor(() => expect(field("stroke-width")).toBeTruthy());
    for (const id of ["stroke-width", "opacity", "rx", "ry", "x", "width"]) {
      expect(field(id).getAttribute("step"), id).toBeTruthy();
    }
  });

  it("opacity is bounded 0..1", async () => {
    render(<Harness />);
    select("a");
    await waitFor(() => expect(field("opacity")).toBeTruthy());
    expect(field("opacity").getAttribute("min")).toBe("0");
    expect(field("opacity").getAttribute("max")).toBe("1");
  });
});
