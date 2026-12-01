// Pure clamp/step rules for the drag-resizable diff rail.
//
// These are the acceptance-critical numbers: they are what keeps the CHAT
// column beside the rail usable and the page free of horizontal scroll when a
// drag (or a stale stored width on a shrunken window) asks for too much.

import { describe, expect, it } from "vitest";

import {
  clampRailWidth,
  clampTwoRails,
  maxPairedRailWidth,
  maxRailWidth,
  MIN_CHAT_WIDTH,
  RAIL_DEFAULT_WIDTH,
  RAIL_MAX_WIDTH,
  RAIL_MIN_WIDTH,
  RAIL_PAIRED_MIN_WIDTH,
  RAIL_STEP,
  stepRailWidth,
} from "./railResize";

describe("railResize constants", () => {
  it("has a default inside [min, max]", () => {
    expect(RAIL_DEFAULT_WIDTH).toBeGreaterThanOrEqual(RAIL_MIN_WIDTH);
    expect(RAIL_DEFAULT_WIDTH).toBeLessThanOrEqual(RAIL_MAX_WIDTH);
    expect(RAIL_STEP).toBeGreaterThan(0);
  });
});

describe("clampRailWidth", () => {
  it("enforces the minimum on a wide container", () => {
    expect(clampRailWidth(100, 1400)).toBe(RAIL_MIN_WIDTH);
  });

  it("enforces the constant maximum on a wide container", () => {
    expect(clampRailWidth(5000, 1400)).toBe(RAIL_MAX_WIDTH);
  });

  it("passes a width through untouched when it is already legal", () => {
    expect(clampRailWidth(600, 1600)).toBe(600);
  });

  // The container clamp — the actual fix for min-w-[480px] squeezing the chat.
  it("clamps against the CONTAINER, not only constants", () => {
    // 800px row - 360px reserved for the chat = 440px rail ceiling.
    expect(clampRailWidth(960, 800)).toBe(440);
  });

  it("re-clamps a stored wide width after the window shrinks", () => {
    const wide = clampRailWidth(RAIL_MAX_WIDTH, 1600);
    expect(wide).toBe(RAIL_MAX_WIDTH);
    const shrunk = clampRailWidth(wide, 900);
    expect(shrunk).toBe(540); // 900 - 360
    expect(shrunk).toBeLessThan(wide);
  });

  it("never collapses the rail below the minimum even on a tiny container", () => {
    expect(clampRailWidth(RAIL_DEFAULT_WIDTH, 400)).toBe(RAIL_MIN_WIDTH);
  });

  it("falls back to the constant ceiling when the container is unmeasured", () => {
    expect(clampRailWidth(600, 0)).toBe(600);
    expect(clampRailWidth(5000, 0)).toBe(RAIL_MAX_WIDTH);
  });

  it("never yields NaN for a non-finite width or container", () => {
    expect(clampRailWidth(Number.NaN, 1400)).toBe(RAIL_DEFAULT_WIDTH);
    expect(clampRailWidth(500, Number.NaN)).toBe(500);
    expect(Number.isFinite(clampRailWidth(500, Number.POSITIVE_INFINITY))).toBe(true);
  });

  it("the default reservation is the bare [rail | chat] MIN_CHAT_WIDTH", () => {
    expect(clampRailWidth(960, 800)).toBe(clampRailWidth(960, 800, MIN_CHAT_WIDTH));
  });
});

// The Ask page row is [rail | chat(flex-1) | 288px conversations panel]: the
// reservation must include that fixed panel (and any flex gap), or a wide rail
// collapses the chat to 1248 - rail - 288 = 72px at the 888 ceiling.
describe("clampRailWidth reserves the row's fixed siblings", () => {
  const ASK_ROW = 1248; // 1280 viewport - 2 x 16px page padding
  const PANEL = 288;

  it("reserves the fixed conversations panel so the chat keeps its minimum", () => {
    const reserved = MIN_CHAT_WIDTH + PANEL;
    const max = clampRailWidth(960, ASK_ROW, reserved);
    expect(max).toBe(ASK_ROW - reserved); // 600
    const chat = ASK_ROW - max - PANEL;
    expect(chat).toBe(MIN_CHAT_WIDTH);
    expect(chat).toBeGreaterThan(100); // never the 72px squeeze
  });

  it("without the reservation the same row squeezes the chat (regression guard)", () => {
    const max = clampRailWidth(960, ASK_ROW); // old behaviour
    const chat = ASK_ROW - max - PANEL;
    expect(chat).toBeLessThan(MIN_CHAT_WIDTH); // 72px — the bug
  });

  it("includes flex gaps in the reservation (the exec page's gap-3)", () => {
    // [rail | gap-3(12px) | chat] on an 848px row ⇒ ceiling 848 - 372 = 476.
    const max = clampRailWidth(960, 848, MIN_CHAT_WIDTH + 12);
    expect(max).toBe(476);
    expect(848 - max - 12).toBe(MIN_CHAT_WIDTH);
  });
});

describe("maxRailWidth", () => {
  it("reserves the chat column's minimum width", () => {
    expect(maxRailWidth(1400)).toBe(Math.min(RAIL_MAX_WIDTH, 1400 - 360));
  });

  it("reserves an explicit reservation when given one", () => {
    expect(maxRailWidth(1248, 648)).toBe(600);
  });
});

describe("stepRailWidth", () => {
  it("grows by one step to the right", () => {
    expect(stepRailWidth(500, 1, 1600)).toBe(500 + RAIL_STEP);
  });

  it("shrinks by one step to the left", () => {
    expect(stepRailWidth(500, -1, 1600)).toBe(500 - RAIL_STEP);
  });

  it("clamps a step at both ends", () => {
    expect(stepRailWidth(RAIL_MIN_WIDTH, -1, 1600)).toBe(RAIL_MIN_WIDTH);
    expect(stepRailWidth(RAIL_MAX_WIDTH, 1, 1600)).toBe(RAIL_MAX_WIDTH);
    expect(stepRailWidth(600, 1, 800)).toBe(440); // container-clamped ceiling
  });

  it("honours the reservation", () => {
    // 1248 row - (360 chat + 288 panel) = 600 ceiling.
    expect(stepRailWidth(590, 1, 1248, MIN_CHAT_WIDTH + 288)).toBe(600);
  });
});

// ---------------------------------------------------------------------------
// TWO RAILS ON ONE ROW (the file rail beside the diff rail).
//
// The row is [leftRail? | chat | rightRail? | fixed siblings]. Each rail clamps
// INDEPENDENTLY in the single-rail rule above, which reserves MIN_CHAT_WIDTH out
// of the same container twice — the chat ends up at container - fixed - l - r
// and can go NEGATIVE. `clampTwoRails` is the shared rule both rails evaluate;
// these tests are the acceptance-critical proof that the chat keeps its minimum.
// ---------------------------------------------------------------------------
describe("clampTwoRails — the shared two-rail clamp", () => {
  const ASK_FIXED = 288; // the Ask page's conversations panel, when open

  it("is the single-rail rule, unchanged, when only one rail is open", () => {
    // Byte-for-byte parity with clampRailWidth over a grid: this is what keeps
    // DiffSidebar's behaviour (and its 320/480/960 aria values) identical.
    for (const fixed of [0, 12, ASK_FIXED]) {
      for (let c = 0; c <= 3000; c += 40) {
        for (const w of [100, 320, 480, 700, 960, 5000]) {
          const reserved = MIN_CHAT_WIDTH + fixed;
          expect(clampTwoRails({ containerWidth: c, fixed, left: w, right: null }).left).toBe(
            clampRailWidth(w, c, reserved),
          );
          expect(clampTwoRails({ containerWidth: c, fixed, left: null, right: w }).right).toBe(
            clampRailWidth(w, c, reserved),
          );
          expect(clampTwoRails({ containerWidth: c, fixed, left: null, right: null })).toEqual({
            left: null,
            right: null,
            leftMax: maxRailWidth(c, reserved),
            rightMax: maxRailWidth(c, reserved),
            min: RAIL_MIN_WIDTH,
          });
        }
      }
    }
  });

  // THE ACCEPTANCE-CRITICAL INVARIANT: container - fixed - left - right >= chat min.
  // The title names the exact widths swept so a failure is readable.
  it("keeps chat >= MIN_CHAT_WIDTH (360) for both rails open across rows >= 680+fixed, stored widths {320,480,700,960}", () => {
    let cases = 0;
    for (const fixed of [0, ASK_FIXED]) {
      for (let c = 680 + fixed; c <= 2560; c += 16) {
        for (const storedLeft of [320, 480, 700, 960]) {
          for (const storedRight of [320, 480, 700, 960]) {
            const { left, right } = clampTwoRails({
              containerWidth: c,
              fixed,
              left: storedLeft,
              right: storedRight,
            });
            expect(left).not.toBeNull();
            expect(right).not.toBeNull();
            expect(c - fixed - (left as number) - (right as number)).toBeGreaterThanOrEqual(
              MIN_CHAT_WIDTH,
            );
            cases += 1;
          }
        }
      }
    }
    // Guard the guard: the sweep actually ran a meaningful number of rows.
    expect(cases).toBeGreaterThan(2000);
  });

  it("squeezes two 960px rails proportionally on a 1600px row with the 288px panel", () => {
    // available = 1600 - 360 - 288 = 952; 960+960 clamps to 952 each first, then
    // splits 952 in half. chat = 1600 - 288 - 476 - 476 = 360 exactly.
    const layout = clampTwoRails({ containerWidth: 1600, fixed: ASK_FIXED, left: 960, right: 960 });
    expect(layout.left).toBe(476);
    expect(layout.right).toBe(476);
    expect(layout.leftMax).toBe(476);
    expect(layout.rightMax).toBe(476);
    expect(1600 - ASK_FIXED - 476 - 476).toBe(MIN_CHAT_WIDTH);
  });

  it("floors both rails at RAIL_MIN_WIDTH on a 1288px row with the panel", () => {
    // available = 1288 - 648 = 640 < 480 + 480, so proportional shrink gives
    // 320/320 — the paired floor is still the single-rail 320 here.
    const layout = clampTwoRails({ containerWidth: 1288, fixed: ASK_FIXED, left: 480, right: 480 });
    expect(layout.left).toBe(320);
    expect(layout.right).toBe(320);
    expect(layout.min).toBe(RAIL_MIN_WIDTH);
  });

  it("leaves both rails at their stored width on a roomy row", () => {
    // available = 2560 - 648 = 1912 >= 960, so nothing is squeezed and the
    // ceiling is the constant RAIL_MAX_WIDTH again.
    const layout = clampTwoRails({ containerWidth: 2560, fixed: ASK_FIXED, left: 480, right: 480 });
    expect(layout.left).toBe(480);
    expect(layout.right).toBe(480);
    expect(layout.leftMax).toBe(RAIL_MAX_WIDTH);
    expect(layout.rightMax).toBe(RAIL_MAX_WIDTH);
  });

  // THE BUG THIS REPLACES, asserted directly: independent clamping double-books
  // the available width and drives the chat column negative.
  it("proves independent clamping violates the chat minimum (1600px row, two 960px rails)", () => {
    const independent = clampRailWidth(960, 1600, MIN_CHAT_WIDTH + ASK_FIXED);
    expect(independent).toBe(952);
    const chat = 1600 - ASK_FIXED - 2 * independent;
    expect(chat).toBe(-592);
    expect(chat).toBeLessThan(MIN_CHAT_WIDTH);
    // ...and the paired rule is what fixes it.
    expect(1600 - ASK_FIXED - 476 - 476).toBe(MIN_CHAT_WIDTH);
  });

  it("never lets one rail's ceiling eat the other rail's floor", () => {
    for (const fixed of [0, ASK_FIXED]) {
      for (let c = 680 + fixed; c <= 2560; c += 16) {
        const layout = clampTwoRails({ containerWidth: c, fixed, left: 960, right: 960 });
        const available = c - MIN_CHAT_WIDTH - fixed;
        expect((layout.left as number) + layout.rightMax).toBeLessThanOrEqual(available);
        expect((layout.right as number) + layout.leftMax).toBeLessThanOrEqual(available);
      }
    }
  });

  it("clamps a drag past the ceiling back to the paired maximum", () => {
    const layout = clampTwoRails({ containerWidth: 1600, fixed: ASK_FIXED, left: 960, right: 960 });
    expect(maxPairedRailWidth(1600, ASK_FIXED, 476)).toBe(476);
    // A "drag" to 5000 is clamped by the rail's own ceiling → invariant holds.
    const dragged = Math.min(5000, layout.leftMax);
    expect(dragged).toBe(476);
    expect(1600 - ASK_FIXED - dragged - (layout.right as number)).toBeGreaterThanOrEqual(
      MIN_CHAT_WIDTH,
    );
  });

  // AC3: "closing one rail does not shift the other's stored width".
  it("gives a rail its STORED width back when the other one closes", () => {
    const both = clampTwoRails({ containerWidth: 1600, fixed: ASK_FIXED, left: 900, right: 600 });
    expect(both.left).toBeLessThan(900); // squeezed while the file rail is open
    const alone = clampTwoRails({ containerWidth: 1600, fixed: ASK_FIXED, left: 900, right: null });
    expect(alone.left).toBe(900); // ...and restored, untouched, when it closes
    // The function never mutates its inputs (purity is what makes that possible).
    const input = { containerWidth: 1600, fixed: ASK_FIXED, left: 900, right: 600 };
    clampTwoRails(input);
    expect(input.left).toBe(900);
    expect(input.right).toBe(600);
  });

  it("relaxes both rails to RAIL_PAIRED_MIN_WIDTH when the row cannot hold 2 x 320 + chat", () => {
    // available = 848 - 648 = 200 < 2 * 160: documented degradation, both rails
    // sit at the paired floor (and the chat yields — never a negative width).
    const layout = clampTwoRails({ containerWidth: 848, fixed: ASK_FIXED, left: 480, right: 480 });
    expect(layout.min).toBe(RAIL_PAIRED_MIN_WIDTH);
    expect(layout.left).toBe(RAIL_PAIRED_MIN_WIDTH);
    expect(layout.right).toBe(RAIL_PAIRED_MIN_WIDTH);
    expect(RAIL_PAIRED_MIN_WIDTH).toBe(160);
  });

  it("falls back to the constant [320, 960] range while the container is unmeasured", () => {
    const layout = clampTwoRails({ containerWidth: 0, fixed: ASK_FIXED, left: 480, right: 480 });
    expect(layout.left).toBe(480);
    expect(layout.right).toBe(480);
    expect(layout.leftMax).toBe(RAIL_MAX_WIDTH);
    expect(layout.rightMax).toBe(RAIL_MAX_WIDTH);
    expect(layout.min).toBe(RAIL_MIN_WIDTH);

    const tiny = clampTwoRails({ containerWidth: 0, fixed: 0, left: 50, right: 5000 });
    expect(tiny.left).toBe(RAIL_MIN_WIDTH);
    expect(tiny.right).toBe(RAIL_MAX_WIDTH);
  });

  it("never yields NaN for a non-finite row or stored width", () => {
    const layout = clampTwoRails({
      containerWidth: Number.NaN,
      fixed: Number.NaN,
      left: Number.NaN,
      right: Number.NaN,
    });
    for (const v of [layout.left, layout.right, layout.leftMax, layout.rightMax, layout.min]) {
      expect(Number.isFinite(v)).toBe(true);
    }
    const huge = clampTwoRails({
      containerWidth: Number.POSITIVE_INFINITY,
      fixed: 0,
      left: 480,
      right: 480,
    });
    expect(Number.isFinite(huge.leftMax)).toBe(true);
  });
});

describe("maxPairedRailWidth", () => {
  it("equals maxRailWidth when the other rail is closed", () => {
    expect(maxPairedRailWidth(1400, 0, 0)).toBe(maxRailWidth(1400, MIN_CHAT_WIDTH));
    expect(maxPairedRailWidth(1248, 288, 0)).toBe(maxRailWidth(1248, MIN_CHAT_WIDTH + 288));
  });

  it("subtracts the other rail before granting a ceiling", () => {
    // 1600 - 360 - 288 - 476 = 476
    expect(maxPairedRailWidth(1600, 288, 476)).toBe(476);
    // 2560 - 360 - 288 - 480 = 1432, capped at RAIL_MAX_WIDTH.
    expect(maxPairedRailWidth(2560, 288, 480)).toBe(RAIL_MAX_WIDTH);
  });

  it("falls back to the constant ceiling while unmeasured", () => {
    expect(maxPairedRailWidth(0, 288, 480)).toBe(RAIL_MAX_WIDTH);
  });
});
