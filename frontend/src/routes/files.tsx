// /files — the full-page host of the SHARED FileRail (layout="page").
//
// IT MOUNTS THE SAME COMPONENT AS THE RAILS. The tree, the containment rule and
// every file state come from @/components/files/FileRail; this file adds only
// the page chrome (title, project selector) and the page-level states from
// ./..//components/files-page. It does NOT import FileTree, FileContent,
// useListProjectDir or useReadProjectFile — a second browser here is the one
// thing this route must not become.
//
// CONTAINMENT IS THE RAIL'S: the tree is rooted at project_dir and offers no
// parent/up control; a persisted selection outside the root is dropped by
// reconcileSelectedPath before it ever reaches the rail.
//
// CLIENTS: Web and Desktop (the nav item is not desktopOnly). The TUI
// deliberately has no full-page file route: it uses its right-side file rail
// instead (Tasks 5–6, docs/tui-parity.md).

import { useEffect } from "react";
import { createRoute } from "@tanstack/react-router";
import { FolderTree } from "lucide-react";

import { useListProjects } from "@/api/projects";
import { FileRail, type FileRailTab } from "@/components/files";
import { FilesPageNotice } from "@/components/files-page/FilesPageNotice";
import {
  FILES_PAGE_KEYS,
  classifyFilesPage,
  reconcileProjectId,
  reconcileSelectedPath,
} from "@/components/files-page/filesPageState";
import { usePersistentState } from "@/lib/diff/usePersistentState";
import { Route as rootRoute } from "@/routes/__root";

export const Route = createRoute({
  getParentRoute: () => rootRoute,
  path: "/files",
  component: FilesPage,
});

function FilesPage() {
  const { data: projects, isLoading, error } = useListProjects();

  // Persisted across visits/restarts under the page's own key family.
  const [projectId, setProjectId] = usePersistentState<string>(FILES_PAGE_KEYS.projectId, "");
  const [tab, setTab] = usePersistentState<FileRailTab>(FILES_PAGE_KEYS.tab, "tree");
  const [selectedPath, setSelectedPath] = usePersistentState<string>(FILES_PAGE_KEYS.selectedPath, "");

  // A saved project that no longer exists falls back to "no selection" rather
  // than silently auto-picking the first project: browsing a project the
  // operator never chose is worse than asking again. Clearing the file
  // selection with it keeps the fallback honest.
  const nextProjectId = reconcileProjectId(projectId, projects);
  useEffect(() => {
    if (nextProjectId !== projectId) {
      setProjectId(nextProjectId);
      setSelectedPath("");
      setTab("tree");
    }
    // setProjectId/setSelectedPath/setTab are stable (usePersistentState).
  }, [nextProjectId, projectId, setProjectId, setSelectedPath, setTab]);

  const state = classifyFilesPage({ isLoading, error, projects, projectId });

  // The selected file must stay inside the CURRENT root: switching projects
  // must not carry a path across, and a project with no project_dir has no
  // valid path at all.
  useEffect(() => {
    if (state.kind !== "ready") return;
    const contained = reconcileSelectedPath(selectedPath, state.project.projectDir);
    if (contained !== selectedPath) setSelectedPath(contained);
  }, [state, selectedPath, setSelectedPath]);

  const onProjectChange = (id: string) => {
    setProjectId(id);
    setSelectedPath("");
    setTab("tree");
  };

  return (
    <div className="flex h-full flex-col gap-4 p-4 sm:p-6">
      <div className="flex flex-wrap items-center gap-3">
        <FolderTree aria-hidden="true" className="h-5 w-5 shrink-0 text-muted-foreground" />
        <h1 className="text-lg font-semibold">Files</h1>
        <label className="ml-auto flex items-center gap-2 text-xs text-muted-foreground">
          <span className="sr-only sm:not-sr-only">Project</span>
          <select
            aria-label="Project"
            value={projectId}
            onChange={(e) => onProjectChange(e.target.value)}
            disabled={isLoading || !projects || projects.length === 0}
            className="h-11 min-h-[44px] rounded-xl glass-input px-3 text-sm sm:h-9"
          >
            <option value="">Select a project…</option>
            {(projects ?? []).map((p) => (
              <option key={p.id} value={p.id}>
                {p.name || p.id}
              </option>
            ))}
          </select>
        </label>
      </div>

      {state.kind === "ready" ? (
        <div className="glass-panel h-[calc(100dvh-11rem)] min-h-[420px] overflow-hidden rounded-2xl">
          {/* key={projectId}: a project switch resets the tree's expansion state
              instead of reusing directories from the previous root. */}
          <FileRail
            key={state.project.id}
            projectId={projectId}
            open
            onClose={() => {}}
            tab={tab}
            onTabChange={setTab}
            selectedPath={selectedPath}
            onSelectPath={setSelectedPath}
            layout="page"
            title={state.project.name || "Files"}
          />
        </div>
      ) : (
        <FilesPageNotice state={state} />
      )}
    </div>
  );
}
