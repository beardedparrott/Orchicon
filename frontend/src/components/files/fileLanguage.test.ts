import { describe, expect, it } from "vitest";

import {
  basename,
  extensionOf,
  isMarkdownPath,
  languageForPath,
} from "./fileLanguage";

describe("languageForPath", () => {
  it("maps the common source extensions", () => {
    expect(languageForPath("main.go")).toBe("go");
    expect(languageForPath("src/app.ts")).toBe("typescript");
    expect(languageForPath("src/App.tsx")).toBe("typescript");
    expect(languageForPath("src/app.jsx")).toBe("javascript");
    expect(languageForPath("scripts/run.py")).toBe("python");
    expect(languageForPath("a/b/c.yml")).toBe("yaml");
    expect(languageForPath("proto/x.proto")).toBe("protobuf");
    expect(languageForPath("q.sql")).toBe("sql");
    expect(languageForPath("run.sh")).toBe("bash");
    expect(languageForPath("cfg.toml")).toBe("ini");
    expect(languageForPath("lib.rs")).toBe("rust");
    expect(languageForPath("README.md")).toBe("markdown");
  });

  it("maps extension-less well-known filenames", () => {
    expect(languageForPath("Dockerfile")).toBe("dockerfile");
    expect(languageForPath("build/Dockerfile")).toBe("dockerfile");
    expect(languageForPath("Makefile")).toBe("makefile");
  });

  it("is case-insensitive about the extension", () => {
    expect(languageForPath("MAIN.GO")).toBe("go");
    expect(languageForPath("App.TSX")).toBe("typescript");
  });

  it("returns null for unknown or absent extensions (never throws)", () => {
    expect(languageForPath("foo.unknownext")).toBeNull();
    expect(languageForPath("LICENSE")).toBeNull();
    expect(languageForPath(".gitignore")).toBeNull();
    expect(languageForPath("trailing.")).toBeNull();
    expect(languageForPath("")).toBeNull();
  });
});

describe("isMarkdownPath", () => {
  it("accepts md and markdown in any case", () => {
    expect(isMarkdownPath("a/README.md")).toBe(true);
    expect(isMarkdownPath("docs/guide.MARKDOWN")).toBe(true);
  });

  it("rejects everything else", () => {
    expect(isMarkdownPath("a/b.go")).toBe(false);
    expect(isMarkdownPath("mdx/x.mdx")).toBe(false);
    expect(isMarkdownPath("")).toBe(false);
  });
});

describe("basename / extensionOf", () => {
  it("splits on either slash", () => {
    expect(basename("/home/u/proj/a/b.go")).toBe("b.go");
    expect(basename("C:\\proj\\a.go")).toBe("a.go");
    expect(basename("plain.go")).toBe("plain.go");
    expect(basename("")).toBe("");
  });

  it("ignores a leading dot and a trailing dot", () => {
    expect(extensionOf(".gitignore")).toBe("");
    expect(extensionOf("file.")).toBe("");
    expect(extensionOf("a.TS")).toBe("ts");
  });
});
