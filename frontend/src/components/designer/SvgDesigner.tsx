// SvgDesigner — an interactive vector canvas: shape tools, selection with resize and
// rotate handles, a property inspector, and the source pane beside it.
//
// THE CANVAS IS AN INLINE RENDER, NOT AN `<img>`. Handles and hit-testing need real DOM
// elements you can point at, and a data: URI image is a single opaque bitmap. So the
// parsed root is cloned, SANITIZED (`svgCanvas.sanitizeForCanvas` — the only place user
// SVG reaches the live DOM), and imported into a host div with `document.importNode`.
// importNode rather than innerHTML because an HTML parser would reshape unknown elements
// and shift the element-child indices that `SvgRef` addresses.
//
// A PARSE ERROR keeps the last good render: typing a broken `<path>` should not blank the
// canvas the operator is comparing against, so the banner explains the failure, the
// previous render stays, and the tools/inspector go inert rather than editing a tree
// that cannot be parsed.
//
// ONE HISTORY, OWNED HERE. Every edit — a drag, an inspector commit, a keystroke in the
// source pane — goes through `applyEdit`, so Ctrl+Z undoes the lot and Code and Preview
// cannot disagree. A drag commits ONCE, on pointer-up, matching `lib/designer/history`.
//
// DESKTOP ONLY. There is no graphical SVG canvas in the TUI, so this component has no
// terminal counterpart; `internal/tui` is deliberately untouched.

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";

import {
  SvgDocError,
  canRedoSvg,
  canUndoSvg,
  commitSvg,
  createSvgHistory,
  deleteElement,
  elementAt,
  findElement,
  insertShapeElement,
  parseSvg,
  listSelectableElements,
  localBounds,
  moveElementBy,
  redoSvg,
  rotateElement,
  setElementBounds,
  setElementText,
  undoSvg,
  type Bounds,
  type Point,
  type SvgRef,
} from "@/lib/designer/svgDoc";
import {
  HANDLES,
  TOOLS,
  TOOL_KEYS,
  angleDeg,
  attrsFromDrag,
  canvasScale,
  clientToUser,
  composedTransform,
  docViewBox,
  hitRef,
  resizeBox,
  type HostRect,
  sanitizeForCanvas,
  snapAngle,
  textAttrs,
  type Handle,
  type Tool,
} from "@/lib/designer/svgCanvas";
import { cn } from "@/lib/utils";

import { FindInFileBar } from "../files/FindInFileBar";
import { findTextMatches, textareaScrollTopFor } from "../files/findInFile";
import { useFindInFile } from "../files/useFindInFile";
import { SvgInspector } from "./SvgInspector";
import { SvgLayers, type LayerEditBuild } from "./SvgLayers";

/** Zoom bounds: 0.1x shows a whole sheet, 16x shows a single pixel edge. */
export const MIN_ZOOM = 0.1;
export const MAX_ZOOM = 16;

/**
 * clampZoom — a zoom level inside the bounds.
 * Exported because the wheel handler and the +/- buttons must agree on the range.
 */
export function clampZoom(z: number): number {
  if (!Number.isFinite(z)) return 1;
  return Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, z));
}

/**
 * svgDataUrl — the source as a data URI an `<img>` can render.
 *
 * Kept as exported API even though the canvas no longer renders through an `<img>`:
 * an inline render cannot be dropped into an `src`, and callers that need a bitmap or a
 * mailto-able preview still do.
 *
 * encodeURIComponent rather than btoa: SVG source is text and may contain any
 * Unicode, which btoa rejects outright.
 */
export function svgDataUrl(source: string): string {
  const normalized =
    /<svg\b(?![^>]*\bxmlns=)/i.test(source)
      ? source.replace(/<svg\b/i, '<svg xmlns="http://www.w3.org/2000/svg"')
      : source;
  return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(normalized)}`;
}

/**
 * svgParseError — the problem a DOMParser found, or null.
 *
 * DOMParser does not THROW on bad markup; it returns a document whose root is
 * `<parsererror>`. Checking `querySelector("parsererror")` is the only way to see
 * the failure, which is why this is a helper and not a try/catch.
 */
export function svgParseError(source: string): string | null {
  if (!source.trim()) return null;
  if (typeof DOMParser === "undefined") return null;
  try {
    const doc = new DOMParser().parseFromString(source, "image/svg+xml");
    const err = doc.querySelector("parsererror");
    if (!err) return null;
    return err.textContent?.trim().slice(0, 200) || "the SVG could not be parsed";
  } catch {
    return "the SVG could not be parsed";
  }
}

/** The label and shortcut of each tool, for the toolbar and its titles. */
const TOOL_META: Record<Tool, { label: string; key: string }> = {
  select: { label: "Select", key: "V" },
  rect: { label: "Rect", key: "R" },
  ellipse: { label: "Ellipse", key: "E" },
  line: { label: "Line", key: "L" },
  text: { label: "Text", key: "T" },
  pan: { label: "Pan", key: "H" },
};

/** Cursor by tool: a crosshair draws, a hand pans, an arrow selects. */
const TOOL_CURSOR: Record<Tool, string> = {
  select: "cursor-default",
  rect: "cursor-crosshair",
  ellipse: "cursor-crosshair",
  line: "cursor-crosshair",
  text: "cursor-text",
  pan: "cursor-grab active:cursor-grabbing",
};

/**
 * The tools that INSERT something. `select` and `pan` never do, so keeping them out of
 * this type is what lets `draftFor` pass `d.tool` straight to `insertShapeElement` — whose
 * parameter is `ShapeKind` — with no assertion.
 */
type ShapeTool = Exclude<Tool, "select" | "pan">;

/**
 * A drag in flight. A discriminated union because the five kinds share the "start client
 * position + the document the drag began from" shape and differ in everything after.
 *
 * `startSource` is what makes a drag cheap: each move recomputes from the ORIGINAL
 * document rather than compounding on the previous frame, so a hundred pointer moves
 * produce one hundred independent results instead of a hundred accumulated roundings.
 */
type Drag =
  | { kind: "pan"; x: number; y: number; px: number; py: number }
  | { kind: "move"; start: Point; startSource: string; ref: SvgRef }
  | { kind: "resize"; start: Point; startSource: string; ref: SvgRef; handle: Handle; box: Bounds }
  | { kind: "rotate"; startSource: string; ref: SvgRef; centre: Point; startAngle: number }
  | { kind: "create"; startSource: string; p0: Point; tool: ShapeTool };

/** A number as an SVG length: 4dp, no trailing zeros, no `-0` (same rule svgDoc uses). */
function px(n: number): string {
  const rounded = Math.round(n * 1e4) / 1e4;
  return String(Object.is(rounded, -0) ? 0 : rounded);
}

/**
 * Two boxes, compared for equality.
 *
 * The live-bbox effect must not re-render when the measurement did not change: a fresh
 * object every pass would loop, because setting state re-runs the effect that reads the
 * layout the state change just caused.
 */
function sameBox(a: Bounds | null, b: Bounds | null): boolean {
  if (a === null || b === null) return a === b;
  return a.x === b.x && a.y === b.y && a.width === b.width && a.height === b.height;
}

/** Why an error is shown, and where from. */
function message(err: unknown): string {
  return err instanceof SvgDocError ? err.message : "the edit could not be applied";
}

export interface SvgDesignerProps {
  source: string;
  onChange: (source: string) => void;
  className?: string;
}

export function SvgDesigner({ source, onChange, className }: SvgDesignerProps) {
  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState({ x: 0, y: 0 });
  const [layout, setLayout] = useState<"code" | "split" | "preview">("split");
  const [tool, setTool] = useState<Tool>("select");
  const [selectedRef, setSelectedRef] = useState<SvgRef | null>(null);
  // A drag renders `draft` and commits nothing until pointer-up, so the history takes one
  // entry per DRAG rather than one per pointer move.
  const [draft, setDraft] = useState<string | null>(null);
  const [opError, setOpError] = useState<string | null>(null);
  const [history, setHistory] = useState(() => createSvgHistory(source));
  // Inline text editing: WHICH element is being edited and the draft value. The ref, not
  // just "the selection", so the editor stays tied to the element that opened it even if
  // the selection moves underneath it.
  const [editing, setEditing] = useState<{ ref: SvgRef; value: string } | null>(null);
  const [layersOpen, setLayersOpen] = useState(true);

  const dragRef = useRef<Drag | null>(null);
  const viewportRef = useRef<HTMLDivElement>(null);
  const hostRef = useRef<HTMLDivElement>(null);
  // The last source that parsed, so a half-typed tag does not blank the canvas.
  const lastGoodRef = useRef("");
  const textareaRef = useRef<HTMLTextAreaElement>(null);

  // In-file search (AC3): match on the raw source, then select + scroll to the
  // active match in the source textarea. The bar's input stops key propagation, so
  // typing tool shortcuts (v/r/…) in the find box never reaches onKeyDown.
  const search = useCallback((q: string, cs: boolean) => findTextMatches(source, q, cs), [source]);
  const find = useFindInFile(search);

  useEffect(() => {
    // Matches only make sense in the source pane: if only the preview is showing,
    // open the split so the textarea (and its selection) is visible.
    if (find.open && layout === "preview") setLayout("split");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [find.open]);

  useEffect(() => {
    if (!find.open) return;
    const m = find.activeMatch;
    const node = textareaRef.current;
    if (!m || !node) return;
    node.setSelectionRange(m.start, m.end);
    const lineHeight = parseFloat(window.getComputedStyle(node).lineHeight) || 16;
    node.scrollTop = textareaScrollTopFor(source, m.start, lineHeight, node.clientHeight);
  }, [find.open, find.active, find.matches, find.activeMatch, source]);
  // The mirror `commitText` reads. Enter commits and then the input unmounts, whose blur
  // would commit a SECOND time from the closure captured before the state cleared.
  const editingRef = useRef<{ ref: SvgRef; value: string } | null>(null);

  const parseError = useMemo(() => svgParseError(source), [source]);

  // Parse the working document once per change and remember it: rendering, the overlay,
  // the hit test and every edit all read the same tree.
  const parsed = useMemo(() => {
    const active = draft ?? source;
    try {
      const p = parseSvg(active);
      lastGoodRef.current = active;
      return { p, error: null as string | null };
    } catch (err) {
      return { p: null, error: message(err) };
    }
  }, [draft, source]);

  /** What the canvas draws: the working document, or the last one that parsed. */
  const renderSource = parsed.p ? draft ?? source : lastGoodRef.current;
  const disabled = parsed.p === null;

  const vb = useMemo(() => {
    try {
      return docViewBox(parseSvg(renderSource).doc.documentElement);
    } catch {
      // The CSS default replaced-element size, so the overlay still has a coordinate
      // system even if the last good render cannot be re-parsed.
      return { x: 0, y: 0, width: 300, height: 150 };
    }
  }, [renderSource]);

  const selectable = useMemo(() => {
    try {
      return new Set(listSelectableElements(renderSource).map((e) => e.ref));
    } catch {
      return new Set<string>();
    }
  }, [renderSource]);

  // The element's box in ITS OWN user space, DERIVED FROM ATTRIBUTES. This is the
  // FALLBACK: jsdom has no layout, and a browser has not laid the node out yet on the
  // first pass. `selBox` below prefers the live measurement.
  //
  // The overlay draws inside a group carrying the composed transform, so this box is
  // placed by that group rather than by us.
  const attrBox = useMemo(() => {
    if (!parsed.p || selectedRef === null) return null;
    try {
      return localBounds(findElement(parsed.p, selectedRef));
    } catch {
      return null;
    }
  }, [parsed.p, selectedRef]);

  const selTransform = useMemo(() => {
    if (!parsed.p || selectedRef === null) return "";
    try {
      return composedTransform(parsed.p, selectedRef);
    } catch {
      return "";
    }
  }, [parsed.p, selectedRef]);

  /**
   * Where the canvas actually is on screen, measured rather than read during render:
   * `getBoundingClientRect` in a render body is a layout side effect, and doing it there
   * would also break on the first pass when nothing has been laid out yet.
   */
  const [anchor, setAnchor] = useState<HostRect>({ left: 0, top: 0, width: 0 });
  const scale = canvasScale(anchor, vb, zoom);

  /**
   * Measure the inline render's on-screen box. The anchor is the SVG itself, not the host
   * div: the svg is centred inside it, so the div's box is the wrong origin for a pointer
   * wherever the pane is wider than the artwork.
   *
   * In jsdom every rect is zero, so `canvasScale` falls back to `zoom` (=1), which is the
   * right answer there and lets the tests drive client coordinates straight into user units.
   */
  const measure = (): void => {
    const svg = hostRef.current?.firstElementChild ?? null;
    const r = (svg ?? hostRef.current)?.getBoundingClientRect?.();
    if (!r) return;
    // Bail when nothing moved: the effect runs on every document change, and setting a
    // fresh object each time would re-render the whole component for no reason.
    setAnchor((prev) =>
      prev.left === r.left && prev.top === r.top && prev.width === r.width ? prev : { left: r.left, top: r.top, width: r.width },
    );
  };

  // Wheel zoom, centred on the pointer. `passive: false` is required: a React
  // onWheel handler cannot preventDefault reliably, because React attaches wheel
  // listeners as passive at the root.
  useEffect(() => {
    const node = viewportRef.current;
    if (!node) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      // One notch is ~100px; a factor keeps the zoom multiplicative so 1x→2x and
      // 2x→4x feel the same distance apart.
      const factor = e.deltaY < 0 ? 1.1 : 1 / 1.1;
      setZoom((z) => clampZoom(z * factor));
    };
    node.addEventListener("wheel", onWheel, { passive: false });
    return () => node.removeEventListener("wheel", onWheel);
  }, []);

  // Mount the sanitized clone into the host div.
  useLayoutEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    let root: Element | null = null;
    try {
      root = parseSvg(renderSource).doc.documentElement;
    } catch {
      root = null;
    }
    if (!root) {
      host.replaceChildren();
      return;
    }
    const clone = sanitizeForCanvas(root);
    // Sized to the viewBox in CSS pixels so one user unit is one CSS px inside the svg,
    // and the CSS wrapper's scale(zoom) is the only remaining factor.
    const view = docViewBox(clone);
    clone.setAttribute("width", px(view.width));
    clone.setAttribute("height", px(view.height));
    host.replaceChildren(document.importNode(clone, true));
    measure();
  }, [renderSource]);

  /**
   * The element's MEASURED box, from the inline render's `getBBox()`.
   *
   * This is the box the handles hug. `localBounds` reads attributes, which for a `<path>`
   * gives the control hull (an over-approximation), for a `<g>` the union of its children
   * (ignoring non-translate transforms), and for a `<text>` a character-count estimate —
   * all fine as a fallback, none of them what is on screen. `getBBox()` is exact.
   *
   * DUCK-TYPED, not `instanceof SVGGraphicsElement`: jsdom hands out a plain `SVGElement`
   * for a `rect` and has no `getBBox` at all, and a test that stubs
   * `SVGElement.prototype.getBBox` must be able to drive this path.
   *
   * The box `getBBox()` returns is in the element's OWN user space, EXCLUDING its own
   * transform — the same space `localBounds` works in, and the overlay group already
   * applies `composedTransform` (the element's own included), so no conversion is needed.
   */
  const [liveBox, setLiveBox] = useState<Bounds | null>(null);
  useLayoutEffect(() => {
    const root = hostRef.current?.firstElementChild ?? null;
    let next: Bounds | null = null;
    if (root && selectedRef !== null) {
      try {
        const el = elementAt(root, selectedRef) as Element & { getBBox?: () => DOMRect };
        if (typeof el.getBBox === "function") {
          const b = el.getBBox();
          // A zero box means the node has no geometry worth drawing handles around (an
          // empty `<g>`, a collapsed path); fall back to the attribute estimate rather
          // than rendering eight handles on a point.
          if ([b.x, b.y, b.width, b.height].every(Number.isFinite) && (b.width > 0 || b.height > 0)) {
            next = { x: b.x, y: b.y, width: b.width, height: b.height };
          }
        }
      } catch {
        // A stale ref, or `getBBox()` on a node that is not rendered — Firefox throws on
        // the latter. The attribute estimate is still a usable box.
      }
    }
    setLiveBox((prev) => (sameBox(prev, next) ? prev : next));
  }, [renderSource, selectedRef]);

  // The box the overlay draws: the measured one when the browser gave us one, the
  // attribute-derived estimate otherwise.
  const selBox = liveBox ?? attrBox;

  // The canvas moves on screen when the window resizes or the zoom changes (the wrapper
  // carries `scale(zoom)`), and a stale anchor would offset every pointer by the delta.
  useEffect(() => {
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, [zoom, renderSource]);

  // An edit that did not come from us (the parent restoring a draft) joins the history
  // rather than resetting it, so undo still walks back over it. A no-op on echo.
  useEffect(() => {
    setHistory((h) => (h.present === source ? h : commitSvg(h, source)));
  }, [source]);

  // A selection whose element is gone (deleted, or undone past an insert) clears itself:
  // the inspector would otherwise render fields for something that is not there.
  useEffect(() => {
    if (!parsed.p || selectedRef === null) return;
    try {
      findElement(parsed.p, selectedRef);
    } catch {
      setSelectedRef(null);
    }
  }, [parsed.p, selectedRef]);

  /**
   * applyEdit — the ONE way this component changes the document.
   *
   * Committing the history and telling the parent are one act, because the whole point of
   * owning history here is that Ctrl+Z undoes canvas edits and typed edits alike, and the
   * two panes can never disagree about what the document is.
   */
  const applyEdit = (next: string, nextRef?: SvgRef | null): void => {
    setDraft(null);
    setHistory((h) => commitSvg(h, next));
    setOpError(null);
    if (nextRef !== undefined) setSelectedRef(nextRef);
    onChange(next);
  };

  /** An edit that may fail: an SvgDocError becomes a banner, never a crash. */
  const tryEdit = (fn: () => string, nextRef?: SvgRef | null): void => {
    try {
      applyEdit(fn(), nextRef);
    } catch (err) {
      setOpError(message(err));
    }
  };

  const undo = (): void => {
    if (!canUndoSvg(history)) return;
    const next = undoSvg(history);
    setHistory(next);
    setDraft(null);
    // An open editor would keep its draft value across an undo that rewrote the text.
    cancelEditing();
    onChange(next.present);
  };

  const redo = (): void => {
    if (!canRedoSvg(history)) return;
    const next = redoSvg(history);
    setHistory(next);
    setDraft(null);
    cancelEditing();
    onChange(next.present);
  };

  const deleteSelection = (): void => {
    if (selectedRef === null || disabled) return;
    tryEdit(() => deleteElement(draft ?? source, selectedRef), null);
  };

  /**
   * The inline text editor's lifecycle.
   *
   * `editingRef` is the mirror `commitText` reads. React batches state updates, so the
   * Enter keypress and the blur that follows it (the input unmounting, or the operator
   * clicking away) both see the SAME render's closure: without a ref, the second one would
   * commit the pre-clear value a second time and push a duplicate history entry.
   */
  useEffect(() => {
    editingRef.current = editing;
  }, [editing]);

  /** Close the editor without committing — Escape, or the selection moving away. */
  const cancelEditing = (): void => {
    editingRef.current = null;
    setEditing(null);
  };

  /** Commit the open editor's draft into the document, once. */
  const commitText = (): void => {
    const open = editingRef.current;
    if (open === null) return;
    // Clear the mirror FIRST, so a re-entrant commit (blur after Enter) is a no-op.
    editingRef.current = null;
    setEditing(null);
    tryEdit(() => setElementText(draft ?? source, open.ref, open.value), open.ref);
  };

  /**
   * A Layers-panel edit.
   *
   * The builder runs against the WORKING document (`draft ?? source`), not the render the
   * panel lists: those two differ exactly while the source pane holds something that does
   * not parse yet, and an edit must never be built against a document the canvas is not
   * showing.
   */
  const layerEdit = (build: LayerEditBuild): void => {
    if (disabled) return;
    try {
      const out = build(draft ?? source);
      if (typeof out === "string") applyEdit(out);
      else applyEdit(out.source, out.ref);
    } catch (err) {
      setOpError(message(err));
    }
  };

  /**
   * Keyboard, on the root so it works whenever the canvas is focused.
   *
   * Text fields bail out entirely: Backspace inside the source pane must delete a
   * character, not the selected shape, and the browser's own undo must keep its own stack.
   */
  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>): void => {
    // Ctrl/Cmd+F FIRST (D13), before the text-field bail-out: it must work from
    // inside the source textarea, where the find bar's own input lives.
    if (find.onPaneKeyDown(e)) return;
    const el = e.target as HTMLElement | null;
    if (el) {
      const tag = el.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || el.isContentEditable) return;
    }
    const mod = e.metaKey || e.ctrlKey;
    const key = e.key.toLowerCase();
    if (mod && key === "z") {
      e.preventDefault();
      if (e.shiftKey) redo();
      else undo();
      return;
    }
    if (mod && key === "y") {
      e.preventDefault();
      redo();
      return;
    }
    if (key === "delete" || key === "backspace") {
      if (selectedRef === null) return;
      e.preventDefault();
      deleteSelection();
      return;
    }
    if (key === "escape") {
      setSelectedRef(null);
      return;
    }
    const next = TOOL_KEYS[key];
    if (next) setTool(next);
  };

  /**
   * Open the inline text editor for the `<text>` under a double-click.
   *
   * Falls back to the SELECTION when the double-click lands on the overlay (the selection
   * box sits on top of the shape), so double-clicking a selected text still edits it.
   * A double-click on anything that is not a `<text>` does nothing: only text has text
   * content to edit.
   */
  const onDoubleClick = (e: React.MouseEvent<HTMLDivElement>): void => {
    if (disabled || tool !== "select" || !parsed.p) return;
    const ref = refAt(e.target) ?? selectedRef;
    if (ref === null) return;
    let el: Element;
    try {
      el = findElement(parsed.p, ref);
    } catch {
      return;
    }
    if (el.localName !== "text") return;
    setSelectedRef(ref);
    setEditing({ ref, value: el.textContent ?? "" });
  };

  const toUser = (e: { clientX: number; clientY: number }): Point =>
    clientToUser(e.clientX, e.clientY, anchor, vb, zoom);

  /** The element under a pointer target, or null when the click lands on empty canvas. */
  const refAt = (target: EventTarget | null): SvgRef | null => {
    const root = hostRef.current?.firstElementChild ?? null;
    if (!root) return null;
    return hitRef(root, target instanceof Element ? target : null, selectable);
  };

  // Optional because jsdom implements neither.
  const capture = (e: React.PointerEvent): void => {
    (e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId);
  };
  const release = (e: React.PointerEvent): void => {
    (e.currentTarget as HTMLElement).releasePointerCapture?.(e.pointerId);
  };

  /**
   * The document a create-drag has produced: the new shape, and the ref to select next.
   *
   * Text is placed at the pointer and has nothing to sweep, so it takes its own path;
   * the other three derive their attributes from the swept box.
   */
  const createDrag = (d: Extract<Drag, { kind: "create" }>, now: Point): { source: string; ref: SvgRef } =>
    d.tool === "text"
      ? insertShapeElement(d.startSource, "text", textAttrs(now), { text: "Text" })
      : insertShapeElement(d.startSource, d.tool, attrsFromDrag(d.tool, d.p0, now));

  /**
   * The document a drag has produced at `now` — pure, so pointer-move and pointer-up
   * cannot disagree about what the final state is.
   */
  const draftFor = (d: Exclude<Drag, { kind: "pan" }>, now: Point, snap: boolean): string => {
    switch (d.kind) {
      case "move":
        return moveElementBy(d.startSource, d.ref, now.x - d.start.x, now.y - d.start.y);
      case "resize":
        // `d.box` is what the pointer MEASURED the element at (a live `getBBox()` when the
        // browser had one), and it is passed as `from` so the scale factor comes from the
        // box on screen rather than from the attribute estimate. rect/ellipse/circle/line
        // ignore it — their attributes ARE their geometry.
        return setElementBounds(
          d.startSource,
          d.ref,
          resizeBox(d.box, d.handle, now.x - d.start.x, now.y - d.start.y),
          d.box,
        );
      case "rotate": {
        const delta = angleDeg(d.centre, now) - d.startAngle;
        return rotateElement(d.startSource, d.ref, snap ? snapAngle(delta, 15) : delta, d.centre);
      }
      case "create": {
        if (d.tool === "text") {
          return insertShapeElement(d.startSource, "text", textAttrs(now), { text: "Text" }).source;
        }
        return insertShapeElement(d.startSource, d.tool, attrsFromDrag(d.tool, d.p0, now)).source;
      }
    }
  };

  const onPointerDown = (e: React.PointerEvent<HTMLDivElement>): void => {
    viewportRef.current?.focus();
    if (tool === "pan") {
      dragRef.current = { kind: "pan", x: e.clientX, y: e.clientY, px: pan.x, py: pan.y };
      capture(e);
      return;
    }
    if (disabled) return;
    const p0 = toUser(e);
    if (tool === "select") {
      const ref = refAt(e.target);
      // A click on empty canvas deselects rather than starting a zero-length move.
      if (ref === null) {
        setSelectedRef(null);
        return;
      }
      setSelectedRef(ref);
      dragRef.current = { kind: "move", start: p0, startSource: draft ?? source, ref };
      capture(e);
      return;
    }
    if (tool === "text") {
      // Text is a click, not a drag: there is no box to sweep.
      //
      // The new <text> is SELECTED — `insertShapeElement` returns the ref it inserted, and
      // dropping it here (as this used to do) left the operator with an element they could
      // not see the properties of, and no way to reach the inline editor without a second
      // click. `tryEdit` cannot carry a ref that is only known after the build, so the
      // insert and the commit are written out rather than wrapped.
      try {
        const placed = insertShapeElement(draft ?? source, "text", textAttrs(p0), { text: "Text" });
        applyEdit(placed.source, placed.ref);
      } catch (err) {
        setOpError(message(err));
      }
      setTool("select");
      return;
    }
    dragRef.current = { kind: "create", startSource: draft ?? source, p0, tool };
    capture(e);
  };

  const onPointerMove = (e: React.PointerEvent<HTMLDivElement>): void => {
    const d = dragRef.current;
    if (!d) return;
    if (d.kind === "pan") {
      setPan({ x: d.px + (e.clientX - d.x), y: d.py + (e.clientY - d.y) });
      return;
    }
    try {
      setDraft(draftFor(d, toUser(e), e.shiftKey));
    } catch {
      // A transient failure (the box went unreadable mid-drag) keeps the last good draft
      // rather than blanking the canvas the operator is steering.
    }
  };

  const onPointerUp = (e: React.PointerEvent<HTMLDivElement>): void => {
    const d = dragRef.current;
    dragRef.current = null;
    release(e);
    if (!d || d.kind === "pan") return;
    const final = toUser(e);

    // A ZERO-LENGTH MOVE IS A SELECT, NOT AN EDIT.
    //
    // A plain click starts a "move" drag and lifts at the same point. Committing that used
    // to run moveElementBy(start, ref, 0, 0) — harmless when the coordinates are real, but
    // it also THREW "moveElementBy needs finite numbers" whenever the pointer-up carried no
    // usable position (a synthetic/synthesised event, a `pointercancel`, and jsdom for
    // every case). The operator saw an error banner for merely clicking a shape.
    //
    // Guarding on finiteness here rather than in the pure function is deliberate:
    // moveElementBy SHOULD refuse NaN — that is what protects the document. The caller is
    // what must not ask the question in the first place.
    if (d.kind === "move") {
      const dx = final.x - d.start.x;
      const dy = final.y - d.start.y;
      if (!Number.isFinite(dx) || !Number.isFinite(dy) || (dx === 0 && dy === 0)) return;
    }

    let created: { source: string; ref: SvgRef } | null = null;
    try {
      if (d.kind === "create") {
        created = createDrag(d, final);
        applyEdit(created.source, created.ref);
        // Back to Select, as Figma does: the shape is placed and the operator is now
        // moving it around, not drawing another one by accident.
        setTool("select");
        return;
      }
      applyEdit(draftFor(d, final, e.shiftKey));
    } catch (err) {
      setDraft(null);
      setOpError(message(err));
    }
  };

  /** A handle starts a drag of its own kind, so it must stop the viewport's hit test. */
  const onHandleDown = (kind: "resize" | "rotate", handle?: Handle) =>
    (e: React.PointerEvent<Element>): void => {
      e.stopPropagation();
      if (disabled || selectedRef === null || !selBox) return;
      const p = toUser(e);
      const centre = { x: selBox.x + selBox.width / 2, y: selBox.y + selBox.height / 2 };
      dragRef.current =
        kind === "resize" && handle
          ? { kind: "resize", start: p, startSource: draft ?? source, ref: selectedRef, handle, box: selBox }
          : { kind: "rotate", startSource: draft ?? source, ref: selectedRef, centre, startAngle: angleDeg(centre, p) };
      capture(e);
    };

  // Handles are sized in screen pixels, so a user-unit size is divided by the scale: at
  // 4x zoom an 8-unit handle would otherwise be 32px on screen.
  const hs = 8 / (scale || 1);
  const rotateStem = 20 / (scale || 1);

  return (
    <div
      data-testid="svg-designer"
      className={cn("flex h-full min-h-0 flex-col", className)}
      onKeyDown={onKeyDown}
    >
      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b border-border/60 px-2 py-1">
        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={() => setZoom((z) => clampZoom(z / 1.25))}
            aria-label="Zoom out"
            data-testid="designer-svg-zoom-out"
            className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            −
          </button>
          <span data-testid="designer-svg-zoom" className="w-10 text-center text-[10px] text-muted-foreground">
            {Math.round(zoom * 100)}%
          </span>
          <button
            type="button"
            onClick={() => setZoom((z) => clampZoom(z * 1.25))}
            aria-label="Zoom in"
            data-testid="designer-svg-zoom-in"
            className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            +
          </button>
          <button
            type="button"
            onClick={() => {
              setZoom(1);
              setPan({ x: 0, y: 0 });
            }}
            data-testid="designer-svg-zoom-reset"
            className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            Reset
          </button>
        </div>

        <div className="flex items-center gap-0.5" role="toolbar" aria-label="Tools" data-disabled={disabled}>
          {TOOLS.map((t) => (
            <button
              key={t}
              type="button"
              onClick={() => setTool(t)}
              disabled={disabled && t !== "pan"}
              aria-pressed={tool === t}
              aria-label={TOOL_META[t].label}
              title={`${TOOL_META[t].label} (${TOOL_META[t].key})`}
              data-testid={`designer-svg-tool-${t}`}
              data-active={tool === t}
              className={cn(
                "rounded px-1.5 py-0.5 text-[10px] transition",
                tool === t ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:text-foreground",
                disabled && t !== "pan" && "opacity-40",
              )}
            >
              {TOOL_META[t].label}
            </button>
          ))}
          <button
            type="button"
            onClick={undo}
            disabled={!canUndoSvg(history)}
            aria-label="Undo"
            title="Undo (Ctrl/Cmd+Z)"
            data-testid="designer-svg-undo"
            className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:text-foreground disabled:opacity-40"
          >
            Undo
          </button>
          <button
            type="button"
            onClick={redo}
            disabled={!canRedoSvg(history)}
            aria-label="Redo"
            title="Redo (Ctrl/Cmd+Shift+Z)"
            data-testid="designer-svg-redo"
            className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:text-foreground disabled:opacity-40"
          >
            Redo
          </button>
        </div>

        <FindInFileBar find={find} onClose={() => textareaRef.current?.focus()} />

        <div className="ml-auto flex items-center gap-1" role="group" aria-label="Layout">
          {(["code", "split", "preview"] as const).map((l) => (
            <button
              key={l}
              type="button"
              onClick={() => setLayout(l)}
              aria-pressed={layout === l}
              data-testid={`designer-svg-layout-${l}`}
              className={cn(
                "rounded px-2 py-0.5 text-[10px] capitalize transition",
                layout === l ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:text-foreground",
              )}
            >
              {l}
            </button>
          ))}
        </div>
      </div>

      {parseError && (
        <div
          role="alert"
          data-testid="designer-svg-error"
          className="shrink-0 border-b border-destructive/40 bg-destructive/10 px-2 py-1 text-[10px] text-destructive"
        >
          {parseError} — showing the last good preview.
        </div>
      )}
      {opError && (
        <div
          role="alert"
          data-testid="designer-svg-op-error"
          className="shrink-0 border-b border-destructive/40 bg-destructive/10 px-2 py-1 text-[10px] text-destructive"
        >
          {opError}
        </div>
      )}

      <div className="flex min-h-0 flex-1">
        {layout !== "preview" && (
          <div
            className={cn(
              "flex min-h-0 min-w-0 flex-col",
              layout === "split" ? "w-1/2 border-r border-border/60" : "w-full",
            )}
          >
            <textarea
              ref={textareaRef}
              value={source}
              onChange={(e) => applyEdit(e.target.value)}
              spellCheck={false}
              aria-label="SVG source"
              data-testid="designer-svg-source"
              className="min-h-0 w-full flex-1 resize-none bg-background p-2 font-mono text-[11px] leading-relaxed outline-none"
            />
          </div>
        )}
        {layout !== "code" && (
          <div className="flex min-h-0 min-w-0 flex-1">
            {selectedRef !== null ? (
              <SvgInspector
                source={draft ?? source}
                selectedRef={selectedRef}
                disabled={disabled}
                onEdit={(next, nextRef) => applyEdit(next, nextRef ?? undefined)}
                onDelete={deleteSelection}
                onError={setOpError}
              />
            ) : null}
            <div
              ref={viewportRef}
              tabIndex={0}
              data-testid="designer-svg-viewport"
              className={cn(
                // min-w-[200px] is the canvas's FLOOR: with both side panels open the row has
                // previously driven this to 0px, which makes every handle and the Text tool
                // unreachable. See the note in SvgLayers.tsx.
                "designer-checkerboard min-h-0 min-w-[200px] flex-1 overflow-hidden outline-none",
                TOOL_CURSOR[tool],
              )}
              onPointerDown={onPointerDown}
              onPointerMove={onPointerMove}
              onPointerUp={onPointerUp}
              onDoubleClick={onDoubleClick}
              // A link inside the canvas would navigate the SPA away from unsaved work.
              onClick={(e) => {
                if ((e.target as Element | null)?.closest("a")) e.preventDefault();
              }}
            >
              <div
                className="flex h-full w-full items-center justify-center p-2"
                style={{ transform: `translate(${pan.x}px, ${pan.y}px) scale(${zoom})` }}
              >
                {source.trim() ? (
                  /* Sized to the viewBox so the svg fills it exactly: any letterboxing
                     would offset the overlay, which is positioned over THIS box. */
                  <div className="relative" style={{ width: px(vb.width), height: px(vb.height) }}>
                    {/* The sanitized inline render. Pointer events land here; the overlay
                        above is transparent to them except on its handles. */}
                    <div ref={hostRef} data-testid="designer-svg-canvas" className="h-full w-full" />
                    {selectedRef !== null && selBox ? (
                      <svg
                        data-testid="designer-svg-overlay"
                        className="pointer-events-none absolute inset-0 h-full w-full"
                        // Visible, because the rotate handle sits a stem's length ABOVE the
                        // box and is clipped off the canvas for a shape near the top edge.
                        overflow="visible"
                        width={px(vb.width)}
                        height={px(vb.height)}
                        viewBox={`${px(vb.x)} ${px(vb.y)} ${px(vb.width)} ${px(vb.height)}`}
                      >
                        {/* The composed transform carries the element and its ancestors, so
                            the box tracks a rotated or translated shape for free. */}
                        <g data-testid="designer-svg-selection" transform={selTransform}>
                          <rect
                            data-testid="designer-svg-selection-box"
                            x={px(selBox.x)}
                            y={px(selBox.y)}
                            width={px(selBox.width)}
                            height={px(selBox.height)}
                            fill="none"
                            stroke="#3b82f6"
                            strokeWidth={1 / (scale || 1)}
                            strokeDasharray={`${4 / (scale || 1)} ${3 / (scale || 1)}`}
                            vectorEffect="non-scaling-stroke"
                          />
                          {HANDLES.map((h) => {
                            const cx = h.includes("w") ? selBox.x : h.includes("e") ? selBox.x + selBox.width : selBox.x + selBox.width / 2;
                            const cy = h.includes("n") ? selBox.y : h.includes("s") ? selBox.y + selBox.height : selBox.y + selBox.height / 2;
                            return (
                              <rect
                                key={h}
                                data-testid={`designer-svg-handle-${h}`}
                                data-handle={h}
                                x={px(cx - hs / 2)}
                                y={px(cy - hs / 2)}
                                width={px(hs)}
                                height={px(hs)}
                                fill="#ffffff"
                                stroke="#3b82f6"
                                strokeWidth={1 / (scale || 1)}
                                vectorEffect="non-scaling-stroke"
                                style={{ pointerEvents: "auto", cursor: `${h}-resize` }}
                                onPointerDown={onHandleDown("resize", h)}
                              />
                            );
                          })}
                          {/* The rotate handle sits above the top edge on a stem, so it is
                              reachable without covering a resize handle. */}
                          <line
                            data-testid="designer-svg-rotate-stem"
                            x1={px(selBox.x + selBox.width / 2)}
                            y1={px(selBox.y)}
                            x2={px(selBox.x + selBox.width / 2)}
                            y2={px(selBox.y - rotateStem)}
                            stroke="#3b82f6"
                            strokeWidth={1 / (scale || 1)}
                            vectorEffect="non-scaling-stroke"
                          />
                          <circle
                            data-testid="designer-svg-handle-rotate"
                            cx={px(selBox.x + selBox.width / 2)}
                            cy={px(selBox.y - rotateStem)}
                            r={px(hs / 1.5)}
                            fill="#ffffff"
                            stroke="#3b82f6"
                            strokeWidth={1 / (scale || 1)}
                            vectorEffect="non-scaling-stroke"
                            style={{ pointerEvents: "auto", cursor: "grab" }}
                            onPointerDown={onHandleDown("rotate")}
                          />
                        </g>
                      </svg>
                    ) : null}
                    {/* The inline text editor, positioned over the element being edited.
                        It lives INSIDE the zoom/pan wrapper, so pan and zoom carry it with
                        the canvas for free; the box maps 1:1 to user units offset by the
                        viewBox origin. stopPropagation keeps a click on it from starting a
                        canvas drag, and blur commits (Enter already has). */}
                    {editing !== null && selBox !== null && !disabled ? (
                      <input
                        data-testid="designer-svg-text-editor"
                        autoFocus
                        value={editing.value}
                        onPointerDown={(e) => e.stopPropagation()}
                        onChange={(e) => setEditing({ ref: editing.ref, value: e.target.value })}
                        onKeyDown={(e) => {
                          if (e.key === "Enter") {
                            e.preventDefault();
                            commitText();
                          } else if (e.key === "Escape") {
                            e.preventDefault();
                            cancelEditing();
                          }
                        }}
                        onBlur={commitText}
                        style={{
                          position: "absolute",
                          left: px(selBox.x - vb.x),
                          top: px(selBox.y - vb.y),
                          width: px(Math.max(selBox.width, 16)),
                          height: px(Math.max(selBox.height, 12)),
                        }}
                        className="rounded border border-ring bg-background px-0.5 text-foreground outline-none"
                      />
                    ) : null}
                  </div>
                ) : (
                  <span className="text-[11px] text-muted-foreground">Empty SVG file</span>
                )}
              </div>
            </div>
            <SvgLayers
              source={renderSource}
              selectedRef={selectedRef}
              disabled={disabled}
              open={layersOpen}
              onToggle={() => setLayersOpen((v) => !v)}
              onSelect={(ref) => setSelectedRef(ref)}
              onEdit={layerEdit}
            />
          </div>
        )}
      </div>
    </div>
  );
}

export default SvgDesigner;