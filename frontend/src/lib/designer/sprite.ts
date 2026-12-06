// sprite — the pixel-art document model: layers, frames, per-frame timing and a
// composited RGBA buffer per cel.
//
// WHY HAND-WRITTEN: there is no GIF/zlib/aseprite dependency in
// frontend/package.json and this model is the whole point of the Designer, so it
// stays pure TypeScript with no supply-chain addition. Every mutation returns a
// NEW doc and copies ONLY the cel it touched, so the undo stack (history.ts) can
// hold whole documents without deep-cloning pixels and a component can
// `useMemo` on identity.
//
// COLOUR: `#rrggbbaa` strings in the palette; RGBA bytes as Uint8ClampedArray
// (one per cel, `width*height*4`, zero = transparent).
//
// LAYER ORDER: index 0 is the BOTTOM. The UI lists top→bottom (reversed), the
// compositor walks it forwards.

export type RGBA = [number, number, number, number];

export interface Layer {
  id: string;
  name: string;
  visible: boolean;
  /** 0..255, multiplied into every pixel of this layer when compositing. */
  opacity: number;
}

export interface Frame {
  id: string;
  /** How long this frame is shown when playing, in milliseconds. */
  durationMs: number;
}

export interface SpriteDoc {
  width: number;
  height: number;
  /** Bottom (index 0) → top (last). */
  layers: Layer[];
  frames: Frame[];
  /** celKey(layerId, frameId) → width*height*4 RGBA bytes. */
  cels: Record<string, Uint8ClampedArray>;
  /** "#rrggbbaa" swatches offered by the palette UI. */
  palette: string[];
}

export const DEFAULT_DURATION_MS = 100;
export const MIN_DURATION_MS = 10;
export const MAX_DURATION_MS = 65_535;
/** Editor ceiling: a 512×512×4 doc is already 1 MiB of pixels per frame. */
export const MAX_DIMENSION = 512;

const DEFAULT_PALETTE = [
  "#000000ff",
  "#ffffffff",
  "#7f7fff44",
  "#1d2b53ff",
  "#7e2553ff",
  "#008751ff",
  "#ab5236ff",
  "#5f574fff",
  "#c2c3c7ff",
  "#fff1e8ff",
  "#ff004dff",
  "#ffa300ff",
  "#ffec27ff",
  "#00e436ff",
  "#29adffff",
  "#ff77a8ff",
];

let idCounter = 0;

function nextId(prefix: string): string {
  idCounter += 1;
  return `${prefix}-${Date.now().toString(36)}-${idCounter.toString(36)}`;
}

/** celKey — the single address for "this pixel group of this layer in this frame". */
export function celKey(layerId: string, frameId: string): string {
  return `${layerId}::${frameId}`;
}

/** A transparent cel of the document's size. */
export function emptyCel(doc: Pick<SpriteDoc, "width" | "height">): Uint8ClampedArray {
  return new Uint8ClampedArray(doc.width * doc.height * 4);
}

function clampDim(n: number): number {
  if (!Number.isFinite(n)) return 1;
  return Math.max(1, Math.min(MAX_DIMENSION, Math.round(n)));
}

export interface CreateDocOptions {
  layerName?: string;
  frameDurationMs?: number;
  palette?: string[];
}

/**
 * createDoc — a fresh document: one layer, one frame, transparent, with the
 * default palette unless the caller supplies one (an importer does).
 */
export function createDoc(
  width: number,
  height: number,
  opts: CreateDocOptions = {},
): SpriteDoc {
  const w = clampDim(width);
  const h = clampDim(height);
  const layer: Layer = { id: nextId("layer"), name: opts.layerName ?? "Layer 1", visible: true, opacity: 255 };
  const frame: Frame = {
    id: nextId("frame"),
    durationMs: normaliseDuration(opts.frameDurationMs ?? DEFAULT_DURATION_MS),
  };
  return {
    width: w,
    height: h,
    layers: [layer],
    frames: [frame],
    cels: { [celKey(layer.id, frame.id)]: emptyCel({ width: w, height: h }) },
    palette: (opts.palette ?? DEFAULT_PALETTE).map((c) => ensureAlpha(c)),
  };
}

// ---------------------------------------------------------------------------
// Colour conversion
// ---------------------------------------------------------------------------

/**
 * hexToRgba — parse `#rgb`, `#rgba`, `#rrggbb` or `#rrggbbaa`.
 * A missing alpha is fully opaque; a malformed string is transparent black,
 * which is the safe answer for a value about to be written into a cel.
 */
export function hexToRgba(hex: string): RGBA {
  const m = /^#?([0-9a-f]{3,8})$/i.exec((hex ?? "").trim());
  if (!m) return [0, 0, 0, 0];
  const s = m[1]!;
  const byte = (pair: string) => parseInt(pair, 16);
  if (s.length === 3) {
    return [byte(s[0]! + s[0]!), byte(s[1]! + s[1]!), byte(s[2]! + s[2]!), 255];
  }
  if (s.length === 4) {
    return [
      byte(s[0]! + s[0]!),
      byte(s[1]! + s[1]!),
      byte(s[2]! + s[2]!),
      byte(s[3]! + s[3]!),
    ];
  }
  if (s.length === 6) {
    return [byte(s.slice(0, 2)), byte(s.slice(2, 4)), byte(s.slice(4, 6)), 255];
  }
  return [byte(s.slice(0, 2)), byte(s.slice(2, 4)), byte(s.slice(4, 6)), byte(s.slice(6, 8))];
}

/** rgbaToHex — the inverse of hexToRgba, always `#rrggbbaa`. */
export function rgbaToHex(rgba: RGBA | Uint8ClampedArray): string {
  const h = (n: number) => Math.max(0, Math.min(255, Math.round(n))).toString(16).padStart(2, "0");
  return `#${h(Number(rgba[0] ?? 0))}${h(Number(rgba[1] ?? 0))}${h(Number(rgba[2] ?? 0))}${h(Number(rgba[3] ?? 255))}`;
}

/** ensureAlpha — a palette entry is always `#rrggbbaa`, so `#ff0000` becomes `#ff0000ff`. */
export function ensureAlpha(hex: string): string {
  const rgba = hexToRgba(hex);
  return rgbaToHex(rgba);
}

// ---------------------------------------------------------------------------
// Cel access (the only two mutators that write pixels)
// ---------------------------------------------------------------------------

function copyCel(cel: Uint8ClampedArray): Uint8ClampedArray {
  // `new Uint8ClampedArray(view)` copies the backing bytes (not a view of them).
  return new Uint8ClampedArray(cel);
}

function withCel(doc: SpriteDoc, layerId: string, frameId: string, cel: Uint8ClampedArray): SpriteDoc {
  return { ...doc, cels: { ...doc.cels, [celKey(layerId, frameId)]: cel } };
}

function layerOf(doc: SpriteDoc, layerId: string): Layer | undefined {
  return doc.layers.find((l) => l.id === layerId);
}

function frameOf(doc: SpriteDoc, frameId: string): Frame | undefined {
  return doc.frames.find((f) => f.id === frameId);
}

/** getPixel — the RGBA at (x,y) on one layer/frame, or null when either is unknown. */
export function getPixel(
  doc: SpriteDoc,
  layerId: string,
  frameId: string,
  x: number,
  y: number,
): RGBA | null {
  if (!layerOf(doc, layerId) || !frameOf(doc, frameId)) return null;
  if (x < 0 || y < 0 || x >= doc.width || y >= doc.height) return null;
  const cel = doc.cels[celKey(layerId, frameId)];
  if (!cel) return null;
  const i = (y * doc.width + x) * 4;
  return [cel[i]!, cel[i + 1]!, cel[i + 2]!, cel[i + 3]!];
}

/**
 * setPixel — write one pixel. Out-of-bounds and unknown layer/frame are NO-OPS
 * that still return a new doc: a drag past the canvas edge must not throw and
 * must not be silently dropped by the caller's identity check.
 */
export function setPixel(
  doc: SpriteDoc,
  layerId: string,
  frameId: string,
  x: number,
  y: number,
  rgba: RGBA,
): SpriteDoc {
  if (!layerOf(doc, layerId) || !frameOf(doc, frameId)) return doc;
  if (x < 0 || y < 0 || x >= doc.width || y >= doc.height) return doc;
  const key = celKey(layerId, frameId);
  const cel = copyCel(doc.cels[key] ?? emptyCel(doc));
  const i = (y * doc.width + x) * 4;
  cel[i] = rgba[0];
  cel[i + 1] = rgba[1];
  cel[i + 2] = rgba[2];
  cel[i + 3] = rgba[3];
  return withCel(doc, layerId, frameId, cel);
}

/**
 * floodFill — 4-connected exact-match region fill from (x,y).
 *
 * ITERATIVE with an explicit stack: a 512×512 canvas is 262k cells and a
 * recursive fill would blow the JS stack on a single click. Exact match means
 * the target is compared byte-for-byte, so the fill stops at an antialiased
 * edge instead of leaking through it.
 */
export function floodFill(
  doc: SpriteDoc,
  layerId: string,
  frameId: string,
  x: number,
  y: number,
  rgba: RGBA,
): SpriteDoc {
  if (!layerOf(doc, layerId) || !frameOf(doc, frameId)) return doc;
  if (x < 0 || y < 0 || x >= doc.width || y >= doc.height) return doc;
  const key = celKey(layerId, frameId);
  const cel = copyCel(doc.cels[key] ?? emptyCel(doc));
  const { width: w, height: h } = doc;
  const start = (y * w + x) * 4;
  const target: RGBA = [cel[start]!, cel[start + 1]!, cel[start + 2]!, cel[start + 3]!];
  if (
    target[0] === rgba[0] &&
    target[1] === rgba[1] &&
    target[2] === rgba[2] &&
    target[3] === rgba[3]
  ) {
    return doc; // already the fill colour: nothing to do
  }
  const stack: number[] = [y * w + x];
  const seen = new Uint8Array(w * h);
  seen[y * w + x] = 1;
  while (stack.length) {
    const cell = stack.pop()!;
    const i = cell * 4;
    if (
      cel[i] !== target[0] ||
      cel[i + 1] !== target[1] ||
      cel[i + 2] !== target[2] ||
      cel[i + 3] !== target[3]
    ) {
      continue;
    }
    cel[i] = rgba[0];
    cel[i + 1] = rgba[1];
    cel[i + 2] = rgba[2];
    cel[i + 3] = rgba[3];
    const cx = cell % w;
    const cy = (cell - cx) / w;
    if (cx > 0 && !seen[cell - 1]!) { seen[cell - 1] = 1; stack.push(cell - 1); }
    if (cx < w - 1 && !seen[cell + 1]!) { seen[cell + 1] = 1; stack.push(cell + 1); }
    if (cy > 0 && !seen[cell - w]!) { seen[cell - w] = 1; stack.push(cell - w); }
    if (cy < h - 1 && !seen[cell + w]!) { seen[cell + w] = 1; stack.push(cell + w); }
  }
  return withCel(doc, layerId, frameId, cel);
}

/**
 * pickColor — the COMPOSITED colour under the pointer (all visible layers),
 * as `#rrggbbaa`. An eyedropper that read the active layer alone would pick
 * transparent black wherever a layer had a hole.
 */
export function pickColor(doc: SpriteDoc, frameIdx: number, x: number, y: number): string {
  const frame = doc.frames[frameIdx];
  if (!frame) return "#00000000";
  if (x < 0 || y < 0 || x >= doc.width || y >= doc.height) return "#00000000";
  const flat = compositeFrame(doc, frameIdx);
  const i = (y * doc.width + x) * 4;
  return rgbaToHex([flat[i]!, flat[i + 1]!, flat[i + 2]!, flat[i + 3]!]);
}

// ---------------------------------------------------------------------------
// Layers
// ---------------------------------------------------------------------------

export function addLayer(doc: SpriteDoc, name?: string): SpriteDoc {
  const layer: Layer = {
    id: nextId("layer"),
    name: name ?? `Layer ${doc.layers.length + 1}`,
    visible: true,
    opacity: 255,
  };
  const cels: Record<string, Uint8ClampedArray> = {};
  for (const f of doc.frames) cels[celKey(layer.id, f.id)] = emptyCel(doc);
  // NEW LAYERS GO ON TOP: appending to the array makes index-last the topmost,
  // which is what the painter expects (draw on the layer you just made).
  return { ...doc, layers: [...doc.layers, layer], cels: { ...doc.cels, ...cels } };
}

/** removeLayer — refuses the LAST layer: an empty document has nothing to draw on. */
export function removeLayer(doc: SpriteDoc, layerId: string): SpriteDoc {
  if (doc.layers.length <= 1) return doc;
  const layer = layerOf(doc, layerId);
  if (!layer) return doc;
  const layers = doc.layers.filter((l) => l.id !== layerId);
  const cels: Record<string, Uint8ClampedArray> = {};
  for (const [k, v] of Object.entries(doc.cels)) {
    if (k.startsWith(`${layerId}::`)) continue;
    cels[k] = v;
  }
  return { ...doc, layers, cels };
}

/** moveLayer — reorder by index (0 = bottom). Out-of-range or no-op → unchanged. */
export function moveLayer(doc: SpriteDoc, from: number, to: number): SpriteDoc {
  const n = doc.layers.length;
  if (!Number.isInteger(from) || !Number.isInteger(to)) return doc;
  if (from < 0 || from >= n || to < 0 || to >= n || from === to) return doc;
  const layers = doc.layers.slice();
  const [moved] = layers.splice(from, 1);
  layers.splice(to, 0, moved!);
  return { ...doc, layers };
}

export function setLayerVisible(doc: SpriteDoc, layerId: string, visible: boolean): SpriteDoc {
  if (!layerOf(doc, layerId)) return doc;
  return {
    ...doc,
    layers: doc.layers.map((l) => (l.id === layerId ? { ...l, visible } : l)),
  };
}

export function setLayerOpacity(doc: SpriteDoc, layerId: string, opacity: number): SpriteDoc {
  if (!layerOf(doc, layerId)) return doc;
  const clamped = Math.max(0, Math.min(255, Math.round(Number.isFinite(opacity) ? opacity : 255)));
  return {
    ...doc,
    layers: doc.layers.map((l) => (l.id === layerId ? { ...l, opacity: clamped } : l)),
  };
}

export function renameLayer(doc: SpriteDoc, layerId: string, name: string): SpriteDoc {
  if (!layerOf(doc, layerId)) return doc;
  const clean = name.trim().slice(0, 64);
  return {
    ...doc,
    layers: doc.layers.map((l) => (l.id === layerId ? { ...l, name: clean || l.name } : l)),
  };
}

// ---------------------------------------------------------------------------
// Frames
// ---------------------------------------------------------------------------

/** normaliseDuration — an integer clamped to the GIF-safe 10..65535 ms range. */
export function normaliseDuration(ms: number): number {
  if (!Number.isFinite(ms)) return DEFAULT_DURATION_MS;
  return Math.max(MIN_DURATION_MS, Math.min(MAX_DURATION_MS, Math.round(ms)));
}

/** addFrame — a new empty frame after `afterIdx` (default: appended). */
export function addFrame(doc: SpriteDoc, afterIdx?: number): SpriteDoc {
  const frame: Frame = { id: nextId("frame"), durationMs: DEFAULT_DURATION_MS };
  const cels: Record<string, Uint8ClampedArray> = {};
  for (const l of doc.layers) cels[celKey(l.id, frame.id)] = emptyCel(doc);
  const at =
    afterIdx == null || afterIdx < 0 || afterIdx >= doc.frames.length
      ? doc.frames.length
      : afterIdx + 1;
  const frames = doc.frames.slice();
  frames.splice(at, 0, frame);
  return { ...doc, frames, cels: { ...doc.cels, ...cels } };
}

/** duplicateFrame — copies every layer's pixels AND the frame's timing. */
export function duplicateFrame(doc: SpriteDoc, idx: number): SpriteDoc {
  const frame = doc.frames[idx];
  if (!frame) return doc;
  const copy: Frame = { id: nextId("frame"), durationMs: frame.durationMs };
  const cels = { ...doc.cels };
  for (const l of doc.layers) {
    cels[celKey(l.id, copy.id)] = copyCel(doc.cels[celKey(l.id, frame.id)] ?? emptyCel(doc));
  }
  const frames = doc.frames.slice();
  frames.splice(idx + 1, 0, copy);
  return { ...doc, frames, cels };
}

/** deleteFrame — refuses the LAST frame: an animation always has one frame to show. */
export function deleteFrame(doc: SpriteDoc, idx: number): SpriteDoc {
  if (doc.frames.length <= 1) return doc;
  const frame = doc.frames[idx];
  if (!frame) return doc;
  const frames = doc.frames.filter((_, i) => i !== idx);
  const cels: Record<string, Uint8ClampedArray> = {};
  for (const [k, v] of Object.entries(doc.cels)) {
    if (k.endsWith(`::${frame.id}`)) continue;
    cels[k] = v;
  }
  return { ...doc, frames, cels };
}

/** moveFrame — reorder by index. */
export function moveFrame(doc: SpriteDoc, from: number, to: number): SpriteDoc {
  const n = doc.frames.length;
  if (!Number.isInteger(from) || !Number.isInteger(to)) return doc;
  if (from < 0 || from >= n || to < 0 || to >= n || from === to) return doc;
  const frames = doc.frames.slice();
  const [moved] = frames.splice(from, 1);
  frames.splice(to, 0, moved!);
  return { ...doc, frames };
}

/** setFrameDuration — per-frame timing, clamped to 10..65535 ms. */
export function setFrameDuration(doc: SpriteDoc, idx: number, ms: number): SpriteDoc {
  const frame = doc.frames[idx];
  if (!frame) return doc;
  const durationMs = normaliseDuration(ms);
  if (durationMs === frame.durationMs) return doc;
  return {
    ...doc,
    frames: doc.frames.map((f, i) => (i === idx ? { ...f, durationMs } : f)),
  };
}

// ---------------------------------------------------------------------------
// Compositing
// ---------------------------------------------------------------------------

/**
 * compositeFrame — flatten one frame: bottom→top, invisible layers skipped,
 * source-over with each layer's opacity folded into its alpha.
 */
export function compositeFrame(doc: SpriteDoc, frameIdx: number): Uint8ClampedArray {
  const { width: w, height: h } = doc;
  const out = new Uint8ClampedArray(w * h * 4);
  const frame = doc.frames[frameIdx];
  if (!frame) return out;
  for (const layer of doc.layers) {
    if (!layer.visible) continue;
    const cel = doc.cels[celKey(layer.id, frame.id)];
    if (!cel || cel.length < w * h * 4) continue;
    const layerAlpha = Math.max(0, Math.min(255, layer.opacity)) / 255;
    for (let i = 0; i < cel.length; i += 4) {
      const srcA = (cel[i + 3]! / 255) * layerAlpha;
      if (srcA <= 0) continue;
      const dstA = out[i + 3]! / 255;
      const outA = srcA + dstA * (1 - srcA);
      if (outA <= 0) {
        out[i] = 0; out[i + 1] = 0; out[i + 2] = 0; out[i + 3] = 0;
        continue;
      }
      const wSrc = srcA / outA;
      const wDst = (dstA * (1 - srcA)) / outA;
      out[i] = Math.round(cel[i]! * wSrc + out[i]! * wDst);
      out[i + 1] = Math.round(cel[i + 1]! * wSrc + out[i + 1]! * wDst);
      out[i + 2] = Math.round(cel[i + 2]! * wSrc + out[i + 2]! * wDst);
      out[i + 3] = Math.round(outA * 255);
    }
  }
  return out;
}

export interface OnionOptions {
  /** How many frames BEFORE the current one to ghost in. Default 1. */
  before?: number;
  /** How many frames AFTER the current one to ghost in. Default 1. */
  after?: number;
  /** 0..1 strength of the ghosts. Default 0.3. */
  alpha?: number;
}

/**
 * Previous frames ghost red-ish, next frames ghost blue-ish. The alpha channel is
 * present (RGBA is a 4-tuple) but the ghost's strength comes from `alpha`, not from
 * this value, which is why both are fully opaque.
 */
const ONION_BEFORE: RGBA = [255, 70, 70, 255];
const ONION_AFTER: RGBA = [70, 140, 255, 255];

/**
 * onionSkin — the current frame's composite with faded, tinted ghosts of its
 * neighbours underneath, so an animator can see the motion without stepping
 * through the timeline.
 */
export function onionSkin(
  doc: SpriteDoc,
  frameIdx: number,
  opts: OnionOptions = {},
): Uint8ClampedArray {
  const { before = 1, after = 1, alpha = 0.3 } = opts;
  const { width: w, height: h } = doc;
  const out = new Uint8ClampedArray(w * h * 4);
  const strength = Math.max(0, Math.min(1, alpha));
  const ghost = (idx: number, tint: RGBA) => {
    if (idx < 0 || idx >= doc.frames.length) return;
    const flat = compositeFrame(doc, idx);
    for (let i = 0; i < flat.length; i += 4) {
      const a = (flat[i + 3]! / 255) * strength;
      if (a <= 0) continue;
      out[i] = Math.round(flat[i]! * (1 - strength) + tint[0]! * strength);
      out[i + 1] = Math.round(flat[i + 1]! * (1 - strength) + tint[1]! * strength);
      out[i + 2] = Math.round(flat[i + 2]! * (1 - strength) + tint[2]! * strength);
      const existing = out[i + 3]! / 255;
      out[i + 3] = Math.round(Math.max(existing, a) * 255);
    }
  };
  // Ghosts first (they are UNDERNEATH), furthest from the current frame first.
  for (let d = before; d >= 1; d -= 1) ghost(frameIdx - d, ONION_BEFORE);
  for (let d = 1; d <= after; d += 1) ghost(frameIdx + d, ONION_AFTER);

  const current = compositeFrame(doc, frameIdx);
  for (let i = 0; i < current.length; i += 4) {
    const srcA = current[i + 3]! / 255;
    if (srcA <= 0) continue;
    const dstA = out[i + 3]! / 255;
    const outA = srcA + dstA * (1 - srcA);
    out[i] = Math.round((current[i]! * srcA + out[i]! * dstA * (1 - srcA)) / (outA || 1));
    out[i + 1] = Math.round((current[i + 1]! * srcA + out[i + 1]! * dstA * (1 - srcA)) / (outA || 1));
    out[i + 2] = Math.round((current[i + 2]! * srcA + out[i + 2]! * dstA * (1 - srcA)) / (outA || 1));
    out[i + 3] = Math.round(outA * 255);
  }
  return out;
}
