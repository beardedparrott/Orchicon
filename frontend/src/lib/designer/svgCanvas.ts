// svgCanvas — the geometry and sanitising rules behind the INTERACTIVE svg canvas.
//
// WHY THIS IS A SEPARATE MODULE FROM svgDoc: svgDoc is a pure `string -> string`
// document model with no DOM in its API. The canvas needs the other half — client
// pixels to user units, handle arithmetic, hit testing an inline render, and above all
// the SANITISER that makes user SVG safe to put in the live DOM. Those are DOM-shaped
// and would drag the whole DOM into every svgDoc caller, so they live here instead.
//
// THE SANITISER (§decision 2) IS THE SECURITY BOUNDARY and it NEUTERS rather than
// REMOVES: an element-child index is an `SvgRef`, and `refOf`/`findElement` address
// elements by that index. Dropping a `<script>` would shift every later index and the
// hit test would select the wrong shape, so the script element stays and loses its
// attributes and children instead.

import { SVG_NS, findElement, refOf, type Bounds, type ParsedSvg, type Point, type SvgRef } from "./svgDoc";

/** The tools the canvas offers. `select` is the default and `pan` the camera. */
export type Tool = "select" | "rect" | "ellipse" | "line" | "text" | "pan";

export const TOOLS: readonly Tool[] = ["select", "rect", "ellipse", "line", "text", "pan"];

/** Keyboard shortcuts. Lower-cased keys only — the caller lower-cases `event.key`. */
export const TOOL_KEYS: Record<string, Tool> = {
  v: "select",
  r: "rect",
  e: "ellipse",
  l: "line",
  t: "text",
  h: "pan",
};

/** The eight resize handles, named by compass point. */
export type Handle = "nw" | "n" | "ne" | "e" | "se" | "s" | "sw" | "w";

export const HANDLES: readonly Handle[] = ["nw", "n", "ne", "e", "se", "s", "sw", "w"];

/** The minimum a shape may be resized to, in user units. */
export const MIN_SIZE = 1;

/**
 * A CSS host rectangle: the bits of `DOMRect` the math actually uses.
 * Typed structurally so tests can pass a plain object (and so jsdom's all-zero rect
 * needs no stubbing).
 */
export interface HostRect {
  left: number;
  top: number;
  width: number;
}

export interface ViewBox {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** A number as SVG writes it, identical to svgDoc's formatter (4dp, no `-0`). */
function fmt(n: number): string {
  const rounded = Math.round(n * 1e4) / 1e4;
  return String(Object.is(rounded, -0) ? 0 : rounded);
}

/** The CSS default replaced-element size, used when a document states no size at all. */
const DEFAULT_VIEWBOX: ViewBox = { x: 0, y: 0, width: 300, height: 150 };

/**
 * docViewBox — the document's user-space window.
 *
 * Three fallbacks, in the order the spec implies: the `viewBox` attribute; else the
 * root's `width`/`height` (which are lengths in user units before any viewBox maps
 * them); else 300x150, the CSS default replaced-element size. A malformed value falls
 * through rather than throwing — a canvas with a slightly wrong window still works.
 */
export function docViewBox(root: Element): ViewBox {
  const raw = root.getAttribute("viewBox");
  if (raw) {
    const parts = raw.trim().split(/[\s,]+/).map(Number);
    if (parts.length === 4 && parts.every((n) => Number.isFinite(n)) && parts[2] > 0 && parts[3] > 0) {
      return { x: parts[0], y: parts[1], width: parts[2], height: parts[3] };
    }
  }
  const w = Number.parseFloat(root.getAttribute("width") ?? "");
  const h = Number.parseFloat(root.getAttribute("height") ?? "");
  if (Number.isFinite(w) && Number.isFinite(h) && w > 0 && h > 0) {
    return { x: 0, y: 0, width: w, height: h };
  }
  return { ...DEFAULT_VIEWBOX };
}

/**
 * canvasScale — user units per CSS pixel.
 *
 * The cloned root is sized to the viewBox in CSS pixels and keeps its viewBox, so the
 * scale is exactly `hostRect.width / vb.width`. When the host has no layout yet —
 * jsdom, or the first frame — `zoom` stands in, which is the honest answer at zoom 1.
 * This is why the module never calls `getScreenCTM`: jsdom does not implement it.
 */
export function canvasScale(hostRect: HostRect, vb: ViewBox, zoom: number): number {
  if (hostRect.width > 0 && vb.width > 0) return hostRect.width / vb.width;
  return zoom > 0 ? zoom : 1;
}

/**
 * clientToUser — a pointer position in the document's user space.
 *
 * Dividing by the scale converts CSS pixels to user units; adding the viewBox origin
 * converts the host's local space to the document's. No CTM: the wrapper transform
 * `translate(pan) scale(zoom)` is applied in CSS by the canvas itself, and
 * `hostRect` already sits inside it.
 */
export function clientToUser(
  clientX: number,
  clientY: number,
  hostRect: HostRect,
  vb: ViewBox,
  zoom: number,
): Point {
  const scale = canvasScale(hostRect, vb, zoom);
  return {
    x: (clientX - hostRect.left) / scale + vb.x,
    y: (clientY - hostRect.top) / scale + vb.y,
  };
}

/**
 * resizeBox — the box after dragging `handle` by (dx, dy) user units.
 *
 * Clamped, never flipped: a handle dragged past the opposite edge stops one unit short
 * instead of inverting the shape. Inverting would also invert the scale factors the
 * caller computes, which would mirror the geometry — a resize that un-resizes.
 */
export function resizeBox(box: Bounds, handle: Handle, dx: number, dy: number): Bounds {
  const west = handle === "w" || handle === "nw" || handle === "sw";
  const east = handle === "e" || handle === "ne" || handle === "se";
  const north = handle === "n" || handle === "nw" || handle === "ne";
  const south = handle === "s" || handle === "sw" || handle === "se";
  const left = box.x;
  const top = box.y;
  const right = box.x + box.width;
  const bottom = box.y + box.height;
  const x0 = west ? Math.min(left + dx, right - MIN_SIZE) : left;
  const y0 = north ? Math.min(top + dy, bottom - MIN_SIZE) : top;
  const x1 = east ? Math.max(right + dx, left + MIN_SIZE) : right;
  const y1 = south ? Math.max(bottom + dy, top + MIN_SIZE) : bottom;
  return { x: x0, y: y0, width: x1 - x0, height: y1 - y0 };
}

/**
 * anchorFor — the point a resize about `handle` scales away from: the OPPOSITE edge.
 *
 * A corner anchors on the opposite corner; an edge anchors on the opposite edge
 * midpoint. `setElementBounds` re-derives this from the box, so the two must agree.
 */
export function anchorFor(box: Bounds, handle: Handle): Point {
  const left = box.x;
  const top = box.y;
  const right = box.x + box.width;
  const bottom = box.y + box.height;
  const cx = left + box.width / 2;
  const cy = top + box.height / 2;
  switch (handle) {
    case "nw":
      return { x: right, y: bottom };
    case "n":
      return { x: cx, y: bottom };
    case "ne":
      return { x: left, y: bottom };
    case "e":
      return { x: left, y: cy };
    case "se":
      return { x: left, y: top };
    case "s":
      return { x: cx, y: top };
    case "sw":
      return { x: right, y: top };
    case "w":
      return { x: right, y: cy };
  }
}

/** dragBox — the normalized box a drag from p0 to p1 swept. */
export function dragBox(p0: Point, p1: Point): Bounds {
  const x = Math.min(p0.x, p1.x);
  const y = Math.min(p0.y, p1.y);
  return { x, y, width: Math.abs(p1.x - p0.x), height: Math.abs(p1.y - p0.y) };
}

/** A drag below this many user units on both axes is a click, not a shape. */
const CLICK_SLOP = 2;
/** The box a click-with-a-shape-tool inserts instead. */
const DEFAULT_SIZE = 40;

/** The paint a freshly inserted shape carries (decision 11). */
const SHAPE_FILL = { fill: "#94a3b8", stroke: "#334155", "stroke-width": "1" };
const LINE_STROKE = { stroke: "#334155", "stroke-width": "2" };
const TEXT_FILL = { fill: "#0f172a" };

/**
 * attrsFromDrag — the attributes of a shape swept from p0 to p1.
 *
 * A sub-2-unit drag on BOTH axes is a click: it inserts the default 40x40 box at the
 * pointer rather than a degenerate sliver, because a 0-width rect is invisible and
 * would read as "the tool did nothing".
 */
export function attrsFromDrag(kind: "rect" | "ellipse" | "line", p0: Point, p1: Point): Record<string, string> {
  const box = dragBox(p0, p1);
  const tiny = box.width < CLICK_SLOP && box.height < CLICK_SLOP;
  if (kind === "line") {
    const end = tiny ? { x: p0.x + DEFAULT_SIZE, y: p0.y + DEFAULT_SIZE } : p1;
    return {
      x1: fmt(p0.x),
      y1: fmt(p0.y),
      x2: fmt(end.x),
      y2: fmt(end.y),
      ...LINE_STROKE,
    };
  }
  const w = tiny ? DEFAULT_SIZE : box.width;
  const h = tiny ? DEFAULT_SIZE : box.height;
  if (kind === "rect") {
    return { x: fmt(box.x), y: fmt(box.y), width: fmt(w), height: fmt(h), ...SHAPE_FILL };
  }
  return {
    cx: fmt(box.x + w / 2),
    cy: fmt(box.y + h / 2),
    rx: fmt(w / 2),
    ry: fmt(h / 2),
    ...SHAPE_FILL,
  };
}

/** The paint a freshly inserted text carries. */
export function textAttrs(p: Point): Record<string, string> {
  return { x: fmt(p.x), y: fmt(p.y), "font-size": "16", ...TEXT_FILL };
}

// ---------------------------------------------------------------------------
// The sanitiser (decision 2 / §decision 22).
//
// This is the ONLY place user-supplied SVG reaches the live DOM, so it is the only
// place that has to be right. Two classes of risk, both neutralised in place:
//
//   1. `on*` attributes and `javascript:` hrefs execute on interaction — an `<a
//      xlink:href="javascript:alert(1)">` is a stored XSS in the operator's own
//      session. svgDoc refuses to WRITE those; this refuses to RENDER them.
//   2. `<script>`, `<foreignObject>`, `<iframe>`, and the `<animate*>` family either
//      run code or animate the canvas out from under an edit. Their CONTENT is what
//      matters, so all of it goes — but the element itself stays (see the header).
// ---------------------------------------------------------------------------

/** Elements whose content is never rendered in the canvas. */
const NEUTERED_TAGS: ReadonlySet<string> = new Set([
  "script",
  "foreignObject",
  "iframe",
  "set",
  "animate",
  "animateMotion",
  "animateTransform",
]);

/** Any attribute whose local name is href: resolves its namespace and may be javascript:. */
function isHref(localName: string): boolean {
  return /href$/i.test(localName);
}

/**
 * neuter — strip one subtree of everything that can execute or move.
 *
 * `removeAllAttributes` plus `replaceChildren()` for the neutered tags: children are
 * removed so a `<script>`'s payload is never in the document, but the element itself is
 * kept so element indices (the SvgRef addresses) do not shift.
 */
function neuter(el: Element): void {
  const tag = el.localName;
  if (tag && NEUTERED_TAGS.has(tag)) {
    while (el.firstChild) el.removeChild(el.firstChild);
    while (el.attributes.length > 0) el.removeAttribute(el.attributes[0].name);
    // `foreignObject` is HTML content: it would re-enter the HTML parser's rules and
    // could carry its own handlers, so it is treated as neutered rather than trusted.
    return;
  }
  const live: string[] = [];
  for (let i = 0; i < el.attributes.length; i++) live.push(el.attributes[i].name);
  for (const name of live) {
    const attribute = el.getAttributeNode(name);
    const local = attribute?.localName ?? name;
    const value = el.getAttribute(name) ?? "";
    if (/^on/i.test(local)) {
      el.removeAttributeNode(attribute!);
      continue;
    }
    if (isHref(local) && /^\s*javascript:/i.test(value)) {
      el.removeAttributeNode(attribute!);
    }
  }
  for (let i = 0; i < el.children.length; i++) neuter(el.children[i]);
}

/**
 * sanitizeForCanvas — a deep clone of `root`, safe to import into the live document.
 *
 * The clone, not the original: the parsed document is the operator's source of truth
 * and every svgDoc operation reads it, so mutating it would corrupt the round trip.
 * `cloneNode(true)` also keeps the clone in the XML document's own namespace handling,
 * which is why the caller imports it with `document.importNode` rather than writing
 * markup — an HTML parser would reshape unknown elements and break ref parity.
 */
export function sanitizeForCanvas(root: Element): Element {
  const clone = root.cloneNode(true) as Element;
  neuter(clone);
  return clone;
}

// ---------------------------------------------------------------------------
// Transform composition and hit testing (decisions 5, 12).
// ---------------------------------------------------------------------------

/**
 * composedTransform — the transform list an element accumulates from its ancestors.
 *
 * Concatenated outer→inner, which is exactly SVG's list semantics: in
 * `transform="A B"`, A applies last, so an ancestor's transform written first composes
 * correctly. The ROOT's own transform is excluded because the overlay `<svg>` shares the
 * root's coordinate system through the same `viewBox`, so the root is already the
 * overlay's origin — including it would double-apply.
 */
export function composedTransform(p: ParsedSvg, ref: SvgRef): string {
  const parts: string[] = [];
  const segments = ref === "" ? [] : ref.split("/");
  // Every level from the element itself up to the root's children, outermost first —
  // ANCESTORS PLUS SELF. The overlay shares the root's viewBox coordinate system, so the
  // root is already the overlay's origin and is excluded; including it would double-apply
  // it. Self is included because the selection box is drawn around a rotated shape and
  // must rotate with it.
  for (let i = segments.length; i >= 1; i--) {
    const level = segments.slice(0, i).join("/");
    try {
      const value = findElement(p, level).getAttribute("transform");
      if (value) parts.push(value);
    } catch {
      // A stale ref: the caller's selection validity effect will clear it.
      break;
    }
  }
  // The root (level "") is deliberately NOT included — see the doc comment.
  return parts.join(" ").trim();
}

/**
 * hitRef — the deepest selectable element under a pointer target.
 *
 * Walks from the target up to the inline root, computing `refOf` at each step and
 * keeping the deepest one the document also lists as selectable. Deepest, not shallowest:
 * a `<rect>` inside a `<g>` is the thing the operator clicked, and selecting the group
 * instead would move something else than what the box surrounds.
 *
 * Returns null on a click the canvas itself owns (empty space, or a `<defs>` resource),
 * which the caller reads as "clear the selection".
 */
export function hitRef(inlineRoot: Element, target: Element | null, selectable: ReadonlySet<string>): SvgRef | null {
  if (!target) return null;
  let node: Element | null = target;
  while (node && node !== inlineRoot) {
    try {
      const ref = refOf(inlineRoot, node);
      if (selectable.has(ref)) return ref;
    } catch {
      return null;
    }
    node = node.parentElement;
  }
  return null;
}

/** angleDeg — the direction from `centre` to `p`, in degrees (0 = east, clockwise). */
export function angleDeg(centre: Point, p: Point): number {
  return (Math.atan2(p.y - centre.y, p.x - centre.x) * 180) / Math.PI;
}

/** snapAngle — `deg` rounded to the nearest `step`. */
export function snapAngle(deg: number, step = 15): number {
  if (!Number.isFinite(deg) || step <= 0) return deg;
  return Math.round(deg / step) * step;
}

/** The SVG namespace, re-exported so callers do not reach into svgDoc for a constant. */
export { SVG_NS };
