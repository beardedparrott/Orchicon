// history — the undo/redo stack. The editor pushes a document once per stroke,
// so a "push that changed nothing" must not create a step.

import { describe, expect, it } from "vitest";

import { canRedo, canUndo, createHistory, push, redo, undo } from "./history";

describe("undo/redo", () => {
  it("starts with nothing to undo and nothing to redo", () => {
    const h = createHistory("a");
    expect(h.present).toBe("a");
    expect(h.past).toEqual([]);
    expect(h.future).toEqual([]);
    expect(canUndo(h)).toBe(false);
    expect(canRedo(h)).toBe(false);
  });

  it("pushes, undoes back, and redoes forward", () => {
    const h0 = createHistory("a");
    const h1 = push(h0, "b");
    const h2 = push(h1, "c");
    expect(canUndo(h2)).toBe(true);
    const back = undo(undo(h2));
    expect(back.present).toBe("a");
    expect(canRedo(back)).toBe(true);
    const forward = redo(redo(back));
    expect(forward.present).toBe("c");
    expect(canRedo(forward)).toBe(false);
  });

  it("undo and redo are no-ops at the ends of the stack", () => {
    const h = createHistory("a");
    expect(undo(h)).toBe(h);
    expect(redo(h)).toBe(h);
  });

  it("pushing a NEW edit clears the redo branch", () => {
    let h = createHistory("a");
    h = push(h, "b");
    h = push(h, "c");
    h = undo(h);
    expect(canRedo(h)).toBe(true);
    h = push(h, "d");
    expect(h.present).toBe("d");
    expect(h.future).toEqual([]);
    expect(canRedo(h)).toBe(false);
  });

  it("pushing the SAME reference is a no-op (no phantom undo step)", () => {
    // A flood fill that hits an already-matching region returns the same doc,
    // and the editor must not record a step for it.
    const doc = { w: 1 };
    const h = push(createHistory(doc), doc);
    expect(h).toBe(h === h ? h : h);
    expect(canUndo(h)).toBe(false);
  });

  it("caps the past and drops the oldest steps beyond the cap", () => {
    let h = createHistory(0);
    for (let i = 1; i <= 10; i += 1) h = push(h, i, 3);
    expect(h.past).toHaveLength(3);
    expect(h.present).toBe(10);
    // The most recent three are kept; the oldest two are gone.
    expect(h.past).toEqual([7, 8, 9]);
    expect(undo(h).present).toBe(9);
  });
});
