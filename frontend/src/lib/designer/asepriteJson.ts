// asepriteJson — the Aseprite `.json` sprite-sheet metadata loader.
//
// Aseprite's "Export Sprite" writes a JSON sheet alongside a PNG (or GIF): one
// `frames[]` entry per animation frame giving its RECTANGLE in the sheet and its
// `duration` in milliseconds, plus a `layers[]` list and a `size` for the whole
// sheet. This module turns that into a SpriteDoc: every sheet cell becomes its own
// layer-less frame, and each frame keeps its own timing.
//
// WHY THE PIXELS COME FROM ELSEWHERE: the JSON carries geometry, not pixels. The
// sheet image is decoded separately (raster.ts) and its cells sliced out here, so
// `sheetToDoc` takes the decoded sheet and the metadata together.
//
// ROTATION: Aseprite's JSON sets `rotated: true` on a frame stored turned 90°
// counter-clockwise in the sheet (the TexturePacker convention). Those cells have to
// be turned back or the sprite reads sideways, so `unrotate` is part of the contract
// rather than an edge case.

import {
  addFrame,
  celKey,
  createDoc,
  type SpriteDoc,
} from "./sprite";
import type { SheetRect } from "./sheet";
import { baseName } from "./assetKind";

/** One `frames[]` entry, as Aseprite writes it. */
export interface AsepriteJsonFrame {
  frame: { x: number; y: number; w: number; h: number };
  /** Milliseconds this frame is shown. Aseprite writes it per frame. */
  duration: number;
  /** Present and true when the cell is stored rotated 90° counter-clockwise. */
  rotated?: boolean;
  /** Trim metadata, when the sheet was exported with trimming. */
  spriteSourceSize?: { x: number; y: number; w: number; h: number };
  sourceSize?: { w: number; h: number };
}

export interface AsepriteJsonSheet {
  frames: AsepriteJsonFrame[];
  layers?: Array<{ name?: string }>;
  /** The sheet's own size. */
  size?: { w: number; h: number };
  meta?: {
    image?: string;
    size?: { w: number; h: number };
    frameTags?: unknown;
    scale?: string;
  };
}

export interface SheetFrame {
  /** The cell's pixels, `rect.w * rect.h * 4` RGBA. */
  rgba: Uint8Array;
  width: number;
  height: number;
  durationMs: number;
  /** Where this frame came from in the sheet, for the inspector. */
  rect: SheetRect;
}

/**
 * parseAsepriteJson — validate and normalise a decoded JSON sheet.
 *
 * Throws on a file that is not an Aseprite sheet (no `frames`, or a frame with no
 * rectangle) rather than returning a half-built document: the caller shows this
 * message to the operator, so a precise failure is worth more than a wrong sprite.
 */
export function parseAsepriteJson(input: unknown): AsepriteJsonSheet {
  if (!input || typeof input !== "object") throw new Error("not an Aseprite JSON sheet");
  const obj = input as Record<string, unknown>;
  const frames = obj.frames;
  if (!Array.isArray(frames) || frames.length === 0) {
    throw new Error("not an Aseprite JSON sheet: no frames");
  }
  const parsed: AsepriteJsonFrame[] = frames.map((f, i) => {
    const rec = (f ?? {}) as Record<string, unknown>;
    const rect = rec.frame as { x?: number; y?: number; w?: number; h?: number } | undefined;
    if (!rect || !Number.isFinite(rect.w) || !Number.isFinite(rect.h) || rect.w! <= 0 || rect.h! <= 0) {
      throw new Error(`not an Aseprite JSON sheet: frame ${i} has no valid rectangle`);
    }
    const duration = Number(rec.duration);
    return {
      frame: { x: rect.x ?? 0, y: rect.y ?? 0, w: rect.w!, h: rect.h! },
      // A missing or absurd duration is clamped by the sprite model anyway.
      duration: Number.isFinite(duration) ? duration : 100,
      rotated: rec.rotated === true,
      spriteSourceSize: rec.spriteSourceSize as AsepriteJsonFrame["spriteSourceSize"],
      sourceSize: rec.sourceSize as AsepriteJsonFrame["sourceSize"],
    };
  });
  const layers = Array.isArray(obj.layers)
    ? (obj.layers as Array<Record<string, unknown>>).map((l) => ({ name: String(l?.name ?? "") }))
    : undefined;
  return {
    frames: parsed,
    layers,
    size: obj.size as { w: number; h: number } | undefined,
    meta: obj.meta as AsepriteJsonSheet["meta"] | undefined,
  };
}

/** The rectangles `sheetToDoc` will slice, in frame order. */
export function sheetRects(sheet: AsepriteJsonSheet): SheetRect[] {
  return sheet.frames.map((f) => ({
    x: f.frame.x,
    y: f.frame.y,
    width: f.frame.w,
    height: f.frame.h,
  }));
}

/** The sheet image Aseprite names in `meta.image` (its file name, or ""). */
export function sheetImageName(sheet: AsepriteJsonSheet): string {
  return sheet.meta?.image ? baseName(sheet.meta.image) : "";
}

/**
 * unrotate — turn a cell stored rotated 90° counter-clockwise back upright.
 *
 * Aseprite stores some sheets rotated to keep cells square, and the JSON says so
 * per frame. Reading such a cell without this yields a sprite lying on its side.
 */
export function unrotate(
  src: Uint8Array,
  width: number,
  height: number,
): { rgba: Uint8Array; width: number; height: number } {
  if (width <= 0 || height <= 0) return { rgba: new Uint8Array(0), width: 0, height: 0 };
  // Rotated 90° CCW in the sheet: sheet column becomes the upright row.
  const out = new Uint8Array(width * height * 4);
  for (let y = 0; y < height; y += 1) {
    for (let x = 0; x < width; x += 1) {
      // Upright (x,y) reads from sheet (height-1-y, x).
      const from = ((height - 1 - y) * width + x) * 4;
      const to = (y * width + x) * 4;
      out[to] = src[from]!;
      out[to + 1] = src[from + 1]!;
      out[to + 2] = src[from + 2]!;
      out[to + 3] = src[from + 3]!;
    }
  }
  return { rgba: out, width, height };
}

/**
 * sliceCell — copy one rectangle out of a decoded sheet.
 *
 * A cell hanging off the sheet edge is clipped rather than throwing: a sheet whose
 * metadata disagrees with its image by a pixel is worth showing, not worth refusing.
 */
export function sliceCell(
  sheet: Uint8Array,
  sheetWidth: number,
  sheetHeight: number,
  rect: SheetRect,
  rotated = false,
): { rgba: Uint8Array; width: number; height: number } {
  const w = Math.max(0, rect.width);
  const h = Math.max(0, rect.height);
  const out = new Uint8Array(w * h * 4);
  if (w === 0 || h === 0) return { rgba: out, width: w, height: h };

  for (let y = 0; y < h; y += 1) {
    for (let x = 0; x < w; x += 1) {
      const sx = rect.x + x;
      const sy = rect.y + y;
      const to = (y * w + x) * 4;
      if (sx < 0 || sy < 0 || sx >= sheetWidth || sy >= sheetHeight) continue; // clip
      const from = (sy * sheetWidth + sx) * 4;
      out[to] = sheet[from]!;
      out[to + 1] = sheet[from + 1]!;
      out[to + 2] = sheet[from + 2]!;
      out[to + 3] = sheet[from + 3]!;
    }
  }
  return rotated ? unrotate(out, w, h) : { rgba: out, width: w, height: h };
}

export interface SheetToDocInput {
  /** The decoded sheet image (`w * h * 4` RGBA). */
  sheet: Uint8Array;
  sheetWidth: number;
  sheetHeight: number;
  /** The parsed metadata. */
  json: AsepriteJsonSheet;
  /** Layer names to carry over, when the metadata has them. */
  layerNames?: string[];
}

/**
 * sheetToDoc — a decoded sheet plus its JSON into an editable SpriteDoc.
 *
 * Every cell becomes one FRAME of a single layer: the JSON describes cells, not a
 * layer stack, and inventing layers from nothing would give the operator a stack
 * that cannot be edited meaningfully. Timing comes from each frame's `duration`.
 */
export function sheetToDoc(input: SheetToDocInput): SpriteDoc {
  const { sheet, sheetWidth, sheetHeight, json } = input;
  const first = json.frames[0]!;
  // All cells are the same size in a well-formed sheet; if one is not, the sheet's
  // own dimensions win so the document can still be opened.
  const width = first.frame.w > 0 ? first.frame.w : Math.max(1, sheetWidth);
  const height = first.frame.h > 0 ? first.frame.h : Math.max(1, sheetHeight);

  // Layer names come from the caller, or from the sheet's own `layers[]` metadata.
  const names = input.layerNames?.filter(Boolean) ?? [];
  const fromMeta = names.length
    ? names
    : (json.layers ?? []).map((l) => l?.name ?? "").filter(Boolean);
  let doc = createDoc(width, height, {
    layerName: fromMeta[0] ?? "Layer 1",
    frameDurationMs: first.duration,
  });

  for (let i = 0; i < json.frames.length; i += 1) {
    const f = json.frames[i]!;
    if (i > 0) doc = addFrame(doc);
    const frame = doc.frames[i]!;
    const { rgba } = sliceCell(
      sheet,
      sheetWidth,
      sheetHeight,
      { x: f.frame.x, y: f.frame.y, width: width, height: height },
      f.rotated,
    );
    // Write the cell into this frame's cel, copying rather than aliasing so the
    // caller's sheet buffer can be released.
    const key = celKey(doc.layers[0]!.id, frame.id);
    const cel = new Uint8ClampedArray(doc.cels[key]!.length);
    cel.set(rgba.subarray(0, Math.min(rgba.length, cel.length)));
    doc.cels[key] = cel;
    if (Number.isFinite(f.duration) && f.duration > 0) {
      doc.frames[i] = { ...frame, durationMs: f.duration };
    }
  }
  return doc;
}
