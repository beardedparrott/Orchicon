// FileTree — the project-rooted directory tree.
//
// HARD CONTAINMENT: the tree has exactly one root — the project's project_dir —
// and it offers NO parent-above-root control. There is no "../" row, no "up"
// button, no path input: navigation only ever goes DOWN into a directory the
// server listed. The client half of that rule lives in ./filePath
// (isWithinRoot/containedEntries), and the backend enforces it again in
// internal/project/readfile.go + listDirectory.
//
// EVERY DIRECTORY IS ITS OWN COMPONENT so its listing hook runs
// unconditionally for that node: a directory is only ever fetched once it has
// been expanded, and "not expanded" is a render decision made by the PARENT,
// not a conditional hook.
//
// DEGRADED STATES: each expanded directory renders the state ./fileViewState
// classified — error FIRST, then loading, then empty — so a failed listing never
// masquerades as an empty directory.

import { useEffect, useMemo, useState } from "react";
import { ChevronRight, File as FileIcon, Folder, FolderOpen } from "lucide-react";

import { useListProjectDir } from "@/api/projectFiles";
import type { FileTreeEntry } from "@/api/gen/orchicon/api/v1/project_pb";
import { cn } from "@/lib/utils";

import { containedEntries, relativeTo, rootOfEntries } from "./filePath";
import { classifyDirState } from "./fileViewState";

/**
 * ListDirHook is the snapshot shape one directory listing produces.
 *
 * It exists so the tree's rendered contract (containment, the five list states)
 * can be exercised in a SYNCHRONOUS static render: react-query's server render
 * does not surface a seeded query error to an observer, so a test cannot drive
 * the error state through the real hook. Production always uses
 * `useListProjectDir`; the seam is the hook's own return shape, not a bespoke
 * test API.
 */
export type ListDirSnapshot = {
  isLoading: boolean;
  error: unknown;
  data?: { parentPath: string; dirName: string; entries: FileTreeEntry[] };
};

export type ListDirHook = (projectId: string, subpath: string) => ListDirSnapshot;

export interface FileTreeProps {
  projectId: string;
  /** absolute path of the selected file, or "" */
  selectedPath: string;
  onSelectPath: (path: string) => void;
  className?: string;
  /** Override the listing hook. Production omits it and gets useListProjectDir. */
  listDir?: ListDirHook;
}

/** RowButton is the shared shape for one row of the tree (dir or file). */
function RowButton({
  depth,
  active,
  disabled,
  onClick,
  expanded,
  isDir,
  label,
  title,
}: {
  depth: number;
  active?: boolean;
  disabled?: boolean;
  onClick?: () => void;
  expanded?: boolean;
  isDir: boolean;
  label: string;
  title?: string;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      aria-expanded={isDir ? !!expanded : undefined}
      aria-current={active ? "true" : undefined}
      title={title ?? label}
      data-depth={depth}
      data-kind={isDir ? "dir" : "file"}
      className={cn(
        "flex w-full items-center gap-1 rounded px-1.5 py-0.5 text-left text-xs transition",
        active
          ? "bg-accent text-accent-foreground"
          : "text-muted-foreground hover:bg-accent/60 hover:text-foreground",
        disabled && "opacity-50",
      )}
      style={{ paddingLeft: 6 + depth * 12 }}
    >
      {isDir ? (
        <ChevronRight
          aria-hidden="true"
          className={cn("h-3 w-3 shrink-0 transition-transform", expanded && "rotate-90")}
        />
      ) : (
        <span aria-hidden="true" className="w-3 shrink-0" />
      )}
      {isDir ? (
        expanded ? (
          <FolderOpen aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
        ) : (
          <Folder aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
        )
      ) : (
        <FileIcon aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
      )}
      <span className="truncate">{label}</span>
    </button>
  );
}

/** StateNote is the inline annotation for a directory that did not list cleanly. */
function StateNote({ kind, text }: { kind: string; text: string }) {
  return (
    <div
      // role="alert" for failures so an unreadable directory is ANNOUNCED rather
      // than silently collapsing to "no files here".
      role={kind === "error" || kind === "refused" ? "alert" : "status"}
      data-state={kind}
      style={{ paddingLeft: 18 + 12 }}
      className={cn(
        "px-1.5 py-0.5 text-[11px]",
        kind === "error" || kind === "refused"
          ? "text-destructive"
          : "text-muted-foreground italic",
      )}
    >
      {text}
    </div>
  );
}

/**
 * DirNode renders one expanded directory's children.
 *
 * `root` is the containment prefix the rows are checked against — normally the
 * project root, so a child that escaped (which the backend rejects anyway) can
 * never be rendered as a navigable row.
 */
function DirNode({
  projectId,
  subpath,
  root,
  depth,
  selectedPath,
  onSelectPath,
  expandedPaths,
  onToggle,
  listDir,
}: {
  projectId: string;
  subpath: string;
  root: string;
  depth: number;
  selectedPath: string;
  onSelectPath: (path: string) => void;
  expandedPaths: ReadonlySet<string>;
  onToggle: (path: string) => void;
  listDir: ListDirHook;
}) {
  // Called unconditionally, at the top of the component — the hook's identity may
  // differ per render but it is ALWAYS called exactly once.
  const query = listDir(projectId, subpath);
  const state = classifyDirState({
    isLoading: query.isLoading,
    error: query.error,
    entries: query.data?.entries,
  });

  const entries = useMemo(() => {
    if (state.kind !== "entries") return [];
    const shown = containedEntries(root, state.entries);
    // Directories first, then files, each case-insensitively alphabetical —
    // the same order an operator expects from every file browser.
    return [...shown].sort((a, b) => {
      if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
      return a.name.localeCompare(b.name, undefined, { sensitivity: "base" });
    });
  }, [state, root]);

  if (state.kind === "loading") {
    return <StateNote kind="loading" text="Loading…" />;
  }
  if (state.kind === "no-project-dir") {
    return <StateNote kind="no-project-dir" text="No project directory configured" />;
  }
  if (state.kind === "error") {
    return <StateNote kind="error" text={`Couldn't list this directory: ${state.message}`} />;
  }
  if (state.kind === "empty") {
    // Only reachable when the listing SUCCEEDED with zero entries.
    return <StateNote kind="empty" text="This directory is empty" />;
  }

  return (
    <>
      {entries.map((entry: FileTreeEntry) => {
        const isDir = entry.isDir;
        const expanded = isDir && expandedPaths.has(entry.path);
        const rel = relativeTo(root, entry.path) || entry.name;
        return (
          <div key={entry.path} data-path={entry.path}>
            <RowButton
              depth={depth}
              isDir={isDir}
              expanded={expanded}
              active={!isDir && entry.path === selectedPath}
              label={entry.name}
              title={rel}
              onClick={() => {
                if (isDir) onToggle(entry.path);
                else onSelectPath(entry.path);
              }}
            />
            {isDir && expanded && (
              <DirNode
                projectId={projectId}
                // The RPC takes a subtree-relative path; the absolute path the
                // listing returned is converted with relativeTo so a re-rooted
                // project cannot be reached through a stale row.
                subpath={rel}
                root={root}
                depth={depth + 1}
                selectedPath={selectedPath}
                onSelectPath={onSelectPath}
                expandedPaths={expandedPaths}
                onToggle={onToggle}
                listDir={listDir}
              />
            )}
          </div>
        );
      })}
    </>
  );
}

function readExpandedPaths(projectId: string): ReadonlySet<string> {
  if (!projectId) return new Set();
  try {
    const raw = globalThis.localStorage?.getItem(`fileTree:expanded:${projectId}`);
    if (!raw) return new Set();
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return new Set();
    return new Set(parsed.filter((x): x is string => typeof x === "string"));
  } catch {
    return new Set();
  }
}

function writeExpandedPaths(projectId: string, paths: ReadonlySet<string>): void {
  if (!projectId) return;
  try {
    globalThis.localStorage?.setItem(
      `fileTree:expanded:${projectId}`,
      JSON.stringify(Array.from(paths)),
    );
  } catch {
    /* quota or disabled storage */
  }
}

export function FileTree({
  projectId,
  selectedPath,
  onSelectPath,
  className,
  listDir = useListProjectDir,
}: FileTreeProps) {
  // Expansion is persisted per project so reopening File View or switching projects remembers the last spot.
  const [expandedPaths, setExpandedPaths] = useState<ReadonlySet<string>>(() =>
    readExpandedPaths(projectId),
  );
  useEffect(() => {
    setExpandedPaths(readExpandedPaths(projectId));
  }, [projectId]);

  const toggle = (path: string) =>
    setExpandedPaths((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      writeExpandedPaths(projectId, next);
      return next;
    });

  // The ROOT listing. Its entries' common parent IS project_dir — the RPC
  // reports absolute entry paths but no root of its own — so the root is derived
  // once here and every row below is containment-checked against it.
  const rootQuery = listDir(projectId, "");
  const rootState = classifyDirState({
    isLoading: rootQuery.isLoading,
    error: rootQuery.error,
    entries: rootQuery.data?.entries,
  });

  const root = useMemo(
    () => (rootState.kind === "entries" ? rootOfEntries(rootState.entries) : ""),
    [rootState],
  );

  return (
    <div
      data-component="file-tree"
      data-rooted-at={root || "unset"}
      className={cn("flex min-h-0 flex-1 flex-col overflow-auto py-1", className)}
    >
      {/* THE ROOT LABEL — the only "where am I" affordance, and deliberately not
          a control: there is nothing above it to navigate to. */}
      <div className="flex items-center gap-1 border-b border-border/40 px-2 pb-1 text-[10px] font-medium uppercase tracking-wide text-muted-foreground">
        <Folder aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="truncate" title={root || undefined}>
          {root ? root.split(/[/\\]/).pop() || root : "Project files"}
        </span>
      </div>

      {rootState.kind === "loading" && <StateNote kind="loading" text="Loading…" />}

      {rootState.kind === "no-project-dir" && (
        <StateNote kind="no-project-dir" text="No project directory configured" />
      )}

      {rootState.kind === "error" && (
        // A failed ROOT listing must never look like an empty project.
        <StateNote kind="error" text={`Couldn't list the project directory: ${rootState.message}`} />
      )}

      {rootState.kind === "empty" && (
        <StateNote kind="empty" text="This project directory is empty" />
      )}

      {rootState.kind === "entries" && (
        <DirNode
          projectId={projectId}
          subpath=""
          root={root}
          depth={0}
          selectedPath={selectedPath}
          onSelectPath={onSelectPath}
          expandedPaths={expandedPaths}
          onToggle={toggle}
          listDir={listDir}
        />
      )}
    </div>
  );
}

export default FileTree;
