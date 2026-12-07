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
