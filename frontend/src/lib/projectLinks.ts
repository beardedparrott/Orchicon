// projectLinks — turning a path a MODEL WROTE into something this SPA can act on.
//
// WHY PURE: this decides what a piece of transcript prose becomes on screen — an inline
// image, a button that opens a file, or nothing at all — and it is the boundary between
// "text a model emitted" and "a request this client makes". That deserves a test table
// rather than a click, and it can be written with no React at all.
//
// THE PROBLEM IT SOLVES. A model asked to reference the operator's own work writes what it
// sees on its own filesystem: `monster_1796495999669.jpg`, `./src/main.ts`, or
// `file:///home/ops/game/art/hero.png`. None of those survive react-markdown's URL
// sanitiser (media.tsx's isSafeMediaSrc rejects relative paths and `file://` on purpose —
// see the rejection list there), so today they render as `[image not rendered: …]` and
// dead anchors. This module resolves them against the BOUND PROJECT and returns a
// project-relative path plus an optional line range; the callers then turn that into a
// `/api/v1/projects/{id}/media?path=…` URL or an in-app "open in File View / Designer"
// action.
//
// WHAT IT DELIBERATELY DOES NOT DO: it never turns an absolute path that is OUTSIDE
// projectDir into anything. Containment is checked here (so a link cannot name a file the
// operator never bound) and again server-side (internal/project/media.go), because the
// first check is a UI decision and the second is the security boundary.

import { extOf, isDesignerPath } from "@/lib/designer/assetKind";

/** A `#L10-L20` fragment, inclusive on both ends. */
export interface LineRange {
  start: number;
  end: number;
}

/** A resolved link: the project-relative path, and the line range it asked for. */
export interface ProjectLink {
  /** Project-relative, no leading `./` or `/`, no query string. */
  path: string;
  range: LineRange | null;
}

/**
 * DESIGNER_LINK_EXTS — links to these open the Designer rather than the file viewer.
 *
 * Raster + vector images, Aseprite's own format, and HTML (which the Designer renders in
 * its sandboxed preview). `.jpg`/`.jpeg` are here because assetKind maps them to the pixel
 * surface.
 */
export const DESIGNER_LINK_EXTS: readonly string[] = [
  ".png",
  ".jpg",
  ".jpeg",
  ".webp",
  ".gif",
  ".svg",
  ".aseprite",
  ".html",
  ".htm",
];

/**
 * MARKDOWN_LINK_EXTS — markdown links open the Designer's Markdown surface.
 *
 * WHY THESE ARE NOT IN DESIGNER_LINK_EXTS: that list is the IMAGE/media set, and its members
 * open a rendered visual surface. Markdown is a DOCUMENT surface — the Designer renders it and
 * lets the operator edit the source — so it earns its own list rather than being folded in with
 * the rasters. Kept separate so `linkTarget` composes them explicitly below.
 *
 * `.md`/`.mdx` also appear in ARTIFACT_LINK_EXTS, and that is NOT a conflict: artifacts are
 * files a turn wrote OUTSIDE projectDir and are resolved by `resolveArtifactLink` before this
 * ever runs. These are PROJECT markdown links, which have a real project path.
 */
export const MARKDOWN_LINK_EXTS: readonly string[] = [".md", ".mdx"];

/** INLINE_IMAGE_EXTS — the subset that can be drawn inline in prose as an <img>. */
export const INLINE_IMAGE_EXTS: readonly string[] = [
  ".png",
  ".jpg",
  ".jpeg",
  ".gif",
  ".webp",
  ".svg",
];

/**
 * ARTIFACT_LINK_EXTS — the extensions that qualify as conversation ARTIFACT links.
 *
 * Artifacts are the markdown files a turn writes OUTSIDE the bound project (into the
 * conversation's per-conversation Ask directory, served by
 * `GET /api/v1/ask/conversations/{id}/artifact`). Markdown only, because the artifact
 * endpoint serves `.md`/`.mdx` and nothing else — a link to anything else is not an
 * artifact link and must stay ordinary text.
 */
export const ARTIFACT_LINK_EXTS: readonly string[] = [".md", ".mdx"];

/**
 * A scheme prefix. `file:` is the ONLY scheme this module understands; anything else
 * (`https:`, `mailto:`, `javascript:`, `data:`) is someone else's job, and returning null
 * for it is what keeps a `javascript:` href out of the in-app renderer.
 */
const SCHEME_RE = /^[a-z][a-z0-9+.-]*:/i;

/** decodeSafely — percent-decode, falling back to the raw text on a malformed sequence. */
function decodeSafely(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}

/**
 * parseLineRange — a GitHub-style line fragment, or null.
 *
 * Accepted: `#L10`, `#L10-L20`, `#L10-20` (the trailing shorthand), `#L10–L20` (an en dash),
 * and `#L10-L10`. The second number's own `L` is OPTIONAL, because a model writes whichever of
 * `#L10-20` and `#L10-L20` it feels like and both are common in real transcripts.
 *
 * Anything else — a bare `#anchor`, `#Lx`, a zero line — is null, because a range the viewer
 * cannot honour is worse than no range: it scrolls somewhere wrong.
 */
export function parseLineRange(hash: string): LineRange | null {
  if (!hash) return null;
  const h = hash.replace(/^#/, "").trim();
  const m = /^L(\d+)(?:[-–]L?(\d+))?$/.exec(h);
  if (!m) return null;
  const start = Number(m[1]);
  const end = m[2] === undefined ? start : Number(m[2]);
  if (!Number.isFinite(start) || !Number.isFinite(end)) return null;
  if (start < 1 || end < 1) return null;
  // A reversed range (`#L20-L10`) is sorted rather than refused: the operator meant those two
  // lines, and which one they typed first says nothing about which one they care about.
  return { start: Math.min(start, end), end: Math.max(start, end) };
}

/**
 * stripHashAndQuery — split `path#frag?query` into its parts.
 *
 * A query comes BEFORE the fragment in a real URI (`a.ts?x=1#L3`), but a model writes them
 * in whichever order reads well, so both are looked for wherever they appear.
 */
function stripHashAndQuery(raw: string): { base: string; hash: string; query: string } {
  const hashAt = raw.indexOf("#");
  const queryAt = raw.indexOf("?");
  const hash = hashAt === -1 ? "" : raw.slice(hashAt + 1);
  const query = queryAt === -1 ? "" : raw.slice(queryAt + 1, hashAt === -1 ? undefined : hashAt);
  let end = raw.length;
  if (hashAt !== -1) end = Math.min(end, hashAt);
  if (queryAt !== -1) end = Math.min(end, queryAt);
  return { base: raw.slice(0, end), hash, query };
}

/** normaliseRel — collapse `./`, duplicate and trailing slashes; "" when it is all separators. */
function normaliseRel(p: string): string {
  const parts = p.split("/").filter((seg) => seg !== "" && seg !== ".");
  return parts.join("/");
}

/**
 * underDir — is `abs` the directory `dir`, or inside it?
 *
 * Both are trimmed of trailing separators first, and the comparison is done on the segment
 * boundary so `/home/ops/gamehouse/x.ts` is NOT under `/home/ops/game` (a string-prefix
 * check would say it was).
 */
function underDir(abs: string, dir: string): boolean {
  const trim = (s: string) => s.replace(/\/+$/, "");
  const d = trim(dir);
  const a = trim(abs);
  if (d === "") return false;
  return a === d || a.startsWith(`${d}/`);
}

/**
 * resolveProjectLink — the raw markdown URL → a project path, or null.
 *
 * RETURNS NULL (renders as ordinary text, never a live link) for:
 *   - empty / whitespace-only;
 *   - any scheme other than `file:` (`https:`, `mailto:`, `javascript:`, `data:`, …);
 *   - `//host/x` (protocol-relative — the page's scheme would decide where it goes);
 *   - `#anchor` only, `?query` only (no path to open);
 *   - an absolute path NOT under `projectDir` (containment; see the header);
 *   - any path containing a `..` segment, or a NUL byte.
 *
 * RETURNS the project-relative path for: a bare relative path (`src/a.ts`), a `./`-rooted
 * one, a `file://` URL (`file:///abs`, `file://localhost/abs`), and an absolute path under
 * `projectDir`.
 */
export function resolveProjectLink(raw: string, projectDir: string): ProjectLink | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (trimmed === "") return null;
  if (trimmed.includes("\0")) return null;
  // Protocol-relative: no scheme, but it names a host.
  if (trimmed.startsWith("//")) return null;

  // Any scheme OTHER than `file:` means "someone else's problem" — an https image, a mailto,
  // a javascript: href. Returning null is what keeps those out of the in-app renderer and
  // leaves them to react-markdown's own transform.
  if (SCHEME_RE.test(trimmed) && !/^file:/i.test(trimmed)) return null;

  // The fragment/query is split off BEFORE the scheme dispatch, so `file:///p/a.ts#L10-L20`
  // and `a.ts#L10-L20` yield the same range — the only difference between them is whether
  // the path has to pass containment.
  const isFile = /^file:/i.test(trimmed);
  const body = isFile ? trimmed.replace(/^file:\/\//i, "").replace(/^file:/i, "") : trimmed;
  const { base: rawBase, hash } = stripHashAndQuery(body);
  const range = parseLineRange(hash);

  let base = rawBase;
  if (isFile) {
    // `file://localhost/abs` — the authority is decoration on every platform this runs on.
    base = base.replace(/^localhost(?=\/|$)/i, "");
    if (base === "" || base === "/") return null;
  }
  if (base === "") return null; // `#L3` or `?x=1` alone: there is no file.

  const dir = (projectDir ?? "").trim();

  // An absolute path — from `file://`, or written out in full — is a project file only when
  // it sits inside projectDir.
  if (base.startsWith("/")) {
    if (dir === "") return null;
    const link = absLink(base, dir);
    return link ? { path: link.path, range } : null;
  }

  const rel = normaliseRel(base);
  if (rel === "") return null;
  if (rel.split("/").includes("..")) return null;
  return { path: rel, range };
}

/**
 * absLink — an absolute path that must be inside projectDir, made project-relative.
 * Null when it escapes the directory (containment; see the header).
 */
function absLink(abs: string, dir: string): ProjectLink | null {
  const decoded = decodeSafely(abs);
  if (decoded.includes("\0")) return null;
  if (!underDir(decoded, dir)) return null;
  const rel = normaliseRel(decoded.slice(dir.replace(/\/+$/, "").length));
  if (rel === "") return null;
  if (rel.split("/").includes("..")) return null;
  return { path: rel, range: null };
}

/**
 * isSpaRoute — an in-app route (`/work-items/123`), NOT a file.
 *
 * Only a single leading slash counts: `//host/x` is protocol-relative and is refused
 * upstream. The router's routes all start with one slash and are never filesystem paths, so
 * they keep rendering as real anchors.
 */
export function isSpaRoute(raw: string): boolean {
  if (typeof raw !== "string") return false;
  const t = raw.trim();
  return t.startsWith("/") && !t.startsWith("//");
}

/**
 * linkTarget — where a resolved file link should open.
 *
 * MARKDOWN GOES TO THE DESIGNER TOO. A `.md` link in a transcript used to land in File View,
 * which rendered it read-only; the Designer renders it AND exposes the source pane, so it is the
 * better destination for a file the operator clicked in order to look at. The image/media set and
 * the markdown set are composed here rather than merged into one constant, because they open
 * different surfaces.
 */
export function linkTarget(path: string): "designer" | "files" {
  const ext = extOf(path);
  if ((MARKDOWN_LINK_EXTS as readonly string[]).includes(ext)) return "designer";
  return (DESIGNER_LINK_EXTS as readonly string[]).includes(ext) ? "designer" : "files";
}

/** isInlineImagePath — can this path be drawn inline as an image? */
export function isInlineImagePath(path: string): boolean {
  const ext = extOf(path);
  return ext !== "" && (INLINE_IMAGE_EXTS as readonly string[]).includes(ext);
}

/**
 * projectMediaUrl — the control plane's media route for a project file.
 *
 * The path is percent-encoded as a QUERY PARAMETER, so slashes and spaces inside it survive
 * intact; the server reads `?path=` and re-checks containment (internal/project/media.go).
 */
export function projectMediaUrl(projectId: string, path: string): string {
  return `/api/v1/projects/${encodeURIComponent(projectId)}/media?path=${encodeURIComponent(path)}`;
}

/** MEDIA_PATH_RE — the `?path=` of a URL this module produced. */
const MEDIA_PATH_RE = /^\/api\/v1\/projects\/[^/?]+\/media\?/;

/**
 * projectPathFromMediaUrl — recover the project-relative path from a media URL.
 *
 * The Markdown img renderer receives a src that urlTransform has ALREADY rewritten to this
 * shape, so the "Open in Designer" action needs the original path back out of it.
 */
export function projectPathFromMediaUrl(url: string): string | null {
  if (typeof url !== "string" || !MEDIA_PATH_RE.test(url)) return null;
  const q = url.slice(url.indexOf("?") + 1);
  const m = /(?:^|&)path=([^&]*)/.exec(q);
  if (!m) return null;
  const path = decodeSafely(m[1]!);
  return path === "" || path.includes("\0") ? null : path;
}

/**
 * resolveArtifactLink — the raw markdown URL → an absolute artifact path, or null.
 *
 * THE MIRROR IMAGE of resolveProjectLink: a project link is an absolute path INSIDE
 * projectDir; an artifact link is an absolute path OUTSIDE it (the conversation's Ask
 * directory, e.g. `/tmp/orchicon-ask/<conv>/plan.md`), markdown only. The two predicates
 * are disjoint by construction — underDir() routes every inside-project path back to the
 * project renderer — so a model that writes both kinds of link in one reply gets the
 * right action on each without either renderer guessing.
 *
 * RETURNS NULL (renders as ordinary text, never a live link) for everything
 * resolveProjectLink refuses for the same reasons — empty/whitespace, NUL, protocol-relative,
 * any scheme other than `file:` — plus:
 *   - relative paths (`plan.md`): an artifact is always referenced by its absolute path;
 *   - non-markdown extensions (`.txt`, `.csv`, no extension): the artifact endpoint is
 *     markdown-only, so there is nothing to open;
 *   - any path containing a `..` segment — checked AFTER percent-decoding, so `%2e%2e`
 *     cannot smuggle one past;
 *   - a path inside projectDir — that is a PROJECT link (resolveProjectLink owns it).
 *
 * RETURNS the decoded absolute path for an absolute markdown path that is NOT inside
 * projectDir. `file://` URLs are unwrapped the same way resolveProjectLink unwraps them
 * (`file://` and `file://localhost` stripped), and a `#L10-L20` fragment / `?query` is
 * split off before decoding.
 */
export function resolveArtifactLink(raw: string, projectDir: string): string | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (trimmed === "") return null;
  if (trimmed.includes("\0")) return null;
  if (trimmed.startsWith("//")) return null; // protocol-relative
  // Any scheme OTHER than `file:` is someone else's problem (https:, mailto:,
  // javascript:, data:…). Returning null is what keeps those out of the renderer.
  if (SCHEME_RE.test(trimmed) && !/^file:/i.test(trimmed)) return null;

  const isFile = /^file:/i.test(trimmed);
  let base = trimmed;
  if (isFile) {
    base = base.replace(/^file:\/\//i, "").replace(/^file:/i, "");
  }
  // The fragment/query is split off BEFORE decoding, so `%23` in a filename is not
  // mistaken for a fragment and `%3F` for a query.
  base = stripHashAndQuery(base).base;
  if (base === "") return null; // `#L3` or `?x=1` alone: there is no file.
  if (isFile) {
    base = base.replace(/^localhost(?=\/|$)/i, "");
    if (base === "") return null;
  }

  const decoded = decodeSafely(base);
  if (decoded.includes("\0")) return null;
  if (!decoded.startsWith("/")) return null; // relative paths are never artifacts
  if (decoded.split("/").includes("..")) return null; // traversal, checked after decoding
  // Inside the bound project → a PROJECT link, not an artifact (disjoint by construction).
  if (underDir(decoded, (projectDir ?? "").trim())) return null;

  const ext = extOf(decoded);
  return (ARTIFACT_LINK_EXTS as readonly string[]).includes(ext) ? decoded : null;
}

/**
 * conversationArtifactUrl — the artifact endpoint URL for a conversation markdown file.
 *
 * Both the conversation id and the path are percent-encoded: the path carries slashes and
 * possibly spaces, and the server re-checks containment
 * (internal/askorchicon/artifact_http.go), exactly like projectMediaUrl does for project
 * files. This is the `src` of the DesignerAsset the auto-open hook and the markdown
 * artifact-link click produce.
 */
export function conversationArtifactUrl(conversationId: string, path: string): string {
  return `/api/v1/ask/conversations/${encodeURIComponent(conversationId)}/artifact?path=${encodeURIComponent(path)}`;
}

/**
 * resolveAbsoluteLink — an absolute path the Designer can open directly.
 *
 * THE THIRD CASE, and it exists because agent output does not land in a project or in a
 * conversation's artifact dir. Antigravity writes plans to
 * ~/.gemini/antigravity-cli/brain/<id>/*.md; the artifact endpoint's containment is the Ask
 * directory, so it can NEVER serve one and 404s no matter how often it is retried. An
 * absolute link to a real document therefore belongs on the absolute-file endpoint.
 *
 * DISJOINT FROM THE OTHER TWO RESOLVERS BY CONSTRUCTION, and the caller must test it in this
 * order: inside projectDir is a PROJECT link (resolveProjectLink owns it), a path under the
 * conversation's artifact dir is an ARTIFACT, and everything else absolute lands here. This
 * function refuses anything under projectDir for exactly that reason, so a project file can
 * never be routed to the absolute endpoint by accident.
 *
 * THE PATH IS NOT VALIDATED AGAINST THE FILESYSTEM HERE — the client has no business
 * deciding what is readable. The endpoint refuses protected plane state, `.git`, `..` and
 * relative paths, which is where that judgement belongs.
 */
export function resolveAbsoluteLink(raw: string, projectDir: string): string | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (trimmed === "") return null;
  if (trimmed.includes("\0")) return null;
  if (trimmed.startsWith("//")) return null;
  // A scheme other than file: is someone else's problem (https:, mailto:, javascript:).
  if (SCHEME_RE.test(trimmed) && !/^file:/i.test(trimmed)) return null;

  const isFile = /^file:/i.test(trimmed);
  let base = trimmed;
  if (isFile) {
    base = base.replace(/^file:\/\//i, "").replace(/^file:/i, "");
  }
  base = stripHashAndQuery(base).base;
  if (base === "") return null;
  if (isFile) {
    base = base.replace(/^localhost(?=\/|$)/i, "");
    if (base === "") return null;
  }

  const decoded = decodeSafely(base);
  if (decoded.includes("\0")) return null;
  if (!decoded.startsWith("/")) return null; // relative paths are never absolute links
  if (decoded.split("/").includes("..")) return null;

  // INSIDE THE PROJECT IS A PROJECT LINK. Kept out of here so the two can never disagree
  // about which endpoint a file goes through.
  if (underDir(decoded, (projectDir ?? "").trim())) return null;

  // Only a path the Designer can actually render earns a live link; anything else stays text.
  return isDesignerPath(decoded) ? decoded : null;
}
