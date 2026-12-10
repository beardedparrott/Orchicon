// draftSiblingPath — where "Save draft" writes.
//
// THE SAFETY PROPERTY THIS MUST NEVER BREAK: a draft save may NOT target the original
// file. The two buttons exist so an overwrite is always a deliberate act, and the one way
// to defeat that is for the draft path to collapse back onto the source path.

import { describe, expect, it } from "vitest";

import { draftSiblingPath } from "./designerSave";

describe("draftSiblingPath", () => {
  it("inserts .draft before the extension", () => {
    expect(draftSiblingPath("art/landscape_preview.png")).toBe("art/landscape_preview.draft.png");
    expect(draftSiblingPath("a/b/c.webp")).toBe("a/b/c.draft.webp");
  });

  it("keeps the extension, so the draft is a file the operator's own tools open", () => {
    // `hero.png.draft` would be rejected by most image tools; the extension is the format.
    expect(draftSiblingPath("hero.png")).toMatch(/\.png$/);
    expect(draftSiblingPath("hero.jpg")).toMatch(/\.jpg$/);
  });

  it("never returns the original path", () => {
    for (const p of [
      "art/hero.png",
      "art/hero.jpg",
      "notes.md",
      "data.csv",
      "no-extension",
      "a/b/",
    ]) {
      expect(draftSiblingPath(p), p).not.toBe(p);
    }
  });

  it("does not mistake a dot in a DIRECTORY name for an extension", () => {
    // `art.v2/hero` has a dot before the last slash; treating it as an extension would
    // produce `art.draft.v2/hero`, pointing the draft into a directory that does not exist.
    expect(draftSiblingPath("art.v2/hero")).toBe("art.v2/hero.draft");
  });

  it("appends for an extension-less name", () => {
    expect(draftSiblingPath("no-extension")).toBe("no-extension.draft");
  });

  it("stays in the SAME directory as the original", () => {
    // A draft the operator cannot find is a draft that may as well not exist.
    for (const p of ["art/hero.png", "deep/a/b/hero.png"]) {
      const dir = p.slice(0, p.lastIndexOf("/"));
      expect(draftSiblingPath(p).startsWith(`${dir}/`), p).toBe(true);
    }
  });
});
