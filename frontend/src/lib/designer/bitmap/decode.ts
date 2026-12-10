// decode — bytes to a full-resolution ImageData, with NO size ceiling of its own.
//
// WHY THIS IS SEPARATE FROM raster.ts: raster.loadPixels answers "give me pixels for
// the 512 px pixel model", which is why it now refuses anything larger. The bitmap
// surface needs the same decode WITHOUT that ceiling — its limit is the probed
// canvas budget, applied by the caller before allocating anything.
//
// IT STILL DECODES AT NATIVE SIZE. No scaling, no resampling: the document must be
// the operator's real image, because a shrunk document saved back over the original
// is the exact failure this surface replaces.
//
// UNLIKE loadPixels IT DOES NOT LEAK AN OBJECT URL. The blob URL is revoked in a
// finally block; the old path created one per load and never released it.

/** A decoded raster at its native dimensions. */
export interface DecodedRaster {
  imageData: ImageData;
  width: number;
  height: number;
}

/**
 * isRasterImage — can the DOM decoder handle this MIME?
 *
 * WHY THE GUARD EXISTS: taking the default surface for EVERY image-kind asset meant a
 * conversation ARTIFACT markdown file was handed to the raster decoder the moment it was
 * opened in the Designer. `new Image()` cannot decode markdown, so it fired `onerror` and
 * reported "could not decode this image" — for a .md file. A decoder that refuses what it
 * cannot decode must say so before it is called, not after.
 *
 * `image/svg+xml` is deliberately absent: an SVG is markup, the Designer edits it as TEXT,
 * and decoding it to pixels would be the wrong surface entirely.
 */
export function isRasterImage(mimeType?: string, name?: string): boolean {
  if (mimeType) {
    const bare = mimeType.split(";")[0]!.trim().toLowerCase();
    if (bare === "image/png" || bare === "image/jpeg" || bare === "image/gif" ||
        bare === "image/webp" || bare === "image/bmp" || bare === "image/avif") {
      return true;
    }
    if (bare === "image/svg+xml" || bare.startsWith("text/")) return false;
  }
  // Fall back to the extension when there is no useful MIME (a blob src, an API path).
  if (name) {
    const ext = name.slice(name.lastIndexOf(".")).toLowerCase();
    return [".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".avif"].includes(ext);
  }
  return false;
}

/**
 * decodeRaster — PNG/JPEG/WebP/GIF bytes to ImageData at native size.
 *
 * Throws an operator-readable message when the platform has no DOM decoder or the
 * bytes are not a decodable image. It does NOT enforce a size limit — see the
 * header: the budget is the caller's decision, because only the caller knows the
 * probed budget for this browser.
 */
export async function decodeRaster(bytes: Uint8Array, mimeType?: string, name?: string): Promise<DecodedRaster> {
  // REFUSE A NON-RASTER BEFORE ALLOCATING ANYTHING. `new Image()` on markdown fails with a
  // message about images, which is a lie about the file the operator opened.
  if (!isRasterImage(mimeType, name)) {
    throw new Error(
      `${name ?? "this file"} is not a raster image — the pixel editor cannot open it.`,
    );
  }
  if (typeof document === "undefined" || typeof Image === "undefined") {
    throw new Error("this environment cannot decode images (no DOM)");
  }
  // `new Uint8Array(bytes)` gives an ArrayBuffer-backed copy, which Blob accepts
  // without widening the caller's buffer type.
  const blob = new Blob([new Uint8Array(bytes)], {
    type: mimeType && mimeType.startsWith("image/") ? mimeType : "image/png",
  });
  const url = URL.createObjectURL(blob);
  try {
    const img = new Image();
    img.src = url;
    await new Promise<void>((resolve, reject) => {
      img.onload = () => resolve();
      img.onerror = () => reject(new Error("could not decode this image"));
    });
    const width = img.naturalWidth || img.width;
    const height = img.naturalHeight || img.height;
    if (width <= 0 || height <= 0) throw new Error("this image reports no dimensions");

    const canvas = document.createElement("canvas");
    canvas.width = width;
    canvas.height = height;
    const c = canvas.getContext("2d", { willReadFrequently: false });
    if (!c) throw new Error("this browser cannot open a 2D canvas");
    c.drawImage(img, 0, 0);
    const imageData = c.getImageData(0, 0, width, height);
    // Release the backing store: a 2208x1800 readback is ~15.9 MiB and the
    // document now owns its own canvas.
    canvas.width = 0;
    canvas.height = 0;
    return { imageData, width, height };
  } finally {
    URL.revokeObjectURL(url);
  }
}
