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

export type DesignerKind = "html" | "svg" | "pixel" | "markdown" | "table";

/**
 * Every extension the Designer can open, lower-case and dotted.
 *
 * `.jpg`/`.jpeg` are HERE because the Designer's link policy sends them to this surface (see
 * lib/projectLinks.ts DESIGNER_LINK_EXTS) and `raster.ts` decodes them through the platform's own
 * image decoder — nothing about the pixel editor is PNG-specific. They are NOT written back as JPEG:
 *
 * `.md`/`.mdx` and `.csv`/`.tsv`/`.xlsx` are HERE — the Designer opens and saves them — but they are
 * open-on-REQUEST kinds (see AUTO_OPEN_KINDS): a turn that merely MENTIONED README.md must not hijack
 * the chat with a Markdown editor.
 *
 * "OPEN-ON-REQUEST" DOES NOT MEAN "A TREE CLICK KEEPS THE FILE VIEW". A GUI chat FileRail click on
 * `data.csv` or `README.md` DOES open the Designer: the callback's presence is the request
 * (FileRail.tsx `selectFile`, gated on `isDesignerPath`), and only `/files` and `/executions` —
 * which pass no handler — keep the File view. See docs/tui-parity.md for the per-host rules.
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
  ".md",
  ".mdx",
  ".csv",
  ".tsv",
  ".xlsx",
] as const;

/**
 * XLSX_MIME — the Office Open XML workbook content type.
 *
 * A const because the media endpoint (internal/project/media.go) and useDesignerAsset both need the
 * SAME spelling to agree that a mime-typed attachment is a workbook.
 */
export const XLSX_MIME =
  "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";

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
  ".md": "markdown",
  ".mdx": "markdown",
  ".csv": "table",
  ".tsv": "table",
  ".xlsx": "table",
};

const MIME_TO_KIND: Record<string, DesignerKind> = {
  "image/svg+xml": "svg",
  "text/html": "html",
  "application/xhtml+xml": "html",
  "image/png": "pixel",
  "image/jpeg": "pixel",
  "image/gif": "pixel",
  "image/webp": "pixel",
  "text/markdown": "markdown",
  "text/x-markdown": "markdown",
  "text/csv": "table",
  "text/tab-separated-values": "table",
  [XLSX_MIME]: "table",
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
 * cannot render (a `.txt`, a PDF).
 *
 * NOTE a claimed kind is not an auto-opened one — markdown/table only open on an
 * explicit request (see AUTO_OPEN_KINDS / isAutoOpenPath).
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

/**
 * AUTO_OPEN_KINDS — the kinds the Designer may open WITHOUT an explicit request
 * (an auto-open after a turn, a FileRail tree click).
 *
 * WHY markdown/table ARE NOT IN HERE: `README.md` is edited constantly by agents, and
 * a File view that renders it is a better answer than an editor pane for most turns.
 * Claiming `.md` in EXT_TO_KIND would (a) auto-open the Designer on every README
 * edit and (b) make a tree click on README.md leave the rendered view. So those
 * kinds are open-on-REQUEST: the FileRail "Open in Designer" button (isDesignerPath)
 * is how the operator asks for them.
 */
export const AUTO_OPEN_KINDS: readonly DesignerKind[] = ["html", "svg", "pixel"];

/** isAutoOpenKind — true when a kind may open the Designer unprompted. */
export function isAutoOpenKind(kind: DesignerKind | null): boolean {
  return !!kind && AUTO_OPEN_KINDS.includes(kind);
}

/**
 * isAutoOpenPath — the path/name view of isAutoOpenKind.
 *
 * For a caller that only has a filename: an SVG opens, a README.md does not.
 */
export function isAutoOpenPath(pathOrName: string, mimeType?: string): boolean {
  return isAutoOpenKind(designerKindFor(pathOrName, mimeType));
}

/**
 * isWrittenAutoOpenPath — the path/name view of "should this open the Designer
 * because the turn WROTE it", as opposed to merely mentioning it.
 *
 * The union of the auto-open kinds (svg/html/pixel, always) and markdown: a `.md`
 * opens ONLY when the caller has established the file was WRITTEN by a tool call in
 * this turn (the `written` flag on AutoOpenCandidate, set by the hook's extract
 * step). A `.md` merely mentioned in prose, or read by read_file, does NOT pass this
 * gate — that is the whole reason it is split from isAutoOpenPath. Tables
 * (.csv/.tsv/.xlsx) stay open-on-request: the AC asks for auto-open of `.md` only.
 */
export function isWrittenAutoOpenPath(pathOrName: string, mimeType?: string): boolean {
  const kind = designerKindFor(pathOrName, mimeType);
  return isAutoOpenKind(kind) || kind === "markdown";
}

/**
 * TableFormat — the three tabular formats the Designer's table surface handles.
 *
 * Structurally identical to xlsx.ts's own `TableFormat`; duplicated (rather than
 * imported) so this leaf module stays free of the exceljs type graph.
 */
export type TableFormat = "csv" | "tsv" | "xlsx";

/**
 * tableFormatFor — which tabular format a path/name implies, or null.
 *
 * The extension decides (a query is stripped), the bare mime type is the fallback for
 * an attachment whose name carries no usable extension. Null means "not a table": a
 * `.txt`, a `.md`, an image.
 */
export function tableFormatFor(pathOrName: string, mimeType?: string): TableFormat | null {
  const ext = extOf(pathOrName);
  if (ext === ".csv") return "csv";
  if (ext === ".tsv" || ext === ".tab") return "tsv";
  if (ext === ".xlsx") return "xlsx";
  if (!mimeType) return null;
  const bare = mimeType.split(";")[0]!.trim().toLowerCase();
  if (bare === "text/csv") return "csv";
  if (bare === "text/tab-separated-values") return "tsv";
  if (bare === XLSX_MIME) return "xlsx";
  return null;
}
