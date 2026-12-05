// projectLinks — the table that decides what transcript prose becomes on screen.
// See the module header for WHY these are unit tests rather than clicks.

import { describe, expect, it } from "vitest";

import {
  DESIGNER_LINK_EXTS,
  isInlineImagePath,
  isSpaRoute,
  linkTarget,
  parseLineRange,
  projectMediaUrl,
  projectPathFromMediaUrl,
  resolveProjectLink,
} from "./projectLinks";

const DIR = "/home/ops/game";

describe("parseLineRange", () => {
  it("reads the single-line and range forms", () => {
    expect(parseLineRange("#L10")).toEqual({ start: 10, end: 10 });
    expect(parseLineRange("#L10-L20")).toEqual({ start: 10, end: 20 });
    // The trailing shorthand GitHub also accepts.
    expect(parseLineRange("#L10-20")).toEqual({ start: 10, end: 20 });
    expect(parseLineRange("L10-L20")).toEqual({ start: 10, end: 20 });
  });

  it("normalises a reversed range and refuses what a viewer cannot honour", () => {
    expect(parseLineRange("#L20-L10")).toEqual({ start: 10, end: 20 });
    expect(parseLineRange("#L0")).toBeNull();
    expect(parseLineRange("#anchor")).toBeNull();
    expect(parseLineRange("#Lx")).toBeNull();
    expect(parseLineRange("")).toBeNull();
  });
});

describe("resolveProjectLink — relative and ./-rooted paths", () => {
  it("resolves them against the project", () => {
    expect(resolveProjectLink("monster_1796495999669.jpg", DIR)).toEqual({
      path: "monster_1796495999669.jpg",
      range: null,
    });
    expect(resolveProjectLink("./src/main.ts", DIR)).toEqual({ path: "src/main.ts", range: null });
    expect(resolveProjectLink("docs/x.md#L10-L20", DIR)).toEqual({
      path: "docs/x.md",
      range: { start: 10, end: 20 },
    });
    expect(resolveProjectLink("src/a.ts?raw=1", DIR)).toEqual({ path: "src/a.ts", range: null });
    expect(resolveProjectLink("./", DIR)).toBeNull();
  });

  it("refuses an escaping path and a NUL byte", () => {
    expect(resolveProjectLink("../etc/passwd", DIR)).toBeNull();
    expect(resolveProjectLink("docs/../../etc/passwd", DIR)).toBeNull();
    expect(resolveProjectLink("a\0b.png", DIR)).toBeNull();
  });
});

describe("resolveProjectLink — file:// URLs", () => {
  it("resolves one that sits inside projectDir, keeping its line range", () => {
    expect(resolveProjectLink(`file://${DIR}/src/main.ts`, DIR)).toEqual({
      path: "src/main.ts",
      range: null,
    });
    expect(resolveProjectLink(`file://${DIR}/README.md#L1-L3`, DIR)).toEqual({
      path: "README.md",
      range: { start: 1, end: 3 },
    });
    // The authority part is decoration.
    expect(resolveProjectLink(`file://localhost${DIR}/art/hero.png`, DIR)).toEqual({
      path: "art/hero.png",
      range: null,
    });
    // Percent-encoding in a real file URL is decoded back to a real path.
    expect(resolveProjectLink(`file://${DIR}/my%20file.md`, DIR)).toEqual({
      path: "my file.md",
      range: null,
    });
  });

  it("refuses one OUTSIDE projectDir — the browser must not become a file browser", () => {
    expect(resolveProjectLink("file:///etc/passwd", DIR)).toBeNull();
    expect(resolveProjectLink("file:///home/ops/other/secret.txt", DIR)).toBeNull();
    // A sibling whose name merely starts with the project's name is NOT inside it.
    expect(resolveProjectLink(`file:///home/ops/gamehouse/x.ts`, DIR)).toBeNull();
    expect(resolveProjectLink("file:///", DIR)).toBeNull();
  });
});

describe("resolveProjectLink — absolute paths and refused schemes", () => {
  it("resolves an absolute path under projectDir", () => {
    expect(resolveProjectLink(`${DIR}/src/a.ts`, DIR)).toEqual({ path: "src/a.ts", range: null });
    expect(resolveProjectLink(`${DIR}/src/a.ts#L4`, DIR)).toEqual({
      path: "src/a.ts",
      range: { start: 4, end: 4 },
    });
  });

  it("refuses everything with another scheme, and everything with no project", () => {
    expect(resolveProjectLink("https://example.com/a.png", DIR)).toBeNull();
    expect(resolveProjectLink("mailto:dev@example.com", DIR)).toBeNull();
    expect(resolveProjectLink("javascript:alert(1)", DIR)).toBeNull();
    expect(resolveProjectLink("//evil.example/x.png", DIR)).toBeNull();
    expect(resolveProjectLink("#anchor", DIR)).toBeNull();
    expect(resolveProjectLink("?x=1", DIR)).toBeNull();
    expect(resolveProjectLink("", DIR)).toBeNull();
    expect(resolveProjectLink("   ", DIR)).toBeNull();
    // No project bound: nothing to be inside of, so even a file:// URL is refused.
    expect(resolveProjectLink(`file://${DIR}/a.ts`, "")).toBeNull();
    expect(resolveProjectLink(`${DIR}/a.ts`, "")).toBeNull();
  });
});

describe("isSpaRoute", () => {
  it("treats a single leading slash as an in-app route, and nothing else", () => {
    expect(isSpaRoute("/work-items/123")).toBe(true);
    expect(isSpaRoute("/projects")).toBe(true);
    expect(isSpaRoute("//host/x")).toBe(false);
    expect(isSpaRoute("src/a.ts")).toBe(false);
    expect(isSpaRoute("")).toBe(false);
  });
});

describe("linkTarget / isInlineImagePath", () => {
  it("sends design formats to the Designer and everything else to File View", () => {
    for (const ext of DESIGNER_LINK_EXTS) {
      expect(linkTarget(`art/hero${ext}`)).toBe("designer");
    }
    expect(linkTarget("src/main.ts")).toBe("files");
    expect(linkTarget("README.md")).toBe("files");
    expect(linkTarget("notes.txt")).toBe("files");
  });

  it("recognises the inline image extensions only", () => {
    expect(isInlineImagePath("a.png")).toBe(true);
    expect(isInlineImagePath("a.jpg")).toBe(true);
    expect(isInlineImagePath("a.jpeg")).toBe(true);
    expect(isInlineImagePath("a.gif")).toBe(true);
    expect(isInlineImagePath("a.webp")).toBe(true);
    expect(isInlineImagePath("a.svg")).toBe(true);
    expect(isInlineImagePath("a.html")).toBe(false);
    expect(isInlineImagePath("a.aseprite")).toBe(false);
    expect(isInlineImagePath("a.md")).toBe(false);
  });
});

describe("projectMediaUrl / projectPathFromMediaUrl", () => {
  it("encodes the path as a query parameter and reads it back", () => {
    const url = projectMediaUrl("p 1", "art/my hero.png");
    expect(url).toBe("/api/v1/projects/p%201/media?path=art%2Fmy%20hero.png");
    expect(projectPathFromMediaUrl(url)).toBe("art/my hero.png");
  });

  it("returns null for anything that is not a media URL", () => {
    expect(projectPathFromMediaUrl("https://example.com/a.png")).toBeNull();
    expect(projectPathFromMediaUrl("/api/v1/projects/p1/media")).toBeNull();
    expect(projectPathFromMediaUrl("/api/v1/projects/p1/media?other=x")).toBeNull();
  });
});