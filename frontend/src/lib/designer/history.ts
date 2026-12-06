// history — the undo/redo stack behind the pixel editor.
//
// WHY A PLAIN THREE-ARRAY STACK: every sprite operation is a pure function that
// returns a NEW document, so the stack only ever holds document REFERENCES — no
// cloning, no diffing, and `present` compares by identity against a `useMemo`.
//
// STROKE DISCIPLINE: a pencil drag pushes ONCE, on pointer-up. The editor
// mutates a working document during the drag and pushes it when the pointer is
// released, so one stroke is one undo step (a 200-cell drag must not need 200
// undos).

export interface History<T> {
  past: T[];
  present: T;
  future: T[];
}

/** Default cap: 100 sprite documents is ~100 * cel-bytes of references. */
export const HISTORY_CAP = 100;

export function createHistory<T>(present: T): History<T> {
  return { past: [], present, future: [] };
}

/**
 * push — record `x` as the new present, dropping the redo branch.
 *
 * A push identical to the present is a NO-OP: a click that changes nothing (the
 * fill colour already covered the region) must not add an undo step.
 */
export function push<T>(h: History<T>, x: T, cap: number = HISTORY_CAP): History<T> {
  if (x === h.present) return h;
  const past = h.past.length >= cap ? h.past.slice(h.past.length - cap + 1) : h.past.slice();
  past.push(h.present);
  return { past, present: x, future: [] };
}

/** undo — one step back; a no-op with an empty past. */
export function undo<T>(h: History<T>): History<T> {
  if (h.past.length === 0) return h;
  const past = h.past.slice();
  const present = past.pop()!;
  return { past, present, future: [h.present, ...h.future] };
}

/** redo — one step forward; a no-op with an empty future. */
export function redo<T>(h: History<T>): History<T> {
  if (h.future.length === 0) return h;
  const future = h.future.slice();
  const present = future.shift()!;
  return { past: [...h.past, h.present], present, future };
}

export function canUndo<T>(h: History<T>): boolean {
  return h.past.length > 0;
}

export function canRedo<T>(h: History<T>): boolean {
  return h.future.length > 0;
}
