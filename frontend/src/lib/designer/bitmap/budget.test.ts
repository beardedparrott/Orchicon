// budget — the probed canvas limit and the layer budget.
//
// The probe is injectable (createCanvas), which is what makes this testable in
// node: there is no 2D canvas here, so a fake is the only way to exercise the
// downward search. The cases below are the ones that actually differ in the wild —
// desktop (huge), mobile Safari (16x smaller), and a browser that cannot allocate
// anything, where the surface must refuse rather than show a blank pane.

import { describe, expect, it, vi } from "vitest";

import {
  MAX_LAYER_PIXELS,
  MAX_SIDE,
  checkDocumentFits,
  layersAvailable,
  mib,
  probeCanvasLimit,
  resolveBudget,
  type Budget,
} from "./budget";

/** A fake canvas factory that succeeds at or below `okUpTo`, fails above. */
function fakeCanvas(okUpTo: number) {
  return () => {
    let w = 0;
    let h = 0;
    const canvas = {
      get width() {
        return w;
      },
      set width(v: number) {
        w = v;
      },
      get height() {
        return h;
      },
      set height(v: number) {
        h = v;
      },
      getContext: () => {
        if (w > okUpTo) return null;
        return {
          getImageData: () => ({ data: new Uint8ClampedArray(4) }),
        };
      },
    };
    return canvas as unknown as HTMLCanvasElement;
  };
}

describe("probeCanvasLimit — searches downward and never assumes", () => {
  it("reports the full ceiling on a generous desktop browser", () => {
    const limit = probeCanvasLimit(fakeCanvas(16384));
    expect(limit).toEqual({ maxSide: MAX_SIDE, maxPixels: MAX_SIDE * MAX_SIDE, ok: true });
  });

  it("halves until it fits, so a mobile-Safari-class browser gets 4096", () => {
    // Mobile Safari tops out at 4096; MAX_SIDE is 8192, so it halves once.
    const limit = probeCanvasLimit(fakeCanvas(4096));
    expect(limit.maxSide).toBe(4096);
    expect(limit.ok).toBe(true);
  });

  it("keeps halving for a severely constrained browser", () => {
    const limit = probeCanvasLimit(fakeCanvas(1024));
    expect(limit.maxSide).toBe(1024);
  });

  it("reports NOT OK when nothing can be allocated, rather than guessing", () => {
    // The failure this guards: an over-limit canvas draws NOTHING and throws
    // nothing, so a silent ok:false is the only honest answer.
    const limit = probeCanvasLimit(fakeCanvas(0));
    expect(limit.ok).toBe(false);
    expect(limit.maxSide).toBe(0);
  });

  it("stops at the 256px floor instead of probing forever", () => {
    const create = vi.fn(fakeCanvas(0));
    probeCanvasLimit(create);
    // 8192, 4096, 2048, 1024, 512, 256 = 6 attempts, then it gives up.
    expect(create).toHaveBeenCalledTimes(6);
  });

  it("treats a throwing canvas as a smaller limit rather than crashing", () => {
    const limit = probeCanvasLimit(() => {
      throw new Error("boom");
    });
    expect(limit.ok).toBe(false);
  });
});

describe("resolveBudget — our policy clamped by the browser", () => {
  it("uses our 32M pixel figure on a generous browser", () => {
    const budget = resolveBudget(probeCanvasLimit(fakeCanvas(16384)));
    expect(budget.maxSide).toBe(MAX_SIDE);
    expect(budget.maxLayerPixels).toBe(MAX_LAYER_PIXELS);
  });

  it("is clamped by the browser when it is the smaller one", () => {
    const budget = resolveBudget(probeCanvasLimit(fakeCanvas(4096)));
    expect(budget.maxSide).toBe(4096);
    expect(budget.maxLayerPixels).toBe(4096 * 4096); // 16.7M, below our 32M
  });

  it("passes a failed probe straight through", () => {
    expect(resolveBudget({ maxSide: 0, maxPixels: 0, ok: false })).toEqual({
      maxSide: 0,
      maxLayerPixels: 0,
      ok: false,
    });
  });
});

describe("checkDocumentFits — the operator's real file", () => {
  const budget = resolveBudget(probeCanvasLimit(fakeCanvas(16384)));

  it("accepts landscape_preview at 2208x1800", () => {
    // THE FILE THAT STARTED ALL THIS. It must open, not be refused.
    expect(checkDocumentFits(budget, 2208, 1800)).toEqual({ ok: true });
  });

  it("accepts exactly the per-side limit", () => {
    expect(checkDocumentFits(budget, MAX_SIDE, 8).ok).toBe(true);
  });

  it("refuses one pixel over the per-side limit, and says the size", () => {
    const r = checkDocumentFits(budget, MAX_SIDE + 1, 100);
    expect(r.ok).toBe(false);
    expect(r.reason).toContain(`${MAX_SIDE + 1}`);
    // It must say it is NOT downscaled — that is the promise to the operator.
    expect(r.reason).toContain("not downscaled");
  });

  it("refuses a document that busts the whole budget on one layer", () => {
    const r = checkDocumentFits(budget, 8000, 8000); // 64M px
    expect(r.ok).toBe(false);
    expect(r.reason).toContain("even one layer");
  });

  it("refuses with a distinct message when the browser cannot allocate", () => {
    const r = checkDocumentFits(resolveBudget({ maxSide: 0, maxPixels: 0, ok: false }), 10, 10);
    expect(r.ok).toBe(false);
    expect(r.reason).toContain("cannot allocate a canvas");
  });
});

describe("layersAvailable — 8 layers at the operator's file size", () => {
  const budget: Budget = resolveBudget(probeCanvasLimit(fakeCanvas(16384)));

  it("gives 8 full-resolution layers at 2208x1800", () => {
    // 32,000,000 / (2208*1800 = 3,974,400) = 8.05 -> 8. This is the number the
    // operator chose, so it is asserted rather than described.
    expect(layersAvailable(budget, 2208, 1800, 0)).toBe(8);
  });

  it("counts down as layers are used", () => {
    const used = 3 * (2208 * 1800);
    expect(layersAvailable(budget, 2208, 1800, used)).toBe(5);
  });

  it("returns 0 when the budget is exhausted rather than a negative", () => {
    expect(layersAvailable(budget, 2208, 1800, MAX_LAYER_PIXELS)).toBe(0);
    expect(layersAvailable(budget, 2208, 1800, MAX_LAYER_PIXELS * 2)).toBe(0);
  });

  it("returns 0 for a broken budget", () => {
    expect(layersAvailable({ maxSide: 0, maxLayerPixels: 0, ok: false }, 100, 100, 0)).toBe(0);
  });
});

describe("mib", () => {
  it("quotes a readable figure", () => {
    expect(mib(64 * 1024 * 1024)).toBe("64 MiB");
    expect(mib(0)).toBe("0 MiB");
  });
});
