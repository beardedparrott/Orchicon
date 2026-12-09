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
 * decodeRaster — PNG/JPEG/WebP/GIF bytes to ImageData at native size.
 *
 * Throws an operator-readable message when the platform has no DOM decoder or the
 * bytes are not a decodable image. It does NOT enforce a size limit — see the
 * header: the budget is the caller's decision, because only the caller knows the
 * probed budget for this browser.
 */
export async function decodeRaster(bytes: Uint8Array, mimeType?: string): Promise<DecodedRaster> {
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
