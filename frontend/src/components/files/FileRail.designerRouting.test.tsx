// @vitest-environment jsdom
// FileRail.designerRouting.test.tsx — the CLICK half of AC1, which the SSR-only
// FileRail.test.tsx cannot assert: `renderToStaticMarkup` never fires a handler, so
// "clicking a .md routes to onOpenInDesigner" has to be proven with a real DOM.
//
// FileTree is mocked to a flat list of buttons that call the rail's `onSelectPath`
// prop — the rail passes that prop through `selectFile`, so the click lands on the
// exact function under test while the test stays free of the listing/file queries.
// FileContent is never mounted (the rail stays on the tree tab), and react-query is
// given a client whose queries are disabled, exactly as the SSR test does.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

// The mock must be hoisted above the FileRail import, so the factory is written inline
// rather than referencing a top-level const.
vi.mock("./FileTree", () => ({
  FileTree: ({
    onSelectPath,
  }: {
    onSelectPath: (path: string) => void;
  }) => (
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

// Imported AFTER the mock so the module graph picks up the mock.
import { FileRail } from "./FileRail";

afterEach(cleanup);

/** The rail with a query client attached and every handler a spy. */
function mount(over: Partial<Parameters<typeof FileRail>[0]> = {}) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false, staleTime: Infinity } },
  });
  const onOpenInDesigner = vi.fn();
  const onTabChange = vi.fn();
  const onSelectPath = vi.fn();
  const view = render(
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
  const row = (path: string) => {
    const el = screen
      .getAllByTestId("mock-tree-row")
      .find((n) => n.getAttribute("data-path") === path);
    if (!el) throw new Error(`no mocked tree row for ${path}`);
    return el;
  };
  return { view, onOpenInDesigner, onTabChange, onSelectPath, row };
}

describe("FileRail — tree click routes Designer-capable files (AC1)", () => {
  it("sends .md, .csv, .xlsx and .svg straight to onOpenInDesigner, and never to the File tab", () => {
    // AC1 names .md and .csv and .xlsx explicitly; .svg is the auto-open kind that already worked.
    for (const p of ["README.md", "data.csv", "book.xlsx", "x.svg"]) {
      const { onOpenInDesigner, onTabChange, onSelectPath, row } = mount();
      fireEvent.click(row(p));
      expect(onOpenInDesigner, `${p} opens the Designer`).toHaveBeenCalledWith(p);
      expect(onTabChange, `${p} must not switch to the File tab`).not.toHaveBeenCalled();
      // The host still learns about the selection, so its own state stays truthful.
      expect(onSelectPath).toHaveBeenCalledWith(p);
      cleanup();
    }
  });

  it("keeps the File view for a file the Designer cannot render", () => {
    const { onOpenInDesigner, onTabChange, row } = mount();
    fireEvent.click(row("notes.txt"));
    expect(onOpenInDesigner).not.toHaveBeenCalled();
    expect(onTabChange).toHaveBeenCalledWith("file");

    // A code file: unchanged too — .ts is not in DESIGNER_EXTS.
    fireEvent.click(row("src/main.ts"));
    expect(onOpenInDesigner).not.toHaveBeenCalled();
    expect(onTabChange).toHaveBeenCalledWith("file");
  });

  it("behaves exactly as before on a host that passes no onOpenInDesigner (/files, /executions, TUI)", () => {
    const { onTabChange, row } = mount({ onOpenInDesigner: undefined });
    // The very files AC1 newly routes now fall through to the File view here.
    for (const p of ["README.md", "data.csv", "book.xlsx", "x.svg"]) {
      fireEvent.click(row(p));
      expect(onTabChange, `${p} keeps the File view without a Designer handler`).toHaveBeenCalledWith(
        "file",
      );
    }
  });
});