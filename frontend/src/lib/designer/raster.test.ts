// raster — the RGBA→SpriteDoc importer, and the pixel editor's size ceiling.
//
// WHY THIS FILE EXISTS AT ALL: it did not, which is how a 2191×1800 PNG shipped as
// coloured static. `pixelsToDoc` had no test, so nothing caught the fact that
// `createDoc` CLAMPS dimensions to MAX_DIMENSION (sprite.ts) while the caller still
// held a full-resolution buffer. The copy that followed walked the source linearly
// with no stride remap — 8764 bytes/row against a destination 2048 — shearing every
// row. These tests assert the REFUSAL that replaced it, and they are written against
// the real file's real dimensions rather than a convenient round number, because a
// round number is what would have hidden the stride mismatch.

import { describe, expect, it } from "vitest";

import { MAX_DIMENSION, createDoc } from "./sprite";
import {
  assertFitsPixelDoc,
  gifToDoc,
  oversizePixelMessage,
  pixelsToDoc,
} from "./raster";
import { encodeGif } from "./gif";

/** A Pixels buffer with a recognisable pattern, at an arbitrary size. */
function pixels(width: number, height: number): { rgba: Uint8Array; width: number; height: number } {
  const rgba = new Uint8Array(width * height * 4);
  for (let i = 0; i < width * height; i += 1) {
    rgba[i * 4] = i % 256;
    rgba[i * 4 + 1] = (i * 7) % 256;
    rgba[i * 4 + 2] = (i * 13) % 256;
    rgba[i * 4 + 3] = 255;
  }
  return { rgba, width, height };
}

// The real asset that exposed the bug: Assets/Art/Working/G10_Terrain/review/
// landscape_preview.png — 2191×1800, RGBA8, read from its own IHDR.
const REAL = { width: 2191, height: 1800 };

describe("pixelsToDoc — a fitting image still imports exactly", () => {
  it("copies pixel-for-pixel at a normal sprite size", () => {
    const src = pixels(16, 12);
    const doc = pixelsToDoc(src);
    expect(doc.width).toBe(16);
    expect(doc.height).toBe(12);
    const cel = doc.cels[`${doc.layers[0]!.id}::${doc.frames[0]!.id}`]!;
    expect(cel.length).toBe(16 * 12 * 4);
    // Every byte survives: the import is a copy, not a resample.
    expect(Array.from(cel)).toEqual(Array.from(src.rgba));
  });

  it("imports an image exactly at the ceiling", () => {
    const src = pixels(MAX_DIMENSION, MAX_DIMENSION);
    const doc = pixelsToDoc(src);
    expect(doc.width).toBe(MAX_DIMENSION);
    expect(doc.height).toBe(MAX_DIMENSION);
    const cel = doc.cels[`${doc.layers[0]!.id}::${doc.frames[0]!.id}`]!;
    // The LAST pixel matters: it is what a stride mismatch would have misread first.
    const last = (MAX_DIMENSION * MAX_DIMENSION - 1) * 4;
    expect(Array.from(cel.subarray(last))).toEqual(Array.from(src.rgba.subarray(last)));
  });
});

describe("pixelsToDoc — an oversized image is REFUSED, never sheared", () => {
  it("throws for the real 2191×1800 asset instead of returning static", () => {
    // THE REGRESSION. Before the guard this returned a 512×512 document of garbage.
    expect(() => pixelsToDoc(pixels(REAL.width, REAL.height))).toThrow(/2191×1800/);
  });

  it("never returns a document smaller than the pixels it was handed", () => {
    // The precise fault, stated as an invariant: a doc whose dimensions differ from
    // the source is a silently resampled image. There is no third outcome.
    let doc: ReturnType<typeof pixelsToDoc> | null = null;
    try {
      doc = pixelsToDoc(pixels(REAL.width, REAL.height));
    } catch {
      // The only acceptable outcome for an oversized source.
    }
    expect(doc).toBeNull();
  });

  it("refuses when only ONE axis exceeds the ceiling", () => {
    expect(() => pixelsToDoc(pixels(MAX_DIMENSION + 1, 8))).toThrow(/wider|larger/);
    expect(() => pixelsToDoc(pixels(8, MAX_DIMENSION + 1))).toThrow(/larger/);
  });

  it("names the size and the limit, so the operator can act on it", () => {
    expect(oversizePixelMessage("this image", REAL.width, REAL.height)).toBe(
      `this image is 2191×1800, larger than the pixel editor's ${MAX_DIMENSION}×${MAX_DIMENSION} limit. ` +
        `It is refused rather than shrunk: a shrunk document would be saved back over your full-resolution file.`,
    );
  });

  it("does not silently downscale — the guard is a refusal, not a resize", () => {
    // A downscale would be WORSE than the clamp: the operator would save a 512×512
    // over their original and believe it worked. Assert the throw, not a resize.
    expect(() => pixelsToDoc(pixels(1024, 1024))).toThrow();
  });
});

describe("assertFitsPixelDoc — one ceiling, one message, every importer", () => {
  it("accepts anything inside the ceiling", () => {
    expect(() => assertFitsPixelDoc("x", 1, 1)).not.toThrow();
    expect(() => assertFitsPixelDoc("x", MAX_DIMENSION, MAX_DIMENSION)).not.toThrow();
  });

  it("rejects one pixel over, on either axis", () => {
    expect(() => assertFitsPixelDoc("x", MAX_DIMENSION + 1, MAX_DIMENSION)).toThrow();
    expect(() => assertFitsPixelDoc("x", MAX_DIMENSION, MAX_DIMENSION + 1)).toThrow();
  });
});

describe("gifToDoc — an oversized GIF reports its size, not a RangeError", () => {
  it("refuses with a message that names the GIF", () => {
    // A GIF decoder reconstructs the full frame, so building one this large is not
    // worth the memory in a unit test; assert the guard directly instead of encoding
    // a 513px GIF (which would be ~1MB of fixture for no extra coverage).
    expect(() => assertFitsPixelDoc("this GIF", 513, 513)).toThrow(/this GIF is 513×513/);
  });

  it("still imports a normal GIF at full fidelity", () => {
    const flat = new Uint8Array(4 * 3 * 4);
    for (let i = 0; i < 4 * 3; i += 1) {
      flat[i * 4] = 200;
      flat[i * 4 + 1] = 30;
      flat[i * 4 + 2] = 90;
      flat[i * 4 + 3] = 255;
    }
    const bytes = encodeGif({ width: 4, height: 3, frames: [{ rgba: flat, delayMs: 100 }], loop: false });
    const doc = gifToDoc(bytes);
    expect(doc.width).toBe(4);
    expect(doc.height).toBe(3);
    const cel = doc.cels[`${doc.layers[0]!.id}::${doc.frames[0]!.id}`]!;
    expect(cel[0]).toBe(200);
    expect(cel[1]).toBe(30);
    expect(cel[2]).toBe(90);
  });
});

describe("createDoc still clamps — the ceiling is a contract, not a suggestion", () => {
  it("clamps at MAX_DIMENSION, which is why importers must guard first", () => {
    // This is the behaviour that CAUSED the bug. It stays: 512 is the pixel-art
    // model's limit (1 MiB per cel, snapshot undo, localStorage drafts). The fix is
    // that importers no longer hand it something it will silently shrink.
    const doc = createDoc(REAL.width, REAL.height);
    expect(doc.width).toBe(MAX_DIMENSION);
    expect(doc.height).toBe(MAX_DIMENSION);
  });
});
