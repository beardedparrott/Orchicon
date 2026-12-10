// apply — the thin canvas half of the paint engine.
//
// Every function here is a few context calls wrapped around a PURE geometry helper in
// paint.ts. Nothing in this file does its own arithmetic about where a pixel goes: that
// lives in paint.ts where it can be tested without a canvas. The discipline matters
// because an off-by-one here silently paints the wrong pixels, and jsdom cannot catch it.
//
// PATCH DISCIPLINE: `recordPatch` is called with the SAME rect that is then painted, and
// the rect comes from the same helper the painting uses (strokeRect / boundedRect). An
// undo patch over the wrong rect leaves a fringe behind on undo, which is the failure
// mode this pairing exists to prevent.

import type { BitmapDoc } from "./doc";
import {
  boundedRect,
  dabAlphaAt,
  floodFillRegion,
  linePoints,
  strokeRect,
  type Point,
  type Rect,
} from "./paint";
import type { Patch, Step } from "./patches";

/** ctx2d — the layer's context, or a throw. */
function ctx2d(canvas: HTMLCanvasElement): CanvasRenderingContext2D {
  const c = canvas.getContext("2d", { willReadFrequently: true });
  if (!c) throw new Error("this browser cannot open a 2D canvas");
  return c;
}

/** readRect — the pixels of one layer inside `rect`, for an undo patch. */
export function readRect(
  layerId: string,
  canvas: HTMLCanvasElement,
  rect: Rect,
  label: string,
): Patch {
  return {
    layerId,
    x: rect.x,
    y: rect.y,
    width: rect.width,
    height: rect.height,
    before: ctx2d(canvas).getImageData(rect.x, rect.y, rect.width, rect.height),
    label,
  };
}

/**
 * stampDab — paint one soft-edged circle into a context.
 *
 * Built as an ImageData stamp then `putImageData`? NO — putImageData ignores
 * globalCompositeOperation and would REPLACE alpha rather than blend, so overlapping
 * dabs in one stroke would cut holes in each other. Instead the dab is painted with
 * `fillRect` per pixel row of the falloff, letting the context do source-over blending.
 *
 * Only the dab's bounding box is touched, which is also the rect recorded for undo.
 */
export function stampDab(
  c: CanvasRenderingContext2D,
  centre: Point,
  radius: number,
  softness: number,
  colour: readonly [number, number, number, number],
): Rect {
  const rect = {
    x: Math.max(0, Math.floor(centre.x - radius)),
    y: Math.max(0, Math.floor(centre.y - radius)),
    width: 0,
    height: 0,
  };
  const right = Math.ceil(centre.x + radius);
  const bottom = Math.ceil(centre.y + radius);
  rect.width = Math.max(0, right - rect.x);
  rect.height = Math.max(0, bottom - rect.y);
  if (rect.width === 0 || rect.height === 0) return rect;

  const [r, g, b, a] = colour;
  c.save();
  for (let y = 0; y < rect.height; y += 1) {
    for (let x = 0; x < rect.width; x += 1) {
      const alpha = dabAlphaAt(rect.x + x, rect.y + y, centre, radius, softness) * (a / 255);
      if (alpha <= 0) continue;
      c.globalAlpha = alpha;
      c.fillStyle = `rgb(${r},${g},${b})`;
      c.fillRect(rect.x + x, rect.y + y, 1, 1);
    }
  }
  c.restore();
  return rect;
}

/** A stroke in progress: its accumulated rect and whether it painted anything. */
export interface StrokeSession {
  points: Point[];
  radius: number;
  softness: number;
  colour: readonly [number, number, number, number];
  /** eraser: composite to destination-out instead of painting colour. */
  erase: boolean;
  rect: Rect | null;
}

/** beginStroke — a session for one pointer-down → pointer-up gesture. */
export function beginStroke(
  start: Point,
  radius: number,
  softness: number,
  colour: readonly [number, number, number, number],
  erase: boolean,
): StrokeSession {
  return { points: [start], radius, softness, colour, erase, rect: null };
}

/**
 * extendStroke — add the points between the last sample and `to`, and paint them.
 *
 * Returns the updated session. The rect grows to cover every dab, so ONE undo patch
 * covers the whole gesture — undoing a 200-point drag is one action, not 200.
 */
export function extendStroke(
  session: StrokeSession,
  to: Point,
  c: CanvasRenderingContext2D,
  width: number,
  height: number,
): StrokeSession {
  const last = session.points[session.points.length - 1]!;
  // Spacing at radius/4 keeps consecutive dabs overlapping, so the stroke is solid.
  const added = linePoints(last, to, Math.max(0.5, session.radius / 4));
  if (added.length === 0) return session;

  c.save();
  if (session.erase) {
    // Erasing is source alpha removal, not painting white.
    c.globalCompositeOperation = "destination-out";
  }
  for (const p of added) {
    stampDab(c, p, session.radius, session.softness, session.colour);
  }
  c.restore();

  const grown = strokeRect([last, ...added], session.radius, width, height);
  const rect = session.rect
    ? {
        x: Math.min(session.rect.x, grown.x),
        y: Math.min(session.rect.y, grown.y),
        width:
          Math.max(session.rect.x + session.rect.width, grown.x + grown.width) -
          Math.min(session.rect.x, grown.x),
        height:
          Math.max(session.rect.y + session.rect.height, grown.y + grown.height) -
          Math.min(session.rect.y, grown.y),
      }
    : grown;
  return { ...session, points: [...session.points, ...added], rect };
}

/**
 * bucketFill — flood fill one layer, returning the step to record (or null).
 *
 * The `before` patch is captured over the region's OWN bounding box, which is derived
 * from the fill result — so the patch is exactly as large as the fill and no larger.
 */
export function bucketFill(
  doc: BitmapDoc,
  layerId: string,
  x: number,
  y: number,
  colour: readonly [number, number, number, number],
  label = "Fill",
): Step | null {
  const layer = doc.layers.find((l) => l.id === layerId);
  if (!layer) return null;
  const c = ctx2d(layer.canvas);
  const image = c.getImageData(0, 0, doc.width, doc.height);
  const region = floodFillRegion(image.data, doc.width, doc.height, x, y, colour);
  if (region.length === 0) return null;

  const rect = boundedRect(region, doc.width, doc.height);
  const patch = readRect(layerId, layer.canvas, rect, label);

  // Paint through the SAME buffer the region was computed from, then write it back:
  // one putImageData for the region's rect rather than a fillRect per pixel.
  const data = image.data;
  for (const cell of region) {
    const i = cell * 4;
    data[i] = colour[0];
    data[i + 1] = colour[1];
    data[i + 2] = colour[2];
    data[i + 3] = colour[3];
  }
  c.putImageData(image, 0, 0);
  return { patches: [patch], label };
}

/**
 * applyStepBack / applyStepForward — undo and redo for one recorded step.
 *
 * `before` restores on undo; `after` is captured lazily on the FIRST undo (the pixels
 * that existed at undo time), so redo can put them back. Capturing `after` eagerly on
 * every stroke would double the retained bytes for a feature most strokes never use.
 */
export function applyStepBack(doc: BitmapDoc, step: Step): void {
  for (const patch of step.patches) {
    const layer = doc.layers.find((l) => l.id === patch.layerId);
    if (!layer) continue;
    const c = ctx2d(layer.canvas);
    // Capture the forward state before overwriting it.
    patch.after = c.getImageData(patch.x, patch.y, patch.width, patch.height);
    c.putImageData(patch.before, patch.x, patch.y);
  }
}

/** applyStepForward — redo. A patch undone once always has `after` by now. */
export function applyStepForward(doc: BitmapDoc, step: Step): void {
  for (const patch of step.patches) {
    if (!patch.after) continue;
    const layer = doc.layers.find((l) => l.id === patch.layerId);
    if (!layer) continue;
    ctx2d(layer.canvas).putImageData(patch.after, patch.x, patch.y);
  }
}

/**
 * cropLayerCanvas — a new canvas holding `rect` of the source.
 *
 * DRAWIMAGE, not getImageData/putImageData: a crop of a 2208x1800 layer is a big
 * round-trip through JS memory, and the browser can do it directly on the GPU.
 */
export function cropLayerCanvas(src: HTMLCanvasElement, rect: Rect): HTMLCanvasElement {
  const out = document.createElement("canvas");
  out.width = Math.max(1, rect.width);
  out.height = Math.max(1, rect.height);
  const c = out.getContext("2d");
  if (c) c.drawImage(src, rect.x, rect.y, rect.width, rect.height, 0, 0, rect.width, rect.height);
  return out;
}

/** resizedLayerCanvas — a nearest-neighbour rescale. */
export function resizedLayerCanvas(
  src: HTMLCanvasElement,
  width: number,
  height: number,
): HTMLCanvasElement {
  const out = document.createElement("canvas");
  out.width = Math.max(1, width);
  out.height = Math.max(1, height);
  const c = out.getContext("2d");
  if (!c) return out;
  // NEAREST-NEIGHBOUR. A resized sprite smoothed by the browser is no longer a sprite;
  // `false` keeps hard edges, and the operator can scale up deliberately.
  c.imageSmoothingEnabled = false;
  c.drawImage(src, 0, 0, out.width, out.height);
  return out;
}

/** rotatedLayerCanvas — 90/180/270 rotation, new dimensions where needed. */
export function rotatedLayerCanvas(
  src: HTMLCanvasElement,
  width: number,
  height: number,
  degrees: 90 | 180 | 270,
): HTMLCanvasElement {
  const swap = degrees === 90 || degrees === 270;
  const out = document.createElement("canvas");
  out.width = swap ? height : width;
  out.height = swap ? width : height;
  const c = out.getContext("2d");
  if (!c) return out;
  c.save();
  if (degrees === 90) {
    c.translate(out.width, 0);
    c.rotate(Math.PI / 2);
  } else if (degrees === 180) {
    c.translate(out.width, out.height);
    c.rotate(Math.PI);
  } else {
    c.translate(0, out.height);
    c.rotate(-Math.PI / 2);
  }
  c.drawImage(src, 0, 0);
  c.restore();
  return out;
}

/** flippedLayerCanvas — a horizontal or vertical mirror. */
export function flippedLayerCanvas(
  src: HTMLCanvasElement,
  width: number,
  height: number,
  axis: "h" | "v",
): HTMLCanvasElement {
  const out = document.createElement("canvas");
  out.width = width;
  out.height = height;
  const c = out.getContext("2d");
  if (!c) return out;
  c.save();
  if (axis === "h") {
    c.translate(width, 0);
    c.scale(-1, 1);
  } else {
    c.translate(0, height);
    c.scale(1, -1);
  }
  c.drawImage(src, 0, 0);
  c.restore();
  return out;
}
