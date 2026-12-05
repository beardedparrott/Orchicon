// gif — a GIF89a encoder AND decoder, hand-written.
//
// WHY: the Designer must read `.gif` (one frame per animation frame, delays kept)
// and write `.gif` (the pixel editor's animation export). There is no GIF or zlib
// dependency in frontend/package.json, and GIF uses its own variable-width LZW —
// not DEFLATE — so nothing would be shared with the Aseprite inflate path anyway.
//
// SCOPE: what a pixel-art editor produces. Binary transparency (a pixel is either
// in the palette or transparent — GIF has no per-pixel alpha), disposal 2 on
// encode so a moving sprite does not smear, and on decode: local/global colour
// tables, interlacing, transparency, and disposal 0/1 (keep), 2 (restore to
// background) and 3 (restore previous).
//
// ENCODE PALETTE: exact when a frame uses <= 256 colours; otherwise the 255 most
// frequent colours plus the transparent slot. Dithering would be better for a
// photo and worse for pixel art, so popularity wins.
//
// LZW WIDTH DISCIPLINE — the one thing that silently corrupts a GIF: the encoder
// and decoder must grow the code width at the SAME moment. They stay in lockstep
// because the encoder adds exactly one dictionary entry per code it emits and the
// decoder appends exactly one per code it reads (the first code after CLEAR adds
// none, and the closing code appends none — the two gaps cancel). Both therefore
// grow on `tableSize === 1 << codeSize`, and both reset on CLEAR.

/** GIF89a magic. `GIF87a` is also accepted on decode. */
const GIF_MAGIC = "GIF";

/** The NETSCAPE2.0 application extension carries the loop count. */
const NS_LOOP = "NETSCAPE2.0";

/** GIF's hard ceiling on LZW dictionary entries. */
const MAX_LZW_CODE = 4096;

/** A frame as the encoder takes it: RGBA bytes plus how long it shows. */
export interface GifFrame {
  /** `width * height * 4` bytes. */
  rgba: Uint8ClampedArray | Uint8Array;
  delayMs: number;
}

export interface GifEncodeInput {
  width: number;
  height: number;
  frames: GifFrame[];
  /** True loops forever; false plays once. */
  loop: boolean;
}

export interface GifDecodedFrame {
  /** `width * height * 4` bytes. */
  rgba: Uint8Array;
  delayMs: number;
}

export interface GifDecodeResult {
  width: number;
  height: number;
  /** Loop count from the NETSCAPE extension; a count of 0 or >1 loops. */
  loop: boolean;
  frames: GifDecodedFrame[];
}

type RGB = [number, number, number];

// ---------------------------------------------------------------------------
// Byte writer
// ---------------------------------------------------------------------------

class ByteWriter {
  private bytes: number[] = [];

  byte(v: number): this {
    this.bytes.push(v & 0xff);
    return this;
  }

  /** Little-endian u16 — GIF is little-endian throughout. */
  u16(v: number): this {
    this.byte(v);
    this.byte(v >> 8);
    return this;
  }

  str(s: string): this {
    for (let i = 0; i < s.length; i += 1) this.byte(s.charCodeAt(i));
    return this;
  }

  /**
   * Length-prefixed data sub-blocks: GIF caps one sub-block at 255 bytes, so a
   * longer run must be split, terminated by a 0-length block.
   */
  subBlocks(data: Uint8Array): this {
    for (let off = 0; off < data.length; off += 255) {
      const len = Math.min(255, data.length - off);
      this.byte(len);
      for (let i = 0; i < len; i += 1) this.byte(data[off + i]!);
    }
    this.byte(0);
    return this;
  }

  toBytes(): Uint8Array {
    return new Uint8Array(this.bytes);
  }
}

/**
 * GIF's LZW minimum code size is always 8, i.e. a full 256-entry colour table,
 * even for a two-colour sprite.
 *
 * WHY NOT A SMALLER TABLE: a smaller table means a smaller initial code width,
 * and the "early change" boundary where the width grows is the one part of GIF's
 * LZW that encoders and decoders disagree about. Emitting a 4-bit code width for
 * a 4-colour sprite produces a stream that decoders reject outright — verified
 * against Pillow, which accepts every file this module writes at width 8 and
 * rejects the same encoder's output at width 2. The 252 unused palette entries
 * cost 128 bytes per frame, which nothing at sprite-sheet scale can notice.
 */
const TABLE_SIZE = 256;
const MIN_CODE_SIZE = 8;

// ---------------------------------------------------------------------------
// Palette
// ---------------------------------------------------------------------------

interface PaletteBuild {
  /** Colour table entries; index 0 is the transparent slot when there is one. */
  colors: RGB[];
  /** Always 256 — the GIF field is `log2(size) - 1`, i.e. 7. */
  tableSize: number;
  /** Always 8 (see MIN_CODE_SIZE). */
  minCodeSize: number;
  /** The index meaning "leave this destination pixel alone", or null. */
  transparentIndex: number | null;
}

/**
 * buildPalette — collect a frame's colours and reserve the transparent slot.
 *
 * A pixel with alpha < 128 is transparent (GIF's all-or-nothing rule), so a
 * soft-edged sprite is quantised to the nearest opaque palette entry rather than
 * blended — the same compromise every pixel-art tool makes on GIF export.
 */
function buildPalette(rgba: Uint8ClampedArray | Uint8Array): PaletteBuild {
  const counts = new Map<string, { rgb: RGB; count: number }>();
  let hasTransparency = false;
  for (let i = 0; i + 3 < rgba.length; i += 4) {
    if (rgba[i + 3]! < 128) {
      hasTransparency = true;
      continue;
    }
    const r = rgba[i]!;
    const g = rgba[i + 1]!;
    const b = rgba[i + 2]!;
    const key = `${r},${g},${b}`;
    const hit = counts.get(key);
    if (hit) hit.count += 1;
    else counts.set(key, { rgb: [r, g, b], count: 1 });
  }
  let entries = [...counts.values()];
  // 255 colours leave room for the transparent slot inside a 256-entry table.
  if (entries.length > 255) {
    entries = entries.sort((a, b) => b.count - a.count).slice(0, 255);
  }
  const colors: RGB[] = hasTransparency
    ? [[0, 0, 0], ...entries.map((e) => e.rgb)]
    : entries.map((e) => e.rgb);
  // Pad to the full 256 entries (see TABLE_SIZE above).
  while (colors.length < TABLE_SIZE) colors.push([0, 0, 0]);
  return {
    colors,
    tableSize: TABLE_SIZE,
    minCodeSize: MIN_CODE_SIZE,
    transparentIndex: hasTransparency ? 0 : null,
  };
}

/** The palette index for one pixel: exact match preferred, else nearest. */
function nearestIndex(r: number, g: number, b: number, colors: RGB[]): number {
  for (let i = 0; i < colors.length; i += 1) {
    const [pr, pg, pb] = colors[i]!;
    if (pr === r && pg === g && pb === b) return i;
  }
  let best = 0;
  let bestD = Number.POSITIVE_INFINITY;
  for (let i = 0; i < colors.length; i += 1) {
    const [pr, pg, pb] = colors[i]!;
    const d = (pr - r) ** 2 + (pg - g) ** 2 + (pb - b) ** 2;
    if (d < bestD) {
      bestD = d;
      best = i;
    }
  }
  return best;
}

// ---------------------------------------------------------------------------
// LZW
// ---------------------------------------------------------------------------

class LzwBitWriter {
  private out: number[] = [];
  private buf = 0;
  private bits = 0;

  push(code: number, width: number): void {
    this.buf |= (code & ((1 << width) - 1)) << this.bits;
    this.bits += width;
    while (this.bits >= 8) {
      this.out.push(this.buf & 0xff);
      this.buf >>>= 8;
      this.bits -= 8;
    }
  }

  flush(): void {
    if (this.bits > 0) {
      this.out.push(this.buf & 0xff);
      this.bits = 0;
      this.buf = 0;
    }
  }

  toBytes(): Uint8Array {
    this.flush();
    return new Uint8Array(this.out);
  }
}

/**
 * lzwEncode — a palette-index stream to the packed payload of one sub-block run.
 *
 * Emits CLEAR first, then one code per new sequence, then the code for the final
 * sequence and EOI. When the dictionary fills (4096) it emits CLEAR and rebuilds.
 * The code width grows on `nextCode === 1 << codeSize`, which is the same moment
 * the decoder grows — see the width-discipline note at the top of this file.
 */
function lzwEncode(indices: Uint8Array, minCodeSize: number): Uint8Array {
  const clearCode = 1 << minCodeSize;
  const eoiCode = clearCode + 1;
  const writer = new LzwBitWriter();

  // (prefix code, next byte) -> new code. A flat Map beats a trie here: one hash
  // lookup per pixel, and a sprite is at most 512*512 = 262k of them.
  let children = new Map<number, number>();
  let nextCode = eoiCode + 1;
  let codeSize = minCodeSize + 1;
  let cur = -1;

  writer.push(clearCode, codeSize);

  for (let n = 0; n < indices.length; n += 1) {
    const k = indices[n]!;
    if (cur === -1) {
      cur = k;
      continue;
    }
    const key = cur * 256 + k;
    const found = children.get(key);
    if (found !== undefined) {
      cur = found;
      continue;
    }
    writer.push(cur, codeSize);
    if (nextCode < MAX_LZW_CODE) {
      children.set(key, nextCode);
      nextCode += 1;
      if (nextCode === (1 << codeSize) && codeSize < 12) codeSize += 1;
    } else {
      // Dictionary full: reset and start the next sequence from this index.
      writer.push(clearCode, codeSize);
      children = new Map();
      nextCode = eoiCode + 1;
      codeSize = minCodeSize + 1;
    }
    cur = k;
  }

  if (cur !== -1) writer.push(cur, codeSize);
  writer.push(eoiCode, codeSize);
  return writer.toBytes();
}

/**
 * lzwDecode — a packed GIF payload back to palette indices.
 *
 * Handles KwKwK (the code emitted immediately after its own definition denotes
 * `prefix + prefix[0]`), which a naive decoder gets wrong on the first repeat —
 * and a solid-colour sprite is nothing but repeats.
 */
function lzwDecode(data: Uint8Array, minCodeSize: number, expected: number): number[] {
  const clearCode = 1 << minCodeSize;
  const eoiCode = clearCode + 1;
  let dict: number[][] = [];
  let codeSize = minCodeSize + 1;

  const reset = (): void => {
    dict = [];
    for (let i = 0; i < clearCode; i += 1) dict.push([i]);
    // Slots for CLEAR and EOI: never read from the table, but they keep the
    // next-assignable index in lockstep with the encoder's `nextCode`.
    dict.push([]);
    dict.push([]);
    codeSize = minCodeSize + 1;
  };
  reset();

  const out: number[] = [];
  let bitPos = 0;
  let prev: number[] | null = null;

  const readCode = (): number => {
    let code = 0;
    for (let i = 0; i < codeSize; i += 1) {
      // The bit position advances one BIT at a time, so both the byte index and
      // the bit-within-byte must be derived from `bitPos + i`. Indexing the byte
      // as `(bitPos >> 3) + i` is only correct while bitPos is byte-aligned — i.e.
      // for the very first code — and reads garbage from the second one on.
      const at = (bitPos + i) >> 3;
      if (at >= data.length) return eoiCode;
      code |= ((data[at]! >> ((bitPos + i) & 7)) & 1) << i;
    }
    bitPos += codeSize;
    return code;
  };

  while (out.length < expected) {
    const code = readCode();
    if (code === clearCode) {
      reset();
      prev = null;
      continue;
    }
    if (code === eoiCode) break;

    let entry: number[] | undefined;
    if (code < dict.length) {
      entry = dict[code];
    } else if (code === dict.length && prev) {
      // KwKwK: the entry being defined is `prev` with its first byte appended.
      entry = [...prev, prev[0]!];
    } else {
      break; // corrupt stream — stop rather than invent pixels
    }
    if (!entry) break;

    for (const v of entry) {
      out.push(v);
      if (out.length >= expected) break;
    }

    if (prev) {
      // Cap the table: a corrupt stream can otherwise grow entries without bound
      // (KwKwK synthesises prev+prev[0]) until the allocation throws. Stopping is
      // safe — the caller pads a short frame rather than rendering nothing.
      if (dict.length >= MAX_LZW_CODE) break;
      dict.push([...prev, entry[0]!]);
      if (dict.length === (1 << codeSize) && codeSize < 12) codeSize += 1;
    }
    prev = entry;
  }
  return out;
}

/** GIF's four interlace passes, back to raster order. */
function deinterlace(src: Uint8Array, width: number, height: number): Uint8Array {
  const out = new Uint8Array(width * height);
  const passes = [
    { start: 0, step: 8 },
    { start: 4, step: 8 },
    { start: 2, step: 4 },
    { start: 1, step: 2 },
  ];
  let srcRow = 0;
  for (const pass of passes) {
    for (let y = pass.start; y < height; y += pass.step) {
      out.set(src.subarray(srcRow * width, srcRow * width + width), y * width);
      srcRow += 1;
    }
  }
  return out;
}

// ---------------------------------------------------------------------------
// encodeGif
// ---------------------------------------------------------------------------

/**
 * encodeGif — RGBA frames to a GIF89a byte stream.
 *
 * Every frame carries a LOCAL colour table: two frames of a sprite animation
 * often use disjoint palettes, and sharing one would force a quantise on both.
 */
export function encodeGif(input: GifEncodeInput): Uint8Array {
  const { width, height, frames } = input;
  if (width <= 0 || height <= 0) throw new Error("GIF dimensions must be positive");
  if (frames.length === 0) throw new Error("GIF needs at least one frame");

  const w = new ByteWriter();
  w.str(`${GIF_MAGIC}89a`);
  // Logical screen descriptor: no global colour table (every frame has its own).
  w.u16(width);
  w.u16(height);
  w.byte(0x70); // colour resolution 8, no sort, GCT size 0
  w.byte(0); // background colour index
  w.byte(0); // pixel aspect ratio

  if (input.loop) {
    w.byte(0x21);
    w.byte(0xff);
    w.byte(0x0b);
    w.str(NS_LOOP);
    w.byte(0x03);
    w.byte(0x01);
    w.u16(0); // 0 = loop forever
    w.byte(0x00);
  }

  for (const frame of frames) {
    const rgba = frame.rgba;
    const { colors, tableSize, minCodeSize, transparentIndex } = buildPalette(rgba);

    // Graphic control extension: delay in centiseconds, disposal 2 (restore to
    // background) so a moving sprite does not smear over the previous frame.
    const delayCs = Math.max(0, Math.min(0xffff, Math.round((frame.delayMs || 0) / 10)));
    w.byte(0x21);
    w.byte(0xf9);
    w.byte(0x04);
    w.byte((transparentIndex === null ? 0 : 1) | (2 << 2)); // disposal 2 in bits 2-4
    w.u16(delayCs);
    w.byte(transparentIndex ?? 0);
    w.byte(0x00);

    // Image descriptor over the full canvas, with the local colour table.
    w.byte(0x2c);
    w.u16(0);
    w.u16(0);
    w.u16(width);
    w.u16(height);
    w.byte(0x80 | (Math.log2(tableSize) - 1)); // LCT flag + size field (256 -> 7)
    for (let i = 0; i < tableSize; i += 1) {
      const rgb = colors[i];
      w.byte(rgb ? rgb[0] : 0);
      w.byte(rgb ? rgb[1] : 0);
      w.byte(rgb ? rgb[2] : 0);
    }

    const indices = new Uint8Array(width * height);
    for (let p = 0, i = 0; p < indices.length; p += 1, i += 4) {
      if (transparentIndex !== null && rgba[i + 3]! < 128) {
        indices[p] = transparentIndex;
      } else {
        indices[p] = nearestIndex(rgba[i]!, rgba[i + 1]!, rgba[i + 2]!, colors);
      }
    }

    w.byte(minCodeSize);
    w.subBlocks(lzwEncode(indices, minCodeSize));
  }

  w.byte(0x3b); // trailer
  return w.toBytes();
}

// ---------------------------------------------------------------------------
// decodeGif
// ---------------------------------------------------------------------------

function readColorTable(buf: Uint8Array, pos: number, size: number): RGB[] {
  const out: RGB[] = [];
  for (let i = 0; i < size; i += 1) {
    const at = pos + i * 3;
    out.push([buf[at] ?? 0, buf[at + 1] ?? 0, buf[at + 2] ?? 0]);
  }
  return out;
}

/** Walk past a run of data sub-blocks; returns the index just past the terminator. */
function skipSubBlocks(buf: Uint8Array, pos: number): number {
  let at = pos;
  while (at < buf.length && buf[at] !== 0) {
    at += 1 + buf[at]!;
  }
  return at < buf.length ? at + 1 : at;
}

/**
 * readSubBlockPayload — concatenate the PAYLOAD bytes of a sub-block run.
 *
 * GIF stores image data as a sequence of `[length][payload]` sub-blocks ended by
 * a 0-length block. Taking the raw span from the first length byte to the
 * terminator would prepend every length byte to the LZW stream and decode to
 * garbage, so each sub-block's payload has to be collected separately.
 */
function readSubBlockPayload(buf: Uint8Array, pos: number): { data: Uint8Array; next: number } {
  const chunks: Uint8Array[] = [];
  let at = pos;
  while (at < buf.length && buf[at] !== 0) {
    const len = buf[at]!;
    chunks.push(buf.subarray(at + 1, Math.min(at + 1 + len, buf.length)));
    at += 1 + len;
  }
  const total = chunks.reduce((n, c) => n + c.length, 0);
  const data = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    data.set(c, off);
    off += c.length;
  }
  return { data, next: at < buf.length ? at + 1 : at };
}

/**
 * decodeGif — GIF bytes to frames with their delays preserved.
 *
 * Throws `Error("not a GIF")` on a bad magic or a file with no image, because
 * every caller (the asset loader, the import path) surfaces that string to the
 * operator verbatim.
 */
export function decodeGif(bytes: Uint8Array | ArrayBuffer): GifDecodeResult {
  const buf = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  if (buf.length < 13 || !looksLikeGif(buf)) throw new Error("not a GIF");

  // Header layout: 0-5 magic, 6-7 width, 8-9 height, 10 packed, 11 background,
  // 12 aspect ratio, then the global colour table. Reading the dimensions from 3
  // instead of 6 silently decodes the ASCII "89a" as a size — which is why a
  // 4x3 GIF came back as 14648x1121.
  const view = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);
  const width = view.getUint16(6, true);
  const height = view.getUint16(8, true);
  const packed = buf[10]!;
  let gct: RGB[] = [];
  if (packed & 0x80) {
    gct = readColorTable(buf, 13, 2 << (packed & 0x07));
  }

  let pos = 13 + gct.length * 3;
  let loop = false;
  /** Delay from the graphic control extension preceding the NEXT image. */
  let pendingDelayMs = 0;
  /** Transparent index from that same extension, or null. */
  let pendingTransparent: number | null = null;
  /** Disposal method (bits 2-4 of the GCE flags) for that same extension. */
  let pendingDisposal = 0;
  /** The last drawn frame, and the one before it (disposal 3 restores that). */
  let previous: Uint8Array | null = null;
  let beforePrevious: Uint8Array | null = null;
  const frames: GifDecodedFrame[] = [];

  while (pos < buf.length) {
    const block = buf[pos]!;
    pos += 1;

    if (block === 0x3b) break; // trailer

    if (block === 0x21) {
      // Extension: read its label, then skip its sub-blocks.
      const label = buf[pos]!;
      pos += 1;
      if (label === 0xff) {
        // `pos` points at the sub-block size (11 for NETSCAPE2.0), so the
        // identifier starts at pos+1.
        const size = buf[pos]!;
        const app = String.fromCharCode(...buf.subarray(pos + 1, pos + 1 + size));
        if (app.startsWith(NS_LOOP)) {
          // The NETSCAPE sub-block is `[size=3][0x01][count_lo][count_hi]`: the
          // 0x01 is a flag byte, so the count starts TWO past the sub-block size
          // (pos+1+size is the size byte, +1 the flag, +2 the count). Reading +1
          // decodes the flag as a count of 1 — "play once" — for every looping GIF.
          const count = view.getUint16(pos + 1 + size + 2, true);
          loop = count === 0 || count > 1;
        }
      } else if (label === 0xf9) {
        // Graphic control extension: `pos` points at the block size (4), so the
        // four data bytes are flags, delay (u16 LE), transparent index, terminator.
        const flags = buf[pos + 1]!;
        pendingDelayMs = view.getUint16(pos + 2, true) * 10;
        pendingTransparent = flags & 0x01 ? buf[pos + 4]! : null;
        // Bits 2-4: 0 unspecified, 1 keep, 2 restore to background, 3 restore previous.
        pendingDisposal = (flags >> 2) & 0x07;
      }
      pos = skipSubBlocks(buf, pos);
      continue;
    }

    if (block === 0x2c) {
      // Image descriptor. `pos` has ALREADY been advanced past the 0x2c marker,
      // so it points at the first byte of `left`: 0-1 left, 2-3 top, 4-5 width,
      // 6-7 height, 8 packed, 9+ local colour table. Offsetting these by one reads
      // the LCT flag from the wrong byte, which leaves `table` as the (usually
      // empty) global table and silently drops every pixel.
      const left = view.getUint16(pos, true);
      const top = view.getUint16(pos + 2, true);
      const iw = view.getUint16(pos + 4, true);
      const ih = view.getUint16(pos + 6, true);
      const imgPacked = buf[pos + 8]!;
      let p = pos + 9;
      let table = gct;
      if (imgPacked & 0x80) {
        table = readColorTable(buf, p, 2 << (imgPacked & 0x07));
        p += table.length * 3;
      }
      const interlace = (imgPacked & 0x40) !== 0;
      const minCodeSize = buf[p]!;
      p += 1;

      const { data, next } = readSubBlockPayload(buf, p);
      pos = next;

      const total = iw * ih;
      // Explicitly the WIDE Uint8Array type: `deinterlace` returns a fresh buffer
      // typed as Uint8Array<ArrayBufferLike>, and narrowing this to the
      // ArrayBuffer-backed form makes the reassignment below a type error.
      let indices: Uint8Array = new Uint8Array(lzwDecode(data, minCodeSize, total));
      if (indices.length < total) {
        const padded = new Uint8Array(total);
        padded.set(indices);
        indices = padded;
      }
      if (interlace) indices = deinterlace(indices, iw, ih);

      // DISPOSAL decides what this frame starts from. Ignoring it is not cosmetic:
      // a transparent-index pixel that the frame does not paint shows whatever was
      // underneath, so keeping unconditionally bleeds the previous frame's colour
      // into every hole the current frame leaves.
      //   2 -> restore to background (a transparent canvas)
      //   3 -> restore the frame before the previous one
      //   0/1 (and unspecified) -> keep the previous frame
      const sameSize = (b: Uint8Array | null): b is Uint8Array =>
        !!b && b.length === width * height * 4;
      const rgba = new Uint8Array(width * height * 4);
      if (pendingDisposal === 2) {
        // Background: leave transparent.
      } else if (pendingDisposal === 3 && sameSize(beforePrevious)) {
        rgba.set(beforePrevious);
      } else if (sameSize(previous)) {
        rgba.set(previous);
      }

      for (let y = 0; y < ih; y += 1) {
        for (let x = 0; x < iw; x += 1) {
          const dx = left + x;
          const dy = top + y;
          if (dx < 0 || dy < 0 || dx >= width || dy >= height) continue;
          const idx = indices[y * iw + x]!;
          const entry = table[idx];
          if (!entry) continue; // index past the table: leave the pixel as-is
          const i = (dy * width + dx) * 4;
          if (pendingTransparent !== null && idx === pendingTransparent) {
            // A transparent-index pixel is INVISIBLE, not absent: the palette RGB
            // stays and only the alpha drops. Skipping the write entirely would
            // leave stale pixels from a kept previous frame in the colour channels.
            rgba[i] = entry[0];
            rgba[i + 1] = entry[1];
            rgba[i + 2] = entry[2];
            rgba[i + 3] = 0;
            continue;
          }
          rgba[i] = entry[0];
          rgba[i + 1] = entry[1];
          rgba[i + 2] = entry[2];
          rgba[i + 3] = 255;
        }
      }

      frames.push({ rgba, delayMs: pendingDelayMs });
      beforePrevious = previous;
      previous = rgba;
      pendingDelayMs = 0;
      pendingTransparent = null;
      pendingDisposal = 0;
      continue;
    }

    // Any other block: skip it.
    pos = skipSubBlocks(buf, pos);
  }

  if (frames.length === 0) throw new Error("not a GIF");
  return { width, height, loop, frames };
}

/** True when the bytes carry a GIF87a/89a magic, without paying for a decode. */
export function looksLikeGif(bytes: Uint8Array): boolean {
  if (bytes.length < 6) return false;
  return (
    bytes[0] === 0x47 && // G
    bytes[1] === 0x49 && // I
    bytes[2] === 0x46 && // F
    bytes[3] === 0x38 && // 8
    (bytes[4] === 0x37 || bytes[4] === 0x39) && // 7 or 9
    bytes[5] === 0x61 // a
  );
}
