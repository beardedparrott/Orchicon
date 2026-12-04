// Pure tests for the highlight helpers (no React, no DOM).
//
// `hljs-*` spans are asserted HERE too, because these helpers run the real
// synchronous highlight.js over the registered grammars — the synchronous-ness
// is exactly what makes the highlighting provable in a node test.

import { describe, expect, it } from "vitest";

// FIRST: importing ./HighlightedCode pulls in the theme store, which touches
// `document` at module init (see the shim's header).
import "@/test/theme-test-dom";

// Registers the grammars (importing the component module does that).
import { HighlightedCode } from "./HighlightedCode";
import { escapeHtml, highlightToHtml } from "./highlight";

describe("escapeHtml", () => {
  it("covers the five significant characters", () => {
    expect(escapeHtml(`<>&"'`)).toBe("&lt;&gt;&amp;&quot;&#39;");
  });

  it("leaves ordinary text alone", () => {
    expect(escapeHtml("package main")).toBe("package main");
  });
});

describe("highlightToHtml", () => {
  it("emits real token spans for a registered language", () => {
    const r = highlightToHtml("package main", "go");
    expect(r.highlighted).toBe(true);
    expect(r.html).toContain("hljs-keyword");
  });

  it("falls back to escaped plain text for null and unknown languages", () => {
    const none = highlightToHtml("a <b>", null);
    expect(none.highlighted).toBe(false);
    expect(none.html).toBe("a &lt;b&gt;");

    const unknown = highlightToHtml("a <b>", "not-a-language");
    expect(unknown.highlighted).toBe(false);
    expect(unknown.html).toBe("a &lt;b&gt;");
  });

  it("never lets a script tag through as markup", () => {
    expect(highlightToHtml("<script>alert(1)</script>", "xml").html).not.toContain("<script>");
  });
});

describe("HighlightedCode module", () => {
  it("exports a component (react-refresh shape)", () => {
    expect(typeof HighlightedCode).toBe("function");
  });
});
