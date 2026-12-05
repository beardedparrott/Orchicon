// asset — the DesignerAsset key is what remounts the editor when the operator
// picks another file, so identity is the whole contract here.

import { describe, expect, it } from "vitest";

import { assetKey, assetLabel, assetPath, type DesignerAsset } from "./asset";

const proj = (path: string): DesignerAsset => ({
  source: "project",
  projectId: "p1",
  path,
});
const url = (over: Partial<Extract<DesignerAsset, { source: "url" }>> = {}): DesignerAsset => ({
  source: "url",
  src: "blob:http://x/1",
  name: "image.png",
  mimeType: "image/png",
  ...over,
});

describe("assetKey", () => {
  it("is stable for the same project asset", () => {
    expect(assetKey(proj("a/b.png"))).toBe(assetKey(proj("a/b.png")));
  });

  it("distinguishes two paths in the same project", () => {
    expect(assetKey(proj("a.png"))).not.toBe(assetKey(proj("b.png")));
  });

  it("distinguishes the same path in two projects", () => {
    const a: DesignerAsset = { source: "project", projectId: "p1", path: "x.png" };
    const b: DesignerAsset = { source: "project", projectId: "p2", path: "x.png" };
    expect(assetKey(a)).not.toBe(assetKey(b));
  });

  it("distinguishes two URL assets by src", () => {
    expect(assetKey(url({ src: "blob:1" }))).not.toBe(assetKey(url({ src: "blob:2" })));
  });

  it("never collides between a project asset and a URL asset", () => {
    // Both would otherwise be keyed by a bare file name.
    expect(assetKey(proj("image.png"))).not.toBe(assetKey(url()));
  });
});

describe("assetLabel / assetPath", () => {
  it("labels a project asset by its file name", () => {
    expect(assetLabel(proj("assets/hero.png"))).toBe("hero.png");
  });

  it("labels a URL asset by its name, falling back to `image`", () => {
    expect(assetLabel(url())).toBe("image.png");
    expect(assetLabel(url({ name: "" }))).toBe("image");
  });

  it("exposes the path for a project asset and none for a URL asset", () => {
    expect(assetPath(proj("a/b.png"))).toBe("a/b.png");
    expect(assetPath(url())).toBe("");
  });
});
