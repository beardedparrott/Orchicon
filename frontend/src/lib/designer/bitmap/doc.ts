// doc — the bitmap document model: N full-resolution layers, no downscaling.
//
// WHY THIS IS NOT SpriteDoc: SpriteDoc is the PIXEL-ART model — cels, frames, a
// palette, an integer zoom grid, and a hard 512 px ceiling that is correct for that
// job (a 512x512x4 cel is already 1 MiB, undo holds whole documents, drafts live in
// localStorage). A 2208x1800 image is 15.9 MiB PER LAYER, so pushing it through
// SpriteDoc is what produced the sheared 512x512 static this surface replaces.
//
// Two models, two jobs — exactly as SvgDesigner is a third.
//
// LAYERS ARE CANVASES. Painting, compositing and blend modes all become browser
// operations rather than per-pixel JS: compositing is drawImage per layer, and
// globalCompositeOperation gives multiply/overlay/screen for free instead of
// hundreds of lines of hand-written channel maths.
//
// This module is deliberately DOM-touching but DOES NO REACT: it is the storage and
// compositing layer, kept separate so BitmapViewport owns only view state.

import { BYTES_PER_PIXEL } from "./budget";

/** One layer: a full-size canvas plus its blending state. */
export interface BitmapLayer {
  id: string;
  name: string;
  visible: boolean;
  /** 0..1, multiplied into the layer when composited. */
  opacity: number;
  /** A 2D compositing mode — the free blend modes canvas gives us. */
  blend: GlobalCompositeOperation;
  canvas: HTMLCanvasElement;
}

/**
 * A bitmap document.
 *
 * `canvas` here is the COMPOSITE target: layers are drawn onto it in order, and it
 * is what the viewport paints and what export reads. It is not a layer.
 */
export interface BitmapDoc {
  width: number;
  height: number;
  /** Bottom (index 0) to top, matching how they composite. */
  layers: BitmapLayer[];
  activeLayerId: string;
  /** The flattened image, kept in sync by composite(). */
  composite: HTMLCanvasElement;
}

let counter = 0;
function nextId(): string {
  counter += 1;
  return `layer-${Date.now().toString(36)}-${counter.toString(36)}`;
}

/** createCanvas — a detached canvas of an exact size. */
export function createCanvas(width: number, height: number): HTMLCanvasElement {
  const c = document.createElement("canvas");
  c.width = width;
  c.height = height;
  return c;
}

/** Bytes one layer of this document occupies. */
export function layerBytes(width: number, height: number): number {
  return width * height * BYTES_PER_PIXEL;
}

/** Total bytes across every layer — what the budget is actually guarding. */
export function usedBytes(doc: BitmapDoc): number {
  return doc.layers.length * layerBytes(doc.width, doc.height);
}

/** Total pixels across every layer, for the budget comparison. */
export function usedPixels(doc: BitmapDoc): number {
  return doc.layers.length * doc.width * doc.height;
}

/** ctx — the 2D context, or a throw. A canvas that cannot give one is unusable. */
function ctx(canvas: HTMLCanvasElement): CanvasRenderingContext2D {
  const c = canvas.getContext("2d");
  if (!c) throw new Error("this browser cannot create a 2D canvas context");
  return c;
}

/**
 * createBitmapDoc — a document from already-decoded pixels.
 *
 * The pixels become layer 0 (usually an "Background" layer). The caller has
 * already established that the size fits the budget; this does not shrink anything,
 * because silently resizing an image is the bug this model exists to avoid.
 */
export function createBitmapDoc(
  width: number,
  height: number,
  pixels?: ImageData | HTMLCanvasElement | null,
  options: { backgroundName?: string } = {},
): BitmapDoc {
  const bg = createCanvas(width, height);
  if (pixels) {
    const c = ctx(bg);
    if (pixels instanceof HTMLCanvasElement) c.drawImage(pixels, 0, 0);
    else c.putImageData(pixels, 0, 0);
  }
  const layer: BitmapLayer = {
    id: nextId(),
    name: options.backgroundName ?? "Background",
    visible: true,
    opacity: 1,
    blend: "source-over",
    canvas: bg,
  };
  const composite = createCanvas(width, height);
  const doc: BitmapDoc = {
    width,
    height,
    layers: [layer],
    activeLayerId: layer.id,
    composite,
  };
  compositeDoc(doc);
  return doc;
}

/** The active layer, or the topmost one if the id went stale. */
export function activeLayer(doc: BitmapDoc): BitmapLayer | null {
  return doc.layers.find((l) => l.id === doc.activeLayerId) ?? doc.layers.at(-1) ?? null;
}

/**
 * compositeDoc — flatten every visible layer onto `doc.composite`.
 *
 * THIS IS CLEARED FIRST. drawImage composites source-over by default, so without a
 * clearRect a re-composite would paint opaque pixels over the previous frame and
 * any layer that became transparent would keep its old pixels — a smear that only
 * appears after an edit.
 *
 * `globalAlpha` folds layer opacity in; `globalCompositeOperation` is the layer's
 * blend mode, which is why blend modes cost nothing here.
 */
export function compositeDoc(doc: BitmapDoc): void {
  const c = ctx(doc.composite);
  c.clearRect(0, 0, doc.width, doc.height);
  for (const layer of doc.layers) {
    if (!layer.visible || layer.opacity <= 0) continue;
    c.save();
    c.globalAlpha = layer.opacity;
    c.globalCompositeOperation = layer.blend;
    c.drawImage(layer.canvas, 0, 0);
    c.restore();
  }
}

/** addLayer — a new transparent layer above the active one. */
export function addLayer(doc: BitmapDoc, name?: string): BitmapDoc {
  const layer: BitmapLayer = {
    id: nextId(),
    name: name ?? `Layer ${doc.layers.length + 1}`,
    visible: true,
    opacity: 1,
    blend: "source-over",
    canvas: createCanvas(doc.width, doc.height),
  };
  const at = doc.layers.findIndex((l) => l.id === doc.activeLayerId);
  const layers = doc.layers.slice();
  layers.splice(at < 0 ? layers.length : at + 1, 0, layer);
  return { ...doc, layers, activeLayerId: layer.id };
}

/** removeLayer — refuses the LAST layer: a document always has something to paint on. */
export function removeLayer(doc: BitmapDoc, id: string): BitmapDoc {
  if (doc.layers.length <= 1) return doc;
  const layers = doc.layers.filter((l) => l.id !== id);
  if (layers.length === doc.layers.length) return doc;
  return {
    ...doc,
    layers,
    activeLayerId: layers.at(-1)!.id,
  };
}

/** setLayerOpacity — 0..1, clamped. */
export function setLayerOpacity(doc: BitmapDoc, id: string, opacity: number): BitmapDoc {
  const v = Math.max(0, Math.min(1, Number.isFinite(opacity) ? opacity : 1));
  return {
    ...doc,
    layers: doc.layers.map((l) => (l.id === id ? { ...l, opacity: v } : l)),
  };
}

/** setLayerVisible — the eye toggle. */
export function setLayerVisible(doc: BitmapDoc, id: string, visible: boolean): BitmapDoc {
  return {
    ...doc,
    layers: doc.layers.map((l) => (l.id === id ? { ...l, visible } : l)),
  };
}

/** setLayerBlend — a canvas compositing mode. */
export function setLayerBlend(doc: BitmapDoc, id: string, blend: GlobalCompositeOperation): BitmapDoc {
  return {
    ...doc,
    layers: doc.layers.map((l) => (l.id === id ? { ...l, blend } : l)),
  };
}

/** The blend modes offered in the UI. Not the full canvas set — the useful ones. */
export const BLEND_MODES: readonly GlobalCompositeOperation[] = [
  "source-over",
  "multiply",
  "screen",
  "overlay",
  "darken",
  "lighten",
  "color-dodge",
  "color-burn",
  "hard-light",
  "soft-light",
  "difference",
  "exclusion",
];

/**
 * exportBlob — the flattened image as an encoded file.
 *
 * `toBlob` is where JPEG and WebP come from with no dependency: the pixel-art
 * encoder (lib/designer/png.ts) is RGBA->PNG only, which is why a .jpg save used to
 * be redirected to a sibling .png. A quality below 1 applies only to the lossy
 * formats; PNG ignores it.
 */
export function exportBlob(doc: BitmapDoc, mimeType: string, quality?: number): Promise<Blob> {
  compositeDoc(doc);
  return new Promise((resolve, reject) => {
    doc.composite.toBlob(
      (blob) => (blob ? resolve(blob) : reject(new Error(`${mimeType} encoding failed`))),
      mimeType,
      quality,
    );
  });
}

/** exportBytes — the same as exportBlob, as bytes for WriteProjectFile. */
export async function exportBytes(
  doc: BitmapDoc,
  mimeType: string,
  quality?: number,
): Promise<Uint8Array> {
  const blob = await exportBlob(doc, mimeType, quality);
  return new Uint8Array(await blob.arrayBuffer());
}
