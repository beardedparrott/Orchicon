// assetKind — the extension→surface map that decides which Designer tab opens
// and how a file is loaded. Every AC4 extension is asserted here.

import { describe, expect, it } from "vitest";

import {
  AUTO_OPEN_KINDS,
  DESIGNER_EXTS,
  XLSX_MIME,
  baseName,
  designerKindFor,
  extOf,
  isAutoOpenKind,
  isAutoOpenPath,
  isDesignerPath,
  isWrittenAutoOpenPath,
  kindForExt,
  tableFormatFor,
} from "./assetKind";

describe("extOf", () => {
  it("takes the lower-case dotted extension of a path", () => {
    expect(extOf("assets/hero.PNG")).toBe(".png");
    expect(extOf("/abs/path/index.html")).toBe(".html");
    expect(extOf("sprite.aseprite")).toBe(".aseprite");
  });

  it("strips a query or fragment so an attachment src is not misread", () => {
    expect(extOf("image.png?download=1")).toBe(".png");
    expect(extOf("page.html#top")).toBe(".html");
  });

  it("returns empty for a dotfile, a trailing dot or no extension", () => {
    expect(extOf("README")).toBe("");
    expect(extOf(".gitignore")).toBe("");
    expect(extOf("dir.")) .toBe("");
    expect(extOf("")).toBe("");
    expect(extOf("blob:")).toBe("");
  });
});

describe("baseName", () => {
  it("takes the last path segment", () => {
    expect(baseName("a/b/hero.png")).toBe("hero.png");
    expect(baseName("hero.png")).toBe("hero.png");
    expect(baseName("")).toBe("");
  });
});

describe("designerKindFor", () => {
  it("maps .jpg/.jpeg and image/jpeg onto the pixel surface", () => {
    // The link policy sends .jpg/.jpeg to the Designer, and raster.ts decodes them with the
    // platform decoder — nothing about the pixel editor is PNG-specific.
    expect(designerKindFor("art/hero.jpg")).toBe("pixel");
    expect(designerKindFor("art/hero.jpeg")).toBe("pixel");
    expect(designerKindFor("art/hero.JPG")).toBe("pixel");
    // kindForExt takes the EXTENSION only — the mime type is designerKindFor's second job.
    expect(kindForExt(".jpg")).toBe("pixel");
    expect(kindForExt("jpeg")).toBe("pixel");
    expect(designerKindFor("hero.jpg", "image/jpeg")).toBe("pixel");
  });

  it("lists the jpg extensions among the ones the Designer opens", () => {
    expect(DESIGNER_EXTS).toContain(".jpg");
    expect(DESIGNER_EXTS).toContain(".jpeg");
  });

  it("maps the markdown and tabular extensions to their surfaces", () => {
    // AC1: `.md`/`.mdx` open the Markdown surface, `.csv`/`.tsv`/`.xlsx` the grid.
    expect(designerKindFor("notes.md")).toBe("markdown");
    expect(designerKindFor("docs/guide.mdx")).toBe("markdown");
    expect(designerKindFor("MDX")).toBeNull();
    expect(designerKindFor("data.csv")).toBe("table");
    expect(designerKindFor("data.TSV")).toBe("table");
    expect(designerKindFor("art/book.xlsx")).toBe("table");
    expect(kindForExt(".md")).toBe("markdown");
    expect(kindForExt("xlsx")).toBe("table");
    expect(DESIGNER_EXTS).toContain(".md");
    expect(DESIGNER_EXTS).toContain(".xlsx");
  });

  it("maps the document and tabular mime types when the name has no extension", () => {
    expect(designerKindFor("blob:abc", "text/markdown")).toBe("markdown");
    expect(designerKindFor("blob:abc", "text/csv")).toBe("table");
    expect(
      designerKindFor("blob:abc", XLSX_MIME),
      "the Office workbook mime must name the table surface",
    ).toBe("table");
    // A charset parameter must not defeat the lookup.
    expect(designerKindFor("blob:abc", "text/markdown; charset=utf-8")).toBe("markdown");
  });

  it("maps every AC4 extension to its surface", () => {
    expect(designerKindFor("a.svg")).toBe("svg");
    expect(designerKindFor("a.html")).toBe("html");
    expect(designerKindFor("a.htm")).toBe("html");
    expect(designerKindFor("a.png")).toBe("pixel");
    expect(designerKindFor("a.gif")).toBe("pixel");
    expect(designerKindFor("a.webp")).toBe("pixel");
    expect(designerKindFor("a.aseprite")).toBe("pixel");
    expect(designerKindFor("a.ase")).toBe("pixel");
  });

  it("is case-insensitive and accepts a bare extension", () => {
    expect(designerKindFor("HERO.SVG")).toBe("svg");
    expect(kindForExt("png")).toBe("pixel");
    expect(kindForExt(".Png")).toBe("pixel");
  });

  it("falls back to the mime type when the name carries no extension", () => {
    expect(designerKindFor("blob:abc", "image/svg+xml")).toBe("svg");
    expect(designerKindFor("blob:abc", "image/png")).toBe("pixel");
    expect(designerKindFor("no-name", "text/html; charset=utf-8")).toBe("html");
  });

  it("prefers the extension over a disagreeing mime type", () => {
    // A server that labels everything `application/octet-stream` must not stop
    // a `.svg` from opening in the SVG surface.
    expect(designerKindFor("a.svg", "application/octet-stream")).toBe("svg");
  });

  it("returns null for files the Designer cannot render", () => {
    // `.md` IS claimable now (the Designer renders Markdown) — a `.txt` still is not.
    expect(designerKindFor("a.txt", "application/pdf")).toBeNull();
    expect(designerKindFor("", "text/plain")).toBeNull();
    expect(designerKindFor("")).toBeNull();
  });

  it("covers every extension isDesignerPath claims", () => {
    // A real file name, not `<dir>/.ase`: `extOf` deliberately reads `.ase` alone
    // as a dotfile with no extension (like `.gitignore`), which is right for a
    // dotfile and wrong for an Aseprite document, so the fixture must have one.
    for (const ext of DESIGNER_EXTS) {
      expect(isDesignerPath(`x/hero${ext}`)).toBe(true);
    }
    expect(isDesignerPath("a.txt")).toBe(false);
    expect(isDesignerPath("")).toBe(false);
  });
});

describe("isAutoOpenPath — open-on-request kinds stay out of an auto-open", () => {
  it("auto-opens only html, svg and pixel", () => {
    expect(AUTO_OPEN_KINDS).toEqual(["html", "svg", "pixel"]);
    expect(isAutoOpenPath("a.svg")).toBe(true);
    expect(isAutoOpenPath("a.html")).toBe(true);
    expect(isAutoOpenPath("a.png")).toBe(true);
    expect(isAutoOpenKind("pixel")).toBe(true);
    expect(isAutoOpenKind(null)).toBe(false);
  });

  it("does NOT auto-open .md/.mdx or .csv/.tsv/.xlsx", () => {
    // AC1: a turn that edited README.md must not hijack the rail with an editor pane.
    expect(isAutoOpenPath("README.md")).toBe(false);
    expect(isAutoOpenPath("docs/guide.mdx")).toBe(false);
    expect(isAutoOpenPath("data.csv")).toBe(false);
    expect(isAutoOpenPath("data.tsv")).toBe(false);
    expect(isAutoOpenPath("book.xlsx")).toBe(false);
    expect(isAutoOpenKind("markdown")).toBe(false);
    expect(isAutoOpenKind("table")).toBe(false);
    // …while the Designer still CLAIMS them, so the FileRail button can offer them.
    expect(isDesignerPath("README.md")).toBe(true);
    expect(isDesignerPath("data.csv")).toBe(true);
  });

  it("falls back to the mime type", () => {
    expect(isAutoOpenPath("blob:abc", "image/svg+xml")).toBe(true);
    expect(isAutoOpenPath("blob:abc", "text/csv")).toBe(false);
    expect(isAutoOpenPath("blob:abc", XLSX_MIME)).toBe(false);
  });
});

describe("isWrittenAutoOpenPath — a WRITTEN markdown file opens, a mention does not", () => {
  it("adds markdown to the auto-open kinds", () => {
    // The written-in-turn gate (AC2): a `.md` a tool call created/edited this turn opens the
    // Markdown surface; the standing auto-open kinds keep their behaviour.
    expect(isWrittenAutoOpenPath("README.md")).toBe(true);
    expect(isWrittenAutoOpenPath("docs/guide.mdx")).toBe(true);
    expect(isWrittenAutoOpenPath("hero.svg")).toBe(true);
    expect(isWrittenAutoOpenPath("page.html")).toBe(true);
    expect(isWrittenAutoOpenPath("hero.png")).toBe(true);
  });

  it("still refuses tables and non-Designer files", () => {
    // The AC asks for auto-open of `.md` ONLY: csv/tsv/xlsx stay open-on-request.
    expect(isWrittenAutoOpenPath("data.csv")).toBe(false);
    expect(isWrittenAutoOpenPath("data.tsv")).toBe(false);
    expect(isWrittenAutoOpenPath("book.xlsx")).toBe(false);
    expect(isWrittenAutoOpenPath("notes.txt")).toBe(false);
    expect(isWrittenAutoOpenPath("")).toBe(false);
  });

  it("falls back to the mime type", () => {
    expect(isWrittenAutoOpenPath("blob:abc", "text/markdown")).toBe(true);
    expect(isWrittenAutoOpenPath("blob:abc", "text/csv")).toBe(false);
    expect(isWrittenAutoOpenPath("blob:abc", "image/svg+xml")).toBe(true);
  });
});

describe("tableFormatFor — which tabular format a path implies", () => {
  it("reads the extension, case-insensitively and past a query", () => {
    expect(tableFormatFor("data.csv")).toBe("csv");
    expect(tableFormatFor("a/b/HERO.TSV")).toBe("tsv");
    expect(tableFormatFor("book.xlsx?download=1")).toBe("xlsx");
    expect(tableFormatFor("grid.tab")).toBe("tsv");
  });

  it("falls back to the bare mime type and strips a parameter", () => {
    expect(tableFormatFor("blob:abc", "text/csv")).toBe("csv");
    expect(tableFormatFor("blob:abc", "text/tab-separated-values; charset=utf-8")).toBe("tsv");
    expect(tableFormatFor("blob:abc", XLSX_MIME)).toBe("xlsx");
  });

  it("is null for anything that is not a table", () => {
    expect(tableFormatFor("notes.md")).toBeNull();
    expect(tableFormatFor("a.svg")).toBeNull();
    expect(tableFormatFor("a.txt", "application/pdf")).toBeNull();
    expect(tableFormatFor("")).toBeNull();
  });
});
