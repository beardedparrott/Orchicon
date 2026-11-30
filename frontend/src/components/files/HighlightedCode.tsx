// HighlightedCode — the syntax-highlighted code view.
//
// THE HIGHLIGHTER IS highlight.js, and the reason is testability first:
// `hljs.highlight()` is SYNCHRONOUS, so this repo's node/`renderToStaticMarkup`
// test idiom can assert that real `hljs-*` spans are emitted. shiki is async
// (WASM/oniguruma or the JS regex engine, plus theme/language loading) and
// cannot produce that proof without a pre-loaded highlighter; lowlight would
// add a hast→React step for no gain.
//
// BUNDLE: this module imports `highlight.js/lib/core` plus ~16 language
// modules — NOT the package root, which carries all ~190 languages. It is
// reached only through `React.lazy` (see FileContent.tsx), so it lands in its
// own async chunk and the main entry bundle is untouched.
//
// THEME: hljs emits plain `hljs-*` class spans, so colour comes from
// ./highlight.css keyed on the `data-hl-mode` attribute set from
// `useThemeStore`. One render covers both themes; no stylesheet swap.
//
// SAFETY: hljs HTML-escapes its input, so its output is safe to inject. Raw
// file content is NEVER injected — the no-language/unknown-language path goes
// through our own escapeHtml.

import { useMemo } from "react";
import hljs from "highlight.js/lib/core";
import bash from "highlight.js/lib/languages/bash";
import css from "highlight.js/lib/languages/css";
import dockerfile from "highlight.js/lib/languages/dockerfile";
import go from "highlight.js/lib/languages/go";
import ini from "highlight.js/lib/languages/ini";
import javascript from "highlight.js/lib/languages/javascript";
import json from "highlight.js/lib/languages/json";
import makefile from "highlight.js/lib/languages/makefile";
import markdown from "highlight.js/lib/languages/markdown";
import protobuf from "highlight.js/lib/languages/protobuf";
import python from "highlight.js/lib/languages/python";
import rust from "highlight.js/lib/languages/rust";
import sql from "highlight.js/lib/languages/sql";
import typescript from "highlight.js/lib/languages/typescript";
import xml from "highlight.js/lib/languages/xml";
import yaml from "highlight.js/lib/languages/yaml";

import { useThemeStore } from "@/lib/theme-store";

import "./highlight.css";

// Registered once, at module scope: registration is idempotent and this module
// is evaluated at most once per chunk load.
const REGISTERED: Array<[string, Parameters<typeof hljs.registerLanguage>[1]]> = [
  ["bash", bash],
  ["css", css],
  ["dockerfile", dockerfile],
  ["go", go],
  ["ini", ini],
  ["javascript", javascript],
  ["json", json],
  ["makefile", makefile],
  ["markdown", markdown],
  ["protobuf", protobuf],
  ["python", python],
  ["rust", rust],
  ["sql", sql],
  ["typescript", typescript],
  ["xml", xml],
  ["yaml", yaml],
];
for (const [name, def] of REGISTERED) hljs.registerLanguage(name, def);

const ESCAPES: Readonly<Record<string, string>> = {
  "&": "&amp;",
  "<": "&lt;",
  ">": "&gt;",
  "\"": "&quot;",
  "'": "&#39;",
};

/** escapeHtml makes raw text safe to inject as markup. */
export function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, (c) => ESCAPES[c]);
}

export interface HighlightResultLike {
  html: string;
  highlighted: boolean;
}

/**
 * highlightToHtml highlights `code`, falling back to escaped plain text.
 *
 * It NEVER throws: an unregistered/unknown language, a null language, or an
 * internal hljs error all degrade to plain text rather than a broken pane.
 */
export function highlightToHtml(code: string, language: string | null): HighlightResultLike {
  if (!language || !hljs.getLanguage(language)) {
    return { html: escapeHtml(code), highlighted: false };
  }
  try {
    return {
      html: hljs.highlight(code, { language, ignoreIllegals: true }).value,
      highlighted: true,
    };
  } catch {
    return { html: escapeHtml(code), highlighted: false };
  }
}

export interface HighlightedCodeProps {
  code: string;
  language: string | null;
  className?: string;
}

export function HighlightedCode({ code, language, className }: HighlightedCodeProps) {
  const mode = useThemeStore((s) => s.mode);
  const { html, highlighted } = useMemo(() => highlightToHtml(code, language), [code, language]);
  return (
    <pre
      data-hl-mode={mode}
      data-highlight={highlighted && language ? language : "plain"}
      className={[
        "file-code m-0 overflow-auto p-3 font-mono text-xs leading-relaxed",
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      <code
        className={highlighted && language ? `hljs language-${language}` : undefined}
        dangerouslySetInnerHTML={{ __html: html }}
      />
    </pre>
  );
}

// Default export so FileContent can `lazy(() => import("./HighlightedCode"))`.
export default HighlightedCode;
