// FileRail — the SINGLE shared file-browser component, mounted by both GUI
// hosts: the right-side slide-out rail on the Ask and Execution pages, and the
// full /files page. It serves Web and Desktop (Wails wraps frontend/src/**).
//
// WHY ONE COMPONENT WITH A `layout` PROP: the two hosts differ only in chrome.
// The tree, the containment rule, the file states and the markdown preview are
// identical, so forking them would guarantee they drift — one host would learn
// about the next degraded state and the other would not. `layout` is the whole
// difference: "rail" is a resizable, closable, tabbed panel with a drawer under
// the breakpoint; "page" is the full-page three-tier view (single tabbed pane
// under 768px, tree | code at 768–1279px, tree | code | preview at 1280px and
// up) with no close button, no handle and no drawer.
//
// IT IS NOT A CONTEXT-FILE PICKER. @/components/FileBrowser is a different
// component with a different job (checkbox tree persisting context_files); it is
// neither imported nor modified here.
//
// THE RAIL CONTRACT IS COPIED FROM DiffSidebar ON PURPOSE:
//  - HOST-OWNED state: open, tab, selectedPath, width, containerRef and their
//    setters are props (the host persists them with usePersistentState). This
//    component owns only what is genuinely local: which directories are expanded.
//  - EVERY HOOK RUNS UNCONDITIONALLY, ABOVE `if (!open) return null`. A hook
//    behind the early return would change hook ORDER the moment the rail closes
//    and React would tear the subtree down.
//  - The width is an INLINE style on the measured node, with NO competing fixed
//    width utility class next to it.
//  - The resize handle is a REAL control (role="separator"), and it is omitted
//    entirely in drawer and page modes, where there is nothing to resize.
//  - HEIGHT: the root's height is `var(--file-rail-height, 100%)`.
//    The DEFAULT is `100%`, which is exactly what `h-full` meant before: on a
//    DEFINITE parent (/files' `h-[calc(100dvh-11rem)]` panel, Ask's row under
//    `h-dvh`) it resolves to the parent's height and nothing changes. On an
//    AUTO-height parent (the execution row, which has no height of its own) a
//    percentage computes to auto, the rail's hypothetical height becomes its
//    full expanded tree, and the rail — not the tree — defines the row, so the
//    inner `flex-1 min-h-0 overflow-auto` chain has nothing to overflow and the
//    page grows instead of the tree scrolling. Such a host supplies a DEFINITE
//    height through the custom property; percentages below the root then have a
//    containing block and the tree scrolls. It must be a height and not a
//    max-height: a cap clamps the root's USED height while leaving `height:auto`,
//    so the `h-full` aside still resolves its percentage against an indefinite
//    parent, sizes to content, and is merely clipped by `overflow-hidden`.

import { useCallback, useEffect, useRef, useState } from "react";
import { FolderTree, Palette, PanelRight, X } from "lucide-react";

import { useListProjectDir, useReadProjectFile } from "@/api/projectFiles";
import { useRailResize } from "@/lib/diff/useRailResize";
import { RAIL_DEFAULT_WIDTH } from "@/lib/diff/railResize";
import { isAutoOpenPath, isDesignerPath } from "@/lib/designer/assetKind";
import { cn } from "@/lib/utils";

import { FileContent } from "./FileContent";
import { FileTree } from "./FileTree";
import { classifyDirState, classifyFileState } from "./fileViewState";

// Below this the rail cannot sit inline beside the chat without pushing it out
// of view, so it becomes an overlay drawer and the chat stays usable underneath.
// Same breakpoint and same idiom as DiffSidebar (which does not export its copy;
// extracting it to a shared hook is a later cleanup, not a behaviour change).
const MOBILE_BREAKPOINT = 768;

// At and above this the PAGE host has room for a third pane: tree | code |
// preview side by side instead of a Preview/Source toggle over one pane. It
// only affects layout="page"; the rail is a fixed-width column and never has
// the room, so its two tiers (inline / drawer) are unchanged.
const WIDE_BREAKPOINT = 1280;

function useIsNarrow(): boolean {
  const [narrow, setNarrow] = useState(
    () => typeof window !== "undefined" && window.innerWidth < MOBILE_BREAKPOINT,
  );
  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mq = window.matchMedia(`(max-width: ${MOBILE_BREAKPOINT - 1}px)`);
    const update = () => setNarrow(mq.matches);
    update();
    mq.addEventListener?.("change", update);
    return () => mq.removeEventListener?.("change", update);
  }, []);
  return narrow;
}

/**
 * useIsWide reports whether the viewport can hold the three-pane page tier.
 *
 * Same idiom as useIsNarrow, including the SSR guard: `renderToStaticMarkup`
 * has no window, and a `false` there is the safe answer (the widest tier needs
 * the most room, so it must never be assumed).
 */
function useIsWide(): boolean {
  const [wide, setWide] = useState(
    () => typeof window !== "undefined" && window.innerWidth >= WIDE_BREAKPOINT,
  );
  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mq = window.matchMedia(`(min-width: ${WIDE_BREAKPOINT}px)`);
    const update = () => setWide(mq.matches);
    update();
    mq.addEventListener?.("change", update);
    return () => mq.removeEventListener?.("change", update);
  }, []);
  return wide;
}

export type FileRailTab = "tree" | "file";
/**
 * "rail" (default) = a resizable inline panel; "page" = the full-page 1/2/3-pane
 * browser; "embedded" = a pane inside ANOTHER rail (the WorkbenchRail's Files
 * tab), which owns its own width, resize handle and close button.
 */
export type FileRailLayout = "rail" | "page" | "embedded";

export interface FileRailProps {
  projectId: string;
  /** Host-owned; the rail renders nothing at all when closed. */
  open: boolean;
  onClose: () => void;
  /** Host-owned, so the host can persist it across mounts/restarts. */
  tab: FileRailTab;
  onTabChange: (tab: FileRailTab) => void;
  /** Host-owned absolute path of the selected file, "" for none. */
  selectedPath: string;
  onSelectPath: (path: string) => void;
  /** "rail" (default) = resizable panel; "page" = full-page 1/2/3-pane view. */
  layout?: FileRailLayout;
  /** Which row edge the rail occupies. Ignored for layout="page". */
  side?: "left" | "right";
  /** Host-owned persisted width. */
  width?: number;
  onWidthChange?: (width: number) => void;
  /** The row this rail is a child of, used to clamp its width. */
  containerRef?: React.RefObject<HTMLElement | null>;
  /**
   * The OTHER rail's host-stored width while it is open inline in the SAME row
   * (the diff rail on the left); null/undefined when closed. Both rails pass
   * each other's stored width so each evaluates the shared two-rail clamp with
   * identical inputs, keeping the chat column between them at MIN_CHAT_WIDTH.
   */
  pairedWidth?: number | null;
  /** Header label. */
  title?: string;
  /** Optional project list + handler so File View can switch projects independently of the conversation. */
  projects?: Array<{ id: string; title: string }>;
  onProjectChange?: (projectId: string) => void;
  /**
   * "Open in Designer" for the selected file. GUI chat is the ONLY host that supplies it; when it
   * is present, clicking ANY Designer-capable file in the tree (`.md`/`.mdx`, `.csv`/`.tsv`/`.xlsx`,
   * images, SVG, HTML) opens it straight in Designer Mode instead of the File view. Hosts that omit
   * it (`/files`, `/executions`, the TUI) keep the File view for every file, unchanged.
   */
  onOpenInDesigner?: (path: string) => void;
}

const noop = () => {};

export function FileRail({
  projectId,
  open,
  onClose,
  tab,
  onTabChange,
  selectedPath,
  onSelectPath,
  layout = "rail",
  side = "right",
  width = RAIL_DEFAULT_WIDTH,
  onWidthChange,
  containerRef,
  pairedWidth,
  title = "Files",
  projects,
  onProjectChange,
  onOpenInDesigner,
}: FileRailProps) {
  // ---- hooks, all of them, unconditionally (see the header note) ----
  const narrow = useIsNarrow();
  const wide = useIsWide();
  const railRef = useRef<HTMLDivElement>(null);
  // A stable stand-in container when the host supplies none, so useRailResize
  // always receives a ref object rather than a fresh one each render.
  const detachedRef = useRef<HTMLElement | null>(null);

  const { effectiveWidth, dragging, handleProps } = useRailResize({
    containerRef: containerRef ?? detachedRef,
    railRef,
    width,
    onWidthChange: onWidthChange ?? noop,
    side,
    pairedWidth: pairedWidth ?? null,
    label: "Resize file rail",
  });

  // The ROOT listing. useListProjectDir polls (5 s) to keep a live filesystem
  // view, and it has no enabled flag to switch that off; the tree beneath passes
  // the same query key, so the rail never adds a second listing of the root.
  const rootQuery = useListProjectDir(projectId, "");
  // The BODY, on the other hand, is expensive (up to 2 MiB) and is fetched only
  // while the rail is actually open and a file is selected.
  const fileQuery = useReadProjectFile(projectId, selectedPath, open);

  const rootState = classifyDirState({
    isLoading: rootQuery.isLoading,
    error: rootQuery.error,
    entries: rootQuery.data?.entries,
  });
  const fileState = classifyFileState({
    path: selectedPath,
    isLoading: fileQuery.isLoading,
    error: fileQuery.error,
    data: fileQuery.data,
  });

  const selectFile = useCallback(
    (path: string) => {
      onSelectPath(path);
      // A TREE CLICK routes ANY Designer-capable file to the Designer, because the
      // callback's presence IS the request: GUI chat is the only host that passes
      // onOpenInDesigner (ask-orchicon.tsx), so there a click on README.md opens the
      // markdown surface and data.csv the table surface instead of the File view.
      // /files and /executions pass no handler and therefore keep the File view for
      // every file, exactly as before. The TUI has no Designer surface at all
      // (docs/tui-parity.md) and is deliberately excluded from this routing.
      if (onOpenInDesigner && isDesignerPath(path)) {
        onOpenInDesigner(path);
        return;
      }
      onTabChange("file");
    },
    [onSelectPath, onTabChange, onOpenInDesigner],
  );

  // ---- below this line the rail may return nothing ----
  if (!open) return null;

  const noProjectDir = rootState.kind === "no-project-dir";

  // THE ERROR BANNER. It sits ABOVE the tab content, so a failed root listing is
  // visible whichever tab is showing and can never be read as "the project has
  // no files" — the tree's own inline state covers the tree pane, this makes the
  // failure unmissable from the file pane too.
  const banner =
    rootState.kind === "error" ? (
      <div
        role="alert"
        data-state="error"
        className="shrink-0 border-b border-destructive/40 bg-destructive/10 px-3 py-1.5 text-[11px] text-destructive"
      >
        Couldn&apos;t load files: {rootState.message}. The tree may be incomplete.
      </div>
    ) : null;

  const noProjectDirPane = (
    <div data-state="no-project-dir" className="m-3 rounded-md border border-border/40 bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
      No project directory configured — set one on the project to browse its files.
    </div>
  );

  const treePane = noProjectDir ? (
    noProjectDirPane
  ) : (
    <FileTree projectId={projectId} selectedPath={selectedPath} onSelectPath={selectFile} />
  );

  const filePane = noProjectDir ? (
    noProjectDirPane
  ) : (
    // `key` on the content resets the per-file view state (markdown Preview/
    // Source) when the operator selects a different file, rather than carrying
    // "Source" over to a file it was never chosen for.
    <FileContent key={selectedPath || "none"} state={fileState} />
  );

  // The Designer action appears only on the FILE pane (it acts on the selected file)
  // and only for a path the Designer can actually open. That now includes `.md`/`.mdx`,
  // `.csv`/`.tsv` and `.xlsx`: those are open-on-REQUEST surfaces, so the button IS how
  // the operator asks for them. Note `.xlsx` is binary — the File pane shows its degraded
  // state, which makes this button the only useful way in.
  const showOpenInDesigner =
    !!onOpenInDesigner && tab === "file" && !!selectedPath && isDesignerPath(selectedPath);

  const activePane = tab === "tree" ? treePane : filePane;

  // THE PAGE'S THIRD PANE COMES FROM THE SAME CONTRACT. `view` pins ONE half of
  // FileContent (source or rendered markdown) and both panes are fed the SAME
  // `fileState`, so there is exactly one fileQuery behind the two of them — the
  // code and preview panes can never disagree about what was read.
  const codePane = (
    <FileContent key={(selectedPath || "none") + ":source"} state={fileState} view="source" />
  );
  const previewPane = (
    <FileContent key={(selectedPath || "none") + ":preview"} state={fileState} view="preview" />
  );

  const TabButton = ({ value, label }: { value: FileRailTab; label: string }) => (
    <button
      type="button"
      onClick={() => onTabChange(value)}
      aria-pressed={tab === value}
      data-rail-tab={value}
      className={cn(
        "rounded px-2 py-0.5 text-xs font-medium transition",
        tab === value
          ? "bg-accent text-accent-foreground"
          : "text-muted-foreground hover:text-foreground",
      )}
    >
      {label}
    </button>
  );

  const header = (showTabs: boolean, showClose: boolean) => (
    <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-border/60 px-3 py-2">
      <FolderTree aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      <span className="truncate text-xs font-semibold">{title}</span>
      {projects && projects.length > 0 && onProjectChange && (
        <select
          aria-label="File browser project"
          data-testid="file-rail-project-select"
          value={projectId}
          onChange={(e) => onProjectChange(e.target.value)}
          className="max-w-[140px] truncate rounded border border-border/60 bg-background/80 px-1.5 py-0.5 text-[11px] text-foreground focus:outline-none focus:ring-1 focus:ring-ring"
        >
          {projects.map((p) => (
            <option key={p.id} value={p.id}>
              {p.title}
            </option>
          ))}
        </select>
      )}
      {showTabs && (
        <div className="ml-auto flex items-center gap-1" role="group" aria-label="File rail view">
          <TabButton value="tree" label="Tree" />
          <TabButton value="file" label="File" />
        </div>
      )}
      {showOpenInDesigner && (
        <button
          type="button"
          onClick={() => onOpenInDesigner?.(selectedPath)}
          data-testid="file-rail-open-in-designer"
          title="Open in Designer"
          aria-label={`Open ${selectedPath} in Designer`}
          className={cn(
            "rounded p-1 text-muted-foreground transition hover:bg-accent hover:text-foreground",
            !showTabs && !showClose && "ml-auto",
          )}
        >
          {/* A palette icon rather than a second PanelRight: the rail toggle in
              the page header uses PanelRight, and two lookalike buttons were the
              very problem this change exists to remove. */}
          <Palette aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      )}
      {showClose && (
        <button
          type="button"
          onClick={onClose}
          aria-label="Close file rail"
          className={cn(
            "rounded p-1 text-muted-foreground transition hover:bg-accent hover:text-foreground",
            !showTabs && "ml-auto",
          )}
        >
          <X aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      )}
    </div>
  );

  // ---- embedded: a pane inside another rail ----
  //
  // The host (WorkbenchRail) owns the width, the resize handle and the close
  // affordance, so this branch renders the header + banner + one pane and nothing
  // else: no `width` style, no handle, no drawer. It is deliberately placed BEFORE
  // the narrow-viewport drawer branch, because an embedded pane is never an
  // overlay — the host decides where it lives.
  if (layout === "embedded") {
    return (
      <div
        data-layout="embedded"
        data-testid="file-rail"
        className="flex h-full min-h-0 w-full flex-col overflow-hidden bg-background/60"
      >
        {header(true, true)}
        {banner}
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden">{activePane}</div>
      </div>
    );
  }

  // ---- drawer: narrow viewport, rail layout ----
  if (narrow && layout === "rail") {
    return (
      <div
        className="fixed inset-0 z-50"
        role="dialog"
        aria-modal="true"
        aria-label="File rail"
      >
        {/* The scrim closes the drawer; clicking it must not fall through to the
            chat, which is why it is a full-bleed absolutely positioned layer. */}
        <div className="absolute inset-0 bg-black/50" onClick={onClose} aria-hidden="true" />
        <div
          ref={railRef}
          data-layout="drawer"
          data-testid="file-rail"
          data-side={side}
          className={cn(
            "absolute inset-y-0 flex w-[min(480px,88vw)] max-w-full shrink-0 flex-col overflow-hidden bg-background shadow-xl",
            side === "right" ? "right-0 border-l border-border/60" : "left-0 border-r border-border/60",
          )}
        >
          {header(true, true)}
          {banner}
          <div className="flex min-h-0 flex-1 flex-col overflow-hidden">{activePane}</div>
        </div>
      </div>
    );
  }

  // ---- page: tree | code | preview, degrading by viewport width ----
  if (layout === "page") {
    return (
      <div
        ref={railRef}
        data-layout="page"
        className="flex h-full min-w-0 flex-col overflow-hidden"
      >
        {/* No close button: the page IS the host, so there is nothing to close
            back to. The tabs only appear in the narrow single-pane fallback. */}
        {header(narrow, false)}
        {banner}
        {noProjectDir ? (
          // One pane, not three: the remedy is identical whichever pane the eye
          // lands on, and repeating it 2–3 times reads as three separate
          // problems.
          <div data-page-panes="0" className="flex min-h-0 flex-1 flex-col">
            {noProjectDirPane}
          </div>
        ) : narrow ? (
          <div data-page-panes="1" className="flex min-h-0 flex-1 flex-col overflow-hidden">
            {activePane}
          </div>
        ) : wide ? (
          <div data-page-panes="3" className="flex min-h-0 flex-1">
            <div data-pane="tree" className="w-72 shrink-0 overflow-auto border-r border-border/60">
              {treePane}
            </div>
            <div
              data-pane="code"
              className="flex min-w-0 flex-1 flex-col overflow-hidden border-r border-border/60"
            >
              {codePane}
            </div>
            <div data-pane="preview" className="flex min-w-0 flex-1 flex-col overflow-hidden">
              {previewPane}
            </div>
          </div>
        ) : (
          <div data-page-panes="2" className="flex min-h-0 flex-1">
            <div data-pane="tree" className="w-72 shrink-0 overflow-auto border-r border-border/60">
              {treePane}
            </div>
            <div data-pane="file" className="flex min-w-0 flex-1 flex-col overflow-hidden">
              {filePane}
            </div>
          </div>
        )}
      </div>
    );
  }

  // ---- rail: the wide inline panel ----
  return (
    <div
      ref={railRef}
      data-layout="rail"
      data-side={side}
      data-testid="file-rail"
      data-dragging={dragging || undefined}
      // Marks this node as a RESIZABLE RAIL rather than a fixed sibling: the
      // diff rail's clamp measures this row's children, and counting this rail's
      // width as "fixed" would double-book it against `pairedWidth`.
      data-resizable-rail="file"
      // INLINE width, and deliberately no `w-[…]` class alongside it — two
      // competing sources of width is how a rail ends up unable to shrink.
      style={{ width: effectiveWidth }}
      // HEIGHT BOUND: a host may be auto-height (the execution row), where a
      // percentage height computes to auto and the rail would size the row to
      // its full tree. Such a host supplies a definite height through
      // --file-rail-height; the 100% default is inert on every definite host
      // (/files, Ask), where it is precisely what `h-full` used to be.
      className={cn(
        "relative flex h-[var(--file-rail-height,100%)] shrink-0 items-stretch overflow-hidden bg-background/60 backdrop-blur",
        side === "right" ? "border-l border-border/60" : "border-r border-border/60",
        // Suspend the transition while dragging, so the edge tracks the pointer
        // instead of animating behind it.
        !dragging && "transition-[width] duration-300 ease-in-out",
      )}
    >
      <aside className="flex h-full w-full flex-col">
        {header(true, true)}
        {banner}
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden">{activePane}</div>
      </aside>
      {/* The handle sits on the rail's INNER edge — leading for a right rail,
          trailing for a left one — and AFTER </aside> so the rail's own controls
          keep their tab order. */}
      <div
        {...handleProps}
        data-rail-handle="file"
        className={cn(
          "absolute inset-y-0 z-10 w-1.5 cursor-col-resize touch-none select-none bg-transparent transition-colors hover:bg-accent/60 focus-visible:bg-accent focus-visible:outline-none",
          side === "right" ? "left-0" : "right-0",
        )}
      />
    </div>
  );
}

export default FileRail;

// Re-exported so a host that wants the same affordance in its own toolbar does
// not have to reach into another component's private icons.
export { PanelRight as FileRailIcon };
