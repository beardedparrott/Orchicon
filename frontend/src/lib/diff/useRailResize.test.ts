import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

// WIRING TEST for the rail handle's SIDE awareness.
//
// This repo runs vitest in Node (no jsdom), so a pointer drag and a real
// ArrowLeft keypress cannot be simulated here. What CAN be pinned at source
// level are the three places the side must change behaviour, each of which is
// silent when wrong:
//
//  1. the drag axis — a right rail's width is measured from the container's
//     RIGHT edge, so reusing the left formula makes the rail move backwards;
//  2. the keyboard axis — the handle is on the LEADING edge for a right rail, so
//     ArrowLeft widens;
//  3. the neighbour lookup — the chat column is the rail's PREVIOUS sibling on a
//     right rail, and `nextElementSibling` silently measures the wrong node.
//
// Both defaults must stay on "left" so DiffSidebar's behaviour and its existing
// tests are untouched by the feature that needed the option.
describe("useRailResize — side support", () => {
  const src = fs.readFileSync(path.join(__dirname, "useRailResize.ts"), "utf8");

  it("defaults to a left rail and the diff rail's label", () => {
    expect(src).toContain('side = "left"');
    expect(src).toContain('label = "Resize diff rail"');
  });

  it("measures a right rail's drag from the RAIL's right edge, not the container's", () => {
    // On the Ask page the row is [diff rail | chat | file rail | 288px aside], so
    // the container's right edge is 288px past the file rail's own — measuring
    // from it would make the rail jump that much wider on the first pointermove.
    expect(src).toMatch(/side === "right"\s*\? \(railNode \?\? railRef\?\.current\)/);
    expect(src).toContain("rect?.right");
    // ...and keeps the container-based formula for a left rail, whose leading
    // edge IS the container's leading edge.
    expect(src).toMatch(/rect\?\.left/);
    expect(src).toContain("containerRect");
  });

  it("mirrors the keyboard direction for a right rail", () => {
    // The handle moves toward the rail's inner side to widen it.
    expect(src).toContain('const widen: -1 | 1 = side === "right" ? -1 : 1;');
    expect(src).toContain("stepRailWidth(current, -widen as -1 | 1");
    expect(src).toContain("stepRailWidth(current, widen");
  });

  it("measures the chat column on the rail's inner side", () => {
    expect(src).toContain("railEl.previousElementSibling");
    expect(src).toContain("railEl.nextElementSibling");
    expect(src).toMatch(/side === "right" \? railEl\.previousElementSibling/);
  });

  it("threads the side through every dependency array that reads it", () => {
    // A missing dep would freeze the side at its first value after a host
    // switched it (the /files page and the rail mount differ).
    expect(src).toContain("[node, railNode, railRef, side]");
    expect(src).toContain("[containerRef, railNode, railRef, side, clampToLayout]");
    expect(src).toContain(
      "[containerWidth, reserved, release, side, minWidth, maxWidth, clampToLayout]",
    );
  });

  it("labels the handle from the prop, so the file rail is not announced as the diff rail", () => {
    expect(src).toContain('"aria-label": label,');
    expect(src).not.toContain('"aria-label": "Resize diff rail";');
  });
});

// WIRING TEST for the SHARED TWO-RAIL CLAMP.
//
// The geometry itself is proven mathematically in railResize.test.ts; what is
// pinned HERE is that the hook actually routes through it, because a hook that
// quietly kept clamping on its own would re-introduce the squeeze while every
// pure test stayed green.
//
describe("useRailResize — shared two-rail clamp", () => {
  const src = fs.readFileSync(path.join(__dirname, "useRailResize.ts"), "utf8");

  it("takes the other rail's stored width as `pairedWidth`", () => {
    expect(src).toContain("pairedWidth?: number | null;");
    expect(src).toContain("pairedWidth = null,");
  });

  it("evaluates clampTwoRails for BOTH sides, then reads its own", () => {
    expect(src).toContain("clampTwoRails({");
    expect(src).toContain('left: side === "left" ? width : other,');
    expect(src).toContain('right: side === "right" ? width : other,');
    // The effective width and ceiling then come from the layout, not a local clamp.
    expect(src).toContain('const maxWidth = side === "left" ? layout.leftMax : layout.rightMax;');
    expect(src).toContain("const minWidth = layout.min;");
  });

  it("detects the other rail by the data-resizable-rail marker", () => {
    // Neither rail may be counted as a "fixed sibling": this rail is excluded by
    // identity, and the PAIRED one arrives as `pairedWidth`. Counting the other
    // rail's measured DOM width as fixed would double-book it.
    expect(src).toContain('hasAttribute?.("data-resizable-rail")');
  });

  it("only measures a rail that is a DIRECT child of the row", () => {
    // A sub-768px drawer is rendered INSIDE the row as a fixed inset-0 overlay,
    // so a containment check counts the viewport as fixed and floors the width.
    // Asserted on the COMMENT-STRIPPED source, because the code comment above
    // explains the rejected containment check by name.
    const code = src.replace(/\/\*[\s\S]*?\*\//g, "").replace(/\/\/.*$/gm, "");
    expect(code).toContain("railEl.parentElement !== node");
    expect(code).not.toContain("node.contains(railEl)");
  });

  it("measures a right rail's drag from the RAIL's right edge, not the row's", () => {
    // The Ask row is [diff rail | chat | file rail | 288px panel]: measuring from
    // the container's right edge would add the panel's width on the first move.
    expect(src).toContain("containerRect");
    expect(src).toMatch(/side === "right"\s*\? \(railNode \?\? railRef\?\.current\)/);
    expect(src).toContain("rect?.right");
  });

  it("persists only the SINGLE-rail clamp, so a paired squeeze is display-only", () => {
    // AC3: closing one rail must not have permanently shrunk the other's stored
    // width — which is exactly what persisting the squeezed display width does.
    expect(src).toContain("const storedWidth = clampRailWidth(width, containerWidth, reserved);");
    expect(src).toContain("if (storedWidth !== width) onWidthChangeRef.current(storedWidth);");
  });

  it("steps the keyboard from the width on screen and clamps to the layout", () => {
    expect(src).toContain("const current = effectiveRef.current;");
    expect(src).toContain("onWidthChangeRef.current(clampToLayout(next));");
    expect(src).toContain('"aria-valuemin": Math.round(minWidth),');
  });
});
