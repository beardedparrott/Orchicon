// designerSave — where a save goes and in what shape. Saving is the one Designer
// action that writes to the operator's project_dir, so its routing is a unit test
// rather than a click.

import { describe, expect, it } from "vitest";

import type { DesignerAsset } from "@/lib/designer/asset";
import { modeForKind, planSave, sidecarPaths } from "./designerSave";

const project = (path: string): DesignerAsset => ({
  source: "project",
  projectId: "p1",
  path,
});
const url = (): DesignerAsset => ({
  source: "url",
  src: "blob:http://x/1",
  name: "image.png",
  mimeType: "image/png",
});

describe("modeForKind — markdown, delimited and workbook saves", () => {
  it("saves markdown as text", () => {
    // `.md`/`.mdx` carry the operator's document as UTF-8 text.
    expect(modeForKind("markdown", "README.md")).toBe("text");
    expect(modeForKind("markdown", "docs/guide.mdx")).toBe("text");
  });

  it("saves csv and tsv as text", () => {
    expect(modeForKind("table", "data.csv")).toBe("text");
    expect(modeForKind("table", "data.tsv")).toBe("text");
  });

  it("saves a workbook as xlsx bytes, never as text", () => {
    // A `.xlsx` is a zip: writing text into it would leave the operator a corrupt file.
    expect(modeForKind("table", "book.xlsx")).toBe("xlsx");
    expect(modeForKind("table", "art/BOOK.XLSX")).toBe("xlsx");
  });

  it("keeps the extension's encoding even on a surface mismatch", () => {
    // A surface mismatch must not silently write binary as text.
    expect(modeForKind("markdown", "book.xlsx")).toBe("xlsx");
    expect(modeForKind("table", "README.md")).toBe("text");
  });
});

describe("planSave — project assets", () => {
  it("saves back to the asset's OWN path", () => {
    // Editing a sprite must not create `hero-1.png`.
    const r = planSave({ asset: project("assets/hero.svg"), kind: "svg", projectId: "p1" });
    expect(r).toEqual({ ok: true, path: "assets/hero.svg", mode: "text" });
  });

  it("picks the encoding from the path, not just the surface", () => {
    expect(planSave({ asset: project("a.gif"), kind: "pixel", projectId: "p1" })).toMatchObject({ mode: "gif" });
    expect(planSave({ asset: project("a.png"), kind: "pixel", projectId: "p1" })).toMatchObject({ mode: "png" });
    expect(planSave({ asset: project("a.svg"), kind: "svg", projectId: "p1" })).toMatchObject({ mode: "text" });
    expect(planSave({ asset: project("a.html"), kind: "html", projectId: "p1" })).toMatchObject({ mode: "text" });
  });

  it("routes a markdown and tabular asset to its own path with the right mode", () => {
    // AC2: a `.md`/`.csv`/`.tsv` save is text back to its own path; an `.xlsx` is bytes.
    expect(planSave({ asset: project("README.md"), kind: "markdown", projectId: "p1" })).toEqual({
      ok: true,
      path: "README.md",
      mode: "text",
    });
    expect(planSave({ asset: project("data.csv"), kind: "table", projectId: "p1" })).toEqual({
      ok: true,
      path: "data.csv",
      mode: "text",
    });
    expect(planSave({ asset: project("book.xlsx"), kind: "table", projectId: "p1" })).toEqual({
      ok: true,
      path: "book.xlsx",
      mode: "xlsx",
    });
  });

  it("redirects a .jpg/.jpeg save to a sibling .png — the editor cannot encode JPEG", () => {
    // Writing PNG bytes into a file named .jpg would leave the operator a file their own tools
    // reject, so the save goes to the sibling PNG and the toast names it.
    expect(planSave({ asset: project("art/hero.jpg"), kind: "pixel", projectId: "p1" })).toEqual({
      ok: true,
      path: "art/hero.png",
      mode: "png",
    });
    expect(planSave({ asset: project("art/hero.jpeg"), kind: "pixel", projectId: "p1" })).toEqual({
      ok: true,
      path: "art/hero.png",
      mode: "png",
    });
    // A .png is left alone, and a .jpg text asset (nonsensical, but harmless) is redirected too.
    expect(planSave({ asset: project("art/hero.png"), kind: "pixel", projectId: "p1" })).toMatchObject({
      path: "art/hero.png",
    });
  });

  it("routes .aseprite to the sidecar pair", () => {
    // The Designer reads .aseprite but does not write it; it saves the PNG + JSON
    // pair Aseprite imports, and says so.
    const r = planSave({ asset: project("hero.aseprite"), kind: "pixel", projectId: "p1" });
    expect(r).toEqual({ ok: true, path: "hero.aseprite", mode: "aseprite-sidecars" });
  });

  it("refuses when no project is bound", () => {
    // "No project bound" is the common case for a conversation-scoped Designer.
    const r = planSave({ asset: project("a.svg"), kind: "svg", projectId: "" });
    expect(r).toMatchObject({ ok: false });
    if (!r.ok) expect(r.reason).toMatch(/No project bound/);
  });

  it("refuses an asset with no path", () => {
    const r = planSave({ asset: { source: "project", projectId: "p1", path: "" }, kind: "svg", projectId: "p1" });
    expect(r).toMatchObject({ ok: false });
  });
});

describe("planSave — URL assets", () => {
  it("needs a destination from the operator", () => {
    // Guessing a path would drop a file somewhere they did not ask for.
    const r = planSave({ asset: url(), kind: "pixel", projectId: "p1" });
    expect(r).toMatchObject({ ok: false });
    if (!r.ok) expect(r.reason).toMatch(/Choose a path/);
  });

  it("saves to the typed path once given", () => {
    const r = planSave({
      asset: url(),
      kind: "pixel",
      projectId: "p1",
      savePathInput: "assets/from-chat.png",
    });
    expect(r).toEqual({ ok: true, path: "assets/from-chat.png", mode: "png" });
  });

  it("strips leading ./ and / so a path cannot escape project_dir", () => {
    // The RPC is project-relative; an absolute path would fail or land outside.
    expect(planSave({ asset: url(), kind: "pixel", projectId: "p1", savePathInput: "/a/b.png" })).toMatchObject({ path: "a/b.png" });
    expect(planSave({ asset: url(), kind: "pixel", projectId: "p1", savePathInput: "./a/b.png" })).toMatchObject({ path: "a/b.png" });
  });

  it("refuses a whitespace-only or empty path", () => {
    expect(planSave({ asset: url(), kind: "pixel", projectId: "p1", savePathInput: "   " })).toMatchObject({ ok: false });
    expect(planSave({ asset: url(), kind: "pixel", projectId: "p1", savePathInput: "/" })).toMatchObject({ ok: false });
  });
});

describe("modeForKind", () => {
  it("lets the extension win over the surface", () => {
    // A pixel surface saving to .gif must write GIF, not PNG.
    expect(modeForKind("pixel", "x.gif")).toBe("gif");
    expect(modeForKind("pixel", "x.svg")).toBe("png");
    expect(modeForKind("svg", "x.png")).toBe("png");
  });
});

describe("sidecarPaths", () => {
  it("derives the PNG and JSON names from the .aseprite path", () => {
    expect(sidecarPaths("art/hero.aseprite")).toEqual({
      image: "art/hero.png",
      sheet: "art/hero.json",
    });
    expect(sidecarPaths("hero.ase")).toEqual({ image: "hero.png", sheet: "hero.json" });
  });
});
