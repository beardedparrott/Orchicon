// patches — dirty-rect undo, and the memory ceiling that makes it viable.
//
// THE NUMBER THAT JUSTIFIES THIS FILE: one snapshot of a 2208x1800 layer is 15.9 MiB.
// The undo budget is 64 MiB, so whole-document undo would retain FOUR steps for the
// entire session. Patch undo makes a brush dab cost (size^2 * 4) bytes, so the same
// budget holds thousands. These tests pin both the accounting and the eviction.

import { describe, expect, it } from "vitest";

import { MAX_UNDO_BYTES } from "./budget";
import {
  canRedo,
  canUndo,
  createPatchHistory,
  dabRect,
  emptyRect,
  historyBytes,
  isEmptyRect,
  patchBytes,
  pushStep,
  stepBytes,
  unionRect,
  type Patch,
  type Step,
} from "./patches";

/** A patch standing in for a `w`x`h` region, without needing a canvas. */
function fakePatch(w: number, h: number, label = "Brush"): Patch {
  return {
    layerId: "layer-1",
    x: 0,
    y: 0,
    width: w,
    height: h,
    // getImageData returns RGBA, so one pixel is 4 bytes.
    before: { data: new Uint8ClampedArray(w * h * 4), width: w, height: h } as ImageData,
    label,
  };
}

function fakeStep(w: number, h: number): Step {
  return { patches: [fakePatch(w, h)], label: "Brush" };
}

describe("patch accounting", () => {
  it("counts before + after, because undo retains both once used", () => {
    const p = fakePatch(10, 10);
    // 10*10*4 = 400 bytes for before; after is assumed equal until captured.
    expect(patchBytes(p)).toBe(800);
    p.after = { data: new Uint8ClampedArray(400), width: 10, height: 10 } as ImageData;
    expect(patchBytes(p)).toBe(800);
  });

  it("a brush dab costs its rect, NOT the document", () => {
    // The whole point: a 32px dab on a 2208x1800 image.
    const dab = fakePatch(32, 32);
    expect(patchBytes(dab)).toBe(32 * 32 * 4 * 2);
    // ...against 15.9 MiB for one full-layer snapshot.
    expect(patchBytes(dab)).toBeLessThan(10_000);
  });

  it("sums a multi-patch step", () => {
    const step: Step = { patches: [fakePatch(4, 4), fakePatch(4, 4)], label: "Fill" };
    expect(stepBytes(step)).toBe(4 * 4 * 4 * 2 * 2);
  });
});

describe("pushStep — eviction keeps memory bounded", () => {
  it("keeps every step while under the cap", () => {
    let h = createPatchHistory();
    for (let i = 0; i < 5; i += 1) h = pushStep(h, fakeStep(8, 8));
    expect(h.past.length).toBe(5);
    expect(canUndo(h)).toBe(true);
  });

  it("drops the OLDEST step when the cap is exceeded", () => {
    let h = createPatchHistory();
    // Each step is 64x64 => 64*64*4*2 = 32,768 bytes. Three fit in 100,000.
    for (let i = 0; i < 6; i += 1) h = pushStep(h, fakeStep(64, 64), 100_000);
    expect(h.past.length).toBeLessThan(6);
    expect(historyBytes(h)).toBeLessThanOrEqual(100_000);
  });

  it("never drops the ONLY step, so the last action is always undoable", () => {
    // Refusing it would make a large operation silently un-undoable, which is worse
    // than briefly exceeding the cap.
    let h = createPatchHistory();
    h = pushStep(h, fakeStep(4000, 4000), 1000); // far bigger than the cap
    expect(h.past.length).toBe(1);
    expect(canUndo(h)).toBe(true);
  });

  it("ignores an empty step, so a no-op stroke records nothing", () => {
    let h = createPatchHistory();
    h = pushStep(h, { patches: [], label: "Brush" });
    expect(h.past.length).toBe(0);
  });

  it("drops the redo branch on a new step, as every editor does", () => {
    let h = createPatchHistory();
    h = pushStep(h, fakeStep(4, 4));
    h = { ...h, future: [fakeStep(4, 4)] };
    expect(canRedo(h)).toBe(true);
    h = pushStep(h, fakeStep(4, 4));
    expect(canRedo(h)).toBe(false);
  });

  it("respects the shipped 64 MiB default", () => {
    expect(MAX_UNDO_BYTES).toBe(64 * 1024 * 1024);
  });
});

describe("rect helpers", () => {
  it("dabRect pads by the radius and clamps", () => {
    expect(dabRect(10, 10, 2, 100, 100)).toEqual({ x: 8, y: 8, width: 4, height: 4 });
    expect(dabRect(0, 0, 4, 100, 100)).toEqual({ x: 0, y: 0, width: 4, height: 4 });
  });

  it("dabRect never returns a negative size at the edge", () => {
    const r = dabRect(100, 100, 5, 100, 100);
    expect(r.width).toBeGreaterThanOrEqual(0);
    expect(r.height).toBeGreaterThanOrEqual(0);
  });

  it("unionRect covers both", () => {
    const a = { x: 0, y: 0, width: 10, height: 10 };
    const b = { x: 20, y: 5, width: 10, height: 10 };
    expect(unionRect(a, b)).toEqual({ x: 0, y: 0, width: 30, height: 15 });
  });

  it("emptyRect is the identity", () => {
    expect(isEmptyRect(emptyRect())).toBe(true);
    expect(isEmptyRect({ width: 1, height: 1 })).toBe(false);
  });
});
