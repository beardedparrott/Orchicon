// filesPageState — the pure state layer of the /files page.
//
// WHY IT IS SEPARATE FROM FileRail: the rail's states are about FILES (which
// directory listing, which body, binary, truncated); these are about WHICH
// PROJECT the page is pointed at. Keeping them out of the rail is what lets the
// page host the shared FileRail untouched instead of growing a second browser.
//
// Same order contract as ./fileViewState: ERROR FIRST, then loading, then
// emptiness, then selection. A failed project list must never read as "you have
// no projects", and a still-loading list must never read as "select a project".

import type { Project } from "@/api/gen/orchicon/api/v1/project_pb";
import { isWithinRoot } from "@/components/files/filePath";
import { messageOf } from "@/components/files/fileViewState";

/**
 * FILES_PAGE_KEYS are the page's own persisted-state family.
 *
 * Namespaced under `files-page:` so they cannot collide with the rail's
 * `ask-orchicon:*` keys — the two hosts persist DIFFERENT selections (the rail
 * follows whatever execution you are looking at; the page is a standalone
 * destination).
 */
export const FILES_PAGE_KEYS = {
  projectId: "files-page:projectId",
  tab: "files-page:tab",
  selectedPath: "files-page:selectedPath",
} as const;

export type FilesPageState =
  | { kind: "projects-loading" }
  | { kind: "projects-error"; message: string }
  | { kind: "no-projects" }
  | { kind: "no-selection" }
  | { kind: "ready"; project: Project };

/**
 * classifyFilesPage resolves the page-level state for a project id.
 *
 * `ready` requires the id to be present in the list: an id that no longer
 * resolves (deleted project) is `no-selection`, because the reconcile effect
 * clears it on the next pass and a half-ready page would mount the rail against
 * a project the server will refuse.
 */
export function classifyFilesPage(q: {
  isLoading: boolean;
  error: unknown;
  projects?: Project[];
  projectId: string;
}): FilesPageState {
  if (q.error) return { kind: "projects-error", message: messageOf(q.error) };
  if (q.isLoading) return { kind: "projects-loading" };
  const projects = q.projects ?? [];
  if (projects.length === 0) return { kind: "no-projects" };
  const project = projects.find((p) => p.id === q.projectId);
  if (!project) return { kind: "no-selection" };
  return { kind: "ready", project };
}

/**
 * reconcileProjectId decides whether a persisted project id still stands.
 *
 * `projects === undefined` means the list has not arrived yet — that is NOT
 * evidence the project is gone, so the saved id is kept. Defensive: clearing on
 * "not loaded yet" would wipe the operator's selection on every cold start.
 */
export function reconcileProjectId(
  saved: string,
  projects: ReadonlyArray<{ id: string }> | undefined,
): string {
  if (projects === undefined) return saved;
  if (!saved) return "";
  return projects.some((p) => p.id === saved) ? saved : "";
}

/**
 * reconcileSelectedPath keeps a persisted file selection only while it is still
 * inside the selected project's root.
 *
 * This is the CLIENT half of the containment rule (the server enforces it again):
 * switching projects must not carry a path from the old root into the new one,
 * and a project with no project_dir has no valid path at all.
 */
export function reconcileSelectedPath(path: string, projectDir: string): string {
  if (!path) return "";
  if (!projectDir) return "";
  return isWithinRoot(projectDir, path) ? path : "";
}
