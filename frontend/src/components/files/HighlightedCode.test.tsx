// Rendered-markup contract for the highlighted code view (AC3b).
//
// The highlighter is synchronous on purpose, which is what makes this proof
// possible without a browser: `hljs.highlight()` runs during
// `renderToStaticMarkup` and emits real `hljs-*` spans into the string.

import { describe, expect, it } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

// FIRST: the theme store touches `document` at module init (see the shim).
import "@/test/theme-test-dom";

import { HighlightedCode } from "./HighlightedCode";
import { escapeHtml, highlightToHtml } from "./highlight";

function render(code: string, language: string | null): string {
  return renderToStaticMarkup(createElement(HighlightedCode, { code, language }));
}

describe("HighlightedCode — real token spans", () => {
  it("highlights Go", () => {
    const html = render("package main\nfunc main() {}", "go");
    expect(html).toContain("hljs-keyword");
    expect(html).toContain('data-highlight="go"');
  });

  it("highlights TypeScript", () => {
    const html = render("const x: number = 1;", "typescript");
    expect(html).toContain("hljs-keyword");
    expect(html).toContain('data-highlight="typescript"');
  });

  it("highlights Python", () => {
    const html = render("def f():\n  return 1", "python");
    expect(html).toContain("hljs-keyword");
    expect(html).toContain('data-highlight="python"');
  });

  it("carries the theme mode for the stylesheet", () => {
    const html = render("package main", "go");
    expect(/data-hl-mode="(dark|light)"/.test(html)).toBe(true);
    expect(html).toContain("file-code");
  });
});

describe("HighlightedCode — plain-text fallback", () => {
  it("renders escaped plain text with no hljs token spans", () => {
    const html = render("just some text <b>here</b>", null);
    expect(html).toContain('data-highlight="plain"');
    expect(html).not.toContain("hljs-keyword");
    expect(html).toContain("&lt;b&gt;");
  });

  it("falls back for an unregistered language rather than throwing", () => {
    const html = render("whatever", "brainfuck");
    expect(html).toContain('data-highlight="plain"');
  });
});

describe("HighlightedCode — escaping", () => {
  it("never emits a live script tag from file content", () => {
    const html = render('const s = "<script>alert(1)</script>";', "javascript");
    expect(html).toContain("&lt;script&gt;");
    expect(html).not.toContain("<script>");
  });

  it("escapeHtml covers the five significant characters", () => {
    expect(escapeHtml(`<>&"'`)).toBe("&lt;&gt;&amp;&quot;&#39;");
  });

  it("highlightToHtml reports whether it actually highlighted", () => {
    expect(highlightToHtml("package main", "go").highlighted).toBe(true);
    expect(highlightToHtml("package main", null).highlighted).toBe(false);
  });
});
