// The ABSOLUTE asset kind.
//
// A third kind exists because a file in /tmp belongs to no project: its path is absolute, it
// has no project root, and the project endpoints cannot reach it by design. These tests pin
// the identity rules, because a collision between kinds would make the Designer reuse one
// file's editor state for another's.

import { describe, expect, it } from "vitest";

import { assetKey, assetLabel, assetPath, type DesignerAsset } from "./asset";

const absolute = (path: string): DesignerAsset => ({ source: "absolute", path });

describe("DesignerAsset — absolute kind", () => {
  it("keys by the absolute path, distinct from a project key", () => {
    const a = assetKey(absolute("/tmp/hero.png"));
    expect(a).toBe("absolute:/tmp/hero.png");
    // The SAME textual path under a project is a different file entirely.
    expect(a).not.toBe(assetKey({ source: "project", projectId: "p1", path: "/tmp/hero.png" }));
  });

  it("distinguishes two absolute paths, even with the same file name", () => {
    expect(assetKey(absolute("/tmp/a/hero.png"))).not.toBe(assetKey(absolute("/tmp/b/hero.png")));
  });

  it("labels with the file name, not the whole path", () => {
    expect(assetLabel(absolute("/tmp/deep/hero.png"))).toBe("hero.png");
  });

  it("reports its path through assetPath, so save and note targets work", () => {
    // assetPath is what the Note popover and the save planner read.
    expect(assetPath(absolute("/tmp/deep/hero.png"))).toBe("/tmp/deep/hero.png");
  });

  it("a URL asset still has no path", () => {
    expect(assetPath({ source: "url", src: "data:x", name: "a.png", mimeType: "image/png" })).toBe("");
  });
});
