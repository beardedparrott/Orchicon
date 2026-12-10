// @vitest-environment jsdom
// The three editing surfaces must put their panels in the SAME places.
//
// BitmapSurface and PixelEditor both put LAYERS on the right. SvgDesigner put them on the
// LEFT with the inspector on the right, so an operator learning one surface had to
// re-learn the next. Chrome-like consistency is not cosmetic here: "where are the layers"
// is muscle memory, and a panel that moves per file type is a small constant tax on every
// switch.
//
// THE ASSERTION IS ON DOM ORDER, not on CSS. A test that checked `border-l` would pass while
// the panels sat in the wrong sequence, and visual order is what the operator experiences.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import { SvgDesigner } from "./SvgDesigner";

afterEach(cleanup);

const SVG = `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64">
  <rect id="a" x="0" y="0" width="32" height="32" fill="#f00"/>
  <rect id="b" x="32" y="32" width="32" height="32" fill="#00f"/>
</svg>`;

/** The row that holds inspector, canvas and layers, in DOM order. */
function panelOrder(): string[] {
  const viewport = screen.getByTestId("designer-svg-viewport");
  const row = viewport.parentElement!;
  return Array.from(row.children).map((el) => {
    const testid = el.getAttribute("data-testid");
    if (testid) return testid;
    // The viewport itself has a testid, but its wrapper may not; identify it explicitly.
    return el.contains(viewport) ? "designer-svg-viewport" : "unknown";
  });
}

describe("SvgDesigner — layers on the right, matching the raster surfaces", () => {
  it("orders the row as canvas | layers with nothing selected", () => {
    render(<SvgDesigner source={SVG} onChange={vi.fn()} />);
    // With nothing selected the inspector is absent, so the row is canvas | layers.
    const order = panelOrder();
    expect(order).toEqual(["designer-svg-viewport", "designer-svg-layers"]);
  });

  it("puts LAYERS LAST once a selection opens the inspector", () => {
    // THE ASSERTION THAT MATTERS: before the swap, layers came FIRST. Visual order is what
    // the operator experiences, so this is asserted on DOM order rather than on CSS.
    render(<SvgDesigner source={SVG} onChange={vi.fn()} />);
    // Layer refs are positional indexes, not element ids: `designer-svg-layer-select-0`
    // is the first layer in the tree.
    fireEvent.click(screen.getByTestId("designer-svg-layer-select-0"));
    const order = panelOrder();
    expect(order[0]).toBe("designer-svg-inspector");
    expect(order.at(-1)).toBe("designer-svg-layers");
    expect(order).toContain("designer-svg-viewport");
  });

  it("does not mount the inspector until something is selected", () => {
    // Nothing selected: the row is canvas | layers, which is the same left-to-right
    // convention with the (absent) left panel simply not there.
    render(<SvgDesigner source={SVG} onChange={vi.fn()} />);
    expect(screen.queryByTestId("designer-svg-inspector")).toBeNull();
    const order = panelOrder();
    expect(order.at(-1)).toBe("designer-svg-layers");
  });

});
