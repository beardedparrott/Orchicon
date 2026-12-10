// designerDraft — the TEMPORARY, client-side copy of an edit that has not been saved yet.
//
// THE PROBLEM: an operator iterating on a sprite or an SVG loses everything if they close the pane,
// reload, or open another file. But auto-WRITING the file to project_dir is not an option either —
// a draft is not a decision, and silently rewriting a file the operator did not ask to change is
// destructive. So the edit is kept in `localStorage` under a per-file key, and `doSave` stays the
// ONLY caller of WriteProjectFile. Nothing here touches the filesystem.
//
// WHY SYNC (localStorage) AND NOT IndexedDB: a sprite draft is at most a few hundred KB (32×32 RGBA
// is 4 KB per cel), well inside the quota, and a SYNC read lets DesignerCanvas restore the draft in
// the same effect pass that re-seeds the working copy — there is no async race with `loadDoc`, and
// no flash of the on-disk bytes before the draft replaces them. DECISION (revisitable): move to
// IndexedDB only if a real draft ever exceeds the quota, which `saveDraft` reports as "quota".
//
// WHY EVERYTHING IS try/catch: storage is disabled in private browsing and can be full. A failed
// draft write must never break the editor, so `saveDraft` returns "quota" or "error" and the caller
// decides what to say.

import type { SpriteDoc } from "@/lib/designer/sprite";
import type { TableSheet } from "@/lib/designer/table";

/** DRAFT_PREFIX is the whole key namespace for Designer drafts. */
export const DRAFT_PREFIX = "orchicon:designer-draft:";

/** The minimal storage shape this module needs (localStorage satisfies it). */
export type DraftStorage = Pick<Storage, "getItem" | "setItem" | "removeItem">;

/**
 * draftKey — `orchicon:designer-draft:<projectId>:<path>`.
 *
 * Keyed by project AND path, so two projects with `art/hero.png` never share a draft, and the key
 * is stable across reloads (that is the point of persisting it).
 */
export function draftKey(projectId: string, path: string): string {
  return `${DRAFT_PREFIX}${projectId}:${path}`;
}

/**
 * A SpriteDoc that survives JSON: the `cels` values are base64 instead of
 * Uint8ClampedArray, which JSON.stringify would flatten to `{"0":1,"1":2,…}`.
 */
export interface SerializedSpriteDoc extends Omit<SpriteDoc, "cels"> {
  cels: Record<string, string>;
}

/**
 * DRAFT_KINDS — every draft kind this version can read.
 *
 * Checked on load so an entry written by a FUTURE version (a kind this one has never
 * heard of) is treated as corrupt and removed, rather than sitting in storage with a
 * badge that can never be right.
 */
export const DRAFT_KINDS = ["text", "sprite", "table"] as const;

export type DesignerDraft =
  | { v: 1; kind: "text"; text: string; savedAt: number }
  | { v: 1; kind: "sprite"; doc: SerializedSpriteDoc; savedAt: number }
  /** A workbook edit, kept as the SHEET model rather than as base64 bytes: it is JSON-safe as it
   *  stands, and restoring it re-encodes once instead of storing the whole zip twice. */
  | { v: 1; kind: "table"; sheets: TableSheet[]; savedAt: number };

/**
 * The draft as the caller holds it — version and timestamp are added on write.
 *
 * Written out as an explicit union rather than `Omit<DesignerDraft, "v" | "savedAt">`: `Omit` over a
 * UNION collapses it to the keys common to every member (here, nothing usable), so the discriminated
 * `kind`/`text`/`doc` split would be lost and `saveDraft(_, _, {kind:"text", text})` would not type.
 */
export type DraftInput =
  | { kind: "text"; text: string }
  | { kind: "sprite"; doc: SerializedSpriteDoc }
  | { kind: "table"; sheets: TableSheet[] };

/**
 * The narrowest storage seam available: `globalThis.localStorage`.
 * Returns null rather than throwing when there is no storage at all.
 */
function defaultStorage(): DraftStorage | null {
  try {
    const s = globalThis.localStorage;
    return s ?? null;
  } catch {
    // Accessing localStorage itself throws in some privacy configurations.
    return null;
  }
}

/**
 * bytesToBase64 / base64ToBytes — the cel encoding.
 *
 * Chunked rather than `String.fromCharCode(...bytes)`: a large cel spread into a call's argument
 * list blows the stack on a big sprite. 0x8000 is comfortably under the limit and keeps the loop
 * short.
 */
function bytesToBase64(bytes: Uint8ClampedArray | Uint8Array): string {
  let out = "";
  const CHUNK = 0x8000;
  for (let i = 0; i < bytes.length; i += CHUNK) {
    out += String.fromCharCode(...bytes.subarray(i, i + CHUNK));
  }
  return btoa(out);
}

function base64ToBytes(b64: string): Uint8ClampedArray {
  const bin = atob(b64);
  const out = new Uint8ClampedArray(bin.length);
  for (let i = 0; i < bin.length; i += 1) out[i] = bin.charCodeAt(i);
  return out;
}

/** serializeDoc — a SpriteDoc in JSON-safe form (cels become base64). */
export function serializeDoc(doc: SpriteDoc): SerializedSpriteDoc {
  const cels: Record<string, string> = {};
  for (const [id, bytes] of Object.entries(doc.cels)) cels[id] = bytesToBase64(bytes);
  return { ...doc, cels };
}

/** deserializeDoc — back to a SpriteDoc. A draft written by a FUTURE version with an unknown
 *  shape simply yields empty cels rather than throwing. */
export function deserializeDoc(s: SerializedSpriteDoc): SpriteDoc {
  const cels: Record<string, Uint8ClampedArray> = {};
  for (const [id, b64] of Object.entries(s?.cels ?? {})) {
    try {
      cels[id] = base64ToBytes(b64);
    } catch {
      // One unreadable cel must not cost the operator the whole draft.
    }
  }
  return { ...s, cels };
}

/**
 * saveDraft — write one draft. "ok" | "quota" | "error"; never throws.
 *
 * The caller shows a notice on "quota" so the operator knows to SAVE rather than rely on the draft.
 */
export function saveDraft(
  projectId: string,
  path: string,
  draft: DraftInput,
  storage?: DraftStorage | null,
): "ok" | "quota" | "error" {
  const store = storage === undefined ? defaultStorage() : storage;
  if (!store) return "error";
  const payload: DesignerDraft = { ...draft, v: 1, savedAt: Date.now() } as DesignerDraft;
  try {
    store.setItem(draftKey(projectId, path), JSON.stringify(payload));
    return "ok";
  } catch (err) {
    // Safari/Firefox signal a full store with a distinct name; anything else (a serialise
    // failure, a disabled store) is "error". Both are non-fatal — the editor keeps working.
    const name = err instanceof Error ? err.name : "";
    if (name === "QuotaExceededError" || name === "NS_ERROR_DOM_QUOTA_REACHED") return "quota";
    return "error";
  }
}

/**
 * loadDraft — the stored draft, or null when there is none.
 *
 * A CORRUPT entry is REMOVED, not merely ignored: leaving bad JSON in place would make the draft
 * permanently unreadable and the badge permanently wrong. Anything that is not a `v: 1` draft with a
 * recognisable kind is treated as corrupt.
 */
export function loadDraft(
  projectId: string,
  path: string,
  storage?: DraftStorage | null,
): DesignerDraft | null {
  const store = storage === undefined ? defaultStorage() : storage;
  if (!store) return null;
  const key = draftKey(projectId, path);
  let raw: string | null = null;
  try {
    raw = store.getItem(key);
  } catch {
    return null;
  }
  if (raw === null) return null;
  try {
    const parsed = JSON.parse(raw) as DesignerDraft;
    if (!parsed || parsed.v !== 1) throw new Error("unknown version");
    // An UNKNOWN kind is corrupt: it was written by a version whose shape this one cannot read,
    // and leaving it would make the badge lie forever.
    if (!DRAFT_KINDS.includes(parsed.kind)) throw new Error("unknown draft kind");
    if (parsed.kind === "text" && typeof parsed.text !== "string") throw new Error("bad text draft");
    if (parsed.kind === "sprite" && !parsed.doc) throw new Error("bad sprite draft");
    if (parsed.kind === "table" && !Array.isArray(parsed.sheets)) throw new Error("bad table draft");
    return parsed;
  } catch {
    try {
      store.removeItem(key);
    } catch {
      /* if it cannot be removed it cannot hurt — the next load fails the same way */
    }
    return null;
  }
}

/** clearDraft — drop one draft. Called on a successful save and on "Discard Draft". */
export function clearDraft(projectId: string, path: string, storage?: DraftStorage | null): void {
  const store = storage === undefined ? defaultStorage() : storage;
  if (!store) return;
  try {
    store.removeItem(draftKey(projectId, path));
  } catch {
    /* best-effort, like every other call here */
  }
}