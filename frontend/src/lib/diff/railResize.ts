// railResize — pure geometry for the drag-resizable diff rail.
//
// No React and no DOM here on purpose: the clamp that protects the CHAT
// column is the acceptance-critical rule of this feature ("no squeezed-out
// chat, no horizontal page scroll"), so it lives in a function that can be
// unit-tested without a browser (this repo has no jsdom — see
// BuildLogViewer.test.tsx / AskCard.test.tsx for the established idiom).
//
// The rail is the FIRST flex child of a row that ALSO holds the chat column
// AND (on the Ask page) a fixed right conversations panel. A wider rail is
// literally taken out of the row, so the maximum is not a constant alone: it
// is min(RAIL_MAX_WIDTH, containerWidth - reserved), where `reserved` is the
// width the row must keep for EVERYTHING that is not the rail — the chat
// column (MIN_CHAT_WIDTH) plus any FIXED siblings the row also renders (the
// 288px conversations panel) plus the flex gaps between them. Reserving only
// MIN_CHAT_WIDTH was the actual cause of the squeeze: on the Ask page the row
// is [rail | chat | 288px panel], so a ceiling of containerWidth - 360 left
// the chat with just containerWidth - rail - 288 — 72px at the 888px max.
//
// TWO RAILS ON ONE ROW. A row may now hold TWO resizable rails — the left diff
// rail AND a right file rail, with the chat column between them:
//
//     [leftRail? | chat | rightRail? | fixed siblings]
//
// The single-rail clamp above is not enough for that row: each rail clamping
// independently reserves MIN_CHAT_WIDTH out of the same container, so both
// together double-book the chat's width and squeeze it far below 360px (or off
// the screen). `clampTwoRails` below is the ONE source of truth for that row:
// each rail evaluates it with the SAME inputs — the row's width, the fixed
// siblings, and BOTH rails' stored widths — and reads its own side out, so the
// two rails always agree about how much room is actually left.
//
// `left`/`right` are the rails' STORED widths; the returned `left`/`right` are
// the EFFECTIVE (display) widths. The paired squeeze is therefore display-only:
// closing one rail gives the other its stored width back, instead of a width
// that opening the other rail permanently shrank.

/** Width the rail opens at, and the double-click/kb-reset target. */
export const RAIL_DEFAULT_WIDTH = 480;

/** Below this the diff body (side-by-side, two 240px panes) stops being readable. */
export const RAIL_MIN_WIDTH = 320;

/** Beyond this a "side-by-side" rail is just a stretched single column. */
export const RAIL_MAX_WIDTH = 960;

/** Width the CHAT column beside the rail must keep to stay usable. */
export const MIN_CHAT_WIDTH = 360;

/** One keyboard step (ArrowLeft/ArrowRight on the handle). */
export const RAIL_STEP = 24;

/**
 * The largest rail width the CONTAINER can afford right now.
 *
 * `reserved` is the total width the row must keep for everything that is not
 * the rail (the chat column + any fixed siblings + gaps). It defaults to
 * MIN_CHAT_WIDTH for a bare [rail | chat] row.
 *
 * `containerWidth <= 0` (not measured yet, or a host that passed no ref) falls
 * back to the constant ceiling — never to "unbounded", so an unmeasured host
 * still cannot produce `width: NaN` in the inline style.
 */
export function maxRailWidth(containerWidth: number, reserved: number = MIN_CHAT_WIDTH): number {
  if (!Number.isFinite(containerWidth) || containerWidth <= 0) return RAIL_MAX_WIDTH;
  const r = Number.isFinite(reserved) && reserved > 0 ? reserved : MIN_CHAT_WIDTH;
  return Math.max(RAIL_MIN_WIDTH, Math.min(RAIL_MAX_WIDTH, containerWidth - r));
}

/**
 * Clamp a desired rail width so that (a) the rail stays readable and (b) the
 * chat column beside it keeps at least MIN_CHAT_WIDTH while every FIXED
 * sibling the row also renders keeps its width — the actual fix for the old
 * `min-w-[480px]` behaviour, where a narrow page squeezed the chat instead of
 * the rail.
 */
export function clampRailWidth(
  width: number,
  containerWidth: number,
  reserved: number = MIN_CHAT_WIDTH,
): number {
  const max = maxRailWidth(containerWidth, reserved);
  const w = Number.isFinite(width) ? width : RAIL_DEFAULT_WIDTH;
  return Math.max(RAIL_MIN_WIDTH, Math.min(max, w));
}

/**
 * Keyboard step: `direction` is +1 to widen (ArrowRight — the handle moves
 * right) or -1 to narrow (ArrowLeft), both clamped by the container.
 */
export function stepRailWidth(
  current: number,
  direction: -1 | 1,
  containerWidth: number,
  reserved: number = MIN_CHAT_WIDTH,
): number {
  return clampRailWidth(current + direction * RAIL_STEP, containerWidth, reserved);
}

/**
 * Floor EITHER rail may be squeezed to while BOTH rails are open.
 *
 * Below RAIL_MIN_WIDTH a rail stops being useful, but on a row that genuinely
 * cannot hold two RAIL_MIN_WIDTH rails plus the chat, refusing to shrink means
 * breaking the row (the chat goes negative). 160px is the compromise: both
 * rails stay recognizably present and the chat keeps its minimum on every row
 * at or above 2 * 160 + MIN_CHAT_WIDTH (680px, i.e. 968px with the Ask page's
 * 288px conversations panel). Below that the chat yields — the same documented
 * degradation class as the single-rail RAIL_MIN_WIDTH floor on a tiny window.
 */
export const RAIL_PAIRED_MIN_WIDTH = 160;

/** The row a two-rail clamp describes. */
export interface TwoRailInput {
  /** the shared row's width; <= 0 means "not measured yet" */
  containerWidth: number;
  /** fixed siblings + flex gaps — NOT either rail, NOT the chat */
  fixed: number;
  /** the LEFT rail's stored width, null when closed / not inline */
  left: number | null;
  /** the RIGHT rail's stored width, null when closed / not inline */
  right: number | null;
}

/** The resolved geometry of a row that may hold two rails. */
export interface TwoRailLayout {
  /** effective (display) width of the left rail, null when closed */
  left: number | null;
  /** effective (display) width of the right rail, null when closed */
  right: number | null;
  /** drag/keyboard ceiling for the left rail given the right one */
  leftMax: number;
  /** drag/keyboard ceiling for the right rail given the left one */
  rightMax: number;
  /** floor either rail may be squeezed to in THIS layout */
  min: number;
}

function safeFixed(fixed: number): number {
  return Number.isFinite(fixed) && fixed > 0 ? fixed : 0;
}

/**
 * The paired floor for a row with `available` px to split between two rails.
 *
 * Never above RAIL_MIN_WIDTH (so a roomy row keeps the single-rail floor), but
 * it relaxes down to RAIL_PAIRED_MIN_WIDTH when the row cannot afford two
 * RAIL_MIN_WIDTH rails.
 */
function pairedMin(available: number): number {
  const relaxation = Number.isFinite(available) ? Math.floor(available / 2) : 0;
  return Math.min(RAIL_MIN_WIDTH, Math.max(RAIL_PAIRED_MIN_WIDTH, relaxation));
}

/**
 * Ceiling for ONE rail when the other rail is open at `otherWidth`.
 *
 * This is the paired analogue of `maxRailWidth`: it takes the chat's minimum,
 * the fixed siblings, AND the other rail out of the container first. With no
 * other rail (`otherWidth <= 0`) it is exactly `maxRailWidth`, so the
 * single-rail behaviour is byte-for-byte unchanged.
 */
export function maxPairedRailWidth(
  containerWidth: number,
  fixed: number,
  otherWidth: number,
): number {
  const f = safeFixed(fixed);
  if (!Number.isFinite(containerWidth) || containerWidth <= 0) return RAIL_MAX_WIDTH;
  const available = containerWidth - MIN_CHAT_WIDTH - f;
  const other = Number.isFinite(otherWidth) && otherWidth > 0 ? otherWidth : 0;
  if (other <= 0) return maxRailWidth(containerWidth, MIN_CHAT_WIDTH + f);
  return Math.max(pairedMin(available), Math.min(RAIL_MAX_WIDTH, Math.floor(available - other)));
}

/**
 * Resolve a row that may hold a LEFT rail, the chat, a RIGHT rail and fixed
 * siblings — the single source of truth both rails evaluate.
 *
 * Closed rails are `null`; a null on either side (or an unmeasured container)
 * falls back to the plain single-rail semantics, which is exactly what the diff
 * rail has always done. With BOTH open the two rails share
 * `containerWidth - fixed - MIN_CHAT_WIDTH` proportionally, floored at
 * `pairedMin`, so `containerWidth - fixed - left - right >= MIN_CHAT_WIDTH`
 * holds on any row wide enough to pay for it.
 *
 * The function is PURE: the stored widths passed in are never mutated, so
 * closing one rail hands the other its stored width back rather than the width
 * this function squeezed it to.
 */
export function clampTwoRails(input: TwoRailInput): TwoRailLayout {
  const { containerWidth } = input;
  const f = safeFixed(input.fixed);
  const reserved = MIN_CHAT_WIDTH + f;

  const l0 = input.left == null ? null : clampRailWidth(input.left, containerWidth, reserved);
  const r0 = input.right == null ? null : clampRailWidth(input.right, containerWidth, reserved);

  // Single-rail row (the only shape this row had before the file rail): keep
  // the existing clamp, ceilings and floor untouched.
  if (l0 == null || r0 == null || !(containerWidth > 0)) {
    // `maxRailWidth` already falls back to the constant ceiling when the
    // container is unmeasured, so one call covers both cases.
    const singleMax = maxRailWidth(containerWidth, reserved);
    return {
      left: l0,
      right: r0,
      leftMax: singleMax,
      rightMax: singleMax,
      min: RAIL_MIN_WIDTH,
    };
  }

  const available = containerWidth - reserved;
  const min = pairedMin(available);

  let left = l0;
  let right = r0;
  const total = l0 + r0;
  if (total > available) {
    // Proportional, symmetric shrink — both rails keep their relative shares,
    // so neither rail "wins" the squeeze and the result is stable.
    left = Math.floor((l0 * available) / total);
    right = Math.floor((r0 * available) / total);
    if (left < min) {
      left = min;
      right = Math.max(min, Math.min(r0, Math.floor(available - min)));
    } else if (right < min) {
      right = min;
      left = Math.max(min, Math.min(l0, Math.floor(available - min)));
    }
  }

  return {
    left,
    right,
    leftMax: maxPairedRailWidth(containerWidth, f, right),
    rightMax: maxPairedRailWidth(containerWidth, f, left),
    min,
  };
}
