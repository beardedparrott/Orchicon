// autoOpen — the rule for opening the Designer on a model output. Every AC4
// extension is asserted, and so is the negative case (a `.md` must NOT open it).

import { describe, expect, it } from "vitest";

import { autoOpenDecision, shouldAutoOpen } from "./autoOpen";

describe("autoOpenDecision — structured file events", () => {
  it("opens on every AC4 extension, with the right surface", () => {
    expect(autoOpenDecision({ path: "a.svg" }).kind).toBe("svg");
    expect(autoOpenDecision({ path: "a.html" }).kind).toBe("html");
    expect(autoOpenDecision({ path: "a.htm" }).kind).toBe("html");
    expect(autoOpenDecision({ path: "a.png" }).kind).toBe("pixel");
    expect(autoOpenDecision({ path: "a.gif" }).kind).toBe("pixel");
    expect(autoOpenDecision({ path: "a.webp" }).kind).toBe("pixel");
    expect(autoOpenDecision({ path: "a.aseprite" }).kind).toBe("pixel");
  });

  it("carries the path through so the asset loads", () => {
    const d = autoOpenDecision({ path: "assets/hero.svg" });
    expect(d.open).toBe(true);
    expect(d.path).toBe("assets/hero.svg");
    expect(d.reason).toContain("assets/hero.svg");
  });

  it("uses the mime type for a path with no useful extension", () => {
    expect(autoOpenDecision({ path: "blob:x", mimeType: "image/png" }).kind).toBe("pixel");
  });

  it("does NOT open on a file the Designer cannot render", () => {
    // The Files tab is the right place for a README.
    expect(autoOpenDecision({ path: "notes.txt" }).open).toBe(false);
    expect(shouldAutoOpen({ path: "main.go" })).toBe(false);
  });

  it("does NOT open on a markdown or tabular file the Designer renders on REQUEST only", () => {
    // AC1: the Designer claims `.md`/`.csv`/`.xlsx`, but a turn that edited them must not
    // hijack the rail — the operator asks for those through the FileRail button.
    const md = autoOpenDecision({ path: "README.md" });
    expect(md.open).toBe(false);
    expect(md.reason).toContain("on request");
    expect(autoOpenDecision({ path: "docs/guide.mdx" }).open).toBe(false);
    expect(autoOpenDecision({ path: "data.csv" }).open).toBe(false);
    expect(autoOpenDecision({ path: "data.tsv" }).open).toBe(false);
    expect(autoOpenDecision({ path: "book.xlsx" }).open).toBe(false);
    // …and a csv-typed attachment is not an image block either.
    expect(
      autoOpenDecision({ images: [{ src: "blob:x", name: "sheet.csv" }] }).open,
      "a csv attachment is not an image block",
    ).toBe(false);
  });
});

describe("autoOpenDecision — tool / MCP image attachments", () => {
  it("opens on an image attachment with a src", () => {
    const d = autoOpenDecision({
      images: [{ src: "https://x/y.png", mimeType: "image/png" }],
    });
    expect(d.open).toBe(true);
    expect(d.kind).toBe("pixel");
    expect(d.src).toBe("https://x/y.png");
  });

  it("accepts a `url` key and an attachment named after a Designer file", () => {
    expect(autoOpenDecision({ images: [{ url: "blob:1", name: "a.svg", mimeType: "image/svg+xml" }] }).kind).toBe(
      "svg",
    );
  });

  it("ignores an attachment with no src", () => {
    expect(autoOpenDecision({ images: [{ mimeType: "image/png" }] }).open).toBe(false);
    expect(autoOpenDecision({ images: [] }).open).toBe(false);
  });

  it("prefers a structured file event over an attachment", () => {
    // A turn that both wrote hero.svg and attached a screenshot should open the
    // sprite the model wrote.
    const d = autoOpenDecision({
      path: "hero.svg",
      images: [{ src: "blob:screenshot" }],
    });
    expect(d.path).toBe("hero.svg");
    expect(d.src).toBe("");
  });
});

describe("autoOpenDecision — a path mentioned in prose", () => {
  it("opens when the turn names a Designer asset", () => {
    const d = autoOpenDecision({ text: "I wrote assets/hero.svg for you" });
    expect(d.open).toBe(true);
    expect(d.kind).toBe("svg");
    expect(d.path).toBe("assets/hero.svg");
  });

  it("ignores a mention of a non-Designer file", () => {
    expect(autoOpenDecision({ text: "see README.md for details" }).open).toBe(false);
  });

  it("opens nothing for an empty turn", () => {
    expect(autoOpenDecision({}).open).toBe(false);
    expect(autoOpenDecision({ text: "all done" }).open).toBe(false);
  });
});

describe("autoOpenDecision — a markdown file the turn WROTE (written flag)", () => {
  // THE SPLIT THAT MAKES AC2 SAFE: `written: true` means a tool call in THIS turn created or
  // edited the file (the hook only sets it for WRITE_TOOL_NAMES targets). A `.md` that is merely
  // mentioned in prose, or read by read_file, arrives WITHOUT the flag and must not open the
  // Designer — which is exactly what the tests above pin.

  it("opens a written .md on the markdown surface", () => {
    const d = autoOpenDecision({ path: "README.md", written: true });
    expect(d.open).toBe(true);
    expect(d.kind).toBe("markdown");
    expect(d.path).toBe("README.md");
    expect(d.reason).toContain("README.md");
  });

  it("opens a written .mdx and a nested written .md too", () => {
    expect(autoOpenDecision({ path: "docs/guide.mdx", written: true }).kind).toBe("markdown");
    expect(autoOpenDecision({ path: "docs/deep/plan.md", written: true }).open).toBe(true);
  });

  it("still does NOT open a written table file — the AC asks for .md only", () => {
    expect(autoOpenDecision({ path: "data.csv", written: true }).open).toBe(false);
    expect(autoOpenDecision({ path: "book.xlsx", written: true }).open).toBe(false);
  });

  it("does NOT open a written non-Designer file", () => {
    expect(autoOpenDecision({ path: "notes.txt", written: true }).open).toBe(false);
    expect(autoOpenDecision({ path: "main.go", written: true }).open).toBe(false);
  });

  it("does NOT let written:true open svg/html/pixel that were already auto-open", () => {
    // The flag adds markdown; it never removes the standing auto-open kinds.
    expect(autoOpenDecision({ path: "hero.svg", written: true }).open).toBe(true);
    expect(autoOpenDecision({ path: "page.html", written: true }).open).toBe(true);
  });

  it("does NOT open when written is false or absent", () => {
    // Identical to the pre-flag behaviour: the flag is opt-in, so existing callers and the
    // prose/read paths keep their exact semantics.
    expect(autoOpenDecision({ path: "README.md", written: false }).open).toBe(false);
    expect(autoOpenDecision({ path: "README.md" }).open).toBe(false);
  });

  it("does NOT open on a prose mention even when another file in the turn was written", () => {
    // The prose scan never carries `written`: PATH_IN_TEXT has no .md, and the path branch is
    // the only consumer of the flag. "see README.md" must stay inert.
    expect(autoOpenDecision({ text: "see README.md for details" }).open).toBe(false);
  });
});
