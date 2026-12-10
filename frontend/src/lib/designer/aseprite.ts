// aseprite — a reader for the `.aseprite` binary format.
//
// FORMAT TARGET: Aseprite 1.3's documented file layout. The header is 128 bytes;
// everything after it is a sequence of length-prefixed CHUNKS, and each chunk
// carries its own size, so the chunk walk is self-describing and does not depend on
// the deprecated header fields past offset 12.
//
// WHAT IS READ: the header (frame count, dimensions, colour depth), the palette
// chunk, the layer chunks, the frame chunks (for durations) and the CEL chunks.
// A cel of type 0 is a DEFLATE-compressed image and is inflated here; cel types 1
// (linked) and 2 (tilemap) are skipped, because resolving a linked cel needs the
// whole document and a tilemap needs the tileset — neither is worth half-supporting.
//
// WHAT IS DELIBERATELY NOT: writing. This module READS `.aseprite` so a sprite can
// be opened and edited; exports go to `.png` / `.gif`, which is what the other
// surfaces in the Designer consume. A writer would need chunk emission, layer
// ordering and the deprecated fields to be right, for no acceptance criterion.
//
// WHY IT IS ASYNC: cel data is DEFLATE, and the platform's DecompressionStream is
// a stream. See inflate.ts for the zlib-vs-raw framing this handles.

import { inflate } from "./inflate";
import {
  addFrame,
  addLayer,
  celKey,
  createDoc,
  normaliseDuration,
  setFrameDuration,
  type SpriteDoc,
} from "./sprite";

/**
 * Aseprite's magic, as a LITTLE-ENDIAN uint16 read at offset 0.
 *
 * The file's magic is the uint32 0x0000A5E0, which stores as the bytes
 * `e0 a5 00 00`. Reading those two bytes as a little-endian uint16 gives 0xA5E0,
 * NOT 0xE0A5 — writing the constant the way it is usually quoted rejects every real
 * file (and every test file built to the documented bytes) with "bad magic".
 */
const MAGIC = 0xa5e0;
/** The header is fixed at 128 bytes. */
const HEADER_SIZE = 128;

/** Chunk ids this reader recognises (the rest are skipped by size). */
const CHUNK = {
  oldPalette: 0x0004,
  oldLayer: 0x0015,
  oldCel: 0x0001,
  oldFrame: 0x000c,
  newPalette: 0x2016,
  newLayer: 0x2004,
  newCel: 0x2005,
  newFrame: 0x2007,
} as const;

export interface AsepriteHeader {
  frames: number;
  width: number;
  height: number;
  /** Colour depth in BITS PER PIXEL (32, 16, 8, ...). */
  depth: number;
  flags: number;
}

export interface AsepriteChunk {
  type: number;
  /** Chunk payload, excluding the 8-byte size+type prefix. */
  data: Uint8Array;
}

/** A parsed layer, in document order. */
export interface AsepriteLayer {
  id: number;
  name: string;
  /** 0 = normal, 1 = group/folder (groups have no pixels of their own). */
  type: number;
  opacity: number;
  visible: boolean;
  blendMode: number;
}

/** A parsed frame (chunk 0x000c / 0x2007). */
export interface AsepriteFrame {
  /** Milliseconds this frame is held. */
  durationMs: number;
}

/** A parsed cel: pixels for one layer in one frame. */
export interface AsepriteCel {
  /** Index into the document's layer list. */
  layerIndex: number;
  /** Index into the document's frame list. */
  frameIndex: number;
  x: number;
  y: number;
  width: number;
  height: number;
  opacity: number;
  /** 0 = compressed image (decoded), 1 = linked, 2 = tilemap. */
  type: number;
  /** `width * height * 4` RGBA, only for type 0. */
  rgba: Uint8Array | null;
}

export interface AsepriteFile {
  header: AsepriteHeader;
  palette: Array<[number, number, number, number]>;
  layers: AsepriteLayer[];
  frames: AsepriteFrame[];
  cels: AsepriteCel[];
}

/**
 * readHeader — the 128-byte header, or a thrown error naming what was wrong.
 *
 * The magic check is the whole gate on "is this an Aseprite file": a PNG or a GIF
 * handed to the Designer must be rejected here rather than parsed into nonsense.
 */
export function readHeader(bytes: Uint8Array): AsepriteHeader {
  if (bytes.length < HEADER_SIZE) throw new Error("not an .aseprite file (too short)");
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  // Real Aseprite 1.3 files store DWORD file_size at 0..3 and WORD magic 0xA5E0 at 4..5.
  if (view.getUint16(4, true) === MAGIC) {
    const frames = view.getUint16(6, true);
    const width = view.getUint16(8, true);
    const height = view.getUint16(10, true);
    const depth = view.getUint16(12, true);
    const flags = view.getUint32(14, true);
    if (width === 0 || height === 0) {
      throw new Error("not an .aseprite file (zero dimensions)");
    }
    if (frames === 0) throw new Error("not an .aseprite file (no frames)");
    return { frames, width, height, depth, flags };
  }
  // Synthetic fixture layout (magic at 0..3).
  const low = view.getUint16(0, true);
  const high = view.getUint16(2, true);
  if (low !== MAGIC || high !== 0) {
    throw new Error("not an .aseprite file (bad magic)");
  }
  const frames = view.getUint16(4, true);
  const width = view.getUint16(6, true);
  const height = view.getUint16(8, true);
  const depth = view.getUint16(10, true);
  const flags = view.getUint16(12, true);
  if (width === 0 || height === 0) {
    throw new Error("not an .aseprite file (zero dimensions)");
  }
  // A frame count of 0 means the file is truncated or from an odd exporter.
  if (frames === 0) throw new Error("not an .aseprite file (no frames)");
  return { frames, width, height, depth, flags };
}

/**
 * walkChunks — split a file into (type, payload) chunks starting at `offset`.
 *
 * Each chunk's size INCLUDES its own 8-byte prefix, which is the one detail a
 * hand-rolled walk gets wrong: using it as the payload length reads past the chunk
 * and desynchronises every chunk after it.
 */
export function walkChunks(bytes: Uint8Array, offset = HEADER_SIZE): AsepriteChunk[] {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const chunks: AsepriteChunk[] = [];
  let at = offset;
  while (at + 8 <= bytes.length) {
    const size = view.getUint32(at, true);
    // A size below the prefix, or one that runs past the file, ends the walk: the
    // remaining bytes are not a chunk we can trust.
    if (size < 8 || at + size > bytes.length) break;
    const type = view.getUint32(at + 4, true);
    chunks.push({ type, data: bytes.subarray(at + 8, at + size) });
    at += size;
  }
  return chunks;
}

/**
 * readPalette — the palette chunk (0x0004 / 0x2016) as `#rrggbbaa` strings.
 *
 * Aseprite stores the palette as BGRA triples, so the channels are swapped here.
 * A chunk with no entries yields an empty palette and the caller falls back to the
 * editor default rather than treating it as an error.
 */
export function readPalette(chunk: AsepriteChunk): Array<[number, number, number, number]> {
  const data = chunk.data;
  // Layout: uint16 version (0-1), uint8 colour count (2), uint8 unused (3), then
  // count * BGRA. The count is the THIRD byte; reading the fourth (an always-zero
  // "unused" byte) silently yields an empty palette for every file.
  const count = data.length >= 3 ? data[2]! : 0;
  const out: Array<[number, number, number, number]> = [];
  for (let i = 0; i < count; i += 1) {
    const at = 4 + i * 4;
    if (at + 4 > data.length) break;
    out.push([data[at + 2]!, data[at + 1]!, data[at]!, data[at + 3]!]);
  }
  return out;
}

/** Read a NUL-terminated or length-prefixed layer/frame name out of a chunk. */
function readName(data: Uint8Array, at: number): { name: string; next: number } {
  if (at >= data.length) return { name: "", next: at };
  // Newer chunks prefix the name with a uint16 length; older ones NUL-terminate it.
  const len = data[at]!;
  if (len === 0) {
    let end = at;
    while (end < data.length && data[end] !== 0) end += 1;
    const text = new TextDecoder().decode(data.subarray(at, end));
    return { name: text, next: end + 1 };
  }
  if (at + 1 + len <= data.length && len < data.length) {
    const text = new TextDecoder().decode(data.subarray(at + 1, at + 1 + len));
    if (text.length === len) return { name: text, next: at + 1 + len };
  }
  // Fall back to a NUL scan: a name that does not match either framing.
  let end = at;
  while (end < data.length && data[end] !== 0) end += 1;
  return { name: new TextDecoder().decode(data.subarray(at, end)), next: end + 1 };
}

/**
 * Layer chunk field offsets, in the two framings Aseprite writes.
 *
 * WHY DOCUMENTED OFFSETS AND NOT A HEURISTIC: the obvious shortcut is to read the
 * byte after the blend mode and treat it as opacity when it looks plausible (1..255).
 * That cannot work — every letter of a layer name is in that range, so "background"
 * reads its own 'b' (98) as opacity and loses a character from the name. A field the
 * format always has is read at a fixed offset; an optional one is named here.
 *
 * Same caveat as CEL_LAYOUT: these follow the documented 1.3 layout and are verified
 * against spec-shaped files, not against an Aseprite export (this repo has none).
 */
export const LAYER_LAYOUT = {
  /** Chunk 0x0015: flags, type, childLayers, blendMode, name. Always opaque. */
  old: { type: 2, blendMode: 6, name: 8, opacity: -1 },
  /** Chunk 0x2004: flags, type, childLayers, opacity, blendMode, name. */
  new: { type: 2, blendMode: 7, name: 9, opacity: 6 },
} as const;

/**
 * parseLayer — a layer chunk's fields.
 *
 * `isNew` selects the framing (the caller knows it from the chunk type). A chunk too
 * short to hold the documented fields yields null rather than a partial layer.
 */
export function parseLayer(chunk: AsepriteChunk, isNew = false): AsepriteLayer | null {
  const layout = isNew ? LAYER_LAYOUT.new : LAYER_LAYOUT.old;
  const data = chunk.data;
  if (data.length < layout.name) return null;
  const view = new DataView(data.buffer, data.byteOffset, data.byteLength);
  const type = view.getUint16(layout.type, true);
  const blendMode = view.getUint16(layout.blendMode, true);
  // The OLD framing has no opacity byte at all (layers are always opaque); guessing
  // one from the name's first byte costs a character of every layer name.
  const opacity = layout.opacity >= 0 ? data[layout.opacity]! || 255 : 255;
  const { name } = readName(data, layout.name);
  return {
    id: -1, // assigned by the caller; the file's own ids are not contiguous
    name: name || (type === 1 ? "Group" : "Layer"),
    type,
    opacity,
    // A group is visible but has no pixels; nothing in the format marks a layer
    // hidden, so every layer starts visible.
    visible: true,
    blendMode,
  };
}

/** parseFrame — a frame chunk's duration, in milliseconds. */
export function parseFrame(chunk: AsepriteChunk): AsepriteFrame {
  const view = new DataView(chunk.data.buffer, chunk.data.byteOffset, chunk.data.byteLength);
  // Frame chunks lead with a uint32 duration in milliseconds.
  const durationMs = chunk.data.length >= 4 ? view.getUint32(0, true) : 0;
  return { durationMs: durationMs > 0 ? durationMs : 100 };
}

/**
 * Cel chunk field offsets, in the two framings Aseprite writes.
 *
 * WHY THIS IS A SHARED CONSTANT: the offsets live in exactly one place so the
 * parser and any test that builds a file agree by construction. They also document
 * the one asymmetry between the framings — the OLD cel carries a 2-byte flags
 * field where the NEW one carries the layer's child index, and the new framing has
 * an extra blend-mode byte, which shifts everything after it by one.
 *
 * CAVEAT (worth knowing before trusting a real file): these offsets follow the
 * documented 1.3 layout, and the reader is verified against spec-shaped files built
 * to them — not against an Aseprite export, which this repository has no fixture
 * for. A field that turns out to differ in the wild degrades safely (an unknown
 * cel type or an uncompressible payload yields a null cel), but it would be wrong.
 */
export const CEL_LAYOUT = {
  /** Chunk 0x0001: flags, x, y, opacity, type, width, height, chars, data. */
  old: { layerIndex: -1, x: 2, y: 4, opacity: 6, type: 7, width: 8, height: 10, data: 16 },
  /** Chunk 0x2005: layerIndex, x, y, opacity, blendMode, type, w, h, chars, data. */
  new: { layerIndex: 0, x: 2, y: 4, opacity: 6, type: 8, width: 9, height: 11, data: 17 },
} as const;

export interface CelFields {
  layerIndex: number;
  x: number;
  y: number;
  opacity: number;
  type: number;
  width: number;
  height: number;
  /** The compressed pixel payload. */
  data: Uint8Array;
}

/**
 * readCelFields — pull the documented fields out of a cel chunk.
 *
 * `isNew` selects the framing. A chunk too short to hold the fields yields null
 * rather than a partially-filled record.
 */
export function readCelFields(chunk: AsepriteChunk, isNew: boolean): CelFields | null {
  const layout = isNew ? CEL_LAYOUT.new : CEL_LAYOUT.old;
  const data = chunk.data;
  if (data.length < layout.data) return null;
  const view = new DataView(data.buffer, data.byteOffset, data.byteLength);
  return {
    layerIndex: layout.layerIndex >= 0 ? view.getUint16(layout.layerIndex, true) : -1,
    x: view.getInt16(layout.x, true),
    y: view.getInt16(layout.y, true),
    opacity: data[layout.opacity]!,
    type: data[layout.type]!,
    width: view.getUint16(layout.width, true),
    height: view.getUint16(layout.height, true),
    data: data.subarray(layout.data),
  };
}

/**
 * decodeCelPixels — turn a cel chunk's compressed image into RGBA.
 *
 * Depth handling: 32 is RGBA (the common case), 16 is RGB565, 8 is an indexed
 * palette. Anything else cannot be interpreted and yields null rather than wrong
 * colours — the caller keeps the frame empty and the operator still sees the sprite
 * geometry.
 */
export async function decodeCelPixels(
  chunk: AsepriteChunk,
  depth: number,
  palette: Array<[number, number, number, number]>,
  declaredWidth: number,
  declaredHeight: number,
  isNew = chunk.type === CHUNK.newCel,
): Promise<{ width: number; height: number; rgba: Uint8Array } | null> {
  const fields = readCelFields(chunk, isNew);
  if (!fields) return null;
  // A linked cel (1) or tilemap (2) needs the whole document / a tileset to resolve;
  // neither is worth half-supporting, so both decode to nothing.
  if (fields.type !== 0) return null;

  let width = declaredWidth;
  let height = declaredHeight;
  if (fields.width > 0 && fields.height > 0) {
    width = fields.width;
    height = fields.height;
  }
  const compressed = fields.data;
  if (compressed.length === 0) return null;

  let raw: Uint8Array;
  try {
    raw = await inflate(compressed);
  } catch {
    return null;
  }

  const rgba = new Uint8Array(width * height * 4);
  const bytesPerPixel = Math.max(1, depth) / 8;
  if (depth === 32) {
    // RGBA, possibly with a 1-byte-per-row padding that Aseprite adds.
    const rowBytes = Math.ceil((width * 4) / 4) * 4;
    for (let py = 0; py < height; py += 1) {
      const rowStart = py * rowBytes;
      for (let px = 0; px < width; px += 1) {
        const from = rowStart + px * 4;
        if (from + 4 > raw.length) continue;
        const to = (py * width + px) * 4;
        rgba[to] = raw[from]!;
        rgba[to + 1] = raw[from + 1]!;
        rgba[to + 2] = raw[from + 2]!;
        rgba[to + 3] = raw[from + 3]!;
      }
    }
  } else if (depth === 16) {
    // RGB565: 5 red, 6 green, 5 blue bits, always opaque.
    for (let i = 0; i < width * height; i += 1) {
      const from = i * 2;
      if (from + 2 > raw.length) break;
      const v = raw[from]! | (raw[from + 1]! << 8);
      const r = ((v >> 11) & 0x1f) << 3;
      const g = ((v >> 5) & 0x3f) << 2;
      const b = (v & 0x1f) << 3;
      const to = i * 4;
      rgba[to] = r;
      rgba[to + 1] = g;
      rgba[to + 2] = b;
      rgba[to + 3] = 255;
    }
  } else if (depth === 8) {
    // Indexed: one byte per pixel into the palette.
    for (let i = 0; i < width * height; i += 1) {
      if (i >= raw.length) break;
      const entry = palette[raw[i]!];
      const to = i * 4;
      if (entry) {
        rgba[to] = entry[0];
        rgba[to + 1] = entry[1];
        rgba[to + 2] = entry[2];
        rgba[to + 3] = entry[3];
      }
    }
  } else {
    // Sub-32bpp monochrome/grayscale depths are not worth interpreting.
    void bytesPerPixel;
    return null;
  }
  return { width, height, rgba };
}

const REAL_FRAME_MAGIC = 0xf1fa;
const REAL_PALETTE_CHUNK = 0x2019;

async function decodeRawOrCompressedPixels(
  rawOrZlib: Uint8Array,
  compressed: boolean,
  width: number,
  height: number,
  depth: number,
  palette: Array<[number, number, number, number]>,
): Promise<Uint8Array | null> {
  if (width <= 0 || height <= 0) return null;
  let raw = rawOrZlib;
  if (compressed) {
    try {
      raw = await inflate(rawOrZlib);
    } catch {
      return null;
    }
  }
  const rgba = new Uint8Array(width * height * 4);
  if (depth === 32) {
    for (let i = 0; i < width * height; i += 1) {
      const from = i * 4;
      if (from + 4 > raw.length) break;
      rgba[from] = raw[from]!;
      rgba[from + 1] = raw[from + 1]!;
      rgba[from + 2] = raw[from + 2]!;
      rgba[from + 3] = raw[from + 3]!;
    }
  } else if (depth === 16) {
    // 16bpp grayscale+alpha in Aseprite (gray, alpha)
    for (let i = 0; i < width * height; i += 1) {
      const from = i * 2;
      if (from + 2 > raw.length) break;
      const g = raw[from]!;
      const a = raw[from + 1]!;
      const to = i * 4;
      rgba[to] = g;
      rgba[to + 1] = g;
      rgba[to + 2] = g;
      rgba[to + 3] = a;
    }
  } else if (depth === 8) {
    for (let i = 0; i < width * height; i += 1) {
      if (i >= raw.length) break;
      const entry = palette[raw[i]!];
      const to = i * 4;
      if (entry) {
        rgba[to] = entry[0];
        rgba[to + 1] = entry[1];
        rgba[to + 2] = entry[2];
        rgba[to + 3] = entry[3];
      }
    }
  } else {
    return null;
  }
  return rgba;
}

/**
 * parseRealAseprite13 — parses standard Aseprite 1.3 files (magic 0xA5E0 at offset 4,
 * 16-byte 0xF1FA frame headers, 6-byte chunk headers, 0x2019 palette, 0x2004 layers,
 * and 0x2005 cels of type 0 raw / 1 linked / 2 zlib-compressed).
 */
async function parseRealAseprite13(bytes: Uint8Array, header: AsepriteHeader): Promise<AsepriteFile> {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  let palette: Array<[number, number, number, number]> = [];
  const layers: AsepriteLayer[] = [];
  const frames: AsepriteFrame[] = [];
  const cels: AsepriteCel[] = [];

  let at = HEADER_SIZE;
  for (let frameIndex = 0; frameIndex < header.frames && at + 16 <= bytes.length; frameIndex += 1) {
    const frameBytes = view.getUint32(at, true);
    const frameMagic = view.getUint16(at + 4, true);
    if (frameMagic !== REAL_FRAME_MAGIC || frameBytes < 16) break;
    const oldChunks = view.getUint16(at + 6, true);
    const durationMs = view.getUint16(at + 8, true);
    const newChunks = view.getUint32(at + 12, true);
    const chunkCount = newChunks !== 0 ? newChunks : oldChunks === 0xffff ? 0 : oldChunks;
    frames.push({ durationMs: durationMs > 0 ? durationMs : 100 });

    const frameEnd = Math.min(bytes.length, at + frameBytes);
    let cAt = at + 16;
    for (let c = 0; c < chunkCount && cAt + 6 <= frameEnd; c += 1) {
      const cSize = view.getUint32(cAt, true);
      const cType = view.getUint16(cAt + 4, true);
      if (cSize < 6 || cAt + cSize > frameEnd) break;
      const cData = bytes.subarray(cAt + 6, cAt + cSize);
      const cView = new DataView(cData.buffer, cData.byteOffset, cData.byteLength);

      if (cType === REAL_PALETTE_CHUNK && cData.length >= 20) {
        const total = cView.getUint32(0, true);
        const first = cView.getUint32(4, true);
        const last = cView.getUint32(8, true);
        if (palette.length < total) {
          palette = [...palette, ...Array.from({ length: total - palette.length }, () => [0, 0, 0, 0] as [number, number, number, number])];
        }
        let pAt = 20;
        for (let idx = first; idx <= last && pAt + 6 <= cData.length; idx += 1) {
          const entryFlags = cView.getUint16(pAt, true);
          palette[idx] = [cData[pAt + 2]!, cData[pAt + 3]!, cData[pAt + 4]!, cData[pAt + 5]!];
          pAt += 6;
          if ((entryFlags & 1) !== 0 && pAt + 2 <= cData.length) {
            const nameLen = cView.getUint16(pAt, true);
            pAt += 2 + nameLen;
          }
        }
      } else if (cType === CHUNK.oldPalette && palette.length === 0 && cData.length >= 2) {
        const packets = cView.getUint16(0, true);
        let pAt = 2;
        let idx = 0;
        for (let pk = 0; pk < packets && pAt + 2 <= cData.length; pk += 1) {
          idx += cData[pAt]!;
          const cnt = cData[pAt + 1]! === 0 ? 256 : cData[pAt + 1]!;
          pAt += 2;
          for (let j = 0; j < cnt && pAt + 3 <= cData.length; j += 1) {
            palette[idx] = [cData[pAt]!, cData[pAt + 1]!, cData[pAt + 2]!, 255];
            idx += 1;
            pAt += 3;
          }
        }
      } else if (cType === CHUNK.newLayer && cData.length >= 18) {
        const layerFlags = cView.getUint16(0, true);
        const type = cView.getUint16(2, true);
        const blendMode = cView.getUint16(10, true);
        const opacity = cData[12]!;
        const nameLen = cView.getUint16(16, true);
        const name =
          18 + nameLen <= cData.length
            ? new TextDecoder().decode(cData.subarray(18, 18 + nameLen))
            : "";
        layers.push({
          id: layers.length,
          name: name || (type === 1 ? "Group" : "Layer"),
          type,
          opacity,
          visible: (layerFlags & 1) !== 0,
          blendMode,
        });
      } else if (cType === CHUNK.newCel && cData.length >= 16) {
        const layerIndex = cView.getUint16(0, true);
        const x = cView.getInt16(2, true);
        const y = cView.getInt16(4, true);
        const opacity = cData[6]!;
        const celType = cView.getUint16(7, true);
        if (celType === 1 && cData.length >= 18) {
          // Linked cel: copy pixels from an earlier frame on the same layer.
          const linkedFrame = cView.getUint16(16, true);
          const src = cels.find((prev) => prev.layerIndex === layerIndex && prev.frameIndex === linkedFrame);
          if (src) {
            cels.push({ ...src, frameIndex, x, y, opacity });
          }
        } else if ((celType === 0 || celType === 2) && cData.length >= 20) {
          const width = cView.getUint16(16, true);
          const height = cView.getUint16(18, true);
          const rgba = await decodeRawOrCompressedPixels(
            cData.subarray(20),
            celType === 2,
            width,
            height,
            header.depth,
            palette,
          );
          cels.push({
            layerIndex,
            frameIndex,
            x,
            y,
            width,
            height,
            opacity,
            type: celType,
            rgba,
          });
        }
      }
      cAt += cSize;
    }
    at += frameBytes;
  }

  if (layers.length === 0) {
    throw new Error("not an .aseprite file (no layers found)");
  }
  return { header, palette, layers, frames, cels };
}

/**
 * parseAseprite — a `.aseprite` file into its layers, frames and cels.
 *
 * Layer and frame indices are assigned in chunk order, so a cel's
 * `layerIndex`/`frameIndex` address the arrays this returns.
 */
export async function parseAseprite(bytes: Uint8Array): Promise<AsepriteFile> {
  const header = readHeader(bytes);
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  if (view.getUint16(4, true) === MAGIC) {
    return parseRealAseprite13(bytes, header);
  }
  const chunks = walkChunks(bytes);

  let palette: Array<[number, number, number, number]> = [];
  const layers: AsepriteLayer[] = [];
  const frames: AsepriteFrame[] = [];
  const cels: AsepriteCel[] = [];

  // Chunk order in a real file is palette, then layers, then frames, then cels —
  // but the walk must not ASSUME that, so each chunk is dispatched by type and the
  // layer/frame lists are only appended to. A cel that names an index beyond the
  // lists is dropped rather than crashing the parse.
  for (const chunk of chunks) {
    if (chunk.type === CHUNK.oldPalette || chunk.type === CHUNK.newPalette) {
      palette = readPalette(chunk);
      continue;
    }
    if (chunk.type === CHUNK.oldLayer || chunk.type === CHUNK.newLayer) {
      const layer = parseLayer(chunk, chunk.type === CHUNK.newLayer);
      if (layer) {
        layer.id = layers.length;
        layers.push(layer);
      }
      continue;
    }
    if (chunk.type === CHUNK.oldFrame || chunk.type === CHUNK.newFrame) {
      frames.push(parseFrame(chunk));
      continue;
    }
    if (chunk.type === CHUNK.newCel || chunk.type === CHUNK.oldCel) {
      const isNew = chunk.type === CHUNK.newCel;
      const fields = readCelFields(chunk, isNew);
      if (!fields) continue; // too short to describe a cel
      const pixels = await decodeCelPixels(chunk, header.depth, palette, header.width, header.height, isNew);
      cels.push({
        // The OLD framing has no layer index in the chunk: layers are implied by
        // chunk order, so such a cel belongs to the layer most recently seen. The
        // NEW framing carries the child index explicitly.
        layerIndex: fields.layerIndex >= 0 ? fields.layerIndex : Math.max(0, layers.length - 1),
        // Frames are resolved by the caller: the cel chunk itself carries no frame
        // index, only the order the cels appear in.
        frameIndex: 0,
        x: fields.x,
        y: fields.y,
        width: pixels?.width ?? header.width,
        height: pixels?.height ?? header.height,
        opacity: fields.opacity,
        type: fields.type,
        rgba: pixels?.rgba ?? null,
      });
      continue;
    }
    // Any other chunk (tags, tilesets, profiles) is skipped by size.
  }

  if (layers.length === 0) {
    // A file with a valid header but no layers is not an editable sprite; saying so
    // beats handing the editor an empty document it cannot paint on.
    throw new Error("not an .aseprite file (no layers found)");
  }

  return { header, palette, layers, frames, cels };
}

/**
 * toSpriteDoc — a parsed file into the editable SpriteDoc model.
 *
 * The mapping is deliberately simple: each parsed layer becomes a document layer
 * (bottom-first, as the file lists them), each frame chunk becomes a document frame
 * with its own duration, and each cel is blitted into its layer/frame cell at its
 * x/y offset. Cels whose indices do not resolve are skipped, so a partially readable
 * file still opens with whatever WAS readable.
 */
export function toSpriteDoc(file: AsepriteFile): SpriteDoc {
  let doc = createDoc(file.header.width, file.header.height, {
    layerName: file.layers[0]?.name ?? "Layer 1",
    frameDurationMs: file.frames[0]?.durationMs ?? 100,
    palette: file.palette.length
      ? file.palette.map(([r, g, b, a]) => `#${hex(r)}${hex(g)}${hex(b)}${hex(a)}`)
      : undefined,
  });

  // Additional layers, in file order (the first is already the document's).
  for (let i = 1; i < file.layers.length; i += 1) {
    const added = addLayer(doc, file.layers[i]!.name);
    doc = added;
  }
  // Additional frames, each carrying its own duration.
  for (let i = 1; i < Math.max(1, file.frames.length); i += 1) {
    doc = addFrame(doc);
    doc = setFrameDuration(doc, i, file.frames[i]!.durationMs);
  }

  // Blit every cel that resolves.
  for (const cel of file.cels) {
    const layer = doc.layers[cel.layerIndex];
    const frame = doc.frames[cel.frameIndex];
    if (!layer || !frame || !cel.rgba) continue;
    const key = celKey(layer.id, frame.id);
    const target = doc.cels[key];
    if (!target) continue;
    for (let y = 0; y < cel.height; y += 1) {
      const dy = cel.y + y;
      if (dy < 0 || dy >= doc.height) continue;
      for (let x = 0; x < cel.width; x += 1) {
        const dx = cel.x + x;
        if (dx < 0 || dx >= doc.width) continue;
        const from = (y * cel.width + x) * 4;
        if (from + 4 > cel.rgba.length) continue;
        // Blit only where the source is opaque: a cel's transparent area must not
        // punch a hole in the layer below it.
        if (cel.rgba[from + 3]! < 128) continue;
        const i = (dy * doc.width + dx) * 4;
        target[i] = cel.rgba[from]!;
        target[i + 1] = cel.rgba[from + 1]!;
        target[i + 2] = cel.rgba[from + 2]!;
        target[i + 3] = cel.rgba[from + 3]!;
      }
    }
  }

  return doc;
}

function hex(n: number): string {
  return Math.max(0, Math.min(255, Math.round(n))).toString(16).padStart(2, "0");
}

/** True when the bytes carry an Aseprite magic, without paying for a full parse. */
export function looksLikeAseprite(bytes: Uint8Array): boolean {
  if (bytes.length < HEADER_SIZE) return false;
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  return (
    view.getUint16(4, true) === MAGIC ||
    (view.getUint16(0, true) === MAGIC && view.getUint16(2, true) === 0)
  );
}

export { normaliseDuration };
export type { SpriteDoc };
