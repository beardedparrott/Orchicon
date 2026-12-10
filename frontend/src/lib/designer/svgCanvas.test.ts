// @vitest-environment jsdom
// svgCanvas — unit tests for the interactive-canvas geometry and the sanitiser.
//
// The sanitiser is the security boundary for putting an operator's SVG in the live DOM,
// so its tests assert the LIVE DOM state (no on* attribute survives, no javascript:
// href) rather than a string.
//
// The jsdom pragma is mandatory: vitest's default environment has no DOMParser.

import { describe, expect, it } from "vitest";

import {
  SVG_NS,
  listSelectableElements,
  parseSvg,
  refOf,
  serializeSvg,
} from "./svgDoc";
import {
  anchorFor,
  angleDeg,
  attrsFromDrag,
  canvasScale,
  clientToUser,
  composedTransform,
  docViewBox,
  dragBox,
  hitRef,
  resizeBox,
  sanitizeForCanvas,
  snapAngle,
  textAttrs,
} from "./svgCanvas";

const VB = { x: 0, y: 0, width: 100, height: 50 };

/** A host rect standing in for getBoundingClientRect (which jsdom reports as all zeros). */
const HOST = { left: 0, top: 0, width: 200 };

describe("docViewBox", () => {
  const root = (attrs: string): Element => {
    const doc = new DOMParser().parseFromString(
      `<svg xmlns="${SVG_NS}" ${attrs}><rect/></svg>`,
      "image/svg+xml",
    );
    return doc.documentElement;
  };

  it("reads the viewBox attribute, including a non-zero origin", () => {
    expect(docViewBox(root('viewBox="10 20 300 400"'))).toEqual({ x: 10, y: 20, width: 300, height: 400 });
  });

  it("falls back to width/height, then to the CSS default 300x150", () => {
    expect(docViewBox(root('width="64" height="32"'))).toEqual({ x: 0, y: 0, width: 64, height: 32 });
    expect(docViewBox(root(""))).toEqual({ x: 0, y: 0, width: 300, height: 150 });
  });

  it("ignores a malformed viewBox instead of producing a broken scale", () => {
    expect(docViewBox(root('viewBox="0 0 0 0"'))).toEqual({ x: 0, y: 0, width: 300, height: 150 });
    expect(docViewBox(root('viewBox="a b c d"'))).toEqual({ x: 0, y: 0, width: 300, height: 150 });
  });
});

describe("canvasScale / clientToUser", () => {
  it("maps a 200px host onto a 100-unit viewBox at 2 units per pixel", () => {
    expect(canvasScale(HOST, VB, 1)).toBe(2);
    expect(clientToUser(50, 25, HOST, VB, 1)).toEqual({ x: 25, y: 12.5 });
  });

  it("offsets by a non-zero viewBox origin", () => {
    const vb = { x: 10, y: 20, width: 100, height: 50 };
    expect(clientToUser(0, 0, HOST, vb, 1)).toEqual({ x: 10, y: 20 });
  });

  it("stands in the zoom when the host has no layout yet (jsdom)", () => {
    const zero = { left: 0, top: 0, width: 0 };
    expect(canvasScale(zero, VB, 1)).toBe(1);
    expect(clientToUser(40, 10, zero, VB, 1)).toEqual({ x: 40, y: 10 });
  });
});

describe("resizeBox", () => {
  const box = { x: 10, y: 10, width: 40, height: 20 };

  it("moves only the edges the handle names", () => {
    expect(resizeBox(box, "se", 5, 5)).toEqual({ x: 10, y: 10, width: 45, height: 25 });
    expect(resizeBox(box, "n", 0, -4)).toEqual({ x: 10, y: 6, width: 40, height: 24 });
    expect(resizeBox(box, "w", -3, 0)).toEqual({ x: 7, y: 10, width: 43, height: 20 });
  });

  it("clamps at MIN_SIZE instead of flipping the shape inside out", () => {
    // Dragging `se` far past `nw` must stop, not invert — an inverted box would also
    // invert the scale factors and mirror the geometry back to where it started.
    const flipped = resizeBox(box, "se", -1000, -1000);
    expect(flipped.width).toBe(1);
    expect(flipped.height).toBe(1);
    expect(flipped.x).toBe(10);
    expect(resizeBox(box, "nw", 1000, 1000)).toEqual({ x: 49, y: 29, width: 1, height: 1 });
  });
});

describe("anchorFor", () => {
  const box = { x: 0, y: 0, width: 20, height: 10 };

  it("is the opposite corner for a corner handle", () => {
    expect(anchorFor(box, "se")).toEqual({ x: 0, y: 0 });
    expect(anchorFor(box, "nw")).toEqual({ x: 20, y: 10 });
  });

  it("is the opposite edge midpoint for an edge handle", () => {
    expect(anchorFor(box, "n")).toEqual({ x: 10, y: 10 });
    expect(anchorFor(box, "e")).toEqual({ x: 0, y: 5 });
  });
});

describe("dragBox / attrsFromDrag / textAttrs", () => {
  it("normalises a drag in any direction", () => {
    expect(dragBox({ x: 30, y: 40 }, { x: 10, y: 20 })).toEqual({ x: 10, y: 20, width: 20, height: 20 });
    expect(dragBox({ x: 10, y: 20 }, { x: 30, y: 40 })).toEqual({ x: 10, y: 20, width: 20, height: 20 });
  });

  it("builds rect and ellipse attributes from a drag", () => {
    const rect = attrsFromDrag("rect", { x: 10, y: 10 }, { x: 40, y: 30 });
    expect(rect).toMatchObject({ x: "10", y: "10", width: "30", height: "20" });
    expect(rect.fill).toBeTruthy();
    const ellipse = attrsFromDrag("ellipse", { x: 10, y: 10 }, { x: 40, y: 30 });
    expect(ellipse).toMatchObject({ cx: "25", cy: "20", rx: "15", ry: "10" });
  });

  it("builds line endpoints, including a reversed drag", () => {
    const line = attrsFromDrag("line", { x: 5, y: 5 }, { x: 25, y: 15 });
    expect(line).toMatchObject({ x1: "5", y1: "5", x2: "25", y2: "15" });
    const reversed = attrsFromDrag("line", { x: 25, y: 15 }, { x: 5, y: 5 });
    expect(reversed).toMatchObject({ x1: "25", y1: "15", x2: "5", y2: "5" });
    expect(line.stroke).toBeTruthy();
  });

  it("inserts a default-sized shape for a click rather than a sliver", () => {
    // A 0-width rect is invisible and reads as "the tool did nothing".
    const rect = attrsFromDrag("rect", { x: 20, y: 20 }, { x: 20, y: 20 });
    expect(rect).toMatchObject({ x: "20", y: "20", width: "40", height: "40" });
    const line = attrsFromDrag("line", { x: 20, y: 20 }, { x: 20, y: 20 });
    expect(line).toMatchObject({ x1: "20", y1: "20", x2: "60", y2: "60" });
  });

  it("places text at the pointer with a readable size", () => {
    expect(textAttrs({ x: 12.5, y: 7 })).toMatchObject({ x: "12.5", y: "7", "font-size": "16" });
  });
});

describe("sanitizeForCanvas", () => {
  const SOURCE = `<svg xmlns="${SVG_NS}" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 10 10"><rect id="keep" width="4" height="4" onclick="alert(1)"/><script>alert(1)</script><a xlink:href="javascript:alert(1)"><text>hi</text></a></svg>`;

  /** Parse + sanitize + import, the path the canvas takes to reach the live DOM. */
  const mounted = (source: string): Element => {
    const p = parseSvg(source);
    const clone = sanitizeForCanvas(p.doc.documentElement);
    return document.importNode(clone, true);
  };

  it("strips on* handlers so a click cannot run the operator's markup", () => {
    const el = mounted(SOURCE);
    const rect = el.querySelector("rect")!;
    expect(rect.getAttribute("onclick")).toBeNull();
    expect(rect.getAttribute("width")).toBe("4"); // innocent attributes survive
  });

  it("neuters a script but keeps its slot, so element indices still match the refs", () => {
    const p = parseSvg(SOURCE);
    const el = mounted(SOURCE);
    expect(el.querySelectorAll("script").length).toBe(1);
    expect(el.querySelector("script")!.textContent).toBe("");
    // THE INDEX PARITY: dropping the element would shift every later child and make the
    // hit test select a different shape than the one under the pointer.
    for (const entry of listSelectableElements(SOURCE)) {
      expect(el.children.length).toBeGreaterThan(Number(entry.ref.split("/")[0]));
    }
    expect(refOf(el as Element, el.children[1])).toBe("1");
    expect(p.doc.documentElement.children.length).toBe(el.children.length);
  });

  it("drops a javascript: href but keeps an ordinary one", () => {
    const el = mounted(SOURCE);
    expect(el.querySelector("a")!.getAttribute("xlink:href")).toBeNull();
    const safe = mounted(
      `<svg xmlns="${SVG_NS}" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 10 10"><a xlink:href="https://example.com"><text>x</text></a></svg>`,
    );
    expect(safe.querySelector("a")!.getAttribute("xlink:href")).toBe("https://example.com");
  });

  it("leaves the parsed source untouched, so the round trip is still lossless", () => {
    const before = SOURCE;
    mounted(SOURCE);
    expect(SOURCE).toBe(before);
    const p = parseSvg(SOURCE);
    p.doc.documentElement.querySelector("rect")!.setAttribute("data-later", "1");
    expect(serializeSvg(p)).toContain('data-later="1"');
  });
});

describe("composedTransform / hitRef", () => {
  const GROUPED = `<svg xmlns="${SVG_NS}" viewBox="0 0 100 100"><g transform="translate(10 10) rotate(30)"><rect width="5" height="5"/></g></svg>`;

  it("collects ancestor transforms but not the root's (the overlay shares its viewBox)", () => {
    const p = parseSvg(GROUPED);
    // Ancestors BELOW the root, plus the element itself, outermost first.
    expect(composedTransform(p, "0/0")).toBe("translate(10 10) rotate(30)");
    expect(composedTransform(p, "0")).toBe("translate(10 10) rotate(30)");
    // The root is excluded — the overlay shares its coordinate system via viewBox.
    expect(composedTransform(p, "")).toBe("");
  });

  it("hits the deepest selectable element, not the group that contains it", () => {
    const p = parseSvg(GROUPED);
    const inlineRoot = document.importNode(sanitizeForCanvas(p.doc.documentElement), true);
    document.body.append(inlineRoot);
    const selectable = new Set(listSelectableElements(GROUPED).map((e) => e.ref));
    const rect = inlineRoot.querySelector("rect")!;
    expect(hitRef(inlineRoot, rect, selectable)).toBe("0/0");
    expect(hitRef(inlineRoot, inlineRoot.firstElementChild, selectable)).toBe("0");
    // The svg root itself and an unknown node select nothing -> "click empty space".
    expect(hitRef(inlineRoot, inlineRoot, selectable)).toBeNull();
    expect(hitRef(inlineRoot, null, selectable)).toBeNull();
  });
});

describe("angleDeg / snapAngle", () => {
  it("measures clockwise from east", () => {
    expect(angleDeg({ x: 0, y: 0 }, { x: 1, y: 0 })).toBeCloseTo(0);
    expect(angleDeg({ x: 0, y: 0 }, { x: 0, y: 1 })).toBeCloseTo(90);
    expect(angleDeg({ x: 10, y: 10 }, { x: 11, y: 10 })).toBeCloseTo(0);
  });

  it("snaps to the step and leaves a NaN angle alone", () => {
    expect(snapAngle(23)).toBe(30);
    expect(snapAngle(-23)).toBe(-30);
    // Nearest multiple of the step: 20 is closer to 0, 30 is closer to 45.
    expect(snapAngle(20, 45)).toBe(0);
    expect(snapAngle(30, 45)).toBe(45);
    expect(snapAngle(Number.NaN)).toBeNaN();
  });
});
