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
  | { source: "url"; src: string; name: string; mimeType: string };

/**
 * assetKey — a stable string for React `key`/dedup.
 *
 * Both halves matter: switching files must remount the editor (dropping its
 * undo history, which belongs to the other document) and re-selecting the SAME
 * file must not.
 */
export function assetKey(a: DesignerAsset): string {
  return a.source === "project"
    ? `project:${a.projectId}:${a.path}`
    : `url:${a.mimeType}|${a.name}|${a.src}`;
}

/** assetLabel — the short name shown in the Designer header. */
export function assetLabel(a: DesignerAsset): string {
  return a.source === "project" ? baseName(a.path) : a.name || "image";
}

/**
 * assetPath — the project-relative path, or "" for a URL asset (it has none
 * until the operator picks one to save to).
 */
export function assetPath(a: DesignerAsset): string {
  return a.source === "project" ? a.path : "";
}

function baseName(p: string): string {
  if (!p) return "";
  return p.slice(p.lastIndexOf("/") + 1);
}
