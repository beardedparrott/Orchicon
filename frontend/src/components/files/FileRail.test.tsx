// @vitest-environment jsdom
// FileRail — the host-facing contract (AC1) and the rail disciplines it inherits
// from DiffSidebar.
//
// The component is rendered with `renderToStaticMarkup`; react-query gets a
// QueryClient whose queries are DISABLED, so every hook still runs (this is the
// point: the hooks must be above `if (!open) return null`) while nothing is
// fetched. What is asserted is the markup contract plus, where a hook/wiring
// contract cannot be seen in markup, an assertion on the source.

import { afterEach, describe, expect, it, vi } from "vitest";
import fs from "node:fs";
import path from "node:path";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { cleanup, fireEvent, render as renderDom, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

// THE CLICK HALF OF AC1 NEEDS A REAL DOM: `renderToStaticMarkup` never fires a handler, so
// "clicking .md/.csv/.xlsx calls onOpenInDesigner" is proven below with jsdom. FileTree is
// mocked to a flat list of buttons that call the rail's `onSelectPath` prop — the rail passes
// that prop through `selectFile`, so the click lands on the exact function under test while
// the file stays free of the listing/file queries. FileContent is never mounted (the rail
// stays on the tree tab). The SSR renders above keep working under jsdom: renderToStaticMarkup
// is environment-independent, and the width hooks fall back to their two-pane/narrow=false
// answers (jsdom has no matchMedia and innerWidth 1024 is neither narrow nor wide).
vi.mock("./FileTree", () => ({
  FileTree: ({ onSelectPath }: { onSelectPath: (path: string) => void }) => (
    <div data-component="file-tree">
      {["README.md", "data.csv", "book.xlsx", "x.svg", "src/main.ts", "notes.txt"].map((p) => (
        <button
          key={p}
          type="button"
          data-testid="mock-tree-row"
          data-path={p}
          onClick={() => onSelectPath(p)}
        >
          {p}
        </button>
      ))}
    </div>
  ),
}));

import { FileRail } from "./FileRail";

afterEach(cleanup);

const SRC = fs.readFileSync(path.join(__dirname, "FileRail.tsx"), "utf8");

/**
 * CODE is SRC with comments removed.
 *
 * Several of the assertions below are negative ("does not import the picker"),
 * and the module header DOCUMENTS those rules by name — asserting on the raw
 * file would fail on its own explanatory comment. Strip the comments and the
 * assertions are about behaviour again.
 */
const CODE = SRC.replace(/\/\*[\s\S]*?\*\//g, "").replace(/^\s*\/\/.*$/gm, "");

function render(over: Partial<Parameters<typeof FileRail>[0]> = {}): string {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false, staleTime: Infinity } },
  });
  return renderToStaticMarkup(
    createElement(
      QueryClientProvider,
      { client: qc },
      createElement(FileRail, {
        projectId: "p1",
        open: true,
        onClose: () => {},
        tab: "tree",
        onTabChange: () => {},
        selectedPath: "",
        onSelectPath: () => {},
        ...over,
      }),
    ),
  );
}

describe("FileRail — host-owned state props (AC1)", () => {
  it("is exported as `export function FileRail` and takes every host-owned prop", () => {
    expect(SRC).toContain("export function FileRail(");
    for (const prop of [
      "projectId",
      "open",
      "onClose",
      "tab",
      "onTabChange",
      "selectedPath",
      "onSelectPath",
      "width",
      "onWidthChange",
      "containerRef",
      "side",
      "layout",
    ]) {
      expect(SRC).toContain(`${prop}`);
    }
    // Host-owned means the component does not persist them itself: no host
    // state is kept here beyond expansion (which FileTree owns).
    expect(CODE).not.toContain("usePersistentState");
  });

  it("does NOT import or reference the context-file picker", () => {
    // No import, no usage — the only mention is the module header explaining WHY.
    expect(CODE).not.toContain("FileBrowser");
    expect(CODE).not.toContain("context_files");
    expect(CODE).not.toContain("useUpdateContextFiles");
    // Every import line, for the reader: none of them is the picker.
    for (const line of CODE.split("\n").filter((l) => l.startsWith("import"))) {
      expect(line).not.toContain("FileBrowser");
    }
    // ...and the picker is untouched by this feature.
    const browser = fs.readFileSync(path.join(__dirname, "..", "FileBrowser.tsx"), "utf8");
    expect(browser).toContain("useUpdateContextFiles");
  });

  it("renders nothing at all when closed, after every hook has run", () => {
    expect(render({ open: false })).toBe("");
    // Hook-order proof: the early return is AFTER the query hooks, not above them.
    const earlyReturn = SRC.indexOf("if (!open) return null;");
    expect(earlyReturn).toBeGreaterThan(SRC.indexOf("useRailResize("));
    expect(earlyReturn).toBeGreaterThan(SRC.indexOf("useReadProjectFile("));
    expect(earlyReturn).toBeGreaterThan(SRC.indexOf("useIsNarrow()"));
  });
});

describe("FileRail — rail mode", () => {
  it("renders the tree/file tabs and a close control", () => {
    const html = render();
    expect(html).toContain('data-layout="rail"');
    expect(html).toContain('data-rail-tab="tree"');
    expect(html).toContain('data-rail-tab="file"');
    expect(html).toContain('aria-label="Close file rail"');
    expect(html).toContain("Files");
  });

  it("puts the width in an INLINE style with no competing width class", () => {
    const html = render({ width: 520 });
    expect(html).toContain("width:520px");
    // A fixed width utility next to the inline style is what makes a rail
    // impossible to shrink; DiffSidebar's `w-[480px]` is deliberately not copied.
    expect(html).not.toContain("w-[480px]");
    expect(html).not.toMatch(/class="[^"]*\bw-96\b/);
  });

  it("renders the resize handle as an operable vertical separator", () => {
    const html = render();
    expect(html).toContain('role="separator"');
    expect(html).toContain('aria-orientation="vertical"');
    expect(html).toContain('tabindex="0"');
    expect(html).toContain('aria-label="Resize file rail"');
    expect(html).toContain('data-rail-handle="file"');
    expect(html).toContain("aria-valuenow");
  });

  it("places the handle on the INNER edge for the given side", () => {
    // side="right" → the handle is the rail's LEADING (left) edge.
    expect(render({ side: "right" })).toContain("left-0");
    // side="left" → trailing (right) edge.
    expect(render({ side: "left" })).toContain("right-0");
    expect(SRC).toContain('side === "right" ? "left-0" : "right-0"');
  });

  it("gives the resize hook the right-side orientation", () => {
    // The hook must be told which side it is on, or ArrowLeft/Right and the drag
    // axis are mirrored and the rail fights the pointer.
    expect(SRC).toContain("useRailResize({");
    expect(SRC).toContain("side,");
    expect(SRC).toContain('label: "Resize file rail"');
  });
});

describe("FileRail — narrow-viewport drawer (source assertions)", () => {
  // `narrow` is driven by window.innerWidth/matchMedia, and this repo has no
  // jsdom, so the drawer branch cannot be entered in a node test. Its contract is
  // pinned at source instead — real drawer behaviour is Task 7's Playwright job.
  it("switches to an overlay drawer below 768px in rail layout only", () => {
    expect(SRC).toContain("const MOBILE_BREAKPOINT = 768;");
    expect(SRC).toContain('if (narrow && layout === "rail")');
    // The drawer is a modal dialog with a click-to-close scrim.
    expect(SRC).toContain('role="dialog"');
    expect(SRC).toContain('aria-modal="true"');
    expect(SRC).toContain('onClick={onClose}');
    // ...and it renders NO resize handle: there is nothing to resize in a drawer.
    const drawer = SRC.slice(SRC.indexOf('if (narrow && layout === "rail")'), SRC.indexOf('if (layout === "page")'));
    expect(drawer).toContain("data-layout=\"drawer\"");
    expect(drawer).not.toContain("handleProps");
  });
});

describe("FileRail — page mode", () => {
  it("renders as a page with no close button, no handle and no drawer", () => {
    const html = render({ layout: "page" });
    expect(html).toContain('data-layout="page"');
    expect(html).not.toContain('aria-label="Close file rail"');
    expect(html).not.toContain('data-rail-handle="file"');
    expect(html).not.toContain('role="dialog"');
    // Both panes are present at once, unlike the tabbed rail.
    expect(html).toContain('data-component="file-tree"');
  });

  it("falls back to the two-pane tier under SSR, where there is no window", () => {
    // renderToStaticMarkup has no window, so useIsWide() must answer false —
    // the WIDEST tier is the one thing that must never be assumed, because it
    // is the layout that needs the most room.
    const html = render({ layout: "page" });
    expect(html).toContain('data-page-panes="2"');
    expect(html).toContain('data-pane="tree"');
    expect(html).toContain('data-pane="file"');
    expect(html).not.toContain('data-page-panes="3"');
    expect(html).not.toContain('data-pane="preview"');
  });

  it("has a three-pane WIDE tier at 1280px, with code and preview as real panes", () => {
    expect(SRC).toContain("const WIDE_BREAKPOINT = 1280;");
    expect(SRC).toContain("function useIsWide(): boolean");
    expect(SRC).toContain("(min-width: ${WIDE_BREAKPOINT}px)");
    // The tier itself: three panes, the third driven by the SAME FileContent
    // contract with `view` pinned, so there is still one fileQuery behind it.
    expect(SRC).toContain('data-page-panes="3"');
    expect(SRC).toContain('data-pane="code"');
    expect(SRC).toContain('data-pane="preview"');
    expect(SRC).toContain('view="source"');
    expect(SRC).toContain('view="preview"');
    expect(SRC).toContain('data-page-panes="1"');
    // The no-project_dir state collapses the panes instead of repeating itself
    // in each of them.
    expect(SRC).toContain('data-page-panes="0"');
  });

  it("runs useIsWide unconditionally, above the closed-rail early return", () => {
    // A hook behind `if (!open) return null` would change hook ORDER the moment
    // the rail closes and React would tear the subtree down.
    const wideAt = CODE.indexOf("const wide = useIsWide();");
    const narrowAt = CODE.indexOf("const narrow = useIsNarrow();");
    const earlyReturnAt = CODE.indexOf("if (!open) return null;");
    expect(wideAt).toBeGreaterThan(-1);
    expect(narrowAt).toBeGreaterThan(-1);
    expect(earlyReturnAt).toBeGreaterThan(-1);
    expect(wideAt).toBeGreaterThan(narrowAt);
    expect(wideAt).toBeLessThan(earlyReturnAt);
  });

  it("does not fork the file pane: the page reuses FileContent, it does not re-implement it", () => {
    // One import of FileContent, used by rail/file/code/preview alike.
    expect(CODE.match(/<FileContent\s/g)?.length ?? 0).toBe(3); // filePane, codePane, previewPane
    expect(CODE).not.toContain("hljs.");
    expect(CODE).not.toContain("<Markdown");
  });
});

describe("FileRail — data flow", () => {
  it("reads the file body through useReadProjectFile, not an ad-hoc RPC", () => {
    expect(SRC).toContain("useReadProjectFile(projectId, selectedPath, open)");
    expect(SRC).not.toContain("projectClient.readProjectFile");
    // The listing comes from the shared hook too.
    expect(SRC).toContain("useListProjectDir");
    expect(SRC).not.toContain("projectClient.listProjectFiles");
  });

  it("selecting a file switches to the File tab so the pane is visible", () => {
    expect(SRC).toContain("onSelectPath(path);");
    expect(SRC).toContain('onTabChange("file");');
  });

  it("classifies both snapshots through the pure helpers", () => {
    expect(SRC).toContain("classifyDirState(");
    expect(SRC).toContain("classifyFileState(");
  });
});

describe("FileRail — Open in Designer for markdown and tabular files", () => {
  const designerProps = {
    tab: "file" as const,
    selectedPath: "README.md",
    onOpenInDesigner: () => {},
  };

  it("offers the Designer button for .md, .csv, .tsv and .xlsx", () => {
    // AC2: these four are open-on-REQUEST surfaces, so the button IS the only way in.
    for (const selectedPath of ["README.md", "docs/guide.mdx", "data.csv", "data.tsv", "book.xlsx"]) {
      const html = render({ ...designerProps, selectedPath });
      expect(html).toContain('data-testid="file-rail-open-in-designer"');
      expect(html).toContain(`Open ${selectedPath} in Designer`);
    }
  });

  it("still offers it for the auto-open kinds and refuses a file it cannot render", () => {
    const svg = render({ ...designerProps, selectedPath: "art/hero.svg" });
    expect(svg).toContain('data-testid="file-rail-open-in-designer"');
    const png = render({ ...designerProps, selectedPath: "art/hero.png" });
    expect(png).toContain('data-testid="file-rail-open-in-designer"');
    // A `.txt` is not a Designer asset: no button, rather than a tab that will not open.
    const txt = render({ ...designerProps, selectedPath: "notes.txt" });
    expect(txt).not.toContain('data-testid="file-rail-open-in-designer"');
  });

  it("does NOT offer it on the Tree tab or without a selection", () => {
    expect(render({ ...designerProps, tab: "tree" })).not.toContain(
      'data-testid="file-rail-open-in-designer"',
    );
    expect(render({ ...designerProps, selectedPath: "" })).not.toContain(
      'data-testid="file-rail-open-in-designer"',
    );
  });

  it("routes a TREE CLICK to the Designer for ANY Designer-capable file when the handler is supplied", () => {
    // AC1: the callback's presence IS the request. GUI chat is the only host that passes
    // onOpenInDesigner, so a click on README.md / data.csv / book.xlsx opens the Designer
    // instead of the File view. The predicate is the permissive isDesignerPath, not the
    // restrictive isAutoOpenPath — and isAutoOpenPath is no longer imported at all.
    expect(SRC).toContain("if (onOpenInDesigner && isDesignerPath(path)) {");
    expect(CODE).not.toContain("isAutoOpenPath(path)");
    expect(CODE).not.toContain("isAutoOpenPath");
    // The button uses the same permissive predicate.
    expect(SRC).toContain("isDesignerPath(selectedPath)");
  });
});

describe("FileRail — tree clicks invoke onOpenInDesigner for .md/.csv/.xlsx (AC1, real DOM)", () => {
  /** The rail in a real DOM, with every handler a spy and FileTree mocked to flat rows. */
  function mountRail(over: Partial<Parameters<typeof FileRail>[0]> = {}) {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, enabled: false, staleTime: Infinity } },
    });
    const onOpenInDesigner = vi.fn();
    const onTabChange = vi.fn();
    const onSelectPath = vi.fn();
    const view = renderDom(
      <QueryClientProvider client={qc}>
        <FileRail
          projectId="p1"
          open
          onClose={() => {}}
          tab="tree"
          onTabChange={onTabChange}
          selectedPath=""
          onSelectPath={onSelectPath}
          onOpenInDesigner={onOpenInDesigner}
          {...over}
        />
      </QueryClientProvider>,
    );
    const row = (p: string) => {
      const el = screen
        .getAllByTestId("mock-tree-row")
        .find((n) => n.getAttribute("data-path") === p);
      if (!el) throw new Error(`no mocked tree row for ${p}`);
      return el;
    };
    return { view, onOpenInDesigner, onTabChange, onSelectPath, row };
  }

  it("clicking .md, .csv, .xlsx or .svg invokes onOpenInDesigner when it is provided", () => {
    // AC1's evidence, verbatim: these clicks route straight to the Designer and never switch
    // to the File tab. The host still learns about the selection, so its state stays truthful.
    for (const p of ["README.md", "data.csv", "book.xlsx", "x.svg"]) {
      const { onOpenInDesigner, onTabChange, onSelectPath, row } = mountRail();
      fireEvent.click(row(p));
      expect(onOpenInDesigner, `${p} opens the Designer`).toHaveBeenCalledWith(p);
      expect(onTabChange, `${p} must not switch to the File tab`).not.toHaveBeenCalled();
      expect(onSelectPath).toHaveBeenCalledWith(p);
      cleanup();
    }
  });

  it("keeps the File view for a file the Designer cannot render", () => {
    const { onOpenInDesigner, onTabChange, row } = mountRail();
    fireEvent.click(row("notes.txt"));
    expect(onOpenInDesigner).not.toHaveBeenCalled();
    expect(onTabChange).toHaveBeenCalledWith("file");

    // A code file: unchanged too — .ts is not in DESIGNER_EXTS.
    fireEvent.click(row("src/main.ts"));
    expect(onOpenInDesigner).not.toHaveBeenCalled();
    expect(onTabChange).toHaveBeenCalledWith("file");
  });

  it("behaves exactly as before on a host that passes no onOpenInDesigner (/files, /executions, TUI)", () => {
    const { onTabChange, row } = mountRail({ onOpenInDesigner: undefined });
    // The very files AC1 newly routes now fall through to the File view here.
    for (const p of ["README.md", "data.csv", "book.xlsx", "x.svg"]) {
      fireEvent.click(row(p));
      expect(
        onTabChange,
        `${p} keeps the File view without a Designer handler`,
      ).toHaveBeenCalledWith("file");
    }
  });
});
