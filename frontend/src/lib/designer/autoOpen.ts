// autoOpen — decide whether a finished turn should open the Designer, and on what.
//
// THE RULE: a turn that produced or edited a file the Designer can render, or that
// emitted an image attachment, opens the Designer on that asset. Everything else
// leaves the rail alone — opening a side panel on every turn is the fastest way to
// make an operator disable it.
//
// WHY A PURE MODULE: the route's effect is a handful of lines, but the DECISION is
// the part worth pinning. "Does a turn mentioning a README.md open the Designer?"
// has one right answer and it is easy to get wrong in an effect.

import { designerKindFor, isAutoOpenKind, type DesignerKind } from "./assetKind";

/**
 * A tool result's image attachment, as the chat's tool blocks carry them.
 * Deliberately structural: the route passes through whatever the block holds.
 */
export interface ToolImage {
  src?: string;
  url?: string;
  mimeType?: string;
  name?: string;
}

export interface AutoOpenCandidate {
  /** Project-relative path of a created/edited file, when there is one. */
  path?: string;
  /** Its MIME type, when known. */
  mimeType?: string;
  /**
   * True when `path` was WRITTEN by a tool call in this turn — as opposed to merely
   * mentioned in prose, or read. Only markdown consults it: a written `.md` opens the
   * Designer, a mentioned one does not (see isWrittenAutoOpenPath).
   */
  written?: boolean;
  /** Tool-result images (an MCP image block, a screenshot). */
  images?: ToolImage[];
  /**
   * Free text to scan for a path. A model that writes `assets/hero.svg` in prose
   * and never emits a structured file event should still open the Designer.
   */
  text?: string;
}

export interface AutoOpenDecision {
  /** True when the Designer should open. */
  open: boolean;
  /** The Designer surface to open, if any. */
  kind: DesignerKind | null;
  /** The path to load ("" for a URL-only attachment). */
  path: string;
  /** A src to load when there is no project path (an MCP image). */
  src: string;
  /** Why it opened — surfaced in the log, and useful when QA asks. */
  reason: string;
}

/** A path mentioned in free text: `assets/hero.svg` or `hero.svg`, quoted or bare. */
const PATH_IN_TEXT = /([\w./~-]+\.(?:svg|html|htm|png|jpg|jpeg|gif|webp|aseprite|ase))\b/i;

const NO: AutoOpenDecision = { open: false, kind: null, path: "", src: "", reason: "" };

/**
 * autoOpenDecision — the whole rule, in one pure function.
 *
 * PRECEDENCE: a structured file event beats a tool image beats a path in prose.
 * A turn that both edited `hero.svg` and attached a screenshot should open the
 * sprite the model wrote, not the screenshot.
 */
export function autoOpenDecision(cand: AutoOpenCandidate): AutoOpenDecision {
  // 1. A structured path (a WriteProjectFile / FileEdit / media write).
  const path = (cand.path ?? "").trim();
  if (path) {
    const kind = designerKindFor(path, cand.mimeType);
    // svg/html/pixel always open (auto-open kinds). Markdown opens ONLY when the caller
    // knows the file was WRITTEN by a tool call in this turn (`written`): a turn that
    // wrote plan.md should open the Markdown surface, but a turn that merely MENTIONS
    // plan.md (the prose scan below) or read it (read_file is not scanned) must not.
    if (isAutoOpenKind(kind) || (cand.written === true && kind === "markdown")) {
      return { open: true, kind, path, src: "", reason: `file ${path}` };
    }
    // A path the Designer cannot render must NOT open it, even though the turn produced a file.
    // The same is true of a kind it CAN render but only on request (a `.csv`, a `.tsv`, a
    // `.xlsx`, or a `.md` the turn did not write): the Files tab is the right place for those,
    // and the Designer is one button away if the operator wants it. Opening an editor pane for
    // every agent's README edit is how a rail gets disabled.
    return {
      ...NO,
      reason: kind
        ? `${path} opens in the Designer on request only`
        : `${path} is not a Designer asset`,
    };
  }

  // 2. A tool/MCP image attachment.
  for (const img of cand.images ?? []) {
    const src = (img.src ?? img.url ?? "").trim();
    if (!src) continue;
    // An attachment named after a kind the Designer only renders on REQUEST (a `sheet.csv`, a
    // `notes.md`) is not an image block, so it is SKIPPED rather than opened as a pixel document —
    // opening a raster editor over a csv would show garbage. An attachment with no usable name
    // still opens as the pixel surface, which is what an MCP image block is.
    const named = designerKindFor(img.name ?? "", img.mimeType);
    if (named && !isAutoOpenKind(named)) continue;
    const kind = named ?? "pixel";
    return {
      open: true,
      kind,
      path: "",
      src,
      reason: `image attachment${img.mimeType ? ` (${img.mimeType})` : ""}`,
    };
  }

  // 3. A path named in the turn's text.
  const text = cand.text ?? "";
  if (text) {
    const m = PATH_IN_TEXT.exec(text);
    const found = m?.[1];
    if (found) {
      const kind = designerKindFor(found);
      if (isAutoOpenKind(kind)) {
        return { open: true, kind, path: found, src: "", reason: `mentioned ${found}` };
      }
    }
  }

  return NO;
}

/**
 * shouldAutoOpen — the boolean view, for a caller that only needs the gate.
 */
export function shouldAutoOpen(cand: AutoOpenCandidate): boolean {
  return autoOpenDecision(cand).open;
}


