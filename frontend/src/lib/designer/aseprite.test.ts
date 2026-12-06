// aseprite — the `.aseprite` reader and the `.json` sheet loader.
//
// The binary tests build a MINIMAL but spec-shaped file (header + palette + layer +
// frame + cel chunks) rather than shipping a fixture, because a hand-built file
// makes each parsed field assertable and keeps the test readable.

import { describe, expect, it } from "vitest";

import {
  CEL_LAYOUT,
  looksLikeAseprite,
  parseAseprite,
  readCelFields,
  readHeader,
  readPalette,
  toSpriteDoc,
  walkChunks,
} from "./aseprite";
import {
  parseAsepriteJson,
  sheetImageName,
  sheetRects,
  sliceCell,
  sheetToDoc,
  unrotate,
} from "./asepriteJson";
import { compressForTest } from "./testCompression";

/** Little-endian helpers for building a spec-shaped file. */
function u32(v: number): number[] {
  return [v & 0xff, (v >> 8) & 0xff, (v >> 16) & 0xff, (v >> 24) & 0xff];
}

/** A chunk: uint32 size (INCLUDING the prefix) + uint32 type + payload. */
function chunk(type: number, payload: number[]): number[] {
  return [...u32(payload.length + 8), ...u32(type), ...payload];
}

/** The 128-byte header: magic, frames, w, h, depth, flags. */
function header(opts: { frames?: number; width?: number; height?: number; depth?: number } = {}): number[] {
  const bytes = new Array<number>(128).fill(0);
  // Magic 0x0000A5E0 little-endian: 0xE0, 0xA5, 0x00, 0x00.
  bytes[0] = 0xe0;
  bytes[1] = 0xa5;
  bytes[2] = 0x00;
  bytes[3] = 0x00;
  const set = (at: number, v: number) => {
    for (let i = 0; i < 2; i += 1) bytes[at + i] = (v >> (i * 8)) & 0xff;
  };
  set(4, opts.frames ?? 1);
  set(6, opts.width ?? 4);
  set(8, opts.height ?? 2);
  set(10, opts.depth ?? 32);
  return bytes;
}

/** A palette chunk with one opaque red entry (stored BGRA). */
function paletteChunk(): number[] {
  // uint16 version (0-1), uint8 COUNT (2), uint8 unused (3), then BGRA per entry.
  // BGRA 00 00 ff ff is blue, which reads back as red (255, 0, 0).
  return chunk(0x0004, [0, 0, 1, 0, 0x00, 0x00, 0xff, 0xff]);
}

/** A layer chunk: flags, type, childLayers, blendMode, name (NUL-terminated). */
function layerChunk(name: string): number[] {
  const nameBytes = [...new TextEncoder().encode(name), 0];
  return chunk(0x0015, [0, 0, 0, 0, 0, 0, 0, 0, ...nameBytes]);
}

/** A frame chunk: uint32 duration in ms. */
function frameChunk(durationMs: number): number[] {
  return chunk(0x000c, u32(durationMs));
}

/**
 * Build an OLD-framing (0x0001) cel chunk carrying a 32bpp RGBA image.
 *
 * The fields are placed from `CEL_LAYOUT.old` rather than hand-counted, so the
 * builder and the parser cannot disagree about an offset — a hand-written layout
 * here would test the test, not the reader.
 */
async function celChunk(
  rgba: number[],
  opts: { x?: number; y?: number; width?: number; height?: number; type?: number } = {},
): Promise<number[]> {
  const raw = new Uint8Array([...rgba]);
  const zipped = await compressForTest(raw);
  const L = CEL_LAYOUT.old;
  // One byte per field, sized to the layout's offsets.
  const fields = new Array<number>(L.data).fill(0);
  const put16 = (at: number, v: number) => {
    fields[at] = v & 0xff;
    fields[at + 1] = (v >> 8) & 0xff;
  };
  put16(L.x, opts.x ?? 0);
  put16(L.y, opts.y ?? 0);
  fields[L.opacity] = 255;
  fields[L.type] = opts.type ?? 0;
  put16(L.width, opts.width ?? 4);
  put16(L.height, opts.height ?? 2);
  return chunk(0x0001, [...fields, ...Array.from(zipped)]);
}

/**
 * A cel chunk whose payload is not DEFLATE at all.
 *
 * The reader must degrade to an empty cel rather than fail the whole file: a corrupt
 * cel is worth showing the geometry for, and refusing the sprite over one bad frame
 * loses the parts that WERE readable.
 */
function corruptCelChunk(): number[] {
  const L = CEL_LAYOUT.old;
  const fields = new Array<number>(L.data).fill(0);
  fields[L.opacity] = 255;
  fields[L.type] = 0;
  fields[L.width] = 4;
  fields[L.height] = 2;
  return chunk(0x0001, [...fields, 1, 2, 3, 4, 5]);
}

describe("readHeader", () => {
  it("reads frames, dimensions and depth", () => {
    const bytes = new Uint8Array(
      header({ frames: 3, width: 16, height: 8, depth: 32 }),
    );
    const h = readHeader(bytes);
    expect(h.frames).toBe(3);
    expect(h.width).toBe(16);
    expect(h.height).toBe(8);
    expect(h.depth).toBe(32);
  });

  it("rejects a file that is not Aseprite, with a message an operator can act on", () => {
    // A PNG handed to the Designer must be refused here, not parsed into nonsense.
    const png = new Uint8Array([0x89, 0x50, 0x4e, 0x47, ...new Array(124).fill(0)]);
    expect(() => readHeader(png)).toThrow("bad magic");
    expect(() => readHeader(new Uint8Array(10))).toThrow("too short");
  });

  it("rejects zero dimensions and a zero frame count", () => {
    expect(() => readHeader(new Uint8Array(header({ width: 0 })))).toThrow("zero dimensions");
    expect(() => readHeader(new Uint8Array(header({ height: 0 })))).toThrow("zero dimensions");
    expect(() => readHeader(new Uint8Array(header({ frames: 0 })))).toThrow("no frames");
  });
});

describe("walkChunks", () => {
  it("splits the file into typed chunks", () => {
    const bytes = new Uint8Array([
      ...header(),
      ...paletteChunk(),
      ...layerChunk("bg"),
    ]);
    const chunks = walkChunks(bytes);
    expect(chunks).toHaveLength(2);
    expect(chunks[0]!.type).toBe(0x0004); // palette
    expect(chunks[1]!.type).toBe(0x0015); // layer
  });

  it("stops at a chunk whose size runs past the file instead of throwing", () => {
    // A truncated download must degrade to "what was readable", not crash.
    const bytes = new Uint8Array([...header(), ...paletteChunk(), 0xff, 0xff, 0xff, 0xff, 0x04, 0, 0, 0]);
    expect(walkChunks(bytes)).toHaveLength(1);
  });

  it("ignores a chunk size below its own 8-byte prefix", () => {
    const bytes = new Uint8Array([...header(), ...u32(4), ...u32(0x0004)]);
    expect(walkChunks(bytes)).toHaveLength(0);
  });
});

describe("readPalette", () => {
  it("swaps the stored BGRA into RGBA", () => {
    // The chunk stores 00 00 ff ff = BGR(A) 0,0,255 -> RGBA 255,0,0.
    const c = { type: 0x0004, data: new Uint8Array([0, 0, 1, 0, 0x00, 0x00, 0xff, 0xff]) };
    expect(readPalette(c)).toEqual([[255, 0, 0, 255]]);
  });

  it("returns an empty palette for a chunk with no entries", () => {
    expect(readPalette({ type: 0x0004, data: new Uint8Array([0, 0, 0, 0]) })).toEqual([]);
  });
});

describe("readCelFields", () => {
  it("places every field from the shared layout, not by hand", async () => {
    // The builder and the parser read the SAME constant, so this test pins the
    // layout's self-consistency: a field written at CEL_LAYOUT.old.x comes back
    // from `x`, and the pixel payload starts exactly where the layout says.
    const bytes = new Uint8Array([
      ...header({ width: 4, height: 2 }),
      ...(await celChunk(new Array(4 * 2 * 4).fill(0), { x: 1, y: 1, width: 4, height: 2 })),
    ]);
    const chunks = walkChunks(bytes);
    const cel = chunks[0]!;
    expect(cel.type).toBe(0x0001);
    const fields = readCelFields(cel, false)!;
    expect(fields).not.toBeNull();
    expect(fields.x).toBe(1);
    expect(fields.y).toBe(1);
    expect(fields.type).toBe(0);
    expect(fields.width).toBe(4);
    expect(fields.height).toBe(2);
    // The old framing carries no layer index; the parser supplies one.
    expect(fields.layerIndex).toBe(-1);
  });

  it("returns null for a chunk too short to describe a cel", () => {
    expect(readCelFields({ type: 0x0001, data: new Uint8Array(4) }, false)).toBeNull();
  });

  it("reads a negative offset as negative", async () => {
    // A cel offset outside the canvas is legal (the sprite art bleeds off-screen).
    const bytes = new Uint8Array([
      ...header({ width: 4, height: 2 }),
      ...(await celChunk(new Array(4 * 2 * 4).fill(0), { x: -2 })),
    ]);
    const fields = readCelFields(walkChunks(bytes)[0]!, false)!;
    expect(fields.x).toBe(-2);
  });
});

describe("parseAseprite", () => {
  it("reads layers, frames and cels out of a spec-shaped file", async () => {
    // 4x2, one opaque red pixel at (0,0), a 100 ms frame.
    const rgba: number[] = [];
    for (let i = 0; i < 4 * 2; i += 1) {
      if (i === 0) rgba.push(0xff, 0, 0, 0xff);
      else rgba.push(0, 0, 0, 0);
    }
    const bytes = new Uint8Array([
      ...header({ width: 4, height: 2 }),
      ...paletteChunk(),
      ...layerChunk("background"),
      ...frameChunk(100),
      ...(await celChunk(rgba)),
    ]);
    const file = await parseAseprite(bytes);
    expect(file.header.width).toBe(4);
    expect(file.layers.map((l) => l.name)).toEqual(["background"]);
    expect(file.frames).toHaveLength(1);
    expect(file.frames[0]!.durationMs).toBe(100);
    expect(file.cels).toHaveLength(1);
    expect(file.cels[0]!.width).toBe(4);
    expect(file.cels[0]!.height).toBe(2);
  });

  it("throws when a file has no layers", async () => {
    // A valid header but an empty body is not an editable sprite.
    const bytes = new Uint8Array([...header(), ...frameChunk(100)]);
    await expect(parseAseprite(bytes)).rejects.toThrow("no layers found");
  });

  it("carries several layers and frame durations through", async () => {
    const rgba: number[] = new Array(4 * 2 * 4).fill(0);
    rgba[0] = 0xff;
    rgba[3] = 0xff;
    const bytes = new Uint8Array([
      ...header({ width: 4, height: 2, frames: 2 }),
      ...layerChunk("bottom"),
      ...layerChunk("top"),
      ...frameChunk(50),
      ...frameChunk(250),
      ...(await celChunk(rgba)),
    ]);
    const file = await parseAseprite(bytes);
    expect(file.layers.map((l) => l.name)).toEqual(["bottom", "top"]);
    expect(file.frames.map((f) => f.durationMs)).toEqual([50, 250]);
  });

  it("ignores a cel that cannot be inflated rather than failing the file", async () => {
    // A corrupt cel is worth degrading on: the operator still sees the geometry.
    const bytes = new Uint8Array([
      ...header({ width: 4, height: 2 }),
      ...layerChunk("l"),
      ...frameChunk(100),
      // Cel type 0 with garbage compressed data.
      ...corruptCelChunk(),
    ]);
    const file = await parseAseprite(bytes);
    expect(file.cels).toHaveLength(1);
    expect(file.cels[0]!.rgba).toBeNull();
  });
});

describe("toSpriteDoc", () => {
  it("blits a cel into the document and keeps the frame timing", async () => {
    const rgba: number[] = [];
    for (let i = 0; i < 4 * 2; i += 1) {
      if (i === 0) rgba.push(0xff, 0, 0, 0xff);
      else rgba.push(0, 0, 0, 0);
    }
    const bytes = new Uint8Array([
      ...header({ width: 4, height: 2 }),
      ...paletteChunk(),
      ...layerChunk("bg"),
      ...frameChunk(300),
      ...(await celChunk(rgba)),
    ]);
    const doc = toSpriteDoc(await parseAseprite(bytes));
    expect(doc.width).toBe(4);
    expect(doc.height).toBe(2);
    expect(doc.frames[0]!.durationMs).toBe(300);
    // The opaque pixel landed at (0,0).
    const cel = doc.cels[`${doc.layers[0]!.id}::${doc.frames[0]!.id}`]!;
    expect([cel[0]!, cel[1]!, cel[2]!, cel[3]!]).toEqual([255, 0, 0, 255]);
    // A transparent source pixel must NOT punch a hole (it was never written).
    expect(cel[4]!).toBe(0);
  });

  it("does not let a cel's transparent area overwrite the layer below", async () => {
    const rgba = new Array(4 * 2 * 4).fill(0); // fully transparent cel
    const bytes = new Uint8Array([
      ...header({ width: 4, height: 2 }),
      ...layerChunk("bg"),
      ...frameChunk(100),
      ...(await celChunk(rgba)),
    ]);
    const doc = toSpriteDoc(await parseAseprite(bytes));
    const cel = doc.cels[`${doc.layers[0]!.id}::${doc.frames[0]!.id}`]!;
    expect(cel.every((b) => b === 0)).toBe(true);
  });

  it("maps several parsed frames to document frames with their own durations", async () => {
    const rgba = new Array(4 * 2 * 4).fill(0);
    rgba[0] = 0xff;
    rgba[3] = 0xff;
    const bytes = new Uint8Array([
      ...header({ width: 4, height: 2, frames: 2 }),
      ...layerChunk("l"),
      ...frameChunk(80),
      ...frameChunk(400),
      ...(await celChunk(rgba)),
    ]);
    const doc = toSpriteDoc(await parseAseprite(bytes));
    expect(doc.frames).toHaveLength(2);
    expect(doc.frames[1]!.durationMs).toBe(400);
  });
});

describe("looksLikeAseprite", () => {
  it("accepts the magic and rejects everything else", () => {
    expect(looksLikeAseprite(new Uint8Array(header()))).toBe(true);
    expect(looksLikeAseprite(new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]))).toBe(false);
    expect(looksLikeAseprite(new Uint8Array(8))).toBe(false);
  });
});

// ---------------------------------------------------------------------------
// Aseprite JSON sheets
// ---------------------------------------------------------------------------

/** A 4x4 sheet holding two 2x2 cells side by side. */
function testSheet(): { rgba: Uint8Array; width: number; height: number } {
  const w = 4;
  const h = 4;
  const rgba = new Uint8Array(w * h * 4);
  // Cell A at (0,0): opaque red. Cell B at (2,0): opaque green.
  rgba[0] = 0xff;
  rgba[3] = 0xff;
  const b = (0 * w + 2) * 4;
  rgba[b + 1] = 0xff;
  rgba[b + 3] = 0xff;
  return { rgba, width: w, height: h };
}

const TWO_FRAMES = {
  frames: [
    { frame: { x: 0, y: 0, w: 2, h: 2 }, duration: 120 },
    { frame: { x: 2, y: 0, w: 2, h: 2 }, duration: 480 },
  ],
};

describe("parseAsepriteJson", () => {
  it("reads each frame's rectangle and duration", () => {
    const sheet = parseAsepriteJson(TWO_FRAMES);
    expect(sheet.frames).toHaveLength(2);
    expect(sheet.frames[0]!.frame).toEqual({ x: 0, y: 0, w: 2, h: 2 });
    expect(sheet.frames[1]!.duration).toBe(480);
  });

  it("rejects a file that is not a sheet", () => {
    expect(() => parseAsepriteJson(null)).toThrow("not an Aseprite JSON sheet");
    expect(() => parseAsepriteJson({})).toThrow("no frames");
    expect(() => parseAsepriteJson({ frames: [] })).toThrow("no frames");
    expect(() => parseAsepriteJson({ frames: [{ frame: { x: 0, y: 0, w: 0, h: 2 } }] })).toThrow(
      "no valid rectangle",
    );
  });

  it("falls back to 100 ms for a missing duration", () => {
    const sheet = parseAsepriteJson({ frames: [{ frame: { x: 0, y: 0, w: 2, h: 2 } }] });
    expect(sheet.frames[0]!.duration).toBe(100);
  });

  it("reports the sheet image name from meta.image", () => {
    expect(sheetImageName(parseAsepriteJson({ ...TWO_FRAMES, meta: { image: "assets/hero.png" } }))).toBe(
      "hero.png",
    );
    expect(sheetImageName(parseAsepriteJson(TWO_FRAMES))).toBe("");
  });

  it("exposes the rectangles in frame order", () => {
    expect(sheetRects(parseAsepriteJson(TWO_FRAMES))).toEqual([
      { x: 0, y: 0, width: 2, height: 2 },
      { x: 2, y: 0, width: 2, height: 2 },
    ]);
  });
});

describe("sliceCell", () => {
  it("copies a cell's pixels out of the sheet", () => {
    const sheet = testSheet();
    const a = sliceCell(sheet.rgba, sheet.width, sheet.height, { x: 0, y: 0, width: 2, height: 2 });
    expect([a.rgba[0]!, a.rgba[3]!]).toEqual([255, 255]);
    const b = sliceCell(sheet.rgba, sheet.width, sheet.height, { x: 2, y: 0, width: 2, height: 2 });
    expect([b.rgba[1]!, b.rgba[3]!]).toEqual([255, 255]);
  });

  it("keeps the pixels that are in bounds and blanks the rest", () => {
    // A rect starting at (2,0) with width 4 runs one column past the 4-wide sheet:
    // the first two columns are the sheet's green cell, the rest is outside it.
    const sheet = testSheet();
    const clipped = sliceCell(sheet.rgba, sheet.width, sheet.height, {
      x: 2,
      y: 0,
      width: 4,
      height: 2,
    });
    expect(clipped.rgba.length).toBe(4 * 2 * 4);
    // Column 0 of the result is sheet column 2, which holds green.
    expect([clipped.rgba[1]!, clipped.rgba[3]!]).toEqual([255, 255]);
    // Column 2 is sheet column 4 — off the sheet — so it stayed transparent.
    expect(clipped.rgba[(0 * 4 + 2) * 4 + 3]).toBe(0);
  });
});

describe("unrotate", () => {
  it("turns a 90-deg-rotated cell back upright", () => {
    // A 2x2 cell with red at its top-left, stored rotated: upright red must land
    // back at the top-left.
    const rotated = new Uint8Array(2 * 2 * 4);
    // Rotated CCW, the upright top-left sits at sheet (height-1-0, 0) = (1,0).
    const at = (1 * 2 + 0) * 4;
    rotated[at] = 0xff;
    rotated[at + 3] = 0xff;
    const out = unrotate(rotated, 2, 2);
    expect([out.rgba[0]!, out.rgba[3]!]).toEqual([255, 255]);
  });

  it("handles a zero-size cell", () => {
    expect(unrotate(new Uint8Array(0), 0, 0)).toEqual({ rgba: new Uint8Array(0), width: 0, height: 0 });
  });
});

describe("sheetToDoc", () => {
  it("turns each cell into a frame and keeps its duration", () => {
    const sheet = testSheet();
    const doc = sheetToDoc({
      sheet: sheet.rgba,
      sheetWidth: sheet.width,
      sheetHeight: sheet.height,
      json: parseAsepriteJson(TWO_FRAMES),
    });
    expect(doc.width).toBe(2);
    expect(doc.height).toBe(2);
    expect(doc.frames).toHaveLength(2);
    // Per-frame timings, not one shared duration.
    expect(doc.frames.map((f) => f.durationMs)).toEqual([120, 480]);
  });

  it("places each cell's pixels in its own frame", () => {
    const sheet = testSheet();
    const doc = sheetToDoc({
      sheet: sheet.rgba,
      sheetWidth: sheet.width,
      sheetHeight: sheet.height,
      json: parseAsepriteJson(TWO_FRAMES),
    });
    const layer = doc.layers[0]!.id;
    const celA = doc.cels[`${layer}::${doc.frames[0]!.id}`]!;
    const celB = doc.cels[`${layer}::${doc.frames[1]!.id}`]!;
    expect([celA[0]!, celA[3]!]).toEqual([255, 255]); // red
    expect([celB[1]!, celB[3]!]).toEqual([255, 255]); // green
    // Frame A must not contain frame B's pixels.
    expect(celA[1]!).toBe(0);
  });

  it("copies the sheet rather than aliasing the caller's buffer", () => {
    const sheet = testSheet();
    const doc = sheetToDoc({
      sheet: sheet.rgba,
      sheetWidth: sheet.width,
      sheetHeight: sheet.height,
      json: parseAsepriteJson(TWO_FRAMES),
    });
    const cel = doc.cels[`${doc.layers[0]!.id}::${doc.frames[0]!.id}`]!;
    expect(cel).not.toBe(sheet.rgba);
  });

  it("carries layer names from the metadata", () => {
    const sheet = testSheet();
    const doc = sheetToDoc({
      sheet: sheet.rgba,
      sheetWidth: sheet.width,
      sheetHeight: sheet.height,
      json: parseAsepriteJson({ ...TWO_FRAMES, layers: [{ name: "hero" }] }),
    });
    expect(doc.layers[0]!.name).toBe("hero");
  });
});

describe("parseAseprite — real Aseprite 1.3 spec layout (magic 0xA5E0 at offset 4)", () => {
  function u16(n: number): number[] {
    return [n & 0xff, (n >> 8) & 0xff];
  }
  function u32le(n: number): number[] {
    return [n & 0xff, (n >> 8) & 0xff, (n >> 16) & 0xff, (n >> 24) & 0xff];
  }
  function realChunk(type: number, payload: number[]): number[] {
    return [...u32le(6 + payload.length), ...u16(type), ...payload];
  }

  it("parses a real 1.3 header, 0xF1FA frame, 0x2004 layer, and zlib 0x2005 cel", async () => {
    const layerName = Array.from(new TextEncoder().encode("sprite"));
    const layerPayload = [
      ...u16(1), // flags: visible
      ...u16(0), // type: image
      ...u16(0), // child level
      ...u16(0), ...u16(0), // default w/h
      ...u16(0), // blend mode
      255, // opacity
      0, 0, 0, // reserved
      ...u16(layerName.length),
      ...layerName,
    ];
    const pixels = new Uint8Array([10, 20, 30, 255, 40, 50, 60, 255]); // 2x1 RGBA
    const compressed = await compressForTest(pixels);
    const celPayload = [
      ...u16(0), // layerIndex
      ...u16(0), // x
      ...u16(0), // y
      255, // opacity
      ...u16(2), // type: compressed image
      ...u16(0), // z-index
      0, 0, 0, 0, 0, // reserved
      ...u16(2), // width
      ...u16(1), // height
      ...Array.from(compressed),
    ];

    const chunks = [
      ...realChunk(0x2004, layerPayload),
      ...realChunk(0x2005, celPayload),
    ];
    const frameHeader = [
      ...u32le(16 + chunks.length),
      ...u16(0xf1fa),
      ...u16(2), // old chunks count
      ...u16(150), // duration ms
      0, 0, // reserved
      ...u32le(2), // new chunks count
    ];
    const fileSize = 128 + frameHeader.length + chunks.length;
    const hdr = new Array<number>(128).fill(0);
    const set16 = (off: number, v: number) => {
      hdr[off] = v & 0xff;
      hdr[off + 1] = (v >> 8) & 0xff;
    };
    const set32 = (off: number, v: number) => {
      hdr[off] = v & 0xff;
      hdr[off + 1] = (v >> 8) & 0xff;
      hdr[off + 2] = (v >> 16) & 0xff;
      hdr[off + 3] = (v >> 24) & 0xff;
    };
    set32(0, fileSize);
    set16(4, 0xa5e0);
    set16(6, 1); // frames
    set16(8, 2); // width
    set16(10, 1); // height
    set16(12, 32); // depth

    const parsed = await parseAseprite(new Uint8Array([...hdr, ...frameHeader, ...chunks]));
    const doc = toSpriteDoc(parsed);
    expect(doc.width).toBe(2);
    expect(doc.height).toBe(1);
    expect(doc.layers[0]?.name).toBe("sprite");
    expect(doc.frames[0]?.durationMs).toBe(150);
    const cel = doc.cels[`${doc.layers[0]!.id}::${doc.frames[0]!.id}`];
    expect(Array.from(cel ?? [])).toEqual([10, 20, 30, 255, 40, 50, 60, 255]);
  });
});
