// Pure highlight helpers, kept out of the component module so HighlightedCode.tsx
// only exports components (react-refresh) and so these are unit-testable without
// pulling in React or the highlight.js grammars.

import hljs from "highlight.js/lib/core";

const ESCAPES: Readonly<Record<string, string>> = {
  "&": "&amp;",
  "<": "&lt;",
  ">": "&gt;",
  '"': "&quot;",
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
