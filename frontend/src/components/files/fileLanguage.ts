// fileLanguage — path → highlighter language id, and the path predicates the
// file rail needs.
//
// Pure and DOM-free on purpose: this repo runs vitest in node (no jsdom), so
// the mapping is unit-tested directly rather than through a rendered tree.
//
// THE MAP IS DELIBERATELY SMALL AND EXPLICIT. Ids are highlight.js language
// names, and highlight.js/lib/core only knows the languages we register in
// HighlightedCode.tsx — so anything mapped here must be registered there.
// An UNKNOWN extension is not an error: the caller renders plain text.

export const LANGUAGE_BY_EXT: Readonly<Record<string, string>> = {
  go: "go",
  ts: "typescript",
  tsx: "typescript",
  mts: "typescript",
  cts: "typescript",
  js: "javascript",
  jsx: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  py: "python",
  json: "json",
  yaml: "yaml",
  yml: "yaml",
  sql: "sql",
  proto: "protobuf",
  sh: "bash",
  bash: "bash",
  zsh: "bash",
  css: "css",
  html: "xml",
  htm: "xml",
  xml: "xml",
  svg: "xml",
  md: "markdown",
  markdown: "markdown",
  toml: "ini",
  ini: "ini",
  rs: "rust",
  dockerfile: "dockerfile",
  mk: "makefile",
};

// Extension-less files are matched by EXACT name (case-sensitive: `Dockerfile`
// is the convention, `dockerfile` is not).
export const LANGUAGE_BY_NAME: Readonly<Record<string, string>> = {
  Dockerfile: "dockerfile",
  Makefile: "makefile",
};

/** basename splits a project-relative or absolute path on either slash. */
export function basename(path: string): string {
  if (!path) return "";
  const parts = path.split(/[/\\]/);
  return parts[parts.length - 1] || path;
}

/** extensionOf returns the lowercased trailing extension, or "" for none. */
export function extensionOf(path: string): string {
  const name = basename(path);
  const dot = name.lastIndexOf(".");
  // A leading dot means a dotfile (`.gitignore`), not an extension; a trailing
  // dot means no extension at all.
  if (dot <= 0 || dot === name.length - 1) return "";
  return name.slice(dot + 1).toLowerCase();
}

/**
 * languageForPath maps a path to a highlight.js language id.
 *
 * Returns null for anything unrecognised — the caller then renders plain text.
 * That is the whole contract: an unknown extension is NEVER an error state.
 */
export function languageForPath(path: string): string | null {
  if (!path) return null;
  const name = basename(path);
  const byName = LANGUAGE_BY_NAME[name];
  if (byName) return byName;
  const ext = extensionOf(path);
  return ext ? LANGUAGE_BY_EXT[ext] ?? null : null;
}

/** isMarkdownPath reports whether the file should render as RENDERED markdown. */
export function isMarkdownPath(path: string): boolean {
  const ext = extensionOf(path);
  return ext === "md" || ext === "markdown";
}
