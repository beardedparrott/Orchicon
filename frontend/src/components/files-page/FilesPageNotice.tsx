// FilesPageNotice — the page-level states of /files, in one place.
//
// These are deliberately OUTSIDE FileRail: they answer "which project am I
// looking at", which is a property of the page, not of the file browser. The
// rail owns every file-level degraded state (binary, truncate, no project_dir,
// RPC error) — see components/files/FileContent.tsx.
//
// Each state gets its own `data-state` and its own tone so the states are
// VISUALLY DISTINCT, not just textually different:
//   projects-loading → muted, role="status"   (progress, not a problem)
//   projects-error   → destructive, role="alert" (the one real failure)
//   no-projects      → muted + a create link   (an empty-but-valid account)
//   no-selection     → muted                   (valid data, no choice made yet)

import type { FilesPageState } from "./filesPageState";

type NoticeState = Exclude<FilesPageState, { kind: "ready" }>;

const BASE = "glass-panel rounded-2xl p-6 text-sm";
const MUTED = "text-muted-foreground";
const DESTRUCTIVE = "border-destructive/40 bg-destructive/10 text-destructive";

export function FilesPageNotice({ state }: { state: NoticeState }) {
  if (state.kind === "projects-loading") {
    return (
      <div
        role="status"
        data-state="projects-loading"
        className={`${BASE} ${MUTED} flex items-center gap-2`}
      >
        <span
          aria-hidden="true"
          className="h-3.5 w-3.5 shrink-0 animate-spin rounded-full border-2 border-current border-t-transparent"
        />
        Loading projects…
      </div>
    );
  }

  if (state.kind === "projects-error") {
    return (
      <div role="alert" data-state="projects-error" className={`${BASE} ${DESTRUCTIVE}`}>
        Couldn&apos;t load projects: {state.message}
      </div>
    );
  }

  if (state.kind === "no-projects") {
    return (
      <div role="status" data-state="no-projects" className={`${BASE} ${MUTED}`}>
        No projects yet —{" "}
        {/* A plain anchor, not <Link>: this component stays router-free so it
            renders under renderToStaticMarkup with no RouterProvider. */}
        <a href="/projects/new" className="font-medium text-foreground underline underline-offset-2">
          create a project
        </a>{" "}
        to browse its files.
      </div>
    );
  }

  return (
    <div role="status" data-state="no-selection" className={`${BASE} ${MUTED}`}>
      Select a project to browse its files.
    </div>
  );
}

export default FilesPageNotice;
