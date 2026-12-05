// PixelEditor — the pure half of the editor, which is where its real logic lives.
//
// The component's canvas, rAF loop and pointer capture are browser behaviour (the
// QA step drives those); what a unit test can prove, and what would be miserable to
// debug through React state, is the geometry and the undo discipline:
//  - a fast drag must paint a LINE, not dots (Bresenham interpolation);
//  - a pointer→cell mapping must survive any zoom level;
//  - zoom must clamp to the 1x..32x the AC names.

import { describe, expect, it } from "vitest";

import {
  MAX_ZOOM,
  MIN_ZOOM,
  cellFromEvent,
  clampPixelZoom,
  lineCells,
} from "./PixelEditor";

/** A stand-in canvas whose rect we control. */
function fakeCanvas(width: number, height: number, cssWidth = width) {
  return {
    width,
    height,
    getBoundingClientRect: () => ({
      left: 0,
      top: 0,
      width: cssWidth,
      height: (cssWidth / width) * height,
      right: cssWidth,
      bottom: (cssWidth / width) * height,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    }),
  } as unknown as HTMLCanvasElement;
}

describe("cellFromEvent", () => {
  it("maps a pointer to the sprite cell under it", () => {
    // A 16x16 sprite displayed at 8x (128 CSS px): a pointer at CSS (80, 40) is
    // 80/128 = 0.625 across and 40/128 = 0.3125 down, i.e. cell (10, 5).
    const canvas = fakeCanvas(16, 16, 128);
    expect(cellFromEvent({ clientX: 80, clientY: 40 }, canvas)).toEqual({ x: 10, y: 5 });
  });

  it("maps the origin and the far corner", () => {
    const canvas = fakeCanvas(16, 16, 128);
    expect(cellFromEvent({ clientX: 0, clientY: 0 }, canvas)).toEqual({ x: 0, y: 0 });
    // The last cell, not one past it: floor(127/128*16) = 15.
    expect(cellFromEvent({ clientX: 127, clientY: 127 }, canvas)).toEqual({ x: 15, y: 15 });
  });

  it("is independent of the zoom prop — the rect already encodes it", () => {
    // The canvas is SCALED BY CSS, so the rect's width is sprite-width * zoom. The
    // mapping therefore needs no zoom argument; passing one was a latent bug where
    // a stale zoom would misplace every stroke.
    const at8x = fakeCanvas(16, 16, 128);
    const at32x = fakeCanvas(16, 16, 512);
    // The same fractional position maps to the same cell either way.
    expect(cellFromEvent({ clientX: 64, clientY: 0 }, at8x)).toEqual(
      cellFromEvent({ clientX: 256, clientY: 0 }, at32x),
    );
  });

  it("returns null for a canvas with no box (not yet laid out)", () => {
    const canvas = fakeCanvas(16, 16, 0);
    expect(cellFromEvent({ clientX: 0, clientY: 0 }, canvas)).toBeNull();
  });
});

describe("lineCells", () => {
  it("fills the cells BETWEEN two samples, so a fast drag paints a line", () => {
    // Without interpolation a 20px drag paints two dots instead of a stroke.
    const cells = lineCells({ x: 0, y: 0 }, { x: 5, y: 0 });
    expect(cells).toHaveLength(6);
    expect(cells[0]).toEqual({ x: 0, y: 0 });
    expect(cells[5]).toEqual({ x: 5, y: 0 });
    for (let i = 1; i < 5; i += 1) expect(cells[i]!.x).toBe(i);
  });

  it("is symmetric in both directions", () => {
    // A drag from A to B and from B to A must paint the same stroke.
    const forward = lineCells({ x: 0, y: 0 }, { x: 4, y: 4 });
    const backward = lineCells({ x: 4, y: 4 }, { x: 0, y: 0 });
    expect(backward).toEqual([...forward].reverse());
  });

  it("handles a negative (leftward / upward) drag", () => {
    const cells = lineCells({ x: 5, y: 5 }, { x: 0, y: 0 });
    expect(cells[0]).toEqual({ x: 5, y: 5 });
    expect(cells.at(-1)).toEqual({ x: 0, y: 0 });
    // Monotonically decreasing in both axes.
    for (let i = 1; i < cells.length; i += 1) {
      expect(cells[i]!.x).toBeLessThanOrEqual(cells[i - 1]!.x);
      expect(cells[i]!.y).toBeLessThanOrEqual(cells[i - 1]!.y);
    }
  });

  it("handles a single-cell drag", () => {
    expect(lineCells({ x: 3, y: 3 }, { x: 3, y: 3 })).toEqual([{ x: 3, y: 3 }]);
  });

  it("terminates on a long diagonal across a whole sprite", () => {
    // The guard exists so a pathological input cannot spin forever; a 512-cell
    // diagonal must complete rather than hit it.
    const cells = lineCells({ x: 0, y: 0 }, { x: 511, y: 511 });
    expect(cells.length).toBe(512);
    expect(cells.at(-1)).toEqual({ x: 511, y: 511 });
  });
});

describe("zoom clamping", () => {
  it("clamps to the 1x..32x range the AC names", () => {
    expect(MIN_ZOOM).toBe(1);
    expect(MAX_ZOOM).toBe(32);
    expect(clampPixelZoom(0)).toBe(1);
    expect(clampPixelZoom(-5)).toBe(1);
    expect(clampPixelZoom(8)).toBe(8);
    expect(clampPixelZoom(99)).toBe(32);
  });

  it("rounds to a whole multiple and floors garbage", () => {
    // A fractional zoom on a pixel canvas produces a half-pixel seam.
    expect(clampPixelZoom(7.6)).toBe(8);
    expect(clampPixelZoom(NaN)).toBe(1);
  });
});
