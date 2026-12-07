// @vitest-environment jsdom
// svgDoc — unit tests for the SVG scene graph.
//
// The jsdom pragma is MANDATORY: vitest's default environment is node, which has no
// DOMParser, and every function here parses.

import { describe, expect, it } from "vitest";

import {
  SVG_NS,
  XLINK_NS,
  SvgDocError,
  canRedoSvg,
  canUndoSvg,
  commitSvg,
  createSvgHistory,
  deleteElement,
  duplicateElement,
  elementAt,
  elementBox,
  findElement,
  insertShapeElement,
  listSelectableElements,
  localBounds,
  moveElementBy,
  parseSvg,
  pathBounds,
  refOf,
  reorderElement,
  roundTrip,
  rotateElement,
  scaleElement,
  serializeSvg,
  setElementAttrs,
  setElementBounds,
  setElementText,
  undoSvg,
  redoSvg,
  type Bounds,
} from "./svgDoc";

/**
 * FIXTURE — a canonical SVG: already self-closing, double-quoted, and laid out so that
 * `roundTrip` returns it BYTE-IDENTICALLY. That identity is the strongest statement this
 * module can make about losslessness, so the fixture is written in the shape the
 * serializer produces.
 *
 * Root element children (the ref indices): 0=defs, 1=rect#a, 2=g#grp, 3=use.
 */
const FIXTURE = `<?xml version="1.0" encoding="UTF-8"?>
<!-- header comment -->
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 100 100" data-keep="1" xmlns:inkscape="http://www.inkscape.org/namespaces/inkscape" inkscape:label="root">
  <defs>
    <linearGradient id="lg"><stop offset="0" stop-color="#f00"/><stop offset="1" stop-color="#00f"/></linearGradient>
    <radialGradient id="rg"><stop offset="0" stop-color="#fff"/></radialGradient>
  </defs>
  <!-- inside comment -->
  <rect id="a" x="10" y="10" width="20" height="20" fill="url(#lg)"/>
  <g id="grp"><ellipse id="e" cx="5" cy="5" rx="5" ry="5"/><path id="p" d="M0 0 L1 1"/></g>
  <use xlink:href="#a"/>
</svg>
<!-- trailing comment -->
`;

/**
 * Shapes `insertShapeElement` cannot make (its ShapeKind is the five it knows) but the
 * bounds writer still has to handle, because an operator's document can contain any of
 * them: refs are the root's direct children, 0=circle, 1=polygon, 2=path.
 */
const WITH_OTHER_TAGS = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <circle cx="0" cy="0" r="10"/>
  <polygon points="0,0 10,0 10,10"/>
  <path d="M0 0 L10 10"/>
</svg>
`;

/** A polygon collapsed onto one axis: no span to scale from. */
const FLAT_POLYGON = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <polygon points="0,0 10,0"/>
</svg>
`;

/** A diagonal line: the proportional endpoint mapping needs a span on both axes. */
const LINES = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <line x1="0" y1="0" x2="20" y2="10"/>
</svg>
`;

/** A vertical line: zero width, so proportional mapping has nothing to scale. */
const VERTICAL_LINE = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <line x1="5" y1="0" x2="5" y2="10"/>
</svg>
`;

/** Text: x/y position, and a box estimated from its content. */
const TEXT = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <text x="0" y="10">Hi</text>
</svg>
`;

/** A path collapsed to one point: a box exists, but there is no span to scale from. */
const DEGENERATE_PATH = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <path d="M0 0"/>
</svg>
`;

/** A source with no XML declaration, single quotes, and an open-close `rect`. */
const NON_CANONICAL = `<?xml version='1.0'?>
<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 10 10'><rect></rect></svg>
`;

const DEFS_SUBSTRING = `<defs>
    <linearGradient id="lg"><stop offset="0" stop-color="#f00"/><stop offset="1" stop-color="#00f"/></linearGradient>
    <radialGradient id="rg"><stop offset="0" stop-color="#fff"/></radialGradient>
  </defs>`;

describe("round trip (AC1)", () => {
  it("returns a canonical document byte-identically", () => {
    expect(roundTrip(FIXTURE)).toBe(FIXTURE);
  });

  it("preserves defs, gradients, viewBox, comments and unrelated attributes", () => {
    const out = roundTrip(FIXTURE);
    expect(out).toContain('<?xml version="1.0" encoding="UTF-8"?>');
    expect(out).toContain(DEFS_SUBSTRING);
    expect(out).toContain("linearGradient");
    expect(out).toContain("radialGradient");
    expect(out).toContain('viewBox="0 0 100 100"');
    expect(out).toContain("<!-- header comment -->");
    expect(out).toContain("<!-- inside comment -->");
    expect(out).toContain("<!-- trailing comment -->");
    expect(out).toContain('data-keep="1"');
    expect(out).toContain("inkscape:label");
    expect(out).toContain('xlink:href="#a"');
  });

  it("is idempotent on a document the serializer would rewrite", () => {
    const once = roundTrip(NON_CANONICAL);
    // The parser's own normalizations happened exactly once and then stopped.
    expect(once).toContain("<rect/>");
    expect(once).toContain('xmlns="http://www.w3.org/2000/svg"');
    expect(roundTrip(once)).toBe(once);
  });

  it("splices the prolog and epilog back verbatim around the parsed root", () => {
    const p = parseSvg(FIXTURE);
    expect(p.prolog).toBe(`<?xml version="1.0" encoding="UTF-8"?>\n<!-- header comment -->\n`);
    expect(p.epilog).toBe("\n<!-- trailing comment -->\n");
    expect(serializeSvg(p)).toBe(FIXTURE);
  });

  it("injects a missing root xmlns so inserted shapes carry no stray namespace", () => {
    const bare = `<svg viewBox="0 0 10 10"><rect/></svg>`;
    const { source } = insertShapeElement(bare, "rect");
    expect(source).toContain(`<svg xmlns="${SVG_NS}"`);
    // Exactly one xmlns declaration: the injected root one, not one on the new <rect>.
    expect(source.match(/xmlns=/g)).toHaveLength(1);
    expect(source).toContain(`<rect x="0" y="0" width="10" height="10" fill="#000000"/>`);
  });

  it("throws SvgDocError on markup the XML parser rejects", () => {
    expect(() => parseSvg("<svg><rect></svg>")).toThrow(SvgDocError);
    expect(() => roundTrip("<svg><rect></svg>")).toThrow(/could not be parsed/);
  });

  it("throws SvgDocError when the source has no root element", () => {
    expect(() => parseSvg("<!-- just a comment -->")).toThrow(SvgDocError);
  });
});

describe("operations preserve the untouched document", () => {
  it("leaves defs, comments and gradients byte-identical after an edit", () => {
    const moved = moveElementBy(FIXTURE, "1", 5, -3);
    expect(moved).toContain(DEFS_SUBSTRING);
    expect(moved).toContain("<!-- header comment -->");
    expect(moved).toContain("<!-- inside comment -->");
    expect(moved).toContain("<!-- trailing comment -->");
    expect(moved).toContain('viewBox="0 0 100 100"');
    expect(moved).toContain('data-keep="1"');
    expect(moved).toContain('<?xml version="1.0" encoding="UTF-8"?>');
    expect(roundTrip(moved)).toBe(moved);
  });
});

describe("listSelectableElements", () => {
  it("lists editable elements in document order and skips defs resources", () => {
    const list = listSelectableElements(FIXTURE);
    expect(list.map((e) => [e.ref, e.tag, e.depth])).toEqual([
      ["1", "rect", 0],
      ["2", "g", 0],
      ["2/0", "ellipse", 1],
      ["2/1", "path", 1],
      ["3", "use", 0],
    ]);
    expect(list.every((e) => e.id === null || e.tag !== "defs")).toBe(true);
    expect(list.some((e) => e.ref.startsWith("0"))).toBe(false);
    expect(list.find((e) => e.ref === "1")?.label).toBe("rect#a");
    expect(list.find((e) => e.ref === "2")?.label).toBe("g#grp");
  });

  it("labels a text element with its content and treats tspan as a leaf", () => {
    const src = `<svg xmlns="${SVG_NS}"><text id="t" x="0" y="10">Hello label</text></svg>`;
    const list = listSelectableElements(src);
    expect(list.map((e) => e.label)).toEqual(["text#t: Hello label"]);
  });
});

describe("moveElementBy", () => {
  it("prepends a translate", () => {
    const out = moveElementBy(FIXTURE, "1", 5, -3);
    expect(out).toContain('transform="translate(5 -3)"');
  });

  it("folds a repeated drag into one translate", () => {
    const once = moveElementBy(FIXTURE, "1", 5, -3);
    const twice = moveElementBy(once, "1", 2, 2);
    expect(twice).toContain('transform="translate(7 -1)"');
    expect(twice.match(/translate\(/g)).toHaveLength(1);
  });

  it("removes the attribute when the element is moved back to the origin", () => {
    const once = moveElementBy(FIXTURE, "1", 5, -3);
    const back = moveElementBy(once, "1", -5, 3);
    expect(back).not.toContain("transform=");
    expect(back).toBe(FIXTURE);
  });

  it("keeps an existing transform after the prepended translate", () => {
    const rotated = rotateElement(FIXTURE, "1", 45, { x: 0, y: 0 });
    const moved = moveElementBy(rotated, "1", 5, -3);
    expect(moved).toContain('transform="translate(5 -3) rotate(45 0 0)"');
  });

  it("throws on a non-finite delta", () => {
    expect(() => moveElementBy(FIXTURE, "1", Number.NaN, 0)).toThrow(SvgDocError);
  });
});

describe("scaleElement", () => {
  const SRC = `<svg xmlns="${SVG_NS}"><rect x="10" y="10" width="20" height="20"/></svg>`;

  it("wraps the scale so the centre stays put", () => {
    const out = scaleElement(SRC, "0", 2);
    expect(out).toContain("translate(20 20) scale(2 2) translate(-20 -20)");
  });

  it("respects an explicit origin", () => {
    const out = scaleElement(SRC, "0", 2, 3, { x: 1, y: 2 });
    expect(out).toContain("translate(1 2) scale(2 3) translate(-1 -2)");
  });

  it("throws on a zero or non-finite factor", () => {
    expect(() => scaleElement(SRC, "0", 0)).toThrow(SvgDocError);
    expect(() => scaleElement(SRC, "0", 1, 0)).toThrow(SvgDocError);
    expect(() => scaleElement(SRC, "0", Number.POSITIVE_INFINITY)).toThrow(SvgDocError);
  });
});

describe("rotateElement", () => {
  const SRC = `<svg xmlns="${SVG_NS}"><rect x="10" y="10" width="20" height="20"/><path id="pp" d="M0 0"/></svg>`;

  it("appends a rotate about the local centre", () => {
    const out = rotateElement(SRC, "0", 45);
    expect(out).toContain('transform="rotate(45 20 20)"');
  });

  it("folds a repeated rotate about the same centre", () => {
    const once = rotateElement(SRC, "0", 45);
    const twice = rotateElement(once, "0", 45);
    expect(twice).toContain('transform="rotate(90 20 20)"');
    expect(twice.match(/rotate\(/g)).toHaveLength(1);
  });

  it("does not fold a rotate about a different centre", () => {
    const once = rotateElement(SRC, "0", 45);
    const twice = rotateElement(once, "0", 45, { x: 0, y: 0 });
    expect(twice.match(/rotate\(/g)).toHaveLength(2);
  });

  it("rotates a degenerate path about its own point", () => {
    // `M0 0` is one point: the path HAS a box now, and it is a zero-sized one at the
    // origin — so the rotation is about (0,0), which is both the path's point and its
    // centre.
    expect(localBounds(parseSvg(SRC).doc.getElementById("pp")!)).toEqual({ x: 0, y: 0, width: 0, height: 0 });
    const out = rotateElement(SRC, "1", 30);
    expect(out).toContain('transform="rotate(30 0 0)"');
  });
});

describe("setElementAttrs", () => {
  it("sets and removes attributes", () => {
    const out = setElementAttrs(FIXTURE, "1", { fill: "#0f0", "stroke-width": "2", x: null });
    expect(out).toContain('fill="#0f0"');
    expect(out).toContain('stroke-width="2"');
    expect(out).not.toContain('x="10"');
    expect(out).toContain(DEFS_SUBSTRING);
  });

  it("writes xlink:href into the xlink namespace", () => {
    const out = setElementAttrs(FIXTURE, "3", { "xlink:href": "#rg" });
    expect(out).toContain(`xlink:href="#rg"`);
    expect(out).toContain(`xmlns:xlink="${XLINK_NS}"`);
    const p = parseSvg(out);
    const el = findElement(p, "3");
    expect(el.getAttributeNS(XLINK_NS, "href")).toBe("#rg");
  });

  it("refuses event handler attributes", () => {
    expect(() => setElementAttrs(FIXTURE, "1", { onclick: "alert(1)" })).toThrow(SvgDocError);
    expect(() => setElementAttrs(FIXTURE, "1", { ONLOAD: "alert(1)" })).toThrow(/event handler/);
  });

  it("refuses javascript: href values", () => {
    expect(() =>
      setElementAttrs(FIXTURE, "3", { "xlink:href": "javascript:alert(1)" }),
    ).toThrow(/javascript:/);
    expect(() => setElementAttrs(FIXTURE, "3", { href: " javascript:x" })).toThrow(SvgDocError);
  });

  it("throws on a ref that is out of range and on an unresolvable prefix", () => {
    expect(() => setElementAttrs(FIXTURE, "99", { fill: "#000" })).toThrow(SvgDocError);
    expect(() => setElementAttrs(FIXTURE, "1", { "nosuch:attr": "v" })).toThrow(/unknown namespace prefix/);
  });
});

describe("insertShapeElement", () => {
  const kinds: Array<["rect" | "ellipse" | "line" | "path" | "text", string]> = [
    ["rect", '<rect x="0" y="0" width="10" height="10" fill="#000000"/>'],
    ["ellipse", '<ellipse cx="5" cy="5" rx="5" ry="5" fill="#000000"/>'],
    ["line", '<line x1="0" y1="0" x2="10" y2="10" stroke="#000000"/>'],
    ["path", '<path d="M0 0 L10 10" fill="none" stroke="#000000"/>'],
    ["text", '<text x="0" y="10" fill="#000000">Text</text>'],
  ];

  it.each(kinds)("inserts %s with its defaults at the returned ref", (kind, markup) => {
    const { source, ref } = insertShapeElement(FIXTURE, kind);
    expect(source).toContain(markup);
    expect(ref).toBe("4");
    const el = findElement(parseSvg(source), ref);
    expect(el.namespaceURI).toBe(SVG_NS);
    expect(el.localName).toBe(kind);
    expect(listSelectableElements(source).map((e) => e.ref)).toContain(ref);
  });

  it("lets caller attrs override the defaults and opts.text set the content", () => {
    const { source } = insertShapeElement(
      FIXTURE,
      "rect",
      { width: "40", fill: "#fff" },
      { index: 1 },
    );
    expect(source).toContain('<rect x="0" y="0" width="40" height="10" fill="#fff"/>');
    const { source: text } = insertShapeElement(FIXTURE, "text", {}, { text: "Layer 1" });
    expect(text).toContain(">Layer 1</text>");
  });

  it("lands inside opts.parent at opts.index", () => {
    const { source, ref } = insertShapeElement(FIXTURE, "rect", { id: "in-grp" }, {
      parent: "2",
      index: 0,
    });
    expect(ref).toBe("2/0");
    expect(findElement(parseSvg(source), "2/0").getAttribute("id")).toBe("in-grp");
    expect(findElement(parseSvg(source), "2/1").localName).toBe("ellipse");
    expect(source).toContain(DEFS_SUBSTRING);
  });

  it("refuses a non-container parent and an out-of-range index", () => {
    // ref "0" is <defs>: a resource, not a paint target.
    expect(() => insertShapeElement(FIXTURE, "rect", {}, { parent: "0" })).toThrow(SvgDocError);
    expect(() => insertShapeElement(FIXTURE, "rect", {}, { index: 99 })).toThrow(SvgDocError);
    expect(() => insertShapeElement(FIXTURE, "rect", {}, { parent: "7" })).toThrow(SvgDocError);
  });
});

describe("deleteElement", () => {
  it("removes the element and the whitespace before it", () => {
    const out = deleteElement(FIXTURE, "1");
    expect(out).not.toContain('id="a"');
    expect(out).toContain(DEFS_SUBSTRING);
    expect(out).toContain("<!-- inside comment -->");
    // No stray blank line where the rect used to be.
    expect(out).not.toMatch(/-->\n\s*\n/);
    expect(listSelectableElements(out).map((e) => e.ref)).toEqual(["1", "1/0", "1/1", "2"]);
  });

  it("refuses to delete the root", () => {
    expect(() => deleteElement(FIXTURE, "")).toThrow(/root cannot be deleted/);
  });

  it("throws on a stale ref", () => {
    expect(() => deleteElement(FIXTURE, "1/0/3")).toThrow(SvgDocError);
  });
});

describe("reorderElement", () => {
  it("moves forward, backward, front and back and reports the new ref", () => {
    // Root element children: 0=defs, 1=rect#a, 2=g#grp, 3=use. Selectable: 1, 2, 3.
    const forward = reorderElement(FIXTURE, "1", "forward");
    expect(forward.ref).toBe("2");
    expect(forward.source.indexOf('id="grp"')).toBeLessThan(
      forward.source.indexOf('id="a"'),
    );

    const backward = reorderElement(FIXTURE, "3", "backward");
    expect(backward.ref).toBe("2");

    const front = reorderElement(FIXTURE, "1", "front");
    expect(front.ref).toBe("3");

    const back = reorderElement(FIXTURE, "3", "back");
    expect(back.ref).toBe("1");
  });

  it("never moves an element in front of <defs>", () => {
    const { source, ref } = reorderElement(FIXTURE, "3", "back");
    // <use> is now the first selectable child, but <defs> is still the root's first
    // element child: a resource never ends up in the paint order.
    expect(ref).toBe("1");
    expect(listSelectableElements(source).map((e) => e.tag)).toEqual([
      "use",
      "rect",
      "g",
      "ellipse",
      "path",
    ]);
    const root = parseSvg(source).doc.documentElement;
    expect(root.children[0].localName).toBe("defs");
    expect(root.children[1].localName).toBe("use");
    expect(source.indexOf("<defs>")).toBeLessThan(source.indexOf("<!-- inside comment -->"));
  });

  it("returns the source unchanged when the element is already at its limit", () => {
    expect(reorderElement(FIXTURE, "3", "front").source).toBe(FIXTURE);
    expect(reorderElement(FIXTURE, "1", "back").source).toBe(FIXTURE);
    expect(reorderElement(FIXTURE, "1", "backward").source).toBe(FIXTURE);
    expect(reorderElement(FIXTURE, "3", "forward").source).toBe(FIXTURE);
  });
});

describe("history wrappers", () => {
  it("round-trips committed sources through undo and redo", () => {
    const s0 = FIXTURE;
    const s1 = moveElementBy(s0, "1", 5, -3);
    const s2 = deleteElement(s1, "3");

    let h = createSvgHistory(s0);
    h = commitSvg(h, s1);
    h = commitSvg(h, s2);
    expect(canUndoSvg(h)).toBe(true);
    expect(canRedoSvg(h)).toBe(false);
    expect(h.present).toBe(s2);

    h = undoSvg(h);
    expect(h.present).toBe(s1);
    h = undoSvg(h);
    expect(h.present).toBe(s0);
    expect(canUndoSvg(h)).toBe(false);

    h = redoSvg(h);
    expect(h.present).toBe(s1);
    h = redoSvg(h);
    expect(h.present).toBe(s2);
    expect(canRedoSvg(h)).toBe(false);
  });

  it("treats a commit of an identical string as a no-op", () => {
    const h = createSvgHistory(FIXTURE);
    expect(canUndoSvg(h)).toBe(false);
    const same = commitSvg(h, FIXTURE);
    expect(same).toBe(h);
    expect(canUndoSvg(same)).toBe(false);
  });

  it("drops the redo branch on a new commit", () => {
    let h = createSvgHistory(FIXTURE);
    h = commitSvg(h, moveElementBy(FIXTURE, "1", 1, 0));
    h = undoSvg(h);
    expect(canRedoSvg(h)).toBe(true);
    const branched = commitSvg(h, deleteElement(FIXTURE, "1"));
    expect(canRedoSvg(branched)).toBe(false);
    expect(branched.future).toHaveLength(0);
  });
});

describe("refOf / findElement", () => {
  it("resolves every listed ref back to its element", () => {
    const p = parseSvg(FIXTURE);
    for (const entry of listSelectableElements(FIXTURE)) {
      expect(refOf(p.doc.documentElement, findElement(p, entry.ref))).toBe(entry.ref);
    }
    expect(refOf(p.doc.documentElement, p.doc.documentElement)).toBe("");
  });

  it("throws on a malformed ref", () => {
    const p = parseSvg(FIXTURE);
    expect(() => findElement(p, "x")).toThrow(SvgDocError);
    expect(() => findElement(p, "-1")).toThrow(SvgDocError);
  });
});

describe("setElementBounds", () => {
  /** Attribute read out of the element at `ref` in the returned source. */
  const attr = (source: string, ref: string, name: string): string | null =>
    findElement(parseSvg(source), ref).getAttribute(name);

  it("writes x/y/width/height directly on a rect", () => {
    const out = setElementBounds(FIXTURE, "1", { x: 20, y: 30, width: 40, height: 50 });
    expect(attr(out, "1", "x")).toBe("20");
    expect(attr(out, "1", "y")).toBe("30");
    expect(attr(out, "1", "width")).toBe("40");
    expect(attr(out, "1", "height")).toBe("50");
    expect(attr(out, "1", "transform")).toBeNull();
  });

  it("re-centres an ellipse onto the box", () => {
    // ref 2/0 is ellipse#e inside g#grp: cx 5 cy 5 rx 5 ry 5.
    const out = setElementBounds(FIXTURE, "2/0", { x: 0, y: 0, width: 20, height: 10 });
    expect(attr(out, "2/0", "cx")).toBe("10");
    expect(attr(out, "2/0", "cy")).toBe("5");
    expect(attr(out, "2/0", "rx")).toBe("10");
    expect(attr(out, "2/0", "ry")).toBe("5");
    expect(elementBox(out, "2/0")).toEqual({ x: 0, y: 0, width: 20, height: 10 });
  });

  it("keeps a circle a circle, taking the smaller axis", () => {
    const out = setElementBounds(WITH_OTHER_TAGS, "0", { x: 0, y: 0, width: 30, height: 6 });
    expect(attr(out, "0", "r")).toBe("3");
    expect(attr(out, "0", "cx")).toBe("15");
    expect(attr(out, "0", "cy")).toBe("3");
  });

  it("remaps a line's endpoints proportionally", () => {
    // Box (0,0)-(20,10) scaled to (0,0)-(40,20): both endpoints double.
    const out = setElementBounds(LINES, "0", { x: 0, y: 0, width: 40, height: 20 });
    expect(attr(out, "0", "x1")).toBe("0");
    expect(attr(out, "0", "y1")).toBe("0");
    expect(attr(out, "0", "x2")).toBe("40");
    expect(attr(out, "0", "y2")).toBe("20");
  });

  it("shifts a degenerate line instead of collapsing it", () => {
    // A vertical line has zero width: proportional mapping would collapse x, so the
    // delta is added.
    const out = setElementBounds(VERTICAL_LINE, "0", { x: 15, y: 0, width: 0, height: 10 });
    expect(attr(out, "0", "x1")).toBe("15");
    expect(attr(out, "0", "x2")).toBe("15");
    expect(attr(out, "0", "y1")).toBe("0");
    expect(attr(out, "0", "y2")).toBe("10");
  });

  it("repositions a text whose box is a point", () => {
    // Text carries x/y but no width/height, so its box is a zero-sized point and
    // dragging it rewrites x/y rather than scaling anything.
    const moved = setElementBounds(TEXT, "0", { x: 7, y: 9, width: 0, height: 0 });
    expect(attr(moved, "0", "x")).toBe("7");
    expect(attr(moved, "0", "y")).toBe("9");
    expect(attr(moved, "0", "transform")).toBeNull();
  });

  it("scales a polygon about the edge that did not move", () => {
    // A polygon has readable bounds but no width/height attributes, so it takes the
    // scale path: dragging `se` pins the `nw` corner, which is what a corner handle means.
    const scaled = setElementBounds(WITH_OTHER_TAGS, "1", { x: 0, y: 0, width: 20, height: 20 });
    expect(attr(scaled, "1", "transform")).toContain("scale(2 2)");
    // The scale is fixed at `nw` (0,0) — the corner that did not move.
    expect(attr(scaled, "1", "transform")).toContain("translate(0 0) scale(2 2) translate(0 0)");
    // Dragging the `nw` corner instead pins the opposite (bottom-right) corner: the
    // left edge MOVED, so the anchor is the far one.
    const other = setElementBounds(WITH_OTHER_TAGS, "1", { x: 5, y: 5, width: 15, height: 15 });
    expect(attr(other, "1", "transform")).toContain("translate(10 10) scale(1.5 1.5) translate(-10 -10)");
  });

  it("scales a path, which has a box but no width/height attributes", () => {
    // `M0 0 L10 10` is a 10x10 box from its control hull, so dragging to 20x20 scales it
    // about the edge that did not move — the same wrapper a polygon gets.
    const out = setElementBounds(WITH_OTHER_TAGS, "2", { x: 0, y: 0, width: 20, height: 20 });
    expect(attr(out, "2", "transform")).toContain("scale(2 2)");
    expect(attr(out, "2", "transform")).toContain("translate(0 0) scale(2 2) translate(0 0)");
  });

  it("throws for geometry it cannot read from attributes", () => {
    // An out-of-range ref is the case that has no geometry to read at all: the document
    // changed under a stale address, and there is nothing to anchor a scale on.
    expect(() => setElementBounds(FIXTURE, "1/0/0", { x: 0, y: 0, width: 1, height: 1 })).toThrow(SvgDocError);
    // Neither is a zero-sized path: `M0 0` has no span to scale FROM.
    expect(() => setElementBounds(DEGENERATE_PATH, "0", { x: 0, y: 0, width: 1, height: 1 })).toThrow(SvgDocError);
  });

  it("rejects a non-finite or negative box", () => {
    expect(() => setElementBounds(FIXTURE, "1", { x: 0, y: 0, width: -5, height: 5 })).toThrow(SvgDocError);
    expect(() => setElementBounds(FIXTURE, "1", { x: 0, y: 0, width: Number.NaN, height: 5 })).toThrow(SvgDocError);
  });

  it("allows a zero axis on an ellipse but not on a flat polygon", () => {
    // An ellipse maps the box straight onto rx/ry, so a flat box is just flat.
    const out = setElementBounds(FIXTURE, "2/0", { x: 0, y: 0, width: 10, height: 0 });
    expect(attr(out, "2/0", "ry")).toBe("0");
    // A degenerate polygon has no span to scale FROM, so there is nothing to anchor on.
    expect(() => setElementBounds(FLAT_POLYGON, "0", { x: 0, y: 0, width: 20, height: 20 })).toThrow(SvgDocError);
  });
});

describe("elementBox", () => {
  it("reads a rect's box from the source alone", () => {
    expect(elementBox(FIXTURE, "1")).toEqual({ x: 10, y: 10, width: 20, height: 20 });
  });

  it("reads a path's box from its control hull and throws for a bad ref", () => {
    // path#p is `M0 0 L1 1`: a unit box, where it used to be null.
    expect(elementBox(FIXTURE, "2/1")).toEqual({ x: 0, y: 0, width: 1, height: 1 });
    // A <g> is the union of its children: the ellipse (0,0)-(10,10) and the path
    // (0,0)-(1,1), so the union is (0,0)-(10,10).
    expect(elementBox(FIXTURE, "2")).toEqual({ x: 0, y: 0, width: 10, height: 10 });
    expect(() => elementBox(FIXTURE, "9")).toThrow(SvgDocError);
  });
});

describe("pathBounds", () => {
  it("reads absolute and relative commands", () => {
    expect(pathBounds("M10 20 L30 40")).toEqual({ x: 10, y: 20, width: 20, height: 20 });
    expect(pathBounds("m10 10 l5 0 l0 5")).toEqual({ x: 10, y: 10, width: 5, height: 5 });
  });

  it("reads H and V", () => {
    // The y of H stays wherever the current point already is: (0,0) to start with.
    expect(pathBounds("M0 0 H10 V5")).toEqual({ x: 0, y: 0, width: 10, height: 5 });
  });

  it("treats extra pairs after M as implicit lineto", () => {
    expect(pathBounds("M0 0 10 10")).toEqual({ x: 0, y: 0, width: 10, height: 10 });
  });

  it("includes curve control points, which over-approximate the curve", () => {
    // The endpoints are (0,0)-(10,0); the control points reach y=-10, so the box is the
    // CONTROL HULL. That is the fallback's job: the browser's getBBox() is exact.
    expect(pathBounds("M0 0 C0 -10 10 -10 10 0")).toEqual({ x: 0, y: -10, width: 10, height: 10 });
  });

  it("returns to the subpath start on Z", () => {
    expect(pathBounds("M0 0 L10 0 L10 10 Z")).toEqual({ x: 0, y: 0, width: 10, height: 10 });
  });

  it("reads an arc's endpoint only", () => {
    expect(pathBounds("M0 0 A5 5 0 0 1 10 10")).toEqual({ x: 0, y: 0, width: 10, height: 10 });
  });

  it("returns null when there is no point at all", () => {
    expect(pathBounds("")).toBeNull();
    expect(pathBounds("M")).toBeNull();
    // A `Z` with no preceding M closes to nothing, so there is no point to report.
    expect(pathBounds("Z")).toBeNull();
  });
});

describe("localBounds — path, text and containers", () => {
  const box = (markup: string, ref = "0"): Bounds | null =>
    localBounds(findElement(parseSvg(markup), ref));

  it("gives a path the box of its control hull", () => {
    expect(box(`<svg xmlns="${SVG_NS}"><path d="M5 5 L15 25"/></svg>`)).toEqual({
      x: 5,
      y: 5,
      width: 10,
      height: 20,
    });
  });

  it("gives text a non-zero box from its content and font size", () => {
    // 2 chars x 10 x 0.6 = 12 wide, 10 tall, and the box sits ABOVE the baseline.
    expect(box(`<svg xmlns="${SVG_NS}"><text x="10" y="20" font-size="10">Hi</text></svg>`)).toEqual({
      x: 10,
      y: 12,
      width: 12,
      height: 10,
    });
  });

  it("shifts a text box by its text-anchor", () => {
    const markup = `<svg xmlns="${SVG_NS}"><text id="t" x="10" y="20" font-size="10" text-anchor="middle">Hi</text></svg>`;
    // w=12, so a middle anchor moves the box half of it to the left of x.
    expect(box(markup)).toEqual({ x: 4, y: 12, width: 12, height: 10 });
  });

  it("falls back to the default font size, and never to a zero box", () => {
    const plain = box(`<svg xmlns="${SVG_NS}"><text x="0" y="0">Hi</text></svg>`)!;
    expect(plain.height).toBe(16);
    expect(plain.width).toBeGreaterThan(0);
    // An empty text still has a box: one character's worth, which is what makes it
    // selectable and grabbable rather than a point.
    const empty = box(`<svg xmlns="${SVG_NS}"><text x="0" y="0"></text></svg>`)!;
    expect(empty.width).toBeGreaterThan(0);
  });

  it("unions a group's children, folding a leading translate", () => {
    const grp = `<svg xmlns="${SVG_NS}"><g><rect x="0" y="0" width="10" height="10"/><rect x="50" y="50" width="10" height="10"/></g></svg>`;
    expect(box(grp)).toEqual({ x: 0, y: 0, width: 60, height: 60 });

    const moved = `<svg xmlns="${SVG_NS}"><g><rect x="0" y="0" width="10" height="10" transform="translate(5 5)"/></g></svg>`;
    expect(box(moved)).toEqual({ x: 5, y: 5, width: 10, height: 10 });
  });

  it("ignores a non-translate child transform, and returns null for an empty group", () => {
    const scaled = `<svg xmlns="${SVG_NS}"><g><rect x="0" y="0" width="10" height="10" transform="scale(2)"/></g></svg>`;
    expect(box(scaled)).toEqual({ x: 0, y: 0, width: 10, height: 10 });
    expect(box(`<svg xmlns="${SVG_NS}"><g/></svg>`)).toBeNull();
  });
});

describe("setElementBounds — text and a measured box", () => {
  const MARKUP = `<svg xmlns="${SVG_NS}"><text x="10" y="20" font-size="10">Hi</text></svg>`;
  const attr = (source: string, ref: string, name: string): string | null =>
    findElement(parseSvg(source), ref).getAttribute(name);

  it("resizes text by its font size, keeping the anchor's relative spot", () => {
    // Box {10,12,12,10} → {10,12,24,20} is k=2: the font size doubles and the anchor
    // point keeps the same relative position in the box.
    const out = setElementBounds(MARKUP, "0", { x: 10, y: 12, width: 24, height: 20 });
    expect(attr(out, "0", "font-size")).toBe("20");
    expect(attr(out, "0", "x")).toBe("10");
    // No transform: text is resized by writing its own attributes.
    expect(attr(out, "0", "transform")).toBeNull();
  });

  it("scales from the box the caller measured when `from` is given", () => {
    // The attributes say 10x10; the live getBBox() says 10x10 too, so the scale factor is
    // 2 either way — what `from` buys is a drag that tracks the RENDERED box for a path.
    const out = setElementBounds(
      `<svg xmlns="${SVG_NS}"><path d="M0 0 L10 10"/></svg>`,
      "0",
      { x: 0, y: 0, width: 20, height: 20 },
      { x: 0, y: 0, width: 10, height: 10 },
    );
    expect(attr(out, "0", "transform")).toContain("scale(2 2)");
  });

  it("rejects a measured box that is not a box", () => {
    expect(() =>
      setElementBounds(MARKUP, "0", { x: 0, y: 0, width: 10, height: 10 }, {
        x: 0,
        y: 0,
        width: -1,
        height: 10,
      }),
    ).toThrow(SvgDocError);
  });
});

describe("setElementText", () => {
  it("replaces the content and round-trips through the document", () => {
    const out = setElementText(TEXT, "0", "Hello & bye");
    expect(findElement(parseSvg(out), "0").textContent).toBe("Hello & bye");
    // Idempotent: a second pass changes nothing, which is what keeps a no-op edit out of
    // the undo stack.
    expect(setElementText(out, "0", "Hello & bye")).toBe(out);
  });

  it("throws on an element that is not a <text>", () => {
    expect(() => setElementText(WITH_OTHER_TAGS, "0", "nope")).toThrow(SvgDocError);
  });
});

describe("duplicateElement", () => {
  it("inserts the clone after the original, without a duplicate id", () => {
    const out = duplicateElement(FIXTURE, "1");
    expect(out.ref).toBe("2");
    const p = parseSvg(out.source);
    expect(findElement(p, "2").getAttribute("id")).toBeNull();
    expect(findElement(p, "1").getAttribute("id")).toBe("a");
    // The original is still the first element child of <g#grp>'s sibling, so the clone is
    // right after it: root children are defs, rect#a, clone, g#grp, use.
    expect(p.doc.documentElement.children[3].getAttribute("id")).toBe("grp");
  });

  it("strips ids from the clone's descendants too", () => {
    const nested = `<svg xmlns="${SVG_NS}"><g id="outer"><rect id="inner" x="0" y="0" width="5" height="5"/></g></svg>`;
    const out = duplicateElement(nested, "0");
    expect(out.ref).toBe("1");
    const clone = findElement(parseSvg(out.source), "1");
    expect(clone.getAttribute("id")).toBeNull();
    expect(clone.firstElementChild!.getAttribute("id")).toBeNull();
    // The ORIGINAL keeps its own ids: the copy loses them, the source does not.
    expect(findElement(parseSvg(out.source), "0").getAttribute("id")).toBe("outer");
    expect(findElement(parseSvg(out.source), "0/0").getAttribute("id")).toBe("inner");
  });

  it("throws on the root and on an out-of-range ref", () => {
    expect(() => duplicateElement(FIXTURE, "")).toThrow(SvgDocError);
    expect(() => duplicateElement(FIXTURE, "9")).toThrow(SvgDocError);
  });
});

describe("listSelectableElements — hidden", () => {
  const hiddenOf = (markup: string): boolean[] =>
    listSelectableElements(markup).map((e) => e.hidden);

  it("reports visibility=hidden and display=none as hidden", () => {
    const markup = `<svg xmlns="${SVG_NS}"><rect id="a"/><rect id="b" visibility="hidden"/><rect id="c" display="none"/></svg>`;
    expect(hiddenOf(markup)).toEqual([false, true, true]);
  });

  it("keeps an opaque element visible", () => {
    expect(hiddenOf(`<svg xmlns="${SVG_NS}"><rect visibility="visible" opacity="0"/></svg>`)).toEqual([false]);
  });
});

describe("elementAt", () => {
  it("addresses the same element as findElement on the parsed root", () => {
    const p = parseSvg(FIXTURE);
    const root = p.doc.documentElement;
    for (const ref of ["", "0", "1", "2", "2/0", "2/1", "3"]) {
      expect(elementAt(root, ref)).toBe(findElement(p, ref));
    }
    expect(() => elementAt(root, "1/0")).toThrow(SvgDocError);
  });
});
