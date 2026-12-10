// BitmapViewport — the zoom maths, and the guarantees the component makes.
//
// WHY THE LOGIC IS SEPARATE: this repo's jsdom setup has no 2D canvas, so the paint
// effect cannot be exercised here. `fitZoom` and `stepZoom` are pure and are what
// actually decide whether the operator sees their whole image, so they are tested
// directly; the component-level rendering is verified in the browser.
//
// THE CASE THAT MATTERS: a 2208x1800 image in a narrow pane. If fit picked a zoom
// that overflows, the operator would open their file and see a crop, which reads as
// "it is still broken".

import { describe, expect, it } from "vitest";

import { fitZoom, stepZoom } from "./BitmapViewport";

describe("fitZoom — the whole image must be visible", () => {
  it("fits the operator's 2208x1800 image in a typical Designer pane", () => {
    // ~700x900 pane, less the 16px padding each side: the width binds.
    const z = fitZoom(668, 868, 2208, 1800);
    expect(z).toBeGreaterThan(0);
    // It must actually FIT, not merely be smaller than 1.
    expect(2208 * z).toBeLessThanOrEqual(668);
    expect(1800 * z).toBeLessThanOrEqual(868);
  });

  it("never returns a zoom that overflows either axis", () => {
    // Sweep a range of pane shapes: the invariant is what matters, not one number.
    for (const [pw, ph] of [[668, 868], [400, 400], [1200, 300], [300, 1200]] as const) {
      const z = fitZoom(pw, ph, 2208, 1800);
      expect(2208 * z, `${pw}x${ph}`).toBeLessThanOrEqual(pw);
      expect(1800 * z, `${pw}x${ph}`).toBeLessThanOrEqual(ph);
    }
  });

  it("does not upscale a small sprite to fill the pane", () => {
    // A 64x64 sprite in a 900px pane at "fit" would be 14x, which is baffling on
    // open. It clamps to a real stop at or below 1x instead.
    const z = fitZoom(900, 900, 64, 64);
    expect(z).toBeLessThanOrEqual(1);
    expect(z).toBeGreaterThan(0);
  });

  it("returns 1 for a pane that has not been measured yet", () => {
    // ResizeObserver has not fired; a 0-size pane must not produce 0 or NaN zoom.
    expect(fitZoom(0, 0, 2208, 1800)).toBe(1);
    expect(Number.isFinite(fitZoom(0, 500, 100, 100))).toBe(true);
  });

  it("guards a zero-sized document", () => {
    expect(fitZoom(500, 500, 0, 0)).toBe(1);
  });
});

describe("stepZoom — discrete stops, no drift", () => {
  it("walks up through the stops", () => {
    expect(stepZoom(1, 1)).toBe(1.5);
    expect(stepZoom(0.5, 1)).toBe(0.75);
  });

  it("walks down through the stops", () => {
    expect(stepZoom(1, -1)).toBe(0.75);
    expect(stepZoom(1.5, -1)).toBe(1);
  });

  it("clamps at both ends rather than running off", () => {
    expect(stepZoom(32, 1)).toBe(32);
    expect(stepZoom(0.05, -1)).toBe(0.05);
  });

  it("recovers from a zoom that is between stops", () => {
    // A fit zoom is snapped, but a future tool could set one; stepping must still
    // land on a real stop rather than returning the input.
    expect(stepZoom(0.37, 1)).toBe(0.5);
    expect(stepZoom(0.37, -1)).toBe(0.25);
  });

  it("is finite from a nonsense input", () => {
    expect(Number.isFinite(stepZoom(Number.NaN, 1))).toBe(true);
  });
});
