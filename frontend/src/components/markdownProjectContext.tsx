// markdownProjectContext — the bound project, available to EVERY <Markdown> on a page.
//
// WHY CONTEXT AND NOT PROPS: <Markdown> is rendered from AssistantBubble and UserBubble, which are
// rendered from ask-orchicon.tsx and from several other pages. Threading `projectId`, `projectDir`,
// `onOpenFile` and `onOpenInDesigner` down through both bubble components would add four props to two
// shared components to serve one page — and every FUTURE consumer would have to remember them.
//
// THE CONTRACT IS "NULL WHEN THERE IS NO PROJECT". A page that does not provide this context renders
// exactly what it rendered before (see markdown.tsx: the components object short-circuits to the shared
// COMPONENTS when there is no project), so the executions page, the projects page and FileContent are
// untouched by this feature.
//
// `Markdown` ALSO accepts `projectId`/`projectDir` props that OVERRIDE the context, for a page that
// needs a project different from the one it wrapped itself in.

import { createContext, useContext } from "react";

import type { LineRange } from "@/lib/projectLinks";

/** What a <Markdown> needs to know to turn a path into an action. */
export interface MarkdownProjectValue {
  /** The bound project's id — the `/api/v1/projects/{id}/media` route needs it. */
  projectId: string;
  /** The project's absolute directory; `file://` URLs are resolved against it and checked for containment. */
  projectDir: string;
  /** Open a project file in File View, optionally scrolled to a line range. */
  onOpenFile: (path: string, range: LineRange | null) => void;
  /** Open a project file in the Designer. */
  onOpenInDesigner: (path: string) => void;
  /**
   * Open a CONVERSATION ARTIFACT markdown file (`.md`/`.mdx` an Ask turn wrote OUTSIDE
   * projectDir) in the Designer, served through GET /api/v1/ask/conversations/{id}/artifact.
   *
   * OPTIONAL: when a page has no artifact to serve (no conversation bound, or a page that never
   * writes artifacts), it simply omits this and artifact links stay inert text, exactly as project
   * links did before this feature. The renderer only branches on it when it is set.
   */
  onOpenArtifact?: (path: string) => void;
  /**
   * Open an ABSOLUTE host path that is neither a project file nor a conversation artifact.
   *
   * OPTIONAL, and it is the third case rather than a widening of the artifact one. An agent
   * writes its plans where it likes — antigravity uses
   * ~/.gemini/antigravity-cli/brain/<id>/*.md — and that directory is NOT a conversation's
   * artifact dir, so the artifact endpoint can never serve it (it would 404 however often
   * it were retried). Routing such a link here means it opens through the absolute-file
   * endpoint, which takes absolute paths and refuses protected plane state.
   *
   * Omitting it leaves those links as inert text, exactly as before.
   */
  onOpenAbsolute?: (path: string) => void;
}

export const MarkdownProjectContext = createContext<MarkdownProjectValue | null>(null);

/** useMarkdownProject — the bound project, or null when the page provides none. */
export function useMarkdownProject(): MarkdownProjectValue | null {
  return useContext(MarkdownProjectContext);
}