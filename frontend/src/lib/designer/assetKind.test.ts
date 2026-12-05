// assetKind — the extension→surface map that decides which Designer tab opens
// and how a file is loaded. Every AC4 extension is asserted here.

import { describe, expect, it } from "vitest";

import {
  DESIGNER_EXTS,
  baseName,
  designerKindFor,
  extOf,
  isDesignerPath,
  kindForExt,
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
    expect(designerKindFor("notes.md")).toBeNull();
    expect(designerKindFor("a.txt", "application/pdf")).toBeNull();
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
