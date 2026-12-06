// png — an RGBA→PNG encoder, for the pixel editor's export.
//
// WHY NOT canvas.toBlob: the editor HAS a canvas, so `toBlob` is the lazy answer,
// but it is asynchronous, browser-only and returns a blob the caller has to convert
// back to bytes for WriteProjectFile. A PNG is also the simplest of the container
// formats — one filter type (0 = none), one colour type (6 = truecolour with alpha)
// — and the only hard part, DEFLATE, the platform already provides.
//
// COLOUR TYPE 6, bit depth 8, no interlace: every pixel is one RGBA quartet.
// A palette-based PNG would be smaller for a 16-colour sprite, but truecolour is
// what every downstream tool assumes and the sizes are trivial at sprite scale.

/** The PNG signature, verbatim. */
const SIGNATURE = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];

// ---------------------------------------------------------------------------
// CRC32 (PNG requires one per chunk)
// ---------------------------------------------------------------------------

let CRC_TABLE: Uint32Array | null = null;

function crcTable(): Uint32Array {
  if (CRC_TABLE) return CRC_TABLE;
  const table = new Uint32Array(256);
  for (let n = 0; n < 256; n += 1) {
    let c = n;
    for (let k = 0; k < 8; k += 1) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    table[n] = c >>> 0;
  }
  CRC_TABLE = table;
  return table;
}

/** CRC32 of `bytes`, as an unsigned 32-bit int. */
export function crc32(bytes: Uint8Array): number {
  const table = crcTable();
  let crc = 0xffffffff;
  for (let i = 0; i < bytes.length; i += 1) {
    crc = table[(crc ^ bytes[i]!) & 0xff]! ^ (crc >>> 8);
  }
  return (crc ^ 0xffffffff) >>> 0;
}

/** A PNG chunk: length, type, data, CRC. */
function chunkBytes(type: string, data: Uint8Array): Uint8Array {
  const out = new Uint8Array(12 + data.length);
  const view = new DataView(out.buffer);
  view.setUint32(0, data.length, false); // big-endian, per the PNG spec
  for (let i = 0; i < 4; i += 1) out[4 + i] = type.charCodeAt(i);
  out.set(data, 8);
  const crc = crc32(out.subarray(4, 8 + data.length));
  view.setUint32(8 + data.length, crc, false);
  return out;
}

// ---------------------------------------------------------------------------
// encodePng
// ---------------------------------------------------------------------------

/**
 * rgbaToPngBytes — an RGBA buffer to PNG bytes.
 *
 * The scanlines are prefixed with filter byte 0 (None) each, which is what PNG
 * requires; the DEFLATE step then compresses them. Filter choice is a size
 * optimisation, not a correctness one, and 0 is the one every decoder handles.
 */
export async function rgbaToPngBytes(
  rgba: Uint8Array,
  width: number,
  height: number,
): Promise<Uint8Array> {
  if (typeof CompressionStream === "undefined") {
    throw new Error("this browser cannot write PNG files (no CompressionStream)");
  }
  if (width <= 0 || height <= 0) throw new Error("PNG dimensions must be positive");
  const expected = width * height * 4;
  if (rgba.length < expected) {
    throw new Error(`PNG buffer is ${rgba.length} bytes, expected ${expected}`);
  }

  // Scanlines: one filter byte per row, then that row's RGBA bytes.
  const stride = width * 4;
  const raw = new Uint8Array((stride + 1) * height);
  for (let y = 0; y < height; y += 1) {
    raw[y * (stride + 1)] = 0; // filter: None
    raw.set(rgba.subarray(y * stride, y * stride + stride), y * (stride + 1) + 1);
  }

  const stream = new Blob([raw as unknown as BlobPart])
    .stream()
    .pipeThrough(new CompressionStream("deflate"));
  const idat = new Uint8Array(await new Response(stream).arrayBuffer());

  // IHDR: width, height, bit depth 8, colour type 6, compression 0, filter 0,
  // interlace 0 — all big-endian.
  const ihdr = new Uint8Array(13);
  const iv = new DataView(ihdr.buffer);
  iv.setUint32(0, width, false);
  iv.setUint32(4, height, false);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 6; // colour type: truecolour with alpha
  ihdr[10] = 0; // compression: deflate
  ihdr[11] = 0; // filter: adaptive
  ihdr[12] = 0; // interlace: none

  const parts = [
    new Uint8Array(SIGNATURE),
    chunkBytes("IHDR", ihdr),
    chunkBytes("IDAT", idat),
    chunkBytes("IEND", new Uint8Array(0)),
  ];
  const total = parts.reduce((n, p) => n + p.length, 0);
  const out = new Uint8Array(total);
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.length;
  }
  return out;
}

/** A `data:image/png` URI for the bytes, for a preview `<img>` or a download link. */
export function pngDataUrl(bytes: Uint8Array): string {
  let binary = "";
  const CHUNK = 0x8000;
  for (let off = 0; off < bytes.length; off += CHUNK) {
    binary += String.fromCharCode(...bytes.subarray(off, off + CHUNK));
  }
  return `data:image/png;base64,${btoa(binary)}`;
}
