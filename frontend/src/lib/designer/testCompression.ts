// testCompression — the platform's DEFLATE, exposed for tests.
//
// WHY A SEPARATE MODULE: `aseprite.ts` inflates through the browser's
// DecompressionStream, and a test that needs to BUILD a compressed cel has to go
// through CompressionStream. Importing the production module's helper from a test
// would make the test pass by construction; keeping the two directions side by
// side here at least makes the framing choice visible in one place.
//
// `CompressionStream("deflate")` emits the zlib-framed (RFC 1950) form, which is
// what Aseprite stores and what `inflate()` tries first.

/** Compress with the platform DEFLATE (zlib framing). */
export async function compressForTest(data: Uint8Array): Promise<Uint8Array> {
  if (typeof CompressionStream === "undefined") {
    throw new Error("this environment has no CompressionStream");
  }
  const stream = new Blob([data as unknown as BlobPart])
    .stream()
    .pipeThrough(new CompressionStream("deflate"));
  const chunks: Uint8Array[] = [];
  const reader = stream.getReader();
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    if (value) chunks.push(value);
  }
  let total = 0;
  for (const c of chunks) total += c.length;
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    out.set(c, off);
    off += c.length;
  }
  return out;
}
