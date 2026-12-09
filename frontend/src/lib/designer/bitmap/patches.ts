// patches — undo built from DIRTY RECTANGLES, not document snapshots.
//
// WHY NOT SNAPSHOT UNDO: lib/designer/history.ts holds whole SpriteDoc references,
// which is right for pixel art (a 512x512x4 cel is 1 MiB). At the bitmap surface's
// sizes it is unworkable: one snapshot of a single 2208x1800 layer is 15.9 MiB, so a
// ten-stroke session would retain 159 MiB per layer touched. The budget is 64 MiB of
// undo TOTAL.
//
// So an operation records the pixels it is ABOUT TO overwrite, for the bounding box
// it is about to touch, and nothing else. Undo writes them back; redo writes forward
// the pixels that were there at undo time. A brush dab therefore costs
// (brushSize^2 * 4) bytes, not (imageWidth * imageHeight * 4).
//
// THE COST OF THIS CHOICE, stated plainly: a patch must know its rectangle exactly. An
// operation that touches pixels OUTSIDE the rect it declared cannot be undone
// correctly — it would leave a fringe. `recordPatch` therefore takes the rect the
// caller is about to modify, and callers derive that rect from the SAME geometry they
// paint with, so the two cannot disagree.
//
// MEMORY IS CAPPED BY EVICTION, OLDEST FIRST. Dropping the oldest history is the
// standard trade (the operator loses the furthest-back undo, never the recent ones)
// and it means memory can never grow without bound regardless of image size.

import { MAX_UNDO_BYTES } from "./budget";

/** A rectangular region of one layer, plus the pixels it held. */
export interface Patch {
  /** Which layer this patch restores. */
  layerId: string;
  x: number;
  y: number;
  width: number;
  height: number;
  /** The pixels BEFORE the operation, RGBA. */
  before: ImageData;
  /** The pixels AFTER the operation, filled in on the first undo. */
  after?: ImageData;
  /** Label shown by the UI ("Brush", "Fill", ...). */
  label: string;
}

/** One undoable step: every layer it touched. */
export interface Step {
  patches: Patch[];
  label: string;
}

/** Bytes one patch retains (before + after, once `after` is filled). */
export function patchBytes(p: Patch): number {
  return p.before.data.length + (p.after?.data.length ?? p.before.data.length);
}

/** Bytes a step retains. */
export function stepBytes(s: Step): number {
  return s.patches.reduce((n, p) => n + patchBytes(p), 0);
}

/** The undo stack: past steps, and steps undone but redoable. */
export interface PatchHistory {
  past: Step[];
  future: Step[];
}

export function createPatchHistory(): PatchHistory {
  return { past: [], future: [] };
}

/**
 * pushStep — record a completed operation and drop the redo branch.
 *
 * EVICTION IS OLDEST-FIRST and happens here rather than at undo time, so the memory
 * ceiling is enforced at the moment it would be exceeded. A single step larger than
 * the whole budget is still kept (refusing it would make the operation silently
 * un-undoable, which is worse than being briefly over); everything else is trimmed
 * until the stack fits.
 */
export function pushStep(h: PatchHistory, step: Step, cap: number = MAX_UNDO_BYTES): PatchHistory {
  if (step.patches.length === 0) return h;
  const past = [...h.past, step];
  let total = past.reduce((n, s) => n + stepBytes(s), 0);
  while (total > cap && past.length > 1) {
    const dropped = past.shift()!;
    total -= stepBytes(dropped);
  }
  return { past, future: [] };
}

export function canUndo(h: PatchHistory): boolean {
  return h.past.length > 0;
}

export function canRedo(h: PatchHistory): boolean {
  return h.future.length > 0;
}

/** Total bytes currently retained — for the UI's budget readout. */
export function historyBytes(h: PatchHistory): number {
  return h.past.reduce((n, s) => n + stepBytes(s), 0);
}

/** The rectangle a brush dab covers, clamped to the canvas. */
export function dabRect(
  cx: number,
  cy: number,
  radius: number,
  width: number,
  height: number,
): { x: number; y: number; width: number; height: number } {
  const x = Math.max(0, Math.floor(cx - radius));
  const y = Math.max(0, Math.floor(cy - radius));
  const right = Math.min(width, Math.ceil(cx + radius));
  const bottom = Math.min(height, Math.ceil(cy + radius));
  return { x, y, width: Math.max(0, right - x), height: Math.max(0, bottom - y) };
}

/**
 * unionRect — the bounding box of two rects.
 *
 * A stroke of many dabs records ONE patch covering the whole stroke, not one patch
 * per dab: a 200-point drag would otherwise flood the stack with 200 tiny patches of
 * the same layer, and undoing a stroke should be one action.
 */
export function unionRect(
  a: { x: number; y: number; width: number; height: number },
  b: { x: number; y: number; width: number; height: number },
): { x: number; y: number; width: number; height: number } {
  const x = Math.min(a.x, b.x);
  const y = Math.min(a.y, b.y);
  const right = Math.max(a.x + a.width, b.x + b.width);
  const bottom = Math.max(a.y + a.height, b.y + b.height);
  return { x, y, width: right - x, height: bottom - y };
}

/** A rect that contains nothing — the identity for unionRect. */
export function emptyRect(): { x: number; y: number; width: number; height: number } {
  return { x: 0, y: 0, width: 0, height: 0 };
}

/** True when a rect covers no pixels, so a no-op stroke records no history. */
export function isEmptyRect(r: { width: number; height: number }): boolean {
  return r.width <= 0 || r.height <= 0;
}
