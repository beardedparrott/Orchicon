// Which Designer surfaces an asset belongs to, decided from its NAME and (when
// there is one) its MIME type.
//
// WHY THE EXTENSION COMES FIRST: a chat image attachment usually arrives with a
// src and a name that is not a real path (`image.png`, or a blob ref), while a
// project asset always has a path. The extension is the one signal both carry,
// so it decides; the mime type is the FALLBACK for a src with no useful name
// (`blob:…`, `data:…`, an MCP image block).
//
// `.aseprite` is a pixel document (its own binary format); `.ase` is the older
// extension some exports still use.

export type DesignerKind = "html" | "svg" | "pixel";

/**
 * Every extension the Designer can open, lower-case and dotted.
 *
 * `.jpg`/`.jpeg` are HERE because the Designer's link policy sends them to this surface (see
 * lib/projectLinks.ts DESIGNER_LINK_EXTS) and `raster.ts` decodes them through the platform's own
 * image decoder — nothing about the pixel editor is PNG-specific. They are NOT written back as JPEG:
 * the editor holds RGBA and encodes PNG, so `designerSave.planSave` redirects a `.jpg` save to a
 * sibling `.png` rather than writing PNG bytes into a `.jpg`.
 */
export const DESIGNER_EXTS = [
  ".svg",
  ".html",
  ".htm",
  ".png",
  ".jpg",
  ".jpeg",
  ".gif",
  ".webp",
  ".aseprite",
  ".ase",
] as const;

const EXT_TO_KIND: Record<string, DesignerKind> = {
  ".svg": "svg",
  ".html": "html",
  ".htm": "html",
  ".png": "pixel",
  ".jpg": "pixel",
  ".jpeg": "pixel",
  ".gif": "pixel",
  ".webp": "pixel",
  ".aseprite": "pixel",
  ".ase": "pixel",
};

const MIME_TO_KIND: Record<string, DesignerKind> = {
  "image/svg+xml": "svg",
  "text/html": "html",
  "application/xhtml+xml": "html",
  "image/png": "pixel",
  "image/jpeg": "pixel",
  "image/gif": "pixel",
  "image/webp": "pixel",
};

/**
 * extOf — the lower-case dotted extension of a path or name ("" when none).
 *
 * A query/fragment is stripped first, because a chat attachment src can carry
 * one (`image.png?download=1`) and `split(".")` would then return the query.
 */
export function extOf(pathOrName: string): string {
  if (!pathOrName) return "";
  const cleaned = pathOrName.split(/[?#]/)[0]!;
  const base = cleaned.slice(cleaned.lastIndexOf("/") + 1);
  const dot = base.lastIndexOf(".");
  if (dot <= 0 || dot === base.length - 1) return "";
  return base.slice(dot).toLowerCase();
}

/** baseName — the last path segment of a path (POSIX separators only). */
export function baseName(pathOrName: string): string {
  if (!pathOrName) return "";
  const cleaned = pathOrName.split(/[?#]/)[0]!;
  return cleaned.slice(cleaned.lastIndexOf("/") + 1);
}

/**
 * kindForExt — the Designer kind for a bare extension, or null.
 * Accepts ".png" and "png" alike, so a caller holding either works.
 */
export function kindForExt(ext: string): DesignerKind | null {
  if (!ext) return null;
  const dotted = ext.startsWith(".") ? ext.toLowerCase() : `.${ext.toLowerCase()}`;
  return EXT_TO_KIND[dotted] ?? null;
}

/**
 * designerKindFor — the kind for a path/name, falling back to its mime type.
 * Returns null when neither signal matches: the Designer must not claim files it
 * cannot render (a `.txt`, a `.md`, a PDF).
 */
export function designerKindFor(
  pathOrName: string,
  mimeType?: string,
): DesignerKind | null {
  const byExt = kindForExt(extOf(pathOrName));
  if (byExt) return byExt;
  if (!mimeType) return null;
  // Mime types can carry parameters (`image/svg+xml; charset=utf-8`).
  const bare = mimeType.split(";")[0]!.trim().toLowerCase();
  return MIME_TO_KIND[bare] ?? null;
}

/** isDesignerPath — true when the path names a file the Designer can open. */
export function isDesignerPath(pathOrName: string): boolean {
  return DESIGNER_EXTS.includes(extOf(pathOrName) as (typeof DESIGNER_EXTS)[number]);
}
