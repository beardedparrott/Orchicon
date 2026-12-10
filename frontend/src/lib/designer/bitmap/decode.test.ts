// decode — the raster guard.
//
// THE BUG THIS PINS: taking the bitmap surface for EVERY image-kind asset meant a
// conversation artifact MARKDOWN file was handed to `new Image()` the moment the Designer
// opened it. That cannot decode markdown, so it failed with a message about images — a lie
// about the file the operator opened ("asset fetch failed", or "could not decode this
// image" for a .md).

import { describe, expect, it } from "vitest";

import { isRasterImage } from "./decode";

describe("isRasterImage — what the DOM decoder may be handed", () => {
  it("accepts the raster formats the Designer edits", () => {
    for (const mime of ["image/png", "image/jpeg", "image/gif", "image/webp", "image/avif"]) {
      expect(isRasterImage(mime), mime).toBe(true);
    }
  });

  it("accepts a MIME with parameters", () => {
    expect(isRasterImage("image/png; charset=binary")).toBe(true);
  });

  it("REFUSES markdown, which is what produced the wrong error", () => {
    expect(isRasterImage("text/markdown", "plan.md")).toBe(false);
    expect(isRasterImage("text/x-markdown", "plan.md")).toBe(false);
  });

  it("refuses SVG — it is markup, and the Designer edits it as text", () => {
    expect(isRasterImage("image/svg+xml", "icon.svg")).toBe(false);
  });

  it("refuses any other text type", () => {
    expect(isRasterImage("text/html", "page.html")).toBe(false);
    expect(isRasterImage("text/csv", "data.csv")).toBe(false);
  });

  it("falls back to the extension when the MIME is useless", () => {
    // A blob: src often arrives with no useful type; the name is then the only signal.
    expect(isRasterImage(undefined, "/tmp/shot.png")).toBe(true);
    expect(isRasterImage("application/octet-stream", "/tmp/shot.webp")).toBe(true);
    expect(isRasterImage("application/octet-stream", "/tmp/notes.md")).toBe(false);
  });

  it("refuses when there is neither a usable MIME nor an extension", () => {
    expect(isRasterImage(undefined, undefined)).toBe(false);
    expect(isRasterImage("", "")).toBe(false);
  });
});
