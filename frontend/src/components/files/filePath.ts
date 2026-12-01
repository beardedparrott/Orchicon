// filePath — lexical containment helpers for the project file tree.
//
// THE BACKEND ALREADY ENFORCES CONTAINMENT (internal/project/readfile.go:
// contextfiles.ResolveWithin + protectedpath checks, and ListProjectFiles comes
// back as CodeInternal for an escape attempt). These helpers are the CLIENT half
// of the same rule, and they exist so the rail cannot even RENDER a node above
// the project root: the tree is rooted at project_dir and has no parent-above-
// root control, so a stray `..` in a path is dropped rather than navigated to.
//
// They are pure string operations on purpose (node tests, no jsdom).

/** normaliseSlashes makes Windows and POSIX paths comparable. */
export function normaliseSlashes(p: string): string {
  return p.replace(/\\/g, "/");
}

/** stripTrailingSlash removes trailing slashes (but keeps a lone "/"). */
export function stripTrailingSlash(p: string): string {
  if (p.length <= 1) return p;
  return p.replace(/\/+$/, "") || "/";
}

/** dirnameOf is the parent of a path, using either slash. */
export function dirnameOf(p: string): string {
  const s = stripTrailingSlash(normaliseSlashes(p));
  const i = s.lastIndexOf("/");
  if (i < 0) return "";
  if (i === 0) return "/";
  return s.slice(0, i);
}

/**
 * isWithinRoot reports whether `path` is `root` itself or a descendant of it.
 *
 * A `..` SEGMENT ANYWHERE is rejected outright, even when it would resolve back
 * inside: the rail never offers an escape, so a path that spells one is a
 * contract violation rather than a navigation the UI should honour.
 */
export function isWithinRoot(root: string, path: string): boolean {
  if (!root || !path) return false;
  const r = stripTrailingSlash(normaliseSlashes(root));
  const p = stripTrailingSlash(normaliseSlashes(path));
  if (hasParentEscape(p)) return false;
  if (p === r) return true;
  return p.startsWith(r.endsWith("/") ? r : `${r}/`);
}

/** hasParentEscape reports whether any segment of `path` is `..`. */
export function hasParentEscape(path: string): boolean {
  return normaliseSlashes(path)
    .split("/")
    .some((seg) => seg === "..");
}

/**
 * relativeTo returns `path` relative to `root`, or null when it is not a
 * descendant. The rail only ever uses relative paths for display (the tree is
 * rooted at project_dir), never to build a request.
 */
export function relativeTo(root: string, path: string): string | null {
  if (!isWithinRoot(root, path)) return null;
  const r = stripTrailingSlash(normaliseSlashes(root));
  const p = stripTrailingSlash(normaliseSlashes(path));
  if (p === r) return "";
  return p.slice(r.length + 1);
}

/**
 * rootOfEntries derives the project root from a directory listing.
 *
 * A directory listing is homogeneous by definition — every entry is a direct
 * child of the ONE directory that was listed — so their shared parent IS that
 * directory, i.e. project_dir. The RPC reports each entry's absolute path but
 * never the root itself, so this is how the client learns it.
 *
 * The MAJORITY parent is taken rather than the first entry's: a listing that
 * disagrees about its own parent already violates the contract, and picking the
 * majority keeps a single rogue row (which containedEntries then drops) from
 * re-rooting the whole tree above project_dir. With no entries there is no root
 * to derive and "" is returned.
 */
export function rootOfEntries(entries: ReadonlyArray<{ path: string }>): string {
  const counts = new Map<string, number>();
  const order: string[] = [];
  for (const e of entries) {
    const parent = dirnameOf(e.path);
    if (parent === "") continue;
    if (!counts.has(parent)) order.push(parent);
    counts.set(parent, (counts.get(parent) ?? 0) + 1);
  }
  let best = "";
  let bestCount = 0;
  for (const parent of order) {
    const n = counts.get(parent) ?? 0;
    // Strictly greater, so a tie keeps the first-seen parent.
    if (n > bestCount) {
      best = parent;
      bestCount = n;
    }
  }
  return best;
}

/**
 * containedEntries filters a listing to the entries the rail may render.
 *
 * A child whose path is not under `root` is DROPPED — it cannot be displayed
 * and it must not become a navigation target.
 */
export function containedEntries<T extends { path: string }>(
  root: string,
  entries: ReadonlyArray<T>,
): T[] {
  if (!root) return entries.slice();
  return entries.filter((e) => isWithinRoot(root, e.path));
}
