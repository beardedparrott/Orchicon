// sheet — lay a sprite document out as a grid of frames (a sprite sheet).
//
// The pixel editor's PNG and Aseprite-JSON exports both need the same geometry,
// so it lives here once: `sheetLayout` for the metadata, `composeSheet` for the
// pixels. Square-ish grids by default (ceil(sqrt(n)) columns) because that is
// what Aseprite's own "by rows/columns" export produces for a small animation.

import {
  compositeFrame,
  type SpriteDoc,
} from "./sprite";

export interface SheetRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface SheetLayout {
  cols: number;
  rows: number;
  width: number;
  height: number;
  /** One rectangle per frame, in frame order. */
  rects: SheetRect[];
}

/** Default column count: a square-ish grid needs the fewest rows. */
export function defaultCols(frameCount: number): number {
  if (frameCount <= 0) return 1;
  return Math.max(1, Math.ceil(Math.sqrt(frameCount)));
}

/**
 * sheetLayout — the geometry of a `frameCount`-cell grid of `w`×`h` frames.
 * `cols` overrides the default; a value below 1 or above the frame count falls
 * back to one frame per row.
 */
export function sheetLayout(
  doc: Pick<SpriteDoc, "width" | "height" | "frames">,
  cols?: number,
): SheetLayout {
  const n = doc.frames.length;
  const requested = cols ?? defaultCols(n);
  const c =
    Number.isFinite(requested) && requested >= 1 && requested <= Math.max(1, n)
      ? Math.floor(requested)
      : Math.max(1, n);
  const rows = Math.max(1, Math.ceil(n / c));
  const rects: SheetRect[] = [];
  for (let i = 0; i < n; i += 1) {
    rects.push({
      x: (i % c) * doc.width,
      y: Math.floor(i / c) * doc.height,
      width: doc.width,
      height: doc.height,
    });
  }
  return { cols: c, rows, width: c * doc.width, height: rows * doc.height, rects };
}

export interface ComposedSheet {
  rgba: Uint8ClampedArray;
  width: number;
  height: number;
}

/**
 * composeSheet — every frame's composite placed into one RGBA buffer.
 *
 * Frames with no cel (a partially-imported sheet) leave their cell transparent
 * rather than being skipped, so the layout always matches `sheetLayout`.
 */
export function composeSheet(doc: SpriteDoc, cols?: number): ComposedSheet {
  const layout = sheetLayout(doc, cols);
  const out = new Uint8ClampedArray(layout.width * layout.height * 4);
  for (let i = 0; i < doc.frames.length; i += 1) {
    const rect = layout.rects[i]!;
    const flat = compositeFrame(doc, i);
    for (let y = 0; y < doc.height; y += 1) {
      const srcOff = y * doc.width * 4;
      const dstOff = ((rect.y + y) * layout.width + rect.x) * 4;
      out.set(flat.subarray(srcOff, srcOff + doc.width * 4), dstOff);
    }
  }
  return { rgba: out, width: layout.width, height: layout.height };
}
