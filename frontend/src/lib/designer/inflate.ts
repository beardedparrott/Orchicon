// inflate — DEFLATE decompression for `.aseprite` cel data.
//
// WHY THIS IS ITS OWN MODULE: an Aseprite cel stores its pixels DEFLATE-compressed,
// and there is no zlib/pako dependency in frontend/package.json. The platform gives
// us `DecompressionStream`, which is DEFLATE with no supply-chain cost — available in
// every browser this Designer runs in and in Node 18+.
//
// THE AMBIGUITY IT RESOLVES: Aseprite's cel payload is zlib-framed (RFC 1950: a
// 2-byte header, the DEFLATE stream, a 4-byte Adler-32 trailer), but tools in the
// ecosystem also emit bare RFC 1951 streams. `DecompressionStream("deflate")` wants
// the framed form and `("deflate-raw")` the bare one, and a mismatch throws rather
// than degrading — so both are tried, framed first.

/**
 * inflate — DEFLATE bytes to plain bytes.
 *
 * Tries the zlib-framed stream first, then the raw one. A caller that needs to
 * distinguish "not DEFLATE" from "truncated" cannot, and does not need to: the
 * only outcome it acts on is "these bytes are not a cel".
 */
export async function inflate(data: Uint8Array): Promise<Uint8Array> {
  if (typeof DecompressionStream === "undefined") {
    // No platform DEFLATE (an old browser, or a worker without it). Saying so is
    // better than a silent empty cel.
    throw new Error("this browser cannot decompress .aseprite files (no DecompressionStream)");
  }
  const framed = new Blob([data as unknown as BlobPart])
    .stream()
    .pipeThrough(new DecompressionStream("deflate"));
  try {
    return await readAll(framed);
  } catch {
    // Not zlib-framed: fall back to the bare DEFLATE stream.
  }
  const raw = new Blob([data as unknown as BlobPart])
    .stream()
    .pipeThrough(new DecompressionStream("deflate-raw"));
  return readAll(raw);
}

/**
 * deflate — the inverse, for the (symmetric) cases a caller might want. Kept next
 * to `inflate` so the two framing choices stay documented in one place.
 */
export async function deflate(data: Uint8Array): Promise<Uint8Array> {
  if (typeof CompressionStream === "undefined") {
    throw new Error("this browser cannot compress data (no CompressionStream)");
  }
  const stream = new Blob([data as unknown as BlobPart])
    .stream()
    .pipeThrough(new CompressionStream("deflate"));
  return readAll(stream);
}

async function readAll(stream: ReadableStream<Uint8Array>): Promise<Uint8Array> {
  const chunks: Uint8Array[] = [];
  let total = 0;
  const reader = stream.getReader();
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    if (value) {
      chunks.push(value);
      total += value.length;
    }
  }
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    out.set(c, off);
    off += c.length;
  }
  return out;
}
