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

  it("measures a right rail's drag from the container's right edge", () => {
    expect(src).toMatch(/side === "right"[\s\S]{0,120}rect\?\.right/);
    // ...and keeps the left formula for a left rail.
    expect(src).toMatch(/rect\?\.left/);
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
    expect(src).toContain("[containerRef, reserved, side]");
    expect(src).toContain("[containerWidth, reserved, release, side]");
  });

  it("labels the handle from the prop, so the file rail is not announced as the diff rail", () => {
    expect(src).toContain('"aria-label": label,');
    expect(src).not.toContain('"aria-label": "Resize diff rail";');
  });
});
