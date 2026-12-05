// note — the "Note to Agent" message builder.
// The message is a contract with the model, so the empty case and the file
// context are both load-bearing.

import { describe, expect, it } from "vitest";

import { NOTE_CONTENT_LIMIT, buildNoteText, noteSummary } from "./note";

describe("buildNoteText", () => {
  it("sends the typed text when there is no file", () => {
    expect(buildNoteText({ text: "make the cape longer", path: "" })).toBe(
      "make the cape longer",
    );
  });

  it("names the active file so the model knows what 'this' means", () => {
    // A note that says only "fix this" is unactionable without the path.
    expect(buildNoteText({ text: "fix this", path: "assets/hero.svg" })).toBe(
      "Regarding `assets/hero.svg`: fix this",
    );
  });

  it("embeds the file contents when they are small and text", () => {
    const out = buildNoteText({
      text: "swap the colours",
      path: "a.svg",
      content: "<svg></svg>",
    })!;
    expect(out).toContain("Regarding `a.svg`: swap the colours");
    expect(out).toContain("Current contents:");
    expect(out).toContain("```\n<svg></svg>\n```");
  });

  it("sends only the path when the contents exceed the limit", () => {
    // A 1 MiB asset pasted into chat is a lot of context for no benefit.
    const big = "x".repeat(NOTE_CONTENT_LIMIT + 1);
    const out = buildNoteText({ text: "tidy this", path: "big.svg", content: big })!;
    expect(out).toBe("Regarding `big.svg`: tidy this");
    expect(out).not.toContain("Current contents:");
  });

  it("never embeds a binary body", () => {
    // An `.aseprite` body would arrive as mojibake and cost tokens.
    const out = buildNoteText({
      text: "look",
      path: "a.aseprite",
      content: "PNG\u0000\u0001binary",
    })!;
    expect(out).toBe("Regarding `a.aseprite`: look");
    expect(out).not.toContain("\u0000");
  });

  it("still names the file when the note is empty", () => {
    // "Note about a.svg" with no words is still a useful message; a blank one is not.
    expect(buildNoteText({ text: "   ", path: "a.svg", content: "hi" })).toContain(
      "Regarding `a.svg`",
    );
  });

  it("returns null when there is neither text nor file", () => {
    // Posting a blank message into the conversation is worse than not posting.
    expect(buildNoteText({ text: "", path: "" })).toBeNull();
    expect(buildNoteText({ text: "   ", path: "" })).toBeNull();
    expect(buildNoteText({ text: "", path: "" , content: "x" })).toBeNull();
  });

  it("trims surrounding whitespace from the text", () => {
    expect(buildNoteText({ text: "  hi  ", path: "" })).toBe("hi");
  });
});

describe("noteSummary", () => {
  it("describes the note by its file name", () => {
    expect(noteSummary({ text: "x", path: "assets/hero.svg" })).toBe("note about hero.svg");
  });

  it("falls back to the text, then to a bare 'note'", () => {
    expect(noteSummary({ text: "change the hat", path: "" })).toBe("note about change the hat");
    expect(noteSummary({ text: "", path: "" })).toBe("note");
  });
});
