// The two things the DesignerCanvas can be pointed at.
//
// A PROJECT asset is a file under `project_dir`: text (svg/html) is read through
// ReadProjectFile and binary (png/gif/webp/aseprite) through the media endpoint,
// because ReadProjectFile returns `is_binary` with an EMPTY body for binaries.
//
// A URL asset is a blob/data/API src that the chat produced (an "Open in
// Designer" click, an MCP image attachment). It is session-scoped — a `blob:`
// URL dies with the tab — which is exactly why the route keeps it in `useState`
// and never in `usePersistentState`.

export type DesignerAsset =
  | { source: "project"; projectId: string; path: string }
  /**
   * An ABSOLUTE host path with NO project association.
   *
   * WHY THIS IS A THIRD KIND rather than a project asset with an absolute path: a project
   * path is relative to its project root, and that root is the authorization for the write.
   * A file in /tmp — where an agent drops its output — has no such root and never will, and
   * pretending otherwise is what produced "path is outside the project directory". This kind
   * goes through /api/v1/files/absolute, which takes absolute paths only and audits writes.
   */
  | { source: "absolute"; path: string }
  | { source: "url"; src: string; name: string; mimeType: string };

/**
 * assetKey — a stable string for React `key`/dedup.
 *
 * Both halves matter: switching files must remount the editor (dropping its
 * undo history, which belongs to the other document) and re-selecting the SAME
 * file must not.
 */
export function assetKey(a: DesignerAsset): string {
  if (a.source === "project") return `project:${a.projectId}:${a.path}`;
  if (a.source === "absolute") return `absolute:${a.path}`;
  return `url:${a.mimeType}|${a.name}|${a.src}`;
}

/** assetLabel — the short name shown in the Designer header. */
export function assetLabel(a: DesignerAsset): string {
  if (a.source === "project" || a.source === "absolute") return baseName(a.path);
  return a.name || "image";
}

/**
 * assetPath — the project-relative path, or "" for a URL asset (it has none
 * until the operator picks one to save to).
 */
export function assetPath(a: DesignerAsset): string {
  if (a.source === "project" || a.source === "absolute") return a.path;
  return "";
}

function baseName(p: string): string {
  if (!p) return "";
  return p.slice(p.lastIndexOf("/") + 1);
}
