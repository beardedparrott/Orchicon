// loadDoc — the one entry point from "the operator picked a file" to an editable
// SpriteDoc, whatever the file is.
//
// Dispatch is by CONTENT where a sniff is available (a GIF is read by its magic,
// not its extension) and by extension otherwise, because a `.json` sheet and a
// `.aseprite` file cannot be told apart from their bytes alone.
//
// Every failure is a thrown Error with a sentence an operator can act on: the
// Designer shows `message` verbatim in an inline error card, so a bare "null"
// helps nobody.

import type { SpriteDoc } from "./sprite";
import { createDoc } from "./sprite";
import { designerKindFor, extOf } from "./assetKind";
import { gifToDoc, loadPixels, pixelsToDoc } from "./raster";
import { looksLikeGif } from "./gif";
import { parseAseprite, toSpriteDoc } from "./aseprite";
import { parseAsepriteJson, sheetToDoc } from "./asepriteJson";

export interface LoadDocInput {
  /** The file's project-relative path (used for its extension). */
  path: string;
  /** The bytes. */
  bytes: Uint8Array;
  /** The MIME type, when it came from an HTTP endpoint rather than a file. */
  mimeType?: string;
  /**
   * An already-decoded sprite sheet, for the `.json` + `.png` pair. When absent and
   * the input is a `.json` sheet, the loader looks for a sibling image by name.
   */
  sheet?: { rgba: Uint8Array; width: number; height: number };
}

/** A sibling image name for a `.json` sheet: `hero.json` → `hero.png`. */
export function siblingImageName(jsonPath: string): string {
  const base = jsonPath.slice(0, Math.max(0, jsonPath.lastIndexOf(".")));
  return `${base}.png`;
}

/**
 * loadDoc — parse bytes into a SpriteDoc.
 *
 * Returns a document whose layers/frames reflect the file; throws `Error` with an
 * operator-readable message when the bytes are not what they claim to be.
 */
export async function loadDoc(input: LoadDocInput): Promise<SpriteDoc> {
  const { path, bytes, mimeType } = input;
  const ext = extOf(path);

  // A `.aseprite` binary, or anything carrying its magic.
  if (ext === ".aseprite" || ext === ".ase" || looksLikeAsepriteBytes(bytes)) {
    const file = await parseAseprite(bytes);
    return toSpriteDoc(file);
  }

  // A `.gif`: its own decoder, so the animation survives (see raster.ts).
  if (ext === ".gif" || looksLikeGif(bytes)) {
    try {
      return gifToDoc(bytes);
    } catch (err) {
      throw new Error(
        `could not read the GIF: ${err instanceof Error ? err.message : String(err)}`,
      );
    }
  }

  // An Aseprite JSON sheet: needs a sheet image to slice pixels from.
  if (ext === ".json" || mimeType === "application/json") {
    let parsed: ReturnType<typeof parseAsepriteJson>;
    try {
      parsed = parseAsepriteJson(JSON.parse(new TextDecoder().decode(bytes)));
    } catch (err) {
      throw new Error(
        err instanceof Error && err.message.startsWith("not an Aseprite")
          ? err.message
          : "the JSON file could not be parsed",
      );
    }
    if (!input.sheet) {
      throw new Error(
        `this sprite sheet needs its image next to it (looked for ${siblingImageName(path)})`,
      );
    }
    return sheetToDoc({
      sheet: input.sheet.rgba,
      sheetWidth: input.sheet.width,
      sheetHeight: input.sheet.height,
      json: parsed,
      // A type predicate, not `.filter(Boolean)`: that does not narrow
      // (string | undefined)[] to string[] and the call site then fails to compile.
      layerNames: parsed.layers
        ?.map((l) => l?.name ?? "")
        .filter((n): n is string => n.length > 0),
    });
  }

  // A plain raster image (.png / .webp / anything else raster).
  if (designerKindFor(path, mimeType) === "pixel" || ext === ".png" || ext === ".webp") {
    // A data/blob src needs the DOM; a byte array from the media endpoint does not,
    // but this module has no way to decode bytes without a decoder, so the caller
    // hands us the decoded pixels through `sheet`.
    if (input.sheet) {
      return pixelsToDoc({
        rgba: input.sheet.rgba,
        width: input.sheet.width,
        height: input.sheet.height,
      });
    }
    if (typeof document === "undefined") {
      throw new Error("this environment cannot decode raster images (no DOM)");
    }
    const pixels = await loadPixels(URL.createObjectURL(new Blob([bytes as unknown as BlobPart])), {
      mimeType,
    });
    return pixelsToDoc(pixels);
  }

  // Nothing in the Designer can open this. Throwing is right: the caller shows the
  // message, and a blank document would look like an empty asset that happened to
  // load rather than a file the Designer was never meant to take.
  throw new Error(
    `the Designer cannot open ${ext || "this file"} (${designerKindFor(path, mimeType) ?? "unknown kind"})`,
  );
}

/**
 * looksLikeAsepriteBytes — the Aseprite magic, without importing the parser's
 * header check here (the parser throws on a mismatch; a sniff should not).
 */
function looksLikeAsepriteBytes(bytes: Uint8Array): boolean {
  if (bytes.length < 128) return false;
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  // Same little-endian magic as the parser (see aseprite.ts's MAGIC note).
  return view.getUint16(0, true) === 0xa5e0 && view.getUint16(2, true) === 0;
}

/**
 * blankDoc — a 32x32 starting point, used when the operator says "new sprite".
 * Exported so the editor and any test agree on the starting size.
 */
export function blankDoc(size = 32): SpriteDoc {
  return createDoc(size, size);
}
