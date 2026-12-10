// svgDoc — the SVG DOM scene graph behind the vector designer.
//
// WHAT "LOSSLESS" MEANS HERE (decisions 3-4). A browser/jsdom DOMParser + XMLSerializer
// pair is NOT byte-preserving: it drops the `<?xml ?>` declaration and the whitespace
// around it, rewrites `<rect></rect>` as `<rect/>`, and turns `'` quotes into `"`. So
// the module keeps the parts the parser destroys OUT of the parser's hands: the source
// is split into `prolog + rootSpan + epilog`, only the root span is parsed, and the
// prolog and epilog are spliced back VERBATIM. Inside the root, every element,
// attribute, comment, `<defs>`, gradient, `viewBox`, `xlink:href` and unknown
// namespaced attribute survives the parse/serialize cycle untouched. A fixture written
// in canonical form therefore round-trips BYTE-IDENTICALLY, and any input is stable
// after one pass (idempotent).
//
// THE ONE NORMALIZATION: a root without `xmlns` is given one before parsing. Without it
// the root lands in the null namespace and every `createElementNS(SVG_NS)` child then
// serializes with a stray `xmlns="http://www.w3.org/2000/svg"` of its own (and does not
// render). This mirrors `SvgDesigner.svgDataUrl`, which injects the same attribute for
// the same reason.
//
// THE STATE IS THE SOURCE STRING. Every operation here is a pure `string -> string`
// function (decision 1), matching SvgDesigner's `source`/`onChange` contract, so undo/
// redo is a `History<string>` and `push`'s identity check becomes value equality — a
// no-op edit adds no undo step for free.
//
// FAILURES THROW `SvgDocError` (decision 5). An operation cannot return a meaningful
// document for a bad ref or bad markup, so the caller catches, keeps the last good
// source and shows the banner, exactly as SvgDesigner already does for parse errors.
//
// CLIENTS: frontend library code, no field/RPC/setting. The desktop app inherits it
// through the SPA. The TUI is deliberately excluded — it has no graphical SVG canvas,
// so designer editing is web/desktop only.

import { canRedo, canUndo, createHistory, push, redo, undo, type History } from "./history";

export const SVG_NS = "http://www.w3.org/2000/svg";
export const XLINK_NS = "http://www.w3.org/1999/xlink";
const XML_NS = "http://www.w3.org/XML/1998/namespace";

/**
 * SvgRef — an element's address in the document: the element-child indices from the
 * root `<svg>` joined with `/`. `""` is the root, `"1/0"` is the first element child of
 * the second element child of the root.
 *
 * Indices count ELEMENT children only (`el.children`): every element, including `defs`
 * and foreign-namespace ones, and never text or comment nodes. Nothing is written into
 * the document to address it, which is what keeps the round trip lossless, and the
 * path is deterministic, so a hit-test on an inline render of the same source computes
 * the same ref.
 */
export type SvgRef = string;

export type ShapeKind = "rect" | "ellipse" | "line" | "path" | "text";
export type ZOrderOp = "forward" | "backward" | "front" | "back";

export interface Point {
  x: number;
  y: number;
}

export interface Bounds {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface SelectableElement {
  /** Address of the element (see SvgRef). */
  ref: SvgRef;
  /** Lower-cased local name, e.g. `rect`. */
  tag: string;
  id: string | null;
  /** 0 for root children, 1 for grandchildren, ... */
  depth: number;
  /** `rect#a`, `text: Label`, ... for the layer list. */
  label: string;
  /** True when `visibility="hidden"` or `display="none"` takes the element off the canvas. */
  hidden: boolean;
}

/** Every failure this module can raise: bad markup, a bad ref, a forbidden write. */
export class SvgDocError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "SvgDocError";
  }
}

export interface ParsedSvg {
  doc: XMLDocument;
  /** Everything before the root start tag, verbatim (XML declaration, comments, ...). */
  prolog: string;
  /** Everything after the root end tag, verbatim. */
  epilog: string;
}

/** Tags the editor may offer for selection (decision 6). */
const SELECTABLE_TAGS: ReadonlySet<string> = new Set([
  "g",
  "a",
  "rect",
  "circle",
  "ellipse",
  "line",
  "polyline",
  "polygon",
  "path",
  "text",
  "image",
  "use",
  "foreignObject",
]);

/** Tags the traversal descends INTO. `switch` is traversed but not itself selectable. */
const CONTAINER_TAGS: ReadonlySet<string> = new Set(["g", "a", "switch"]);

/** Tags a shape may be inserted into besides the root (decision 10). */
const INSERT_PARENT_TAGS: ReadonlySet<string> = new Set(["g", "a"]);

/** A number as SVG writes it: integer, decimal, or exponent, with an optional sign. */
const NUM = "[-+]?(?:\\d+\\.?\\d*|\\.\\d+)(?:e[-+]?\\d+)?";
/** The separator between transform arguments: optional space and/or comma. */
const SEP = "\\s*,?\\s*";

/** A leading `translate(a[,b])` in a transform list, if any. */
const LEADING_TRANSLATE = new RegExp(`^\\s*translate\\(\\s*(${NUM})(?:${SEP}(${NUM}))?\\s*\\)`);
/** A trailing `rotate(a cx cy)`, if any. */
const TRAILING_ROTATE = new RegExp(`rotate\\(\\s*(${NUM})${SEP}(${NUM})${SEP}(${NUM})\\)\\s*$`);

/**
 * TOKEN — one XML-ish construct, so the root span can be found without a full parse.
 *
 * Comments, CDATA, processing instructions and the DOCTYPE are matched FIRST so that a
 * `>` or a stray `</svg>` inside them cannot end the document, and quoted attribute
 * values keep their `>` and `/` out of the tag structure.
 */
const TOKEN =
  /<!--[\s\S]*?-->|<!\[CDATA\[[\s\S]*?\]\]>|<\?[\s\S]*?\?>|<!DOCTYPE[^>[]*(?:\[[\s\S]*?\])?\s*>|<(\/)?([A-Za-z_][\w.-]*)((?:[^>"']|"[^"]*"|'[^']*')*)(\/)?>/g;

/** Root-start-tag injection for a source that forgot its namespace (decision 4). */
const MISSING_XMLNS = /<svg\b(?![^>]*\bxmlns=)/i;

/**
 * rootSpan — the [start, end) offsets of the root element in `source`, or null when the
 * source has no root element.
 *
 * A depth-tracking token scan, NOT a `<svg ...>` regex: the prolog is everything before
 * the root start tag and the epilog everything after its end tag, and finding the end
 * tag is what makes the split possible. Nested elements with the root's name (an
 * `<svg>` inside a `<foreignObject>`, or a `<use>` referencing one) are counted, and a
 * self-closing root leaves end === start + tag length.
 */
function rootSpan(source: string): { start: number; end: number } | null {
  let depth = 0;
  let name: string | null = null;
  let start = -1;
  let end = -1;
  TOKEN.lastIndex = 0;
  let m: RegExpExecArray | null;
  while ((m = TOKEN.exec(source))) {
    if (m[2] === undefined) continue; // comment, CDATA, PI or DOCTYPE
    if (m[1] === undefined && m[4] === undefined) {
      // A start tag.
      if (depth === 0) {
        name = m[2].toLowerCase();
        start = m.index;
        depth = 1;
        continue;
      }
      if (m[2].toLowerCase() === name) depth++;
      continue;
    }
    if (depth === 0) continue;
    // A self-closing tag at depth 1 closes the root immediately; `</name>` closes it
    // when the depth drops back to zero.
    if (m[4] !== undefined && depth === 1) {
      end = TOKEN.lastIndex;
      break;
    }
    if (m[1] !== undefined && m[2] !== undefined && m[2].toLowerCase() === name) {
      depth--;
      if (depth === 0) {
        end = TOKEN.lastIndex;
        break;
      }
    }
  }
  return start < 0 || end < 0 ? null : { start, end };
}

/** The text a jsdom `parsererror` carries, or null when the document parsed cleanly. */
function parserErrorText(doc: Document): string | null {
  const all = doc.getElementsByTagNameNS("*", "*");
  for (let i = 0; i < all.length; i++) {
    const el = all[i];
    if (el.localName === "parsererror") {
      const text = (el.textContent || "").trim();
      return text ? text.slice(0, 200) : "the SVG could not be parsed";
    }
  }
  return null;
}

/**
 * parseSvg — split, normalize and parse.
 *
 * Throws `SvgDocError` on markup the XML parser rejects (it does not throw: it hands
 * back a document whose root is `<parsererror>`, so the check is explicit) and on a
 * source with no root element.
 */
export function parseSvg(source: string): ParsedSvg {
  const normalized = MISSING_XMLNS.test(source)
    ? source.replace(/<svg\b/i, `<svg xmlns="${SVG_NS}"`)
    : source;
  const span = rootSpan(normalized);
  if (!span) throw new SvgDocError("the SVG source has no <svg> root element");
  const body = normalized.slice(span.start, span.end);

  let doc: XMLDocument;
  try {
    doc = new DOMParser().parseFromString(body, "image/svg+xml") as XMLDocument;
  } catch {
    throw new SvgDocError("the SVG could not be parsed");
  }
  const failure = parserErrorText(doc);
  if (failure) throw new SvgDocError(`the SVG could not be parsed: ${failure}`);
  if (doc.documentElement.localName !== "svg") {
    throw new SvgDocError(`expected an <svg> root element, found <${doc.documentElement.localName}>`);
  }
  return { doc, prolog: normalized.slice(0, span.start), epilog: normalized.slice(span.end) };
}

/** serializeSvg — prolog + the serialized root + epilog, so the parser's own damage is undone. */
export function serializeSvg(p: ParsedSvg): string {
  const root = new XMLSerializer().serializeToString(p.doc.documentElement);
  return `${p.prolog}${root}${p.epilog}`;
}

/** roundTrip — parse and serialize again; the lossless-normal-form operation. */
export function roundTrip(source: string): string {
  return serializeSvg(parseSvg(source));
}

/**
 * findElement — the element an SvgRef addresses in a parsed document.
 *
 * Throws on a malformed ref (a non-integer or negative segment) and on an index that is
 * out of range, which is what happens when the document changed under a stale ref. The
 * caller's last good source is the recovery.
 */
export function findElement(p: ParsedSvg, ref: SvgRef): Element {
  return elementAt(p.doc.documentElement, ref);
}

/**
 * elementAt — the element an SvgRef addresses under `root`.
 *
 * The same walk as findElement, but over ANY root: the inline render SvgDesigner mounts
 * is a live DOM tree that was never run through parseSvg, and reading a live `getBBox()`
 * off it needs the element itself rather than a re-parsed copy.
 */
export function elementAt(root: Element, ref: SvgRef): Element {
  if (ref === "") return root;
  const parts = ref.split("/");
  let el: Element = root;
  for (const part of parts) {
    if (!/^\d+$/.test(part)) throw new SvgDocError(`malformed element ref ${JSON.stringify(ref)}`);
    const index = Number(part);
    if (index >= el.children.length) {
      throw new SvgDocError(`element ref ${JSON.stringify(ref)} is out of range`);
    }
    el = el.children[index];
  }
  return el;
}

/**
 * refOf — the inverse of findElement, for hit-testing an inline render: the element-child
 * path from the root to `el`.
 */
export function refOf(root: Element, el: Element): SvgRef {
  const parts: number[] = [];
  let node: Element | null = el;
  while (node && node !== root) {
    const parent: Element | null = node.parentElement;
    if (!parent) throw new SvgDocError("the element is not a descendant of the given root");
    parts.unshift(Array.prototype.indexOf.call(parent.children, node));
    node = parent;
  }
  return parts.join("/");
}

/** fmt — a number as SVG writes it: 4 decimal places, no trailing zeros, no `-0`. */
function fmt(n: number): string {
  const rounded = Math.round(n * 1e4) / 1e4;
  const value = Object.is(rounded, -0) ? 0 : rounded;
  return String(value);
}

/** A numeric attribute, 0 when absent or unparseable (decision 8). */
function num(el: Element, name: string, fallback = 0): number {
  const raw = el.getAttribute(name);
  if (raw === null) return fallback;
  const value = Number.parseFloat(raw);
  return Number.isFinite(value) ? value : fallback;
}

/** The default font size a `<text>` inherits when it does not say (SVG's own default). */
const DEFAULT_FONT_SIZE = 16;
/** Baseline → top of the box, in em. An estimate: a browser measures the real glyphs. */
const TEXT_ASCENT = 0.8;
/** Average advance per character, in em. An estimate, for the same reason. */
const TEXT_CHAR_WIDTH = 0.6;

/** A `<text>`'s font size in user units, or the SVG default when absent or unusable. */
function fontSizeOf(el: Element): number {
  const size = num(el, "font-size", DEFAULT_FONT_SIZE);
  return size > 0 && Number.isFinite(size) ? size : DEFAULT_FONT_SIZE;
}

/**
 * textBounds — the box an estimate puts `<text>` at.
 *
 * jsdom has no font metrics, so the width is a character count times an average advance
 * and the height the font size itself: an ESTIMATE, good enough to give the element a box
 * to grab. SvgDesigner prefers the live `getBBox()` whenever the render tree exists.
 */
function textBounds(el: Element): Bounds {
  const fs = fontSizeOf(el);
  const chars = Math.max(1, (el.textContent ?? "").length);
  const width = chars * fs * TEXT_CHAR_WIDTH;
  const height = fs;
  const anchor = el.getAttribute("text-anchor") ?? "start";
  const shift = anchor === "middle" ? width / 2 : anchor === "end" ? width : 0;
  return { x: num(el, "x") - shift, y: num(el, "y") - fs * TEXT_ASCENT, width, height };
}

/**
 * pathBounds — the box a `d` attribute covers, from its control hull.
 *
 * Every endpoint AND every control point of a curve is collected, so the box over-
 * approximates the painted curve. That is deliberate: it is the FALLBACK box for a DOM
 * without a render tree (jsdom, or a browser before layout), where "some box that exists
 * and is deterministic" beats "the right box". `localBounds` uses it for `<path>`.
 *
 * Returns null for a `d` that yields no point at all, or for one carrying a coordinate
 * the parser cannot read — a caller that cannot place the shape should not invent one.
 */
export function pathBounds(d: string): Bounds | null {
  const rx = new RegExp(`[MmLlHhVvCcSsQqTtAaZz]|${NUM}`, "g");
  const tokens: string[] = [];
  let m: RegExpExecArray | null;
  while ((m = rx.exec(d))) tokens.push(m[0]);
  if (tokens.length === 0) return null;

  const xs: number[] = [];
  const ys: number[] = [];
  const add = (x: number, y: number): void => {
    if (!Number.isFinite(x) || !Number.isFinite(y)) return;
    xs.push(x);
    ys.push(y);
  };
  /** The next numeric token, or NaN when the path ran out mid-command. */
  let at = 0;
  const next = (): number => {
    const token = tokens[at++];
    return token === undefined ? NaN : Number.parseFloat(token);
  };

  let cmd = "";
  let cx = 0;
  let cy = 0;
  let sx = 0;
  let sy = 0;
  /** Whether a subpath was ever started: a lone `Z` has no start point to close to. */
  let opened = false;
  /** The previous curve's second control point, which S and T reflect. */
  let prev: [number, number] | null = null;

  while (at < tokens.length) {
    const token = tokens[at];
    if (/^[A-Za-z]$/.test(token)) {
      cmd = token;
      at++;
    } else if (cmd === "") {
      // A number before any command: malformed, and there is no current point to use.
      at++;
      continue;
    }
    const rel = cmd === cmd.toLowerCase();
    const ox = rel ? cx : 0;
    const oy = rel ? cy : 0;
    switch (cmd.toUpperCase()) {
      case "M": {
        cx = ox + next();
        cy = oy + next();
        if (!Number.isFinite(cx) || !Number.isFinite(cy)) return null;
        sx = cx;
        sy = cy;
        opened = true;
        add(cx, cy);
        prev = null;
        // Extra pairs after M are implicit LINETO (moveto after the first pair).
        cmd = rel ? "l" : "L";
        break;
      }
      case "L": {
        cx = ox + next();
        cy = oy + next();
        if (!Number.isFinite(cx) || !Number.isFinite(cy)) return null;
        add(cx, cy);
        prev = null;
        break;
      }
      case "H": {
        cx = ox + next();
        if (!Number.isFinite(cx)) return null;
        add(cx, cy);
        prev = null;
        break;
      }
      case "V": {
        cy = oy + next();
        if (!Number.isFinite(cy)) return null;
        add(cx, cy);
        prev = null;
        break;
      }
      case "C": {
        const c1x = ox + next();
        const c1y = oy + next();
        const c2x = ox + next();
        const c2y = oy + next();
        cx = ox + next();
        cy = oy + next();
        if (!Number.isFinite(cx) || !Number.isFinite(cy)) return null;
        add(c1x, c1y);
        add(c2x, c2y);
        add(cx, cy);
        prev = [c2x, c2y];
        break;
      }
      case "S": {
        const c1x = prev ? 2 * cx - prev[0] : cx;
        const c1y = prev ? 2 * cy - prev[1] : cy;
        const c2x = ox + next();
        const c2y = oy + next();
        cx = ox + next();
        cy = oy + next();
        if (!Number.isFinite(cx) || !Number.isFinite(cy)) return null;
        add(c1x, c1y);
        add(c2x, c2y);
        add(cx, cy);
        prev = [c2x, c2y];
        break;
      }
      case "Q": {
        const qx = ox + next();
        const qy = oy + next();
        cx = ox + next();
        cy = oy + next();
        if (!Number.isFinite(cx) || !Number.isFinite(cy)) return null;
        add(qx, qy);
        add(cx, cy);
        prev = [qx, qy];
        break;
      }
      case "T": {
        // Annotated: TS cannot infer these from the ternary over `prev` without a
        // circularity error (TS7022), because the same block assigns them back to `prev`.
        const qx: number = prev ? 2 * cx - prev[0] : cx;
        const qy: number = prev ? 2 * cy - prev[1] : cy;
        cx = ox + next();
        cy = oy + next();
        if (!Number.isFinite(cx) || !Number.isFinite(cy)) return null;
        add(qx, qy);
        add(cx, cy);
        prev = [qx, qy];
        break;
      }
      case "A": {
        // rx ry x-axis-rotation large-arc-flag sweep-flag — the endpoint is all that
        // bounds the box needs; the arc's own geometry needs a centre parametrization.
        next();
        next();
        next();
        next();
        next();
        cx = ox + next();
        cy = oy + next();
        if (!Number.isFinite(cx) || !Number.isFinite(cy)) return null;
        add(cx, cy);
        prev = null;
        break;
      }
      case "Z": {
        // A `Z` with no preceding M has no start point to close to, so it adds nothing:
        // `d="Z"` is not a shape.
        if (opened) add(sx, sy);
        cx = sx;
        cy = sy;
        prev = null;
        cmd = "";
        break;
      }
      default: {
        // Unreachable: the token regex only emits the commands handled above.
        at++;
        break;
      }
    }
  }

  if (xs.length === 0) return null;
  const minX = Math.min(...xs);
  const minY = Math.min(...ys);
  return { x: minX, y: minY, width: Math.max(...xs) - minX, height: Math.max(...ys) - minY };
}

/** The union of two boxes, in the parent's user space. */
function unionBounds(a: Bounds, b: Bounds): Bounds {
  const x = Math.min(a.x, b.x);
  const y = Math.min(a.y, b.y);
  return {
    x,
    y,
    width: Math.max(a.x + a.width, b.x + b.width) - x,
    height: Math.max(a.y + a.height, b.y + b.height) - y,
  };
}

/**
 * childBoundsInParent — a child's box as seen from its parent's user space.
 *
 * Only a single leading `translate(...)` is folded in. Anything else (a scale, a rotate,
 * a matrix) is ignored and the child's untransformed box is used, because composing an
 * arbitrary matrix is not worth it for a fallback: the live `getBBox()` in a browser is
 * exact, and this only has to place the handles close enough to grab.
 */
function childBoundsInParent(child: Element): Bounds | null {
  const box = localBounds(child);
  if (!box) return null;
  const transform = child.getAttribute("transform");
  if (!transform) return box;
  const head = LEADING_TRANSLATE.exec(transform);
  if (!head || transform.slice(head[0].length).trim() !== "") return box;
  const tx = Number.parseFloat(head[1]);
  const ty = head[2] === undefined ? 0 : Number.parseFloat(head[2]);
  if (!Number.isFinite(tx) || !Number.isFinite(ty)) return box;
  return { ...box, x: box.x + tx, y: box.y + ty };
}

/** A container's box: the union of its children's, or null when none of them has one. */
function groupBounds(el: Element): Bounds | null {
  let box: Bounds | null = null;
  for (let i = 0; i < el.children.length; i++) {
    const child = el.children[i];
    if (child.namespaceURI !== SVG_NS) continue;
    const b = childBoundsInParent(child);
    if (!b) continue;
    box = box ? unionBounds(box, b) : { ...b };
  }
  return box;
}

/**
 * localBounds — the element's box in its own user space, from attributes alone.
 *
 * jsdom has no `getBBox()` and a browser's depends on the render tree, so geometry comes
 * from the shape attributes: the path's control hull for `path`, a character-count
 * estimate for `text`, and the union of the children for a `g`/`a`/`switch`. These are
 * ESTIMATES — SvgDesigner prefers the live `getBBox()` whenever the element is rendered.
 * Returns null for a container with no child that has a box, and for the tags whose
 * geometry genuinely is not readable (`symbol`, `clipPath`, ...) — callers then fall back
 * to the origin.
 */
export function localBounds(el: Element): Bounds | null {
  const tag = el.localName;
  if (tag === "rect" || tag === "image" || tag === "use" || tag === "foreignObject") {
    const x = num(el, "x");
    const y = num(el, "y");
    return { x, y, width: num(el, "width"), height: num(el, "height") };
  }
  if (tag === "circle") {
    const r = num(el, "r");
    const cx = num(el, "cx");
    const cy = num(el, "cy");
    return { x: cx - r, y: cy - r, width: 2 * r, height: 2 * r };
  }
  if (tag === "ellipse") {
    const rx = num(el, "rx");
    const ry = num(el, "ry");
    const cx = num(el, "cx");
    const cy = num(el, "cy");
    return { x: cx - rx, y: cy - ry, width: 2 * rx, height: 2 * ry };
  }
  if (tag === "line") {
    const x1 = num(el, "x1");
    const y1 = num(el, "y1");
    const x2 = num(el, "x2");
    const y2 = num(el, "y2");
    return {
      x: Math.min(x1, x2),
      y: Math.min(y1, y2),
      width: Math.abs(x2 - x1),
      height: Math.abs(y2 - y1),
    };
  }
  if (tag === "polyline" || tag === "polygon") {
    const pairs = (el.getAttribute("points") || "").trim().split(/[\s,]+/).map(Number);
    const xs: number[] = [];
    const ys: number[] = [];
    for (let i = 0; i + 1 < pairs.length; i += 2) {
      if (Number.isFinite(pairs[i]) && Number.isFinite(pairs[i + 1])) {
        xs.push(pairs[i]);
        ys.push(pairs[i + 1]);
      }
    }
    if (xs.length === 0) return null;
    const minX = Math.min(...xs);
    const minY = Math.min(...ys);
    return {
      x: minX,
      y: minY,
      width: Math.max(...xs) - minX,
      height: Math.max(...ys) - minY,
    };
  }
  if (tag === "text") return textBounds(el);
  if (tag === "path") return pathBounds(el.getAttribute("d") ?? "");
  if (CONTAINER_TAGS.has(tag)) return groupBounds(el);
  return null;
}

/** The centre of an element's local bounds, or the origin when it has none. */
function localCenter(el: Element): Point {
  const box = localBounds(el);
  if (!box) return { x: 0, y: 0 };
  return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
}

/**
 * setAttr — one validated attribute write, shared by setElementAttrs and
 * insertShapeElement.
 *
 * A prefixed name resolves its namespace (`xlink:` and `xml:` are fixed, anything else
 * comes from the document's own declarations); `null` removes. Two names are refused:
 * `on*` handlers and `javascript:` hrefs, because the caller renders this markup in the
 * live DOM, where `onload=` executes.
 */
function setAttr(el: Element, name: string, value: string | null): void {
  if (typeof name !== "string" || name.trim() === "") {
    throw new SvgDocError("an attribute name is required");
  }
  if (/^on/i.test(name)) {
    throw new SvgDocError(`refusing to set the event handler attribute ${name}`);
  }
  const local = name.slice(name.indexOf(":") + 1);
  if (value !== null && /href$/i.test(local) && /^\s*javascript:/i.test(value)) {
    throw new SvgDocError(`refusing the javascript: value for ${name}`);
  }
  if (value === null) {
    el.removeAttribute(name);
    return;
  }
  const colon = name.indexOf(":");
  if (colon < 0) {
    el.setAttribute(name, value);
    return;
  }
  const prefix = name.slice(0, colon);
  const ns =
    prefix === "xlink" ? XLINK_NS : prefix === "xml" ? XML_NS : el.lookupNamespaceURI(prefix);
  if (!ns) throw new SvgDocError(`unknown namespace prefix ${prefix} on ${name}`);
  el.setAttributeNS(ns, name, value);
}

/**
 * mutate — parse, resolve `ref`, apply `fn`, serialize.
 *
 * Every single-element operation is one line over this, so the parse/serialize split and
 * the error contract cannot drift between them.
 */
function mutate(source: string, ref: SvgRef, fn: (p: ParsedSvg, el: Element) => void): string {
  const p = parseSvg(source);
  fn(p, findElement(p, ref));
  return serializeSvg(p);
}

/** The label a layer list shows for an element (decision 6). */
function labelOf(el: Element): string {
  const id = el.getAttribute("id");
  const tag = el.localName;
  const base = id ? `${tag}#${id}` : tag;
  if (tag !== "text") return base;
  const content = (el.textContent || "").trim();
  return content ? `${base}: ${content.slice(0, 24)}` : base;
}

function isSelectable(el: Element): boolean {
  return el.namespaceURI === SVG_NS && SELECTABLE_TAGS.has(el.localName);
}

/**
 * listSelectableElements — every editable element in document order.
 *
 * The walk descends only into CONTAINER_TAGS, so `defs`, `symbol`, `clipPath`,
 * `mask`, `marker`, `pattern`, the gradients, `filter`, `style`, `script`, `title`,
 * `desc` and `metadata` are preserved by the round trip but never offered for
 * selection: they are resources, not scene objects. `text` is a leaf, so its `tspan`s
 * are not separately selectable.
 */
export function listSelectableElements(source: string): SelectableElement[] {
  const p = parseSvg(source);
  const root = p.doc.documentElement;
  const out: SelectableElement[] = [];
  const walk = (parent: Element, prefix: SvgRef, depth: number): void => {
    for (let i = 0; i < parent.children.length; i++) {
      const el = parent.children[i];
      const ref = prefix ? `${prefix}/${i}` : String(i);
      if (isSelectable(el)) {
        out.push({
          ref,
          tag: el.localName,
          id: el.getAttribute("id"),
          depth,
          label: labelOf(el),
          hidden: el.getAttribute("visibility") === "hidden" || el.getAttribute("display") === "none",
        });
      }
      if (el.namespaceURI === SVG_NS && CONTAINER_TAGS.has(el.localName)) walk(el, ref, depth + 1);
    }
  };
  walk(root, "", 0);
  return out;
}

/** The parent's element children that the z-order operations may move past. */
function selectableSiblings(el: Element): Element[] {
  const parent = el.parentElement;
  if (!parent) return [];
  return Array.prototype.filter.call(parent.children, (child: Element) => isSelectable(child));
}

/** A transform list split on whitespace, keeping each `name(...)` group intact. */
function transformParts(value: string): string[] {
  const parts: string[] = [];
  let depth = 0;
  let current = "";
  for (const ch of value) {
    if (ch === "(") depth++;
    else if (ch === ")") depth--;
    if (/\s/.test(ch) && depth === 0) {
      if (current) parts.push(current);
      current = "";
      continue;
    }
    current += ch;
  }
  if (current) parts.push(current);
  return parts;
}

/**
 * moveElementBy — translate an element by (dx, dy) in its PARENT's user space.
 *
 * Prepending, not appending: a pointer drag is measured in the parent space, and
 * prepending is what makes the drag follow the cursor rather than sliding along an
 * already-rotated axis. A leading `translate` is folded so a long drag stays one
 * transform instead of accumulating one `translate` per pointer move, and a translate
 * back to the origin removes the attribute entirely.
 */
export function moveElementBy(source: string, ref: SvgRef, dx: number, dy: number): string {
  if (!Number.isFinite(dx) || !Number.isFinite(dy)) {
    throw new SvgDocError("moveElementBy needs finite numbers");
  }
  return mutate(source, ref, (_p, el) => {
    const existing = el.getAttribute("transform");
    const head = existing === null ? null : LEADING_TRANSLATE.exec(existing);
    let parts: string[];
    let tx = dx;
    let ty = dy;
    if (head) {
      const ax = Number.parseFloat(head[1]);
      const ay = head[2] === undefined ? 0 : Number.parseFloat(head[2]);
      tx = ax + dx;
      ty = ay + dy;
      parts = transformParts((existing ?? "").slice(head[0].length));
    } else {
      parts = existing === null ? [] : transformParts(existing);
    }
    if (tx === 0 && ty === 0 && parts.length === 0) {
      el.removeAttribute("transform");
      return;
    }
    if (tx !== 0 || ty !== 0 || !head) {
      parts.unshift(`translate(${fmt(tx)} ${fmt(ty)})`);
    }
    el.setAttribute("transform", parts.join(" "));
  });
}

/**
 * rotateElement — rotate an element by `deg` about `origin` in its LOCAL space.
 *
 * Appending, because local space is the space the element's own geometry lives in, so
 * the origin is correct whatever transforms are already applied. A trailing rotate about
 * the same centre folds into it; a different centre does not.
 */
export function rotateElement(source: string, ref: SvgRef, deg: number, origin?: Point): string {
  if (!Number.isFinite(deg)) throw new SvgDocError("rotateElement needs a finite angle");
  return mutate(source, ref, (_p, el) => {
    const centre = origin ?? localCenter(el);
    const cx = fmt(centre.x);
    const cy = fmt(centre.y);
    const existing = el.getAttribute("transform");
    const tail = existing === null ? null : TRAILING_ROTATE.exec(existing);
    if (tail && tail[2] === cx && tail[3] === cy) {
      const total = Number.parseFloat(tail[1]) + deg;
      el.setAttribute(
        "transform",
        `${existing!.slice(0, tail.index)}rotate(${fmt(total)} ${cx} ${cy})`,
      );
      return;
    }
    const next = existing === null ? `rotate(${fmt(deg)} ${cx} ${cy})` : `${existing} rotate(${fmt(deg)} ${cx} ${cy})`;
    el.setAttribute("transform", next);
  });
}

/**
 * scaleElement — scale an element about `origin` in its LOCAL space.
 *
 * The `translate(c) scale(s) translate(-c)` wrapper is what makes the origin stay put:
 * a bare `scale(sx sy)` would also multiply the element's position. Not folded — a
 * chain of scale wrappers composes correctly and folding would need matrix arithmetic.
 */
export function scaleElement(
  source: string,
  ref: SvgRef,
  sx: number,
  sy: number = sx,
  origin?: Point,
): string {
  if (!Number.isFinite(sx) || !Number.isFinite(sy) || sx === 0 || sy === 0) {
    throw new SvgDocError("scaleElement needs finite, non-zero factors");
  }
  return mutate(source, ref, (_p, el) => {
    const centre = origin ?? localCenter(el);
    const cx = fmt(centre.x);
    const cy = fmt(centre.y);
    const group = `translate(${cx} ${cy}) scale(${fmt(sx)} ${fmt(sy)}) translate(${fmt(-centre.x)} ${fmt(-centre.y)})`;
    const existing = el.getAttribute("transform");
    el.setAttribute("transform", existing === null ? group : `${existing} ${group}`);
  });
}

/** A box a resize may be measured against: finite, non-negative. */
function validBox(box: Bounds): boolean {
  return (
    Number.isFinite(box.x) &&
    Number.isFinite(box.y) &&
    Number.isFinite(box.width) &&
    Number.isFinite(box.height) &&
    box.width >= 0 &&
    box.height >= 0
  );
}

/**
 * setElementBounds — make an element occupy `box` in its own user space.
 *
 * The mapping is per-tag, because "the box" means different attributes to different
 * shapes: the four x/y/width/height tags are written directly, ellipse and circle are
 * re-centred, a line's endpoints are remapped PROPORTIONALLY (so dragging the corner of
 * a diagonal moves both ends rather than translating the line), a `<text>` is rescaled by
 * its font size, and anything else whose geometry cannot be read from attributes — path,
 * g, polygon, polyline — is scaled about the box's opposite edge, the same wrapper
 * `scaleElement` uses.
 *
 * The anchor is DERIVED, not passed: an edge that did not move stays put, an edge that
 * did anchors on the opposite one. That is what lets a caller resize from a handle
 * without telling us which handle it was.
 *
 * `from` is the box the CALLER measured the element at — a live `getBBox()` off the inline
 * render, which is exact for a path or a `<g>` where the attributes only give an estimate.
 * It is what makes a drag consistent for those tags: the element is scaled from the box on
 * screen, not from an approximation. Ignored for the attribute-geometry tags (rect,
 * ellipse, circle, line), whose attributes ARE the geometry.
 *
 * Inlined rather than delegating to the exported `scaleElement`/`moveElementBy`: those
 * parse the source themselves, and a resize must be ONE parse so the rest of the
 * document is not rewritten twice.
 */
export function setElementBounds(source: string, ref: SvgRef, box: Bounds, from?: Bounds): string {
  if (!validBox(box)) {
    throw new SvgDocError("setElementBounds needs a finite, non-negative box");
  }
  if (from !== undefined && !validBox(from)) {
    throw new SvgDocError("setElementBounds needs a finite, non-negative 'from' box");
  }
  return mutate(source, ref, (_p, el) => {
    const tag = el.localName;
    const set = (name: string, value: number): void => {
      el.setAttribute(name, fmt(value));
    };
    if (tag === "rect" || tag === "image" || tag === "use" || tag === "foreignObject") {
      set("x", box.x);
      set("y", box.y);
      set("width", box.width);
      set("height", box.height);
      return;
    }
    if (tag === "ellipse") {
      set("cx", box.x + box.width / 2);
      set("cy", box.y + box.height / 2);
      set("rx", box.width / 2);
      set("ry", box.height / 2);
      return;
    }
    if (tag === "circle") {
      set("cx", box.x + box.width / 2);
      set("cy", box.y + box.height / 2);
      // A circle has one radius, so a non-square box keeps the smaller axis and the
      // shape stays a circle; the box is the caller's, not the shape's.
      set("r", Math.min(box.width, box.height) / 2);
      return;
    }
    if (tag === "line") {
      const before = from ?? localBounds(el);
      if (!before) throw new SvgDocError("<line> has no readable bounds to resize");
      // A degenerate axis (a vertical or horizontal line) has no span to scale, so
      // the delta is added instead of multiplied — otherwise the line would collapse.
      const mapX = (v: number): number =>
        before.width > 0
          ? box.x + ((v - before.x) * box.width) / before.width
          : v + (box.x - before.x);
      const mapY = (v: number): number =>
        before.height > 0
          ? box.y + ((v - before.y) * box.height) / before.height
          : v + (box.y - before.y);
      set("x1", mapX(num(el, "x1")));
      set("y1", mapY(num(el, "y1")));
      set("x2", mapX(num(el, "x2")));
      set("y2", mapY(num(el, "y2")));
      return;
    }
    // A `<text>` is resized by its FONT SIZE, not by a transform: text has no independent
    // width (it is one line of glyphs), so a box change is a uniform scale of the glyph
    // run, and the attributes that express that are x, y and font-size. The anchor point
    // keeps its relative position in the box, which is what makes a corner drag feel
    // anchored for any `text-anchor`.
    //
    // LIMITATION: multi-value x/y lists (`x="1 2 3"`) collapse to one value and a child
    // `<tspan>` keeps its own geometry — one `<text>` per line is the supported shape.
    if (tag === "text") {
      // A zero box is the legacy point move (an editor placing text, not resizing it).
      if (box.width === 0 && box.height === 0) {
        set("x", box.x);
        set("y", box.y);
        return;
      }
      const before = from ?? localBounds(el);
      if (!before) throw new SvgDocError("<text> has no readable bounds to resize");
      const k =
        box.height !== before.height && before.height > 0
          ? box.height / before.height
          : before.width > 0
            ? box.width / before.width
            : 1;
      if (!Number.isFinite(k) || k <= 0) {
        throw new SvgDocError(`<text> cannot be resized by the factor ${k}`);
      }
      set("font-size", Math.max(1, fontSizeOf(el) * k));
      set("x", box.x + (num(el, "x") - before.x) * k);
      set("y", box.y + (num(el, "y") - before.y) * k);
      return;
    }
    const before = from ?? localBounds(el);
    if (!before) throw new SvgDocError(`<${tag}> has no readable bounds to resize`);
    if (before.width <= 0 || before.height <= 0) {
      throw new SvgDocError(`<${tag}> cannot be resized: one of its dimensions is zero`);
    }
    const sx = box.width / before.width;
    const sy = box.height / before.height;
    if (sx === 1 && sy === 1) {
      const dx = box.x - before.x;
      const dy = box.y - before.y;
      if (dx === 0 && dy === 0) return;
      const existing = el.getAttribute("transform");
      const shift = `translate(${fmt(dx)} ${fmt(dy)})`;
      // PREPENDED, so the shift applies after whatever transform the element already
      // has: a resize/move in local space must not be re-rotated by its own rotation.
      el.setAttribute("transform", existing === null ? shift : `${shift} ${existing}`);
      return;
    }
    // The anchor is the corner that did NOT move: a left edge still at `before.x` means
    // the right edge moved, so `before.x` stays; an unchanged right edge means `nw` moved
    // and `before.x + width` stays. Dragging `se` therefore pins `nw` — and the caller
    // (svgCanvas.resizeBox) clamps a dragged handle so it never crosses to the other side,
    // which would otherwise make both edges "moved" and pick an edge that is moving.
    const ax = box.x === before.x ? before.x : before.x + before.width;
    const ay = box.y === before.y ? before.y : before.y + before.height;
    const cx = fmt(ax);
    const cy = fmt(ay);
    const group = `translate(${cx} ${cy}) scale(${fmt(sx)} ${fmt(sy)}) translate(${fmt(-ax)} ${fmt(-ay)})`;
    const existing = el.getAttribute("transform");
    el.setAttribute("transform", existing === null ? group : `${existing} ${group}`);
  });
}

/**
 * setElementText — replace a `<text>`'s content.
 *
 * `textContent` replaces the element's children, so any `<tspan>` a document carried goes
 * with them: the editor writes ONE run of text, and preserving a tspan structure would
 * need the caret to address inside it. Only `<text>` has text content in this scene graph,
 * so anything else throws rather than silently writing an attribute no renderer reads.
 */
export function setElementText(source: string, ref: SvgRef, text: string): string {
  return mutate(source, ref, (_p, el) => {
    if (el.localName !== "text") {
      throw new SvgDocError(`cannot set text on a <${el.localName}>`);
    }
    el.textContent = text;
  });
}

/**
 * duplicateElement — clone an element and insert it right after the original.
 *
 * The clone's `id` (and every descendant's) is REMOVED: an SvgRef is an index, so a
 * duplicate id would not break addressing, but `url(#id)` references, `<use>` and the
 * document's own uniqueness would all be wrong, and a copy is not what the operator
 * meant to keep. The clone's ref is returned because that is what the caller selects next.
 */
export function duplicateElement(
  source: string,
  ref: SvgRef,
): { source: string; ref: SvgRef } {
  const p = parseSvg(source);
  const root = p.doc.documentElement;
  const el = findElement(p, ref);
  if (!isSelectable(el)) throw new SvgDocError("the element is not selectable");
  const clone = el.cloneNode(true) as Element;
  clone.removeAttribute("id");
  for (const descendant of Array.from(clone.querySelectorAll("[id]"))) {
    descendant.removeAttribute("id");
  }
  el.parentElement!.insertBefore(clone, el.nextSibling);
  return { source: serializeSvg(p), ref: refOf(root, clone) };
}

/**
 * elementBox — an element's box from its attributes alone, or null when it has none.
 *
 * The inspector needs a box without a DOM (so it works in tests and before layout), and
 * `localBounds` is attribute-only by design — this is the string-facing entry point.
 */
export function elementBox(source: string, ref: SvgRef): Bounds | null {
  return localBounds(findElement(parseSvg(source), ref));
}

/**
 * parseStyle — an inline `style` declaration into name→value pairs.
 *
 * WHY AN INLINE STYLE MATTERS MORE THAN A PRESENTATION ATTRIBUTE: in CSS, an inline
 * declaration WINS over a presentation attribute. So `<rect style="opacity:1">` ignores a
 * perfectly valid `opacity="0.3"` attribute — the inspector wrote the right value and the
 * shape did not change, which is exactly what "the opacity control does nothing" looks like.
 * Many exported SVGs (Figma, Illustrator, most icon sets) put their paint in `style`, so
 * this is the common case, not an edge one.
 */
export function parseStyle(style: string | null | undefined): Map<string, string> {
  const out = new Map<string, string>();
  for (const decl of (style ?? "").split(";")) {
    const at = decl.indexOf(":");
    if (at < 0) continue;
    const name = decl.slice(0, at).trim();
    const value = decl.slice(at + 1).trim();
    if (name === "") continue;
    out.set(name, value);
  }
  return out;
}

/**
 * getStyleProp — one inline style value, or "" when it is not declared there.
 *
 * The inspector reads this BEFORE the attribute: a property set in `style` is the one
 * actually in effect, so showing the attribute value would display a number whose change the
 * operator cannot see.
 */
export function getStyleProp(el: Element, name: string): string {
  return parseStyle(el.getAttribute("style")).get(name) ?? "";
}

/**
 * setStyleProp — set (or, with null, remove) ONE declaration, leaving the rest untouched.
 *
 * WHY NOT setAttribute("style", …) WHOLESALE: rebuilding the attribute from parseStyle would
 * silently drop anything the parser does not understand — comments, duplicate declarations,
 * an `!important`, or a vendor property with an unusual value. Editing one declaration in
 * place keeps every other byte the operator's file had, which is the same promise the
 * attribute editors already make.
 *
 * The same safety rules as setAttr: an event handler or a `javascript:` URL is refused,
 * because this markup is rendered into the live document.
 */
export function setStyleProp(el: Element, name: string, value: string | null): void {
  const prop = name.trim();
  if (prop === "") throw new SvgDocError("a style property name is required");
  if (/^on/i.test(prop)) {
    throw new SvgDocError(`refusing to set the event handler style ${prop}`);
  }
  if (value !== null && /url\(\s*['"]?\s*javascript:/i.test(value)) {
    throw new SvgDocError(`refusing the javascript: value for ${prop}`);
  }

  const style = el.getAttribute("style") ?? "";
  const kept: string[] = [];
  let replaced = false;
  for (const decl of style.split(";")) {
    const at = decl.indexOf(":");
    if (at < 0) {
      if (decl.trim() !== "") kept.push(decl.trim());
      continue;
    }
    const declName = decl.slice(0, at).trim();
    if (declName.toLowerCase() !== prop.toLowerCase()) {
      kept.push(`${declName}: ${decl.slice(at + 1).trim()}`);
      continue;
    }
    // THE DECLARATION WE ARE EDITING. `!important` is the file author's stated intent and
    // would defeat the operator's new value, so it goes with it.
    if (value !== null) kept.push(`${prop}: ${value}`);
    replaced = true;
  }
  if (value !== null && !replaced) kept.push(`${prop}: ${value}`);

  if (kept.length === 0) {
    el.removeAttribute("style");
    return;
  }
  el.setAttribute("style", kept.join("; "));
}

/**
 * setElementStyleProp — the same containment as setElementAttrs, but for ONE inline style
 * declaration.
 *
 * THE PUBLIC ENTRY POINT, and it exists because the presentation attribute alone is not
 * authoritative: an inline `style` beats it, so a control that only writes the attribute can
 * be silently overruled by the file itself.
 */
export function setElementStyleProp(
  source: string,
  ref: SvgRef,
  name: string,
  value: string | null,
): string {
  return mutate(source, ref, (_p, el) => setStyleProp(el, name, value));
}

/**
 * setElementAttrs — set or remove attributes on one element.
 *
 * `null` removes. Prefixed names resolve their namespace (decision 9), `on*` handlers and
 * `javascript:` hrefs are refused, and an unresolvable prefix throws rather than writing a
 * silently unprefixed attribute.
 */
export function setElementAttrs(
  source: string,
  ref: SvgRef,
  attrs: Record<string, string | null>,
): string {
  return mutate(source, ref, (_p, el) => {
    for (const [name, value] of Object.entries(attrs)) setAttr(el, name, value);
  });
}

/** The attributes a freshly inserted shape carries, before the caller's overrides. */
function shapeDefaults(kind: ShapeKind): Record<string, string> {
  switch (kind) {
    case "rect":
      return { x: "0", y: "0", width: "10", height: "10", fill: "#000000" };
    case "ellipse":
      return { cx: "5", cy: "5", rx: "5", ry: "5", fill: "#000000" };
    case "line":
      // A stroke, because a strokeless line is invisible and would look like a failed insert.
      return { x1: "0", y1: "0", x2: "10", y2: "10", stroke: "#000000" };
    case "path":
      return { d: "M0 0 L10 10", fill: "none", stroke: "#000000" };
    case "text":
      return { x: "0", y: "10", fill: "#000000" };
  }
}

export interface InsertOptions {
  /** Parent ref: the root (`""`, the default) or a `g`/`a` ref. */
  parent?: SvgRef;
  /** Element-child index to insert at; the default appends, which puts the shape on top. */
  index?: number;
  /** Text content for `text` shapes. */
  text?: string;
}

/**
 * insertShapeElement — add a shape and report where it landed.
 *
 * Returns the new ref because the caller needs it for the next operation (and for the
 * selection that follows an insert). `createElementNS` is used rather than string
 * surgery, so the inserted element is a real SVG-namespace element and the rest of the
 * document is untouched.
 */
export function insertShapeElement(
  source: string,
  kind: ShapeKind,
  attrs: Record<string, string> = {},
  opts: InsertOptions = {},
): { source: string; ref: SvgRef } {
  const p = parseSvg(source);
  const root = p.doc.documentElement;
  const parentRef = opts.parent ?? "";
  const parent = findElement(p, parentRef);
  if (parentRef !== "" && !INSERT_PARENT_TAGS.has(parent.localName)) {
    throw new SvgDocError(`cannot insert into <${parent.localName}>; use the root or a <g>/<a>`);
  }
  const el = p.doc.createElementNS(SVG_NS, kind);
  const defaults = shapeDefaults(kind);
  for (const [name, value] of Object.entries({ ...defaults, ...attrs })) setAttr(el, name, value);
  if (kind === "text") el.textContent = opts.text ?? "Text";

  const index = opts.index;
  if (index === undefined) {
    parent.appendChild(el);
  } else {
    if (!Number.isInteger(index) || index < 0 || index > parent.children.length) {
      throw new SvgDocError(`insert index ${index} is out of range`);
    }
    const reference = parent.children[index] ?? null;
    parent.insertBefore(el, reference);
  }
  return { source: serializeSvg(p), ref: refOf(root, el) };
}

/**
 * insertGroupElement — add an empty `<g>` LAYER at the root and report where it landed.
 *
 * A layer in an SVG is a group, so "new layer" is an empty group appended last (on top).
 * It gets a unique `id` (`layer-1`, `layer-2`, …) so the Layers panel has a name to show
 * and so the operator can target it from CSS or code. Kept apart from `insertShapeElement`
 * because a group is a container, not a shape: it has no defaults and must not join the
 * tool set that enumerates `ShapeKind`.
 */
export function insertGroupElement(source: string): { source: string; ref: SvgRef; id: string } {
  const p = parseSvg(source);
  const root = p.doc.documentElement;
  const used = new Set<string>();
  const walk = (el: Element): void => {
    const id = el.getAttribute("id");
    if (id) used.add(id);
    for (const child of Array.from(el.children)) walk(child);
  };
  walk(root);
  let n = 1;
  while (used.has(`layer-${n}`)) n++;
  const id = `layer-${n}`;
  const el = p.doc.createElementNS(SVG_NS, "g");
  setAttr(el, "id", id);
  root.appendChild(el);
  return { source: serializeSvg(p), ref: refOf(root, el), id };
}

/**
 * deleteElement — remove an element.
 *
 * A whitespace-only text node before it goes too, so repeated deletes do not leave the
 * source full of blank lines. The root cannot be deleted; there is no document without one.
 */
export function deleteElement(source: string, ref: SvgRef): string {
  if (ref === "") throw new SvgDocError("the <svg> root cannot be deleted");
  return mutate(source, ref, (_p, el) => {
    const parent = el.parentElement;
    if (!parent) throw new SvgDocError("the element has no parent to delete it from");
    const previous = el.previousSibling;
    parent.removeChild(el);
    if (previous && previous.nodeType === 3 && (previous.nodeValue || "").trim() === "") {
      parent.removeChild(previous);
    }
  });
}

/**
 * reorderElement — change z-order among SELECTABLE siblings only.
 *
 * Interleaved text, comments and non-selectable elements such as `<defs>` are never moved
 * past: `<defs>` is not paint order, and dragging a shape in front of it would put the
 * shape where a resource belongs. `front`/`back` therefore mean front/back of the layer
 * list, and an element already at its limit returns the source unchanged.
 */
export function reorderElement(
  source: string,
  ref: SvgRef,
  op: ZOrderOp,
): { source: string; ref: SvgRef } {
  const p = parseSvg(source);
  const root = p.doc.documentElement;
  const el = findElement(p, ref);
  const siblings = selectableSiblings(el);
  const position = siblings.indexOf(el);
  if (position < 0) throw new SvgDocError("the element is not selectable");

  let target: Element | null;
  switch (op) {
    case "forward":
      target = position < siblings.length - 1 ? siblings[position + 1] : null;
      break;
    case "backward":
      target = position > 0 ? siblings[position - 1] : null;
      break;
    case "front":
      target = position < siblings.length - 1 ? siblings[siblings.length - 1] : null;
      break;
    case "back":
      target = position > 0 ? siblings[0] : null;
      break;
  }
  if (!target) return { source, ref };

  // insertBefore(target, target.nextSibling) lands the element AFTER target; for
  // `backward`/`back` it lands it immediately BEFORE target.
  const anchor = op === "forward" || op === "front" ? target.nextSibling : target;
  el.parentElement!.insertBefore(el, anchor);
  return { source: serializeSvg(p), ref: refOf(root, el) };
}

// ---------------------------------------------------------------------------
// Undo/redo (decision 13): thin wrappers over the generic History<T>, so there is one
// stack implementation in the codebase. The drag discipline from history.ts applies: a
// pointer drag commits ONCE, on pointer-up.
// ---------------------------------------------------------------------------

export type SvgHistory = History<string>;

export const createSvgHistory = (source: string): SvgHistory => createHistory(source);
export const commitSvg = (h: SvgHistory, next: string): SvgHistory => push(h, next);
export const undoSvg = (h: SvgHistory): SvgHistory => undo(h);
export const redoSvg = (h: SvgHistory): SvgHistory => redo(h);
export const canUndoSvg = (h: SvgHistory): boolean => canUndo(h);
export const canRedoSvg = (h: SvgHistory): boolean => canRedo(h);
