// designerSave — the pure "where does this save go, and in what shape" decision.
//
// WHY PURE: saving is the one Designer action that writes to the operator's
// project_dir, so its routing rules deserve a test rather than a click. The rules:
//
//  - a PROJECT asset saves back to ITS OWN PATH. Editing a sprite must not create
//    `hero-1.png`; overwriting the file the operator opened is what they expect.
//  - a URL asset (a chat attachment, an MCP image) has no project path yet, so it
//    needs one from the operator. Guessing a path would drop a file somewhere they
//    did not ask for.
//  - `.aseprite` cannot be written as one file: Aseprite's format is a container,
//    and this Designer READS it but does not write it (see lib/designer/aseprite.ts).
//    It saves the sprite as PNG frames + an Aseprite JSON sheet — the pair Aseprite
//    itself imports — and says so, rather than pretending to have written a binary.
//  - no project bound means nowhere to save: that is an error, not a silent no-op.

// extOf/DesignerKind live in assetKind; DesignerAsset (the project-vs-URL
// discriminator) lives in asset.ts. Both are pure, so importing them here costs nothing.
import { extOf, type DesignerKind } from "@/lib/designer/assetKind";
import type { DesignerAsset } from "@/lib/designer/asset";

export type SaveMode = "text" | "png" | "gif" | "aseprite-sidecars" | "xlsx";

export interface PlanSaveInput {
  asset: DesignerAsset;
  /** The surface the asset is open in — decides text vs binary encoding. */
  kind: DesignerKind;
  projectId: string;
  /**
   * A path the operator typed for a URL asset ("Save as"). Required when the
   * asset has no project path of its own.
   */
  savePathInput?: string;
}

export type PlanSaveResult =
  | { ok: true; path: string; mode: SaveMode }
  | { ok: false; reason: string };

/**
 * planSave — the destination and encoding for one save.
 *
 * NEVER throws: the caller shows `reason` in a toast, so a thrown error would
 * surface as a crash rather than a sentence.
 */
export function planSave(input: PlanSaveInput): PlanSaveResult {
  const { asset, kind, projectId } = input;

  if (!projectId) {
    // "No project bound" is the common case: a Designer opened from a conversation
    // that has no project. Saving has nowhere to go, and saying so beats a
    // silent success.
    return { ok: false, reason: "No project bound — open a project to save edits." };
  }

  // THE ASSET'S PROJECT WINS, AND A MISMATCH IS REFUSED.
  //
  // A project asset's path is RELATIVE TO ITS OWN project root. Writing it against a
  // different project id resolves inside the wrong root, and the server refuses with
  // "path is outside the project directory" — which is what an operator saw after
  // opening a file from the file rail's project while the conversation sat on another.
  // Saying which two projects disagree is far more useful than a containment error.
  if (asset.source === "project" && asset.projectId !== projectId) {
    return {
      ok: false,
      reason:
        "This file belongs to a different project than the one being saved to — reopen it from its own project.",
    };
  }

  // A project asset always saves back to its own path — EXCEPT a JPEG, which cannot be
  // encoded at all (see jpegSaveTarget), so it redirects to a sibling PNG.
  if (asset.source === "project") {
    if (!asset.path) return { ok: false, reason: "This asset has no path to save to." };
    const jpeg = jpegSaveTarget(asset.path);
    if (jpeg) return { ok: true, path: jpeg, mode: "png" };
    return { ok: true, path: asset.path, mode: modeForKind(kind, asset.path) };
  }

  // A URL asset needs a destination from the operator.
  const typed = (input.savePathInput ?? "").trim();
  if (!typed) {
    return {
      ok: false,
      reason: "Choose a path to save this file to — it came from the chat, not the project.",
    };
  }
  // Normalise so a leading "/" or "./" cannot escape project_dir: the RPC is
  // project-relative, and an absolute path would either fail or land outside.
  const path = typed.replace(/^\.?\/+/, "");
  if (!path || path.includes("\0")) {
    return { ok: false, reason: "That is not a valid project-relative path." };
  }
  return { ok: true, path, mode: modeForKind(kind, path) };
}

/**
 * jpegSaveTarget — where a `.jpg`/`.jpeg` asset's save actually goes, or "" when it isn't one.
 *
 * WHY NOT OVERWRITE: the pixel editor holds RGBA and encodes PNG (lib/designer/png.ts); there is no
 * JPEG encoder here, and writing PNG bytes into a file named `.jpg` would leave the operator with a
 * file their tools reject. So the save goes to the sibling `<base>.png` and the caller names it in
 * the toast — an honest new file beats a corrupt one. DECISION (revisitable) if a JPEG encoder ever
 * lands in the Designer.
 */
export function jpegSaveTarget(path: string): string {
  const ext = extOf(path);
  if (ext !== ".jpg" && ext !== ".jpeg") return "";
  return `${path.replace(/\.(jpg|jpeg)$/i, "")}.png`;
}

/**
 * modeForKind — the encoding for a path.
 *
 * A `.gif` saves as GIF, a `.aseprite`/`.ase` as the PNG+JSON sidecar pair, an `.xlsx`
 * as workbook bytes, and everything else the Designer can render as text — svg, html,
 * markdown (`.md`/`.mdx`) and csv/tsv all save as UTF-8 of the working text — or PNG
 * (a raster the editor holds as pixels).
 */
export function modeForKind(kind: DesignerKind, path: string): SaveMode {
  // THE EXTENSION DECIDES, not the surface: an asset saved as `.png` is a PNG even
  // if the surface that opened it was the SVG one (a `.png` opened from Files is
  // pixel, but a surface mismatch must not silently write binary as text).
  const ext = extOf(path);
  if (ext === ".gif") return "gif";
  if (ext === ".aseprite" || ext === ".ase") return "aseprite-sidecars";
  // A workbook is never text: the caller encodes it through encodeTable("xlsx", sheets).
  if (ext === ".xlsx") return "xlsx";
  if (ext === ".png" || ext === ".webp" || kind === "pixel") return "png";
  return "text";
}

/**
 * sidecarPaths — the file names an `.aseprite` save writes alongside the sprite.
 *
 * Aseprite imports a JSON sheet next to a PNG, so this pair is what round-trips.
 * Exported so the UI can tell the operator which files to expect BEFORE saving.
 */
export function sidecarPaths(path: string): { sheet: string; image: string } {
  const base = path.replace(/\.(aseprite|ase)$/i, "");
  return { image: `${base}.png`, sheet: `${base}.json` };
}

/**
 * draftSiblingPath — where a "Save draft" writes, given the asset's own path.
 *
 * `art/hero.png` → `art/hero.draft.png`. A SIBLING, not a hidden working folder, because
 * the point of a draft is that it is inspectable: it shows up in Files, an agent can read
 * it, and `git status` tells the truth about it. Anything else is a file the operator has
 * to be told how to find.
 *
 * WHY THE EXTENSION IS PRESERVED: the draft is the same FORMAT as its original (a PNG
 * draft is a PNG), so an extension-swapping name like `hero.png.draft` would produce a
 * file whose own tools reject it. Inserting `.draft` before the extension keeps it openable.
 *
 * An extension-less path gets `.draft` appended, so the function is total rather than
 * silently returning the original (which would make "Save draft" overwrite it — exactly
 * the mistake the two buttons exist to prevent).
 */
export function draftSiblingPath(path: string): string {
  const dot = path.lastIndexOf(".");
  const slash = path.lastIndexOf("/");
  // A dot in a DIRECTORY name (`art.v2/hero`) is not an extension.
  if (dot <= slash || dot === path.length - 1) return `${path}.draft`;
  return `${path.slice(0, dot)}.draft${path.slice(dot)}`;
}
