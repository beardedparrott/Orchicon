// paint — the pure geometry behind the brush, fill and crop tools.
//
// WHY THESE ARE THE TESTS THAT MATTER: jsdom has no 2D canvas, so nothing that calls
// ctx.* can be verified here. Every decision that can put a pixel in the wrong place —
// where a dab lands, whether a line has gaps, whether a soft edge falls off — is
// therefore pure, and is tested here. The canvas layer (apply.ts) only calls these.

import { describe, expect, it } from "vitest";

import {
  boundedRect,
  clampRect,
  dabAlphaAt,
  falloff,
  floodFillRegion,
  hexToRgba,
  linePoints,
  rgbaToHex,
  sameColour,
  strokeRect,
} from "./paint";

describe("linePoints — a fast drag must not leave dots", () => {
  it("includes the endpoint and nothing else for a zero-length move", () => {
    expect(linePoints({ x: 5, y: 5 }, { x: 5, y: 5 }, 1)).toEqual([{ x: 5, y: 5 }]);
  });

  it("spaces samples no further apart than `spacing`", () => {
    const pts = linePoints({ x: 0, y: 0 }, { x: 10, y: 0 }, 2);
    expect(pts.at(-1)).toEqual({ x: 10, y: 0 });
    for (let i = 1; i < pts.length; i += 1) {
      const d = Math.hypot(pts[i]!.x - pts[i - 1]!.x, pts[i]!.y - pts[i - 1]!.y);
      expect(d).toBeLessThanOrEqual(2.0001);
    }
  });

  it("lands exactly on the end point, not near it", () => {
    // A rounding error here paints a visible stub short of where the pointer went.
    const pts = linePoints({ x: 0, y: 0 }, { x: 7, y: 3 }, 2);
    expect(pts.at(-1)).toEqual({ x: 7, y: 3 });
  });

  it("covers a diagonal evenly", () => {
    const pts = linePoints({ x: 0, y: 0 }, { x: 10, y: 10 }, 1);
    expect(pts.length).toBeGreaterThanOrEqual(14);
  });

  it("never divides by zero on a degenerate spacing", () => {
    expect(linePoints({ x: 0, y: 0 }, { x: 3, y: 0 }, 0).length).toBeGreaterThan(0);
  });
});

describe("strokeRect — the undo patch must cover the brush's RADIUS", () => {
  it("pads the centre line by the radius on every side", () => {
    const r = strokeRect([{ x: 10, y: 10 }], 3, 100, 100);
    expect(r).toEqual({ x: 7, y: 7, width: 6, height: 6 });
  });

  it("clamps to the canvas instead of going negative", () => {
    const r = strokeRect([{ x: 1, y: 1 }], 5, 100, 100);
    expect(r.x).toBe(0);
    expect(r.y).toBe(0);
    expect(r.width).toBe(6);
  });

  it("clamps at the far edge", () => {
    const r = strokeRect([{ x: 99, y: 99 }], 5, 100, 100);
    expect(r.x + r.width).toBeLessThanOrEqual(100);
    expect(r.y + r.height).toBeLessThanOrEqual(100);
  });

  it("covers a whole multi-point drag", () => {
    const r = strokeRect([{ x: 10, y: 10 }, { x: 50, y: 40 }], 2, 100, 100);
    expect(r.x).toBe(8);
    expect(r.y).toBe(8);
    expect(r.x + r.width).toBe(52);
    expect(r.y + r.height).toBe(42);
  });

  it("is empty for no points", () => {
    expect(strokeRect([], 2, 100, 100).width).toBe(0);
  });
});

describe("falloff / dabAlphaAt — the soft edge", () => {
  it("is fully opaque everywhere inside a hard brush", () => {
    expect(falloff(0, 5, 0)).toBe(1);
    expect(falloff(4.9, 5, 0)).toBe(1);
  });

  it("is zero outside the radius", () => {
    expect(falloff(5.1, 5, 0)).toBe(0);
    expect(falloff(100, 5, 0.5)).toBe(0);
  });

  it("keeps a solid CORE for a soft brush, so the stroke is not watery", () => {
    // softness 1 => core is the centre point only; softness 0.5 => half the radius.
    expect(falloff(0, 10, 0.5)).toBe(1);
    expect(falloff(4, 10, 0.5)).toBe(1);
  });

  it("decreases monotonically out to the edge", () => {
    let prev = 1.1;
    for (let d = 0; d <= 10; d += 0.5) {
      const a = falloff(d, 10, 0.8);
      expect(a).toBeLessThanOrEqual(prev + 1e-9);
      prev = a;
    }
  });

  it("is 0 for a zero radius rather than NaN", () => {
    expect(falloff(0, 0, 0.5)).toBe(0);
  });

  it("measures from the pixel CENTRE, so a stroke does not stair-step", () => {
    // A dab centred on a pixel corner should treat the four neighbours equally.
    const a = dabAlphaAt(0, 0, { x: 1, y: 1 }, 2, 0);
    const b = dabAlphaAt(1, 0, { x: 1, y: 1 }, 2, 0);
    const c = dabAlphaAt(0, 1, { x: 1, y: 1 }, 2, 0);
    const d = dabAlphaAt(1, 1, { x: 1, y: 1 }, 2, 0);
    expect(a).toBe(b);
    expect(b).toBe(c);
    expect(c).toBe(d);
  });
});

describe("colour helpers", () => {
  it("parses the three hex forms", () => {
    expect(hexToRgba("#f00")).toEqual([255, 0, 0, 255]);
    expect(hexToRgba("#ff0000")).toEqual([255, 0, 0, 255]);
    expect(hexToRgba("#ff000080")).toEqual([255, 0, 0, 128]);
  });

  it("is transparent on nonsense instead of throwing", () => {
    expect(hexToRgba("nope")).toEqual([0, 0, 0, 0]);
    expect(hexToRgba("")).toEqual([0, 0, 0, 0]);
  });

  it("round-trips", () => {
    expect(rgbaToHex(...hexToRgba("#123456"))).toBe("#123456ff");
  });

  it("compares pixels EXACTLY, so a fill cannot leak through an antialiased edge", () => {
    const data = new Uint8ClampedArray([10, 20, 30, 255]);
    expect(sameColour(data, 0, 10, 20, 30, 255)).toBe(true);
    // One step off must NOT match — a tolerant fill floods the image.
    expect(sameColour(data, 0, 11, 20, 30, 255)).toBe(false);
  });
});

describe("floodFillRegion — the bucket tool", () => {
  /** A 4x4 buffer, all red, with a blue divider down column 2. */
  function divided(): Uint8ClampedArray {
    const data = new Uint8ClampedArray(4 * 4 * 4);
    for (let y = 0; y < 4; y += 1) {
      for (let x = 0; x < 4; x += 1) {
        const i = (y * 4 + x) * 4;
        const blue = x === 2;
        data[i] = blue ? 0 : 255;
        data[i + 1] = 0;
        data[i + 2] = blue ? 255 : 0;
        data[i + 3] = 255;
      }
    }
    return data;
  }

  it("fills only the connected region, stopping at the divider", () => {
    const data = divided();
    const region = floodFillRegion(data, 4, 4, 0, 0, [0, 255, 0, 255]);
    // Columns 0 and 1 only: 2 columns x 4 rows.
    expect(region.length).toBe(8);
  });

  it("does not cross the divider from the other side", () => {
    const region = floodFillRegion(divided(), 4, 4, 3, 0, [0, 255, 0, 255]);
    expect(region.length).toBe(4); // column 3 only
  });

  it("returns nothing when the target is already the fill colour", () => {
    // The infinite-loop guard: filling red with red would never terminate.
    expect(floodFillRegion(divided(), 4, 4, 0, 0, [255, 0, 0, 255])).toEqual([]);
  });

  it("returns nothing for a click outside the canvas", () => {
    expect(floodFillRegion(divided(), 4, 4, -1, 0, [0, 255, 0, 255])).toEqual([]);
    expect(floodFillRegion(divided(), 4, 4, 0, 99, [0, 255, 0, 255])).toEqual([]);
  });

  it("survives a full-image fill without blowing the stack", () => {
    // 200x200 = 40k pixels, all one colour: a recursive fill would die here.
    const size = 200;
    const data = new Uint8ClampedArray(size * size * 4);
    for (let i = 0; i < size * size; i += 1) {
      data[i * 4] = 255;
      data[i * 4 + 3] = 255;
    }
    const region = floodFillRegion(data, size, size, 0, 0, [0, 0, 255, 255]);
    expect(region.length).toBe(size * size);
  });
});

describe("boundedRect / clampRect — the patch AND the crop bounds", () => {
  it("tightly boxes a set of indices", () => {
    // Indices for (1,1), (2,1), (1,2), (2,2) in a 4-wide grid.
    const idx = [1 * 4 + 1, 1 * 4 + 2, 2 * 4 + 1, 2 * 4 + 2];
    expect(boundedRect(idx, 4, 4)).toEqual({ x: 1, y: 1, width: 2, height: 2 });
  });

  it("is empty for no indices", () => {
    expect(boundedRect([], 4, 4)).toEqual({ x: 0, y: 0, width: 0, height: 0 });
  });

  it("clamps a crop rect to the document", () => {
    expect(clampRect({ x: -10, y: -10, width: 40, height: 40 }, 20, 20)).toEqual({
      x: 0,
      y: 0,
      width: 20,
      height: 20,
    });
  });

  it("never produces a negative width from an inverted drag", () => {
    const r = clampRect({ x: 5, y: 5, width: -10, height: -10 }, 20, 20);
    expect(r.width).toBeGreaterThanOrEqual(0);
    expect(r.height).toBeGreaterThanOrEqual(0);
  });
});
