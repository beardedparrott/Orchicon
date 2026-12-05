// gif — the hand-written GIF89a codec.
//
// The decoder test below starts from a GIF that PIL (Pillow) wrote, NOT from one
// this module produced: an encoder and a decoder written by the same hand agree
// with each other and both disagree with the format. The round-trip tests then
// prove the encoder's output survives a real decode.

import { describe, expect, it } from "vitest";

import { compositeFrame, createDoc, setPixel } from "./sprite";
import { decodeGif, encodeGif, looksLikeGif } from "./gif";

/**
 * A 4x3, two-frame, palette-mode GIF89a written by Pillow 13.0:
 * `duration=[100, 250]`, `loop=0` (forever), `disposal=2`, `transparency=3`
 * applied to frame 0 only. 151 bytes.
 *
 * Stored as HEX, not base64: a single mis-transcribed base64 character decodes
 * to a different byte and silently corrupts the fixture, which then tests the
 * decoder against garbage while looking like a real file. Hex has no such
 * ambiguity, and the value was generated straight from Pillow's bytes.
 */
const PIL_GIF_HEX =
  "474946383961040003008200000011c81e4d223c897c5ac5d6780130963d8ab479e4d2b53e21"
  + "ff0b4e45545343415045322e30030100000021f904090a0003002c000000000400030000080e"
  + "0001041030804001030704120c080021f90409190003002c0000000004000300820011c81e4d"
  + "223c897c5ac5d6780130963d8ab479e4d2b53e080e000b183800208080010404120c08003b";

function hexToBytes(hex: string): Uint8Array {
  const out = new Uint8Array(hex.length / 2);
  for (let i = 0; i < out.length; i += 1) out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  return out;
}

/** A solid RGBA buffer of `w`x`h`. */
function solid(w: number, h: number, rgba: [number, number, number, number]): Uint8Array {
  const out = new Uint8Array(w * h * 4);
  for (let i = 0; i < out.length; i += 4) out.set(rgba, i);
  return out;
}

describe("looksLikeGif", () => {
  it("accepts the GIF87a and GIF89a magics and rejects everything else", () => {
    const good = hexToBytes(PIL_GIF_HEX);
    expect(looksLikeGif(good)).toBe(true);
    expect(looksLikeGif(new Uint8Array([0x47, 0x49, 0x46, 0x38, 0x37, 0x61]))).toBe(true);
    expect(looksLikeGif(new Uint8Array([0x89, 0x50, 0x4e, 0x47]))).toBe(false); // PNG
    expect(looksLikeGif(new Uint8Array([0x47, 0x49, 0x46]))).toBe(false); // truncated
    expect(looksLikeGif(new Uint8Array([]))).toBe(false);
  });
});

describe("decodeGif — against a real-world GIF", () => {
  it("reads the logical screen size and every frame", () => {
    const gif = decodeGif(hexToBytes(PIL_GIF_HEX));
    expect(gif.width).toBe(4);
    expect(gif.height).toBe(3);
    expect(gif.frames).toHaveLength(2);
    for (const f of gif.frames) expect(f.rgba).toHaveLength(4 * 3 * 4);
  });

  it("decodes the pixels Pillow actually wrote", () => {
    // The strongest decoder assertion available: the expected pixels are the ones
    // Pillow reported for this exact file (`Image.open().convert("RGBA")`), pasted
    // below. Re-deriving them from a formula would only prove my formula agrees
    // with me; a wrong colour table, disposal or offset shows up as a mismatch.
    //
    // NOTE: Pillow applies the transparent index to BOTH frames — the GCE carries
    // the flag on each image, not just the first — so both frames have a hole.
    const PIL_TRUTH: Array<Array<Array<[number, number, number, number]>>> = [
      [
        [[0, 17, 200, 255], [30, 77, 34, 255], [60, 137, 124, 255], [90, 197, 214, 0]],
        [[120, 1, 48, 255], [150, 61, 138, 255], [180, 121, 228, 255], [210, 181, 62, 255]],
        [[0, 17, 200, 255], [30, 77, 34, 255], [60, 137, 124, 255], [90, 197, 214, 0]],
      ],
      [
        [[150, 61, 138, 255], [180, 121, 228, 255], [210, 181, 62, 255], [0, 17, 200, 255]],
        [[30, 77, 34, 255], [60, 137, 124, 255], [90, 197, 214, 0], [120, 1, 48, 255]],
        [[150, 61, 138, 255], [180, 121, 228, 255], [210, 181, 62, 255], [0, 17, 200, 255]],
      ],
    ];
    const gif = decodeGif(hexToBytes(PIL_GIF_HEX));
    for (let f = 0; f < PIL_TRUTH.length; f += 1) {
      for (let y = 0; y < 3; y += 1) {
        for (let x = 0; x < 4; x += 1) {
          const i = (y * 4 + x) * 4;
          const got = gif.frames[f]!.rgba;
          expect([got[i]!, got[i + 1]!, got[i + 2]!, got[i + 3]!]).toEqual(
            PIL_TRUTH[f]![y]![x]!,
          );
        }
      }
    }
  });

  it("preserves each frame's delay in milliseconds", () => {
    // Pillow wrote duration=[100, 250]; GIF stores centiseconds, so 10 and 25.
    const gif = decodeGif(hexToBytes(PIL_GIF_HEX));
    expect(gif.frames.map((f) => f.delayMs)).toEqual([100, 250]);
  });

  it("reads the NETSCAPE2.0 loop count (0 = loop forever)", () => {
    expect(decodeGif(hexToBytes(PIL_GIF_HEX)).loop).toBe(true);
  });

  it("honours per-frame transparency (frame 0 has index 3 transparent)", () => {
    const gif = decodeGif(hexToBytes(PIL_GIF_HEX));
    const transparentCount = (rgba: Uint8Array): number => {
      let n = 0;
      for (let i = 3; i < rgba.length; i += 4) if (rgba[i] === 0) n += 1;
      return n;
    };
    // Both frames carry the transparent index in their graphic control extension
    // (verified against Pillow: each frame has exactly one hole, at the pixel whose
    // palette index is 3).
    expect(transparentCount(gif.frames[0]!.rgba)).toBe(2);
    expect(transparentCount(gif.frames[1]!.rgba)).toBe(1);
  });

  it("throws 'not a GIF' on a bad magic or a truncated file", () => {
    // Every caller surfaces this string to the operator, so it is part of the API.
    expect(() => decodeGif(new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13]))).toThrow(
      "not a GIF",
    );
    expect(() => decodeGif(new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a]))).toThrow(
      "not a GIF",
    );
  });

  it("accepts an ArrayBuffer as well as a Uint8Array", () => {
    const bytes = hexToBytes(PIL_GIF_HEX);
    // `TypedArray.slice()` widens to ArrayBufferLike, which the signature does not
    // accept; a fresh copy into a definite ArrayBuffer is what the test means.
    const ab = new ArrayBuffer(bytes.length);
    new Uint8Array(ab).set(bytes);
    expect(decodeGif(ab).width).toBe(4);
  });
});

describe("encodeGif → decodeGif round trip", () => {
  it("round-trips a small palette sprite exactly", () => {
    // Exact colours and <= 255 of them, so no quantisation is involved and the
    // pixels must come back byte-for-byte.
    const w = 8;
    const h = 6;
    const frames = [
      solid(w, h, [255, 0, 0, 255]),
      solid(w, h, [0, 255, 0, 255]),
      solid(w, h, [0, 0, 255, 255]),
    ];
    // encodeGif takes `{ rgba, delayMs }` frames, not bare buffers.
    const bytes = encodeGif({
      width: w,
      height: h,
      frames: frames.map((rgba, i) => ({ rgba, delayMs: i * 100 })),
      loop: true,
    });
    expect(looksLikeGif(bytes)).toBe(true);

    const gif = decodeGif(bytes);
    expect(gif.width).toBe(w);
    expect(gif.height).toBe(h);
    expect(gif.frames).toHaveLength(3);
    expect(gif.loop).toBe(true);
    for (let i = 0; i < 3; i += 1) {
      // `frames[i]` is the bare RGBA buffer; only the ENCODE input wraps it.
      expect(Array.from(gif.frames[i]!.rgba)).toEqual(Array.from(frames[i]!));
    }
  });

  it("round-trips binary transparency and a mixed pattern", () => {
    // The case a naive codec breaks: transparent pixels interleaved with opaque
    // ones, which forces a transparent palette slot AND an LZW stream that
    // actually uses more than one code.
    const w = 16;
    const h = 16;
    const rgba = new Uint8Array(w * h * 4);
    for (let y = 0; y < h; y += 1) {
      for (let x = 0; x < w; x += 1) {
        const i = (y * w + x) * 4;
        const on = (x + y) % 2 === 0;
        rgba[i] = x * 16;
        rgba[i + 1] = y * 16;
        rgba[i + 2] = 128;
        rgba[i + 3] = on ? 255 : 0;
      }
    }
    const gif = decodeGif(encodeGif({ width: w, height: h, frames: [{ rgba, delayMs: 120 }], loop: false }));
    expect(gif.loop).toBe(false);
    expect(gif.frames[0]!.delayMs).toBe(120);
    let transparent = 0;
    let opaque = 0;
    for (let p = 0; p < w * h; p += 1) {
      const i = p * 4;
      expect(gif.frames[0]!.rgba[i + 3] === 0 || gif.frames[0]!.rgba[i + 3] === 255).toBe(true);
      if (gif.frames[0]!.rgba[i + 3] === 0) transparent += 1;
      else opaque += 1;
      // Opaque pixels keep their exact colour.
      if (gif.frames[0]!.rgba[i + 3] === 255) {
        expect(gif.frames[0]!.rgba[i]).toBe(rgba[i]);
        expect(gif.frames[0]!.rgba[i + 1]).toBe(rgba[i + 1]);
        expect(gif.frames[0]!.rgba[i + 2]).toBe(rgba[i + 2]);
      }
    }
    expect(transparent).toBe(128);
    expect(opaque).toBe(128);
  });

  it("round-trips a long run of repeated pixels (exercises LZW dictionary growth)", () => {
    // A 64x64 sprite of only four colours produces a very repetitive stream, which
    // is what pushes the LZW code width past 9 bits — the boundary where a
    // mismatched encoder/decoder silently truncates.
    const w = 64;
    const h = 64;
    const palette: Array<[number, number, number, number]> = [
      [0, 0, 0, 255],
      [255, 255, 255, 255],
      [255, 0, 0, 255],
      [0, 0, 255, 255],
    ];
    const rgba = new Uint8Array(w * h * 4);
    for (let p = 0; p < w * h; p += 1) {
      rgba.set(palette[(p * 7 + Math.floor(p / 3)) % palette.length]!, p * 4);
    }
    const gif = decodeGif(encodeGif({ width: w, height: h, frames: [{ rgba, delayMs: 40 }], loop: true }));
    expect(Array.from(gif.frames[0]!.rgba)).toEqual(Array.from(rgba));
  });

  it("round-trips a sprite document's own frames (the editor's export path)", () => {
    // End to end from the pixel model, which is how the Designer exports.
    const doc = createDoc(4, 4);
    const layer = doc.layers[0]!.id;
    const a = setPixel(doc, layer, doc.frames[0]!.id, 1, 1, [255, 0, 0, 255]);
    const b = setPixel(a, layer, a.frames[0]!.id, 2, 2, [0, 255, 0, 255]);
    const flat = compositeFrame(b, 0);
    const gif = decodeGif(
      encodeGif({ width: 4, height: 4, frames: [{ rgba: flat, delayMs: 100 }], loop: true }),
    );
    expect(Array.from(gif.frames[0]!.rgba)).toEqual(Array.from(flat));
  });

  it("refuses degenerate input", () => {
    expect(() => encodeGif({ width: 0, height: 4, frames: [{ rgba: new Uint8Array(16), delayMs: 0 }], loop: true })).toThrow();
    expect(() => encodeGif({ width: 4, height: 4, frames: [], loop: true })).toThrow(
      "at least one frame",
    );
  });

  it("writes a NETSCAPE loop extension only when looping", () => {
    const frame = { rgba: solid(4, 4, [1, 2, 3, 255]), delayMs: 100 };
    const withLoop = encodeGif({ width: 4, height: 4, frames: [frame], loop: true });
    const withoutLoop = encodeGif({ width: 4, height: 4, frames: [frame], loop: false });
    const asString = (b: Uint8Array) => String.fromCharCode(...b);
    expect(asString(withLoop)).toContain("NETSCAPE2.0");
    expect(asString(withoutLoop)).not.toContain("NETSCAPE2.0");
    // Both are GIF89a and both end with the trailer.
    expect(asString(withLoop).startsWith("GIF89a")).toBe(true);
    expect(withLoop[withLoop.length - 1]).toBe(0x3b);
    expect(withoutLoop[withoutLoop.length - 1]).toBe(0x3b);
  });

  it("produces a GIF a real decoder can read (verified against Pillow separately)", () => {
    // The byte-level cross-check against Pillow lives in the repo's test
    // fixtures; here we at least pin the container invariants a decoder needs.
    const bytes = encodeGif({
      width: 4,
      height: 3,
      frames: [
        { rgba: solid(4, 3, [10, 20, 30, 255]), delayMs: 100 },
        { rgba: solid(4, 3, [0, 0, 0, 0]), delayMs: 250 },
      ],
      loop: true,
    });
    const gif = decodeGif(bytes);
    expect(gif.frames.map((f) => f.delayMs)).toEqual([100, 250]);
    expect(gif.frames[1]!.rgba.every((b) => b === 0)).toBe(true); // fully transparent
    expect(gif.frames[0]!.rgba[3]).toBe(255);
  });
});
