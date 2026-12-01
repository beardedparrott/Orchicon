// The keyboard chord that toggles the FILE rail on the Ask and Execution pages.
//
// WHY THIS IS A PURE, TESTED FUNCTION AND NOT AN INLINE `if`: the pages it is
// wired into already bind modifier chords on `document`, and a new global chord
// that collides with an existing one breaks BOTH silently (whichever listener
// runs first wins, and the other feature stops working with no error). Keeping
// the predicate here makes the collision surface auditable in one place with
// unit tests, and keeps the two route mounts literally identical.
//
// THE CHORD IS Mod+Shift+E (VS Code's Explorer chord). Chosen against an audit of
// every `addEventListener("keydown"` handler in `frontend/src/`:
//
//   ask-orchicon.tsx:998     Cmd/Ctrl+F       transcript search   <- NOT this one
//   ask-orchicon.tsx:1003    Escape           close the conversations sheet
//   ask-orchicon.tsx:1431    Escape           deny a pending ask
//   ask-orchicon.tsx:544     Escape           close the mobile sheet
//   workflows_.$id.tsx:660   Cmd/Ctrl+Z       undo (editor)
//   workflows_.$id.tsx:664   Cmd/Ctrl+Shift+Z redo (editor)
//   CodeView.tsx:31          Cmd/Ctrl+S       save (code view)
//   everything else          Escape only (menus, dialogs, drawers)
//
// Nothing in the app claims Cmd/Ctrl+Shift+E. It is not a printable keypress in
// disguise: Shift AND a primary modifier are both required, so ordinary typing
// can never trigger it — and `isEditableTarget` below refuses it anyway while an
// input, textarea, select or contenteditable holds focus. Cmd/Ctrl+F was
// explicitly ruled out (it is transcript find on the Ask page, pinned by
// `-ask-search-chord.test.ts`); Alt+F was rejected because it opens the browser
// menu on Windows/Linux; a bare printable key would hijack the composer.

/** The letter the chord is bound to. */
const CHORD_KEY = "e";
/** The physical key, so a layout whose E position carries another letter still works. */
const CHORD_CODE = "KeyE";

/** True when the chord modifier (Cmd on macOS, Ctrl elsewhere) is held. */
function hasPrimaryModifier(e: ChordEvent): boolean {
  return Boolean(e.metaKey || e.ctrlKey);
}

/** Input types that accept text — the ones a global chord must not steal. */
const TYPING_INPUT_TYPES = new Set([
  "",
  "text",
  "search",
  "email",
  "url",
  "tel",
  "password",
  "number",
  "date",
  "datetime-local",
  "month",
  "time",
  "week",
]);

/**
 * The keydown shape this module reasons about. A DOM `KeyboardEvent` and a React
 * synthetic event both satisfy it structurally, and so does a plain object in a
 * unit test (this repo has no jsdom).
 */
export interface ChordEvent {
  key: string;
  code?: string;
  shiftKey?: boolean;
  altKey?: boolean;
  metaKey?: boolean;
  ctrlKey?: boolean;
  repeat?: boolean;
  defaultPrevented?: boolean;
  target?: unknown;
}

/**
 * Is the event target a place the operator is TYPING?
 *
 * A global chord must never steal a keystroke from the composer, a search box, or
 * any editable surface — including a nested child of one: the target of a keydown
 * inside a contenteditable is the innermost element, not the editable root, which
 * is why the ancestor walk exists.
 */
export function isEditableTarget(target: unknown): boolean {
  if (!target || typeof target !== "object") return false;
  const el = target as {
    tagName?: string;
    type?: string;
    isContentEditable?: boolean;
    closest?: (selector: string) => unknown;
  };
  const tag = (el.tagName ?? "").toUpperCase();
  if (tag === "INPUT") {
    // A checkbox/radio/file input is not a typing target: the operator pressing
    // the chord with one focused means the chord.
    return TYPING_INPUT_TYPES.has((el.type ?? "").toLowerCase());
  }
  if (tag === "TEXTAREA" || tag === "SELECT") return true;
  if (el.isContentEditable) return true;
  // Walk up: a contenteditable ROOT is usually an ancestor of the real target.
  if (typeof el.closest === "function" && el.closest('[contenteditable="true"]')) {
    return true;
  }
  return false;
}

/**
 * Does this keydown toggle the FILE rail?
 *
 * Mod (Cmd/Ctrl) + Shift + E and nothing else: no Alt, no missing Shift, no key
 * repeat, not while typing, and not if a closer handler already consumed the
 * event. The caller is responsible for `preventDefault()` (it must only run when
 * this returns true, otherwise it would eat a keystroke the page needs).
 */
export function isFileRailChord(e: ChordEvent): boolean {
  if (e.defaultPrevented) return false;
  if (e.repeat) return false;
  if (e.altKey) return false;
  if (!e.shiftKey) return false;
  if (!hasPrimaryModifier(e)) return false;
  const byKey = typeof e.key === "string" && e.key.toLowerCase() === CHORD_KEY;
  if (!byKey && e.code !== CHORD_CODE) return false;
  if (isEditableTarget(e.target)) return false;
  return true;
}

/** Human-facing chord name for tooltips and titles. */
export const FILE_RAIL_CHORD_HINT = "Ctrl/⌘+Shift+E";

/**
 * The value for an `aria-keyshortcuts` attribute: ARIA has no "Mod" token, so
 * BOTH platform spellings are listed rather than resolving `navigator.platform`
 * at module scope (which would make importing this module differ between a node
 * test and the browser, for no benefit).
 */
export const FILE_RAIL_ARIA_KEYSHORTCUTS = "Control+Shift+E Meta+Shift+E";
