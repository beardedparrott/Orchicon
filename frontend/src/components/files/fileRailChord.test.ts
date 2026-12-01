// The file rail's keyboard chord — pure, so it is proven here rather than in a
// browser (this repo has no jsdom; route-level wiring is asserted separately in
// routes/-file-rail-width-wiring.test.ts).
//
// The point of these tests is COLLISION SAFETY: the Ask page already owns
// Cmd/Ctrl+F on `document` (transcript search), Escape (deny a pending ask /
// close sheets) and ordinary typing in the composer. The chord must fire for its
// own combination and for nothing else.

import { describe, expect, it } from "vitest";

import {
  FILE_RAIL_ARIA_KEYSHORTCUTS,
  FILE_RAIL_CHORD_HINT,
  isEditableTarget,
  isFileRailChord,
} from "./fileRailChord";

const chord = { key: "e", code: "KeyE", shiftKey: true, metaKey: true };

describe("isFileRailChord — fires on its own chord only", () => {
  it("accepts Cmd+Shift+E and Ctrl+Shift+E", () => {
    expect(isFileRailChord({ key: "e", code: "KeyE", shiftKey: true, metaKey: true })).toBe(true);
    expect(isFileRailChord({ key: "e", code: "KeyE", shiftKey: true, ctrlKey: true })).toBe(true);
  });

  it("accepts the shifted letter and the physical key independently", () => {
    // Some layouts report "E"; some report a different `key` for the physical E.
    expect(isFileRailChord({ key: "E", code: "KeyE", shiftKey: true, metaKey: true })).toBe(true);
    expect(isFileRailChord({ key: "ê", code: "KeyE", shiftKey: true, metaKey: true })).toBe(true);
  });

  it("does NOT fire on Cmd/Ctrl+F — that is the Ask page's transcript search", () => {
    expect(isFileRailChord({ key: "f", code: "KeyF", metaKey: true })).toBe(false);
    expect(isFileRailChord({ key: "f", code: "KeyF", ctrlKey: true })).toBe(false);
    expect(isFileRailChord({ key: "f", code: "KeyF", shiftKey: true, metaKey: true })).toBe(false);
  });

  it("does NOT fire on a bare printable key", () => {
    expect(isFileRailChord({ key: "e", code: "KeyE" })).toBe(false);
    expect(isFileRailChord({ key: "E", code: "KeyE", shiftKey: true })).toBe(false);
  });

  it("requires Shift, so Cmd/Ctrl+E is left free", () => {
    expect(isFileRailChord({ key: "e", code: "KeyE", metaKey: true })).toBe(false);
    expect(isFileRailChord({ key: "e", code: "KeyE", ctrlKey: true })).toBe(false);
  });

  it("rejects Alt combinations (Alt+F and Alt+Shift+E are not ours)", () => {
    expect(isFileRailChord({ key: "f", code: "KeyF", altKey: true })).toBe(false);
    expect(
      isFileRailChord({ key: "e", code: "KeyE", shiftKey: true, altKey: true, metaKey: true }),
    ).toBe(false);
  });

  it("rejects a repeat so holding the chord does not flap the rail", () => {
    expect(isFileRailChord({ ...chord, repeat: true })).toBe(false);
  });

  it("rejects an already-consumed event", () => {
    expect(isFileRailChord({ ...chord, defaultPrevented: true })).toBe(false);
  });

  it("rejects other keys with the same modifiers", () => {
    for (const key of ["z", "s", "a", "k", "ArrowLeft", "Escape"]) {
      expect(isFileRailChord({ key, shiftKey: true, metaKey: true })).toBe(false);
    }
  });
});

describe("isEditableTarget — the chord never steals a keystroke", () => {
  it("treats the composer (textarea) and every text input as editable", () => {
    expect(isEditableTarget({ tagName: "TEXTAREA" })).toBe(true);
    expect(isEditableTarget({ tagName: "INPUT" })).toBe(true);
    expect(isEditableTarget({ tagName: "INPUT", type: "text" })).toBe(true);
    expect(isEditableTarget({ tagName: "INPUT", type: "search" })).toBe(true);
    expect(isEditableTarget({ tagName: "SELECT" })).toBe(true);
  });

  it("treats a contenteditable and its nested child as editable", () => {
    expect(isEditableTarget({ tagName: "DIV", isContentEditable: true })).toBe(true);
    // The keydown target inside a rich editor is the innermost element.
    expect(isEditableTarget({ tagName: "SPAN", closest: () => ({ tagName: "DIV" }) })).toBe(true);
  });

  it("treats a non-typing input and ordinary elements as NOT editable", () => {
    expect(isEditableTarget({ tagName: "INPUT", type: "checkbox" })).toBe(false);
    expect(isEditableTarget({ tagName: "BUTTON" })).toBe(false);
    expect(isEditableTarget({ tagName: "DIV" })).toBe(false);
    expect(isEditableTarget(null)).toBe(false);
    expect(isEditableTarget(undefined)).toBe(false);
  });

  it("refuses the chord while the composer is focused", () => {
    expect(isFileRailChord({ ...chord, target: { tagName: "TEXTAREA" } })).toBe(false);
    expect(
      isFileRailChord({ ...chord, target: { tagName: "INPUT", type: "text" } }),
    ).toBe(false);
  });

  it("still fires when a button (not an editor) has focus", () => {
    expect(isFileRailChord({ ...chord, target: { tagName: "BUTTON" } })).toBe(true);
  });
});

describe("chord presentation", () => {
  it("names the chord and lists BOTH platform spellings for ARIA", () => {
    expect(FILE_RAIL_CHORD_HINT).toBe("Ctrl/⌘+Shift+E");
    expect(FILE_RAIL_ARIA_KEYSHORTCUTS).toBe("Control+Shift+E Meta+Shift+E");
  });
});
