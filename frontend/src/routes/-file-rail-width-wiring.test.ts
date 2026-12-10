// FILE-RAIL wiring, and what the Ask page's merge did to it.
//
// TWO PAGES, TWO CONTRACTS, and this file keeps both straight:
//
//  - The EXECUTION page still mounts TWO independent rails (a diff sidebar and a
//    file rail) with their own open flags, widths and toggles, and their own
//    two-rail clamp. Every assertion about that page below is unchanged by Task
//    1.1, and asserting it is what proves the merge did not reach into it.
//
//  - The ASK page now mounts FIVE panes in one row (File View, Chat, Diff View, Designer,
//    Conversations) — there is no rail at all. The file rail survives there as a PANE (FileRail
//    with layout="embedded"), so its keys are the pane's own and its width and open flag belong
//    to the shared workspace layout. Those assertions live in -workspace-layout-wiring.test.ts;
//    what this file pins is that the OLD ask keys are gone (a stale value would keep a dead
//    rail alive) and that the pane's own state still persists.
//
// Repo idiom for route-level contracts is a source assertion (there is no jsdom
// in this Vitest setup); the pure clamp maths is proven in lib/diff, and route
// rendering is exercised in the browser (Task 7).

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const ask = fs.readFileSync(path.join(__dirname, "ask-orchicon.tsx"), "utf8");
const exec = fs.readFileSync(path.join(__dirname, "executions_.$id.tsx"), "utf8");

/**
 * The first `<FileRail … />` JSX index — matching `<FileRail` alone would find
 * `<FileRailTab>` in the state hook's generic instead, so whitespace, `>` or `/`
 * must follow the name.
 */
function fileRailIndex(src: string): number {
  return src.search(/<FileRail[\s/>]/);
}

/** The `<FileRail … />` JSX slice of a page. */
function fileRailMount(src: string): string {
  const start = fileRailIndex(src);
  expect(start).toBeGreaterThan(-1);
  const end = src.indexOf("/>", start);
  expect(end).toBeGreaterThan(start);
  return src.slice(start, end);
}

/** The `<DiffSidebar … />` JSX slice of a page (first occurrence). */
function diffSidebarMount(src: string): string {
  const start = src.indexOf("<DiffSidebar");
  expect(start).toBeGreaterThan(-1);
  const end = src.indexOf("/>", start);
  expect(end).toBeGreaterThan(start);
  return src.slice(start, end);
}

describe("the execution page keeps all four ask-orchicon:file* keys of its own", () => {
  it("namespaces them by execution id", () => {
    expect(exec).toContain("`execution:${id}:fileOpen`");
    expect(exec).toContain("`execution:${id}:fileTab`");
    expect(exec).toContain("`execution:${id}:fileSelectedPath`");
    expect(exec).toContain("`execution:${id}:fileRailWidth`");
  });

  it("cannot collide with the Ask page's keys", () => {
    // The execution keys are templates carrying the id; the Ask keys are literals.
    // A shared literal would make one page clobber the other.
    expect(ask).not.toContain("execution:${id}:file");
    expect(exec).not.toContain("ask-orchicon:file");
  });

  it("still seeds the width from the shared default constant", () => {
    expect(exec).toMatch(
      /usePersistentState<number>\(\s*`execution:\$\{id\}:fileRailWidth`,\s*RAIL_DEFAULT_WIDTH,/,
    );
  });
});

describe("the Ask page: the rail's keys are gone, the PANE's survive", () => {
  it("no longer persists the file rail's own open flag or width", () => {
    // Both belonged to a rail that no longer exists on this page. A stale value
    // here would keep a dead rail alive across a reload.
    expect(ask).not.toContain('"ask-orchicon:fileOpen"');
    expect(ask).not.toContain('"ask-orchicon:fileRailWidth"');
  });

  it("still persists the file PANE's own sub-tab and selection", () => {
    // The RAILS merged; the PANES did not. Losing these would reset the tree and
    // the selected file on every reload.
    expect(ask).toContain('"ask-orchicon:fileTab"');
    expect(ask).toContain('"ask-orchicon:fileSelectedPath"');
  });

  it("does not persist the diff rail's open flag or width either", () => {
    expect(ask).not.toContain('"ask-orchicon:open"');
    expect(ask).not.toContain('"ask-orchicon:railWidth"');
    // ...while the diff PANE's keys stay.
    expect(ask).toContain('"ask-orchicon:tab"');
    expect(ask).toContain('"ask-orchicon:selectedPath"');
  });

  it("seeds pane widths from the workspace layout module, not from a route literal", () => {
    // The rail is gone: widths come from workspaceLayout's own DEFAULT_LAYOUT and are clamped
    // against the row there. A route-level width literal would be a second source of truth.
    expect(ask).toContain("useWorkspaceLayout()");
    expect(ask).not.toContain("WORKBENCH_WIDTH_KEY");
    expect(ask).not.toContain("RAIL_DEFAULT_WIDTH");
  });

  it("neither page's key family can be produced by a suffix of the other's", () => {
    for (const src of [ask, exec]) {
      expect(src).not.toMatch(/fileOpen.*railWidth.*:open/);
    }
  });
});

describe("the execution page wires its rails to the SHARED row and clamp", () => {
  it("its FileRail mount passes the row, width, setter, side and the diff width", () => {
    const mount = fileRailMount(exec);
    expect(mount).toContain("containerRef={diffRowRef}");
    expect(mount).toContain("width={fileRailWidth}");
    expect(mount).toContain("onWidthChange={setFileRailWidth}");
    expect(mount).toContain('side="right"');
    // The other rail's width — without this each rail clamps independently and
    // the chat column between them is squeezed below MIN_CHAT_WIDTH.
    expect(mount).toContain("pairedWidth={diffOpen ? railWidth : null}");
    expect(mount).toContain("open={fileVisible}");
  });

  it("its DiffSidebar receives the file rail's width (the pairing is mutual)", () => {
    expect(diffSidebarMount(exec)).toContain("containerRef={diffRowRef}");
    expect(exec).toContain("pairedWidth={fileVisible ? fileRailWidth : null}");
  });

  it("keeps DiffSidebar the row's FIRST child, with the file rail after the chat", () => {
    const refIdx = exec.indexOf("ref={diffRowRef}");
    const diffIdx = exec.indexOf("<DiffSidebar", refIdx);
    const fileIdx = fileRailIndex(exec);
    expect(refIdx).toBeGreaterThan(-1);
    expect(diffIdx).toBeGreaterThan(refIdx);
    expect(fileIdx).toBeGreaterThan(diffIdx);
  });

  it("resolves the rail's project from the execution itself", () => {
    // WorkerExecution.project_id — the run's own project, not the route param.
    expect(exec).toContain('const fileProjectId = exec?.projectId ?? "";');
    expect(fileRailMount(exec)).toContain("projectId={fileProjectId}");
  });

  it("does not mount the rail without a project or while it is closed", () => {
    // FileRail's root listing polls every 5 s with no enabled flag, so mounting it
    // while invisible is a permanent background poll.
    expect(exec).toContain("{fileVisible && (\n              <FileRail");
    expect(exec).toContain("const fileVisible = fileOpen && !!");
  });
});

describe("the Ask page renders the file rail as an EMBEDDED pane, not a rail", () => {
  it("passes the embedded layout and is mounted only while its pane is open", () => {
    const mount = fileRailMount(ask);
    expect(mount).toContain('layout="embedded"');
    // The pane itself is gated by `showPane(id)` in renderPane, so FileRail is NOT mounted while
    // the pane is closed — its 5 s root listing poll stops with it. `open` is a bare prop because
    // being mounted IS being open now.
    expect(ask).toContain("showPane(id) ? (");
    expect(mount).toContain("open");
    // Code, not comments: the name may still appear in a comment explaining the old wiring.
    expect(ask).not.toMatch(/\{workbenchOpen[^}]*\}/);
    expect(ask).not.toContain("<WorkbenchRail");
  });

  it("resolves the pane's project from the file project override or the view's effective project", () => {
    expect(ask).toContain("const resolvedFileProjectId = fileProjectId || effectiveProjectId;");
    expect(fileRailMount(ask)).toContain("projectId={resolvedFileProjectId}");
  });

  it("no longer passes a pairedWidth — one rail means one width", () => {
    // The two-rail clamp existed because two rails shared a row. With one rail the
    // pairing is meaningless, and passing a dead value would imply otherwise.
    expect(fileRailMount(ask)).not.toContain("pairedWidth");
    expect(diffSidebarMount(ask)).not.toContain("pairedWidth");
  });

  it("sits inside the pane row, before the conversations pane", () => {
    // Both are panes of the same row now, so the ordering assertion is about the row rather than
    // about a fixed 288px aside the clamp had to reserve room for.
    const rowIdx = ask.indexOf("ref={workspaceRowRef}");
    expect(rowIdx).toBeGreaterThan(-1);
    expect(fileRailIndex(ask)).toBeGreaterThan(rowIdx);
    expect(fileRailIndex(ask)).toBeLessThan(ask.indexOf('id="conversation-history-panel"'));
  });
});

describe("the toggle: one control on Ask, two on the execution page", () => {
  it("Ask's rail toggle is gone — the activity bar's five buttons replaced it", () => {
    // One trigger for a rail became five toggles for five panes. A leftover single trigger would
    // be a second control for the same thing (the problem the rail's one button fixed).
    expect(ask).not.toContain("ask-workbench-trigger");
    expect(ask).toContain("<ActivityBar");
  });

  it("Ask's two lookalike rail toggles are gone", () => {
    expect(ask).not.toContain('data-testid="ask-diff-sidebar-trigger"');
    expect(ask).not.toContain('data-testid="ask-file-rail-trigger"');
  });

  it("the execution page keeps BOTH of its own toggles", () => {
    expect(exec).toContain('data-testid="execution-diff-sidebar-trigger"');
    expect(exec).toContain('data-testid="execution-file-rail-trigger"');
    for (const src of [exec]) {
      expect(src).toContain('aria-label="Toggle file rail"');
      expect(src).toContain("aria-expanded={fileVisible}");
    }
  });

  it("each page's toggle follows its own header order", () => {
    expect(exec.indexOf('data-testid="execution-file-rail-trigger"')).toBeGreaterThan(
      exec.indexOf('data-testid="execution-diff-sidebar-trigger"'),
    );
  });

  it("both pages toggle through the shared predicate, not an inline key test", () => {
    for (const src of [ask, exec]) {
      // Imported from the rail's own module so the collision audit has one home.
      expect(src).toContain("isFileRailChord");
      expect(src).toContain("if (e.defaultPrevented || !isFileRailChord(e)) return;");
      expect(src).toContain('document.addEventListener("keydown", onKeyDown)');
      expect(src).toContain("e.preventDefault();");
    }
  });

  it("the file-rail listener carries none of the chords it must not collide with", () => {
    // The Ask page's transcript search owns Cmd/Ctrl+F and its marker comment;
    // the file-rail effects must not re-implement or shadow either. Asserted on
    // the COMMENT-STRIPPED slice, because the effect's own comment explains
    // which chords it deliberately is NOT.
    expect(ask).toContain("// CMD/CTRL+F IS FIND, NOT THE BROWSER'S.");
    expect(ask).toContain('e.key !== "f"');
    for (const src of [ask, exec]) {
      const start = src.indexOf("if (e.defaultPrevented || !isFileRailChord(e)) return;");
      expect(start).toBeGreaterThan(-1);
      const slice = src
        .slice(start - 400, start + 200)
        .replace(/\/\*[\s\S]*?\*\//g, "")
        .replace(/\/\/.*$/gm, "");
      expect(slice).not.toContain('e.key !== "f"');
      expect(slice).not.toContain("Escape");
      expect(slice).not.toContain("toLowerCase() === \"f\"");
    }
  });
});

// THE HEIGHT BOUND. The rail's inner scroll chain (`h-full` → aside `h-full` →
// `flex-1 min-h-0 overflow-hidden` → FileTree's `overflow-auto`) is correct and
// identical on all three hosts; what differed is whether the RAIL gets a definite
// height from its parent. On /files (`layout="page"`) and on Ask it does. On the
// execution page the row is auto-height, so a percentage height on the rail
// computed to `auto`, the rail's hypothetical height became its full expanded
// tree, and the row grew to fit it — no scrollbar, a longer page. The bound is
// therefore ONE height on the rail branch's root, inert wherever the host is
// already definite.
//
// It is a HEIGHT and not a MAX-HEIGHT: a cap clamps the root's used height while
// leaving `height:auto`, so the `h-full` aside still resolves its percentage
// against an indefinite parent, sizes to content, and is only clipped. Verified
// in a real browser — that was the first attempt and it measured `scrollHeight
// === clientHeight` on a tree 6× taller than the rail.
//
// These are source assertions because this Vitest setup has no jsdom (see the
// header); the rendered proof is the browser measurement in the QA step.
describe("file rail height bound (rail branch only)", () => {
  const rail = fs.readFileSync(
    path.join(__dirname, "../components/files/FileRail.tsx"),
    "utf8",
  );

  /** The three `layout` branches, sliced by the markers that delimit them. */
  function branch(start: string, end: string): string {
    const from = rail.indexOf(start);
    const to = rail.indexOf(end);
    expect(from).toBeGreaterThan(-1);
    expect(to).toBeGreaterThan(from);
    return rail.slice(from, to);
  }

  const drawer = branch('if (narrow && layout === "rail")', 'if (layout === "page")');
  const page = branch('if (layout === "page")', "// ---- rail: the wide inline panel ----");
  const railBranch = branch(
    "// ---- rail: the wide inline panel ----",
    "export default FileRail",
  );

  it("the rail root carries a definite height, defaulted to the full parent", () => {
    // 100% is exactly what `h-full` meant before, so every host that already
    // gives the rail a definite height behaves identically.
    expect(railBranch).toContain("h-[var(--file-rail-height,100%)]");
  });

  it("the bound is a height, not a max-height", () => {
    // A `max-h-` cap alone cannot transfer a definite height: the root keeps
    // `height:auto`, the `h-full` aside sizes to content and is clipped, and the
    // tree never gets slack to scroll. This assertion is the regression guard.
    expect(railBranch).not.toMatch(/max-h-\[/);
    const rootClass = railBranch.match(/className=\{cn\(\s*"relative flex[^"]*"/);
    expect(rootClass).not.toBeNull();
    expect(rootClass![0]).toContain("h-[var(--file-rail-height");
    expect(rootClass![0]).not.toContain("h-full");
  });

  it("the default is a percentage, so an indefinite host still needs the property", () => {
    // A hard-coded `calc(100dvh-260px)` here would pin every host to the
    // execution page's budget and regress Ask (≈100dvh−108px of row).
    expect(railBranch).toContain("var(--file-rail-height,100%)");
    expect(railBranch).not.toMatch(/h-\[calc\(/);
  });

  it("the drawer and page branches are untouched by the bound", () => {
    // The drawer is `absolute inset-y-0` and the page host is
    // `h-[calc(100dvh-11rem)]`; both are already definite, so neither may read
    // the property nor carry a height bound of its own.
    for (const slice of [drawer, page]) {
      expect(slice).not.toContain("--file-rail-height");
      expect(slice).not.toContain("h-[var(--");
    }
  });

  it("the embedded branch renders no width, handle or height of its own", () => {
    // The pane row owns all three for an embedded pane; a width style here would
    // fight the rail's own inline width, and a second resize handle inside a tab
    // would be a control that does nothing.
    const embedded = branch(
      'if (layout === "embedded")',
      '// ---- drawer: narrow viewport, rail layout ----',
    );
    expect(embedded).toContain('data-layout="embedded"');
    expect(embedded).not.toContain("style={{ width");
    expect(embedded).not.toContain("--file-rail-height");
    expect(embedded).not.toContain("handleProps");
  });

  it("the width contract survives: inline width, no competing w-[…] class", () => {
    expect(railBranch).toContain("style={{ width: effectiveWidth }}");
    const rootClass = railBranch.match(/className=\{cn\(\s*"relative flex[^"]*"/);
    expect(rootClass).not.toBeNull();
    expect(rootClass![0]).not.toContain("w-[");
  });

  it("the execution row supplies the height, mirroring SessionChatPane's budget", () => {
    const rowLine = exec
      .split("\n")
      .find((line) => line.includes("ref={diffRowRef}") && line.includes("flex items-stretch"));
    expect(rowLine).toBeDefined();
    expect(rowLine).toContain("[--file-rail-height:max(420px,calc(100dvh_-_260px))]");
  });

  it("the execution row itself gains no height and no overflow", () => {
    // The row must NOT be bounded: its chat column is a STACK (failure card,
    // WorkerSummaryCard, SessionChatPane, ExecutionContextFooter), so pinning the
    // row and scrolling it would put a second scrollbar around the transcript.
    // The rail is bounded at the rail, not at the row.
    const rowLine = exec
      .split("\n")
      .find((line) => line.includes("ref={diffRowRef}") && line.includes("flex items-stretch"));
    expect(rowLine).toBeDefined();
    expect(rowLine).not.toContain("overflow-");
    expect(rowLine).not.toContain("h-[");
    expect(rowLine).not.toContain("h-full");
  });

  it("the chat column keeps its classes, so the transcript keeps one scroller", () => {
    expect(exec).toContain('<div className="flex flex-1 min-w-0 flex-col space-y-4">');
    // ...and the column itself must never acquire a scroll utility.
    expect(exec).not.toContain("flex-1 min-w-0 flex-col space-y-4 overflow-y-auto");
  });

  it("Ask relies on the inert percentage default and never sets the property", () => {
    // Ask's row under `h-dvh` is definite, so 100% resolves there; a property
    // override would be the only way to break that.
    expect(ask).not.toContain("--file-rail-height");
  });
});
