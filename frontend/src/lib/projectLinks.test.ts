// projectLinks — the table that decides what transcript prose becomes on screen.
// See the module header for WHY these are unit tests rather than clicks.

import { describe, expect, it } from "vitest";

import {
  ARTIFACT_LINK_EXTS,
  DESIGNER_LINK_EXTS,
  INLINE_IMAGE_EXTS,
  MARKDOWN_LINK_EXTS,
  conversationArtifactUrl,
  isInlineImagePath,
  isSpaRoute,
  linkTarget,
  parseLineRange,
  projectMediaUrl,
  projectPathFromMediaUrl,
  resolveArtifactLink,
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
    expect(linkTarget("notes.txt")).toBe("files");
  });

  it("sends markdown links to the Designer's document surface, not to File View", () => {
    // THE BUG: `.md` links used to land in File View, which only RENDERS them. The Designer
    // renders AND exposes the source pane, so a link the operator clicks to inspect a document
    // belongs there. Note markdown is NOT in DESIGNER_LINK_EXTS (the image/media set) — it has
    // its own list, and linkTarget composes the two.
    for (const ext of MARKDOWN_LINK_EXTS) {
      expect(linkTarget(`docs/notes${ext}`)).toBe("designer");
    }
    expect(linkTarget("README.md")).toBe("designer");
    expect(linkTarget("docs/guide.mdx")).toBe("designer");
    // Still not an inline image: markdown is a document, not something drawn in prose.
    expect(isInlineImagePath("README.md")).toBe(false);
  });

  it("keeps the markdown and image lists separate", () => {
    // They open DIFFERENT surfaces (document vs rendered visual), so folding `.md` into
    // DESIGNER_LINK_EXTS would quietly claim markdown is media.
    expect(MARKDOWN_LINK_EXTS).toEqual([".md", ".mdx"]);
    for (const ext of MARKDOWN_LINK_EXTS) {
      expect(DESIGNER_LINK_EXTS).not.toContain(ext);
      expect(INLINE_IMAGE_EXTS).not.toContain(ext);
    }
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

describe("resolveArtifactLink — conversation artifact markdown links (AC2)", () => {
  const PROJ = "/home/ops/proj";

  it("resolves an absolute markdown path OUTSIDE the project to itself", () => {
    expect(resolveArtifactLink("/tmp/orchicon-ask/C1/plan.md", PROJ)).toBe(
      "/tmp/orchicon-ask/C1/plan.md",
    );
    // file:// URLs are unwrapped like resolveProjectLink unwraps them.
    expect(resolveArtifactLink("file:///tmp/orchicon-ask/C1/plan.md", PROJ)).toBe(
      "/tmp/orchicon-ask/C1/plan.md",
    );
    expect(resolveArtifactLink("file://localhost/tmp/orchicon-ask/C1/plan.md", PROJ)).toBe(
      "/tmp/orchicon-ask/C1/plan.md",
    );
    // A fragment is split off; the artifact link carries the path, not the range.
    expect(resolveArtifactLink("file:///tmp/orchicon-ask/C1/plan.md#L3", PROJ)).toBe(
      "/tmp/orchicon-ask/C1/plan.md",
    );
    // .mdx qualifies too — the artifact endpoint serves both.
    expect(resolveArtifactLink("/tmp/orchicon-ask/C1/guide.mdx", PROJ)).toBe(
      "/tmp/orchicon-ask/C1/guide.mdx",
    );
    // Percent-encoded paths decode back to a real path.
    expect(resolveArtifactLink("/tmp/orchicon-ask/C1/my%20plan.md", PROJ)).toBe(
      "/tmp/orchicon-ask/C1/my plan.md",
    );
  });

  it("refuses a path INSIDE the project — that is a project link, not an artifact", () => {
    // The two predicates are disjoint by construction (underDir routes inside-project paths
    // back to the project renderer), so one reply can carry both kinds safely.
    expect(resolveArtifactLink(`${PROJ}/README.md`, PROJ)).toBeNull();
    expect(resolveArtifactLink(`file://${PROJ}/docs/x.md`, PROJ)).toBeNull();
    // A sibling whose name merely starts with the project's name is not inside it either —
    // but it is still OUTSIDE, so it WOULD be an artifact… unless its ext is not markdown.
    expect(resolveArtifactLink(`${PROJ}house/README.md`, PROJ)).toBe(`${PROJ}house/README.md`);
  });

  it("refuses non-markdown and extension-less paths — the endpoint is markdown-only", () => {
    expect(resolveArtifactLink("/tmp/x/plan.txt", PROJ)).toBeNull();
    expect(resolveArtifactLink("/tmp/x/data.csv", PROJ)).toBeNull();
    expect(resolveArtifactLink("/tmp/x/Makefile", PROJ)).toBeNull();
  });

  it("refuses traversal, raw and percent-encoded", () => {
    expect(resolveArtifactLink("/tmp/a/../b.md", PROJ)).toBeNull();
    // %2e%2e decodes to ".." and the check runs AFTER decoding.
    expect(resolveArtifactLink("/tmp/%2e%2e/b.md", PROJ)).toBeNull();
    expect(resolveArtifactLink("/tmp/a/..%2Fb.md", PROJ)).toBeNull();
  });

  it("refuses relative paths, other schemes, SPA routes, NUL and empties", () => {
    // An artifact is always referenced by its ABSOLUTE path; a bare "plan.md" is a
    // project-relative mention and stays ordinary text.
    expect(resolveArtifactLink("plan.md", PROJ)).toBeNull();
    expect(resolveArtifactLink("./plan.md", PROJ)).toBeNull();
    expect(resolveArtifactLink("https://x/y.md", PROJ)).toBeNull();
    expect(resolveArtifactLink("mailto:dev@example.com", PROJ)).toBeNull();
    expect(resolveArtifactLink("javascript:alert(1)", PROJ)).toBeNull();
    expect(resolveArtifactLink("//evil.example/x.md", PROJ)).toBeNull();
    // An in-app route is not a file; it has no markdown extension either.
    expect(resolveArtifactLink("/work-items/1", PROJ)).toBeNull();
    expect(resolveArtifactLink("a\0b.md", PROJ)).toBeNull();
    expect(resolveArtifactLink("", PROJ)).toBeNull();
    expect(resolveArtifactLink("   ", PROJ)).toBeNull();
    expect(resolveArtifactLink("#L3", PROJ)).toBeNull();
  });

  it("claims exactly .md and .mdx", () => {
    expect(ARTIFACT_LINK_EXTS).toEqual([".md", ".mdx"]);
  });
});

describe("conversationArtifactUrl — the artifact endpoint URL builder", () => {
  it("percent-encodes the conversation id and the path (slashes and spaces survive)", () => {
    const url = conversationArtifactUrl("C 1", "/tmp/orchicon-ask/C 1/my plan.md");
    expect(url).toBe(
      "/api/v1/ask/conversations/C%201/artifact?path=%2Ftmp%2Forchicon-ask%2FC%201%2Fmy%20plan.md",
    );
  });

  it("matches the server route shape the Go handler registers", () => {
    // internal/askorchicon/artifact_http.go serves GET /api/v1/ask/conversations/{id}/artifact?path=...
    const url = conversationArtifactUrl("conv-abc", "/tmp/orchicon-ask/conv-abc/plan.md");
    expect(url.startsWith("/api/v1/ask/conversations/")).toBe(true);
    expect(url).toContain("/artifact?path=");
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