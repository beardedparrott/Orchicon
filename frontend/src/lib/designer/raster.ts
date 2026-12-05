// raster — decode a raster image (.png / .gif / .webp) into the SpriteDoc model.
//
// TWO PATHS, and the split is the whole design:
//
// 1. `.gif` uses gif.ts, because the Designer must keep the ANIMATION — every
//    frame with its own delay. A canvas decoder flattens a GIF to its first frame,
//    which would silently discard the thing the operator opened the file for.
//
// 2. `.png` / `.webp` go through an `<img>` + canvas, because a single raster image
//    IS one frame and the platform decoder beats any hand-written one. A sprite
//    sheet arrives here as a grid of cells; slicing it is asepriteJson.ts's job
//    (the `.json` carries the rectangles), so this module returns the WHOLE sheet
//    decoded and lets the caller decide.
//
// `pixelsToDoc` is the pure, testable half: it takes RGBA bytes and a size and
// builds the document. The DOM half is thin and untestable in a node environment,
// which is exactly why the logic lives in the pure function.

import {
  addFrame,
  celKey,
  createDoc,
  emptyCel,
  setFrameDuration,
  type SpriteDoc,
} from "./sprite";
import { decodeGif, looksLikeGif } from "./gif";

export interface Pixels {
  /** `width * height * 4` RGBA bytes. */
  rgba: Uint8Array;
  width: number;
  height: number;
}

/**
 * pixelsToDoc — RGBA bytes to a single-frame SpriteDoc.
 *
 * The pixels are COPIED into the cel rather than adopted, so a caller may release
 * or reuse its buffer immediately (a canvas-backed one certainly will).
 */
export function pixelsToDoc(pixels: Pixels, docName?: string): SpriteDoc {
  const width = Math.max(1, pixels.width);
  const height = Math.max(1, pixels.height);
  let doc = createDoc(width, height, { layerName: docName ?? "Layer 1" });
  const key = celKey(doc.layers[0]!.id, doc.frames[0]!.id);
  const cel = new Uint8ClampedArray(emptyCel(doc).length);
  cel.set(pixels.rgba.subarray(0, Math.min(pixels.rgba.length, cel.length)));
  doc = { ...doc, cels: { ...doc.cels, [key]: cel } };
  return doc;
}

/**
 * gifToDoc — every GIF frame to a document frame, keeping each frame's delay.
 *
 * A GIF whose frames are not the declared screen size (some encoders write partial
 * frames) is normalised by compositing onto the canvas size, which is what
 * decodeGif already produces.
 */
export function gifToDoc(bytes: Uint8Array): SpriteDoc {
  const gif = decodeGif(bytes);
  let doc = createDoc(gif.width, gif.height, { layerName: "Layer 1" });
  for (let i = 0; i < gif.frames.length; i += 1) {
    if (i > 0) doc = addFrame(doc);
    const frame = doc.frames[i]!;
    const key = celKey(doc.layers[0]!.id, frame.id);
    const cel = new Uint8ClampedArray(gif.width * gif.height * 4);
    cel.set(gif.frames[i]!.rgba);
    doc = {
      ...doc,
      cels: { ...doc.cels, [key]: cel },
      frames: doc.frames.map((f, idx) =>
        idx === i ? { ...f, durationMs: gif.frames[i]!.delayMs || 100 } : f,
      ),
    };
  }
  // A single-frame GIF has one timing; setFrameDuration keeps the range clamped.
  if (doc.frames.length === 1) {
    doc = setFrameDuration(doc, 0, gif.frames[0]!.delayMs || 100);
  }
  return doc;
}

/**
 * loadPixels — decode an image source to RGBA, in the browser.
 *
 * Throws a named error when the platform has no canvas (a node test run, a worker
 * without OffscreenCanvas), because a caller that shows this string to the operator
 * needs to say "cannot decode here" rather than render a blank frame.
 *
 * NOT used for GIFs — see the note at the top of this file.
 */
export async function loadPixels(
  src: string,
  opts: { mimeType?: string } = {},
): Promise<Pixels> {
  if (typeof document === "undefined" || typeof Image === "undefined") {
    throw new Error("this environment cannot decode image files (no DOM)");
  }
  const blobSrc = opts.mimeType && opts.mimeType.startsWith("image/") ? src : src;
  const img = new Image();
  img.crossOrigin = "anonymous";
  img.src = blobSrc;
  await new Promise<void>((resolve, reject) => {
    img.onload = () => resolve();
    img.onerror = () => reject(new Error("could not decode the image"));
  });
  const width = img.naturalWidth || img.width;
  const height = img.naturalHeight || img.height;
  if (width <= 0 || height <= 0) throw new Error("image has no dimensions");

  const canvas = document.createElement("canvas");
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext("2d", { willReadFrequently: true });
  if (!ctx) throw new Error("this browser cannot open a 2D canvas");
  ctx.drawImage(img, 0, 0);
  const data = ctx.getImageData(0, 0, width, height);
  return { rgba: new Uint8Array(data.data.buffer), width, height };
}

/**
 * isGifBytes — sniff a GIF by its magic rather than its file name.
 *
 * The extension can lie (a `.png` that is really a GIF); the magic cannot.
 */
export function isGifBytes(bytes: Uint8Array): boolean {
  return looksLikeGif(bytes);
}
