// FILE-RAIL wiring on BOTH mounts (Ask + execution detail).
//
// The file rail is the second resizable rail on a row that already has one, and
// every part of that is easy to regress silently:
//  - a shared key family would let the Ask page and an execution page overwrite
//    each other's open/tab/selectedPath/width (four keys, both mounts);
//  - a mount that forgot `containerRef={diffRowRef}` would lose the container
//    clamp, and one that forgot `pairedWidth` would clamp independently — the
//    exact bug this task exists to fix, silently back;
//  - a mount that forgot `open` (or mounted unconditionally) would leave the
//    rail's 5 s root listing polling while nobody can see it;
//  - a chord handler wired into the wrong predicate would collide with the Ask
//    page's Cmd/Ctrl+F transcript search.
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

describe("file-rail state is persisted per page under DISTINCT keys", () => {
  it("the Ask page owns all four ask-orchicon:file* keys", () => {
    expect(ask).toContain('"ask-orchicon:fileOpen"');
    expect(ask).toContain('"ask-orchicon:fileTab"');
    expect(ask).toContain('"ask-orchicon:fileSelectedPath"');
    expect(ask).toContain('"ask-orchicon:fileRailWidth"');
  });

  it("the execution page namespaces all four keys by execution id", () => {
    expect(exec).toContain("`execution:${id}:fileOpen`");
    expect(exec).toContain("`execution:${id}:fileTab`");
    expect(exec).toContain("`execution:${id}:fileSelectedPath`");
    expect(exec).toContain("`execution:${id}:fileRailWidth`");
  });

  it("the two key families cannot collide with each other", () => {
    // The execution keys are templates carrying the id; the Ask keys are
    // literals. A shared literal would make one page clobber the other.
    expect(ask).not.toContain("execution:${id}:file");
    expect(exec).not.toContain("ask-orchicon:file");
  });

  it("the file keys cannot collide with the DIFF keys on either page", () => {
    // Same page, same localStorage: "ask-orchicon:fileOpen" must not be
    // "ask-orchicon:open", and the width keys are distinct the same way. Both
    // families are asserted PRESENT, which is what proves the file ones were
    // added alongside rather than replacing the diff ones.
    expect(ask).toContain('"ask-orchicon:open"');
    expect(ask).toContain('"ask-orchicon:railWidth"');
    expect(exec).toContain("`execution:${id}:open`");
    expect(exec).toContain("`execution:${id}:railWidth`");
    // ...and the file keys are NOT produced by a suffix/slice of the diff keys:
    // each is written out in full at its own usePersistentState call site.
    for (const src of [ask, exec]) {
      expect(src).not.toMatch(/fileOpen.*railWidth.*:open/);
    }
  });

  it("both mounts seed the width from the shared default constant", () => {
    // A literal here would drift from RAIL_DEFAULT_WIDTH and from the diff rail.
    for (const src of [ask, exec]) {
      expect(src).toMatch(
        /usePersistentState<number>\(\s*(?:`execution:\$\{id\}:fileRailWidth`|"ask-orchicon:fileRailWidth"),\s*RAIL_DEFAULT_WIDTH,/,
      );
    }
  });
});

describe("both mounts wire the rail to the SHARED row and the SHARED clamp", () => {
  it("the Ask mount passes the row, width, setter, side and the diff rail's width", () => {
    const mount = fileRailMount(ask);
    expect(mount).toContain("containerRef={diffRowRef}");
    expect(mount).toContain("width={fileRailWidth}");
    expect(mount).toContain("onWidthChange={setFileRailWidth}");
    expect(mount).toContain('side="right"');
    // The other rail's width — without this each rail clamps independently and
    // the chat column between them is squeezed below MIN_CHAT_WIDTH.
    expect(mount).toContain("pairedWidth={diffOpen ? railWidth : null}");
    expect(mount).toContain("open={fileVisible}");
  });

  it("the execution mount passes the row, width, setter, side and the diff rail's width", () => {
    const mount = fileRailMount(exec);
    expect(mount).toContain("containerRef={diffRowRef}");
    expect(mount).toContain("width={fileRailWidth}");
    expect(mount).toContain("onWidthChange={setFileRailWidth}");
    expect(mount).toContain('side="right"');
    expect(mount).toContain("pairedWidth={diffOpen ? railWidth : null}");
    expect(mount).toContain("open={fileVisible}");
  });

  it("each DiffSidebar also receives the file rail's width (the pairing is mutual)", () => {
    for (const src of [ask, exec]) {
      const mount = diffSidebarMount(src);
      expect(mount).toContain("containerRef={diffRowRef}");
      expect(mount).toContain("pairedWidth={fileVisible ? fileRailWidth : null}");
    }
  });

  it("DiffSidebar stays the row's FIRST child, with the file rail after the chat", () => {
    for (const src of [ask, exec]) {
      const refIdx = src.indexOf("ref={diffRowRef}");
      const diffIdx = src.indexOf("<DiffSidebar", refIdx);
      const fileIdx = fileRailIndex(src);
      expect(refIdx).toBeGreaterThan(-1);
      // -diff-rail-width-wiring.test.ts asserts the first two; this pins the third.
      expect(diffIdx).toBeGreaterThan(refIdx);
      expect(fileIdx).toBeGreaterThan(diffIdx);
    }
    // On the Ask page the file rail also sits BEFORE the fixed conversations
    // panel, so it is the chat's next sibling and the panel stays a fixed
    // sibling the clamp reserves room for.
    expect(fileRailIndex(ask)).toBeLessThan(ask.indexOf('id="conversation-history-panel"'));
  });

  it("the execution mount resolves the rail's project from the execution itself", () => {
    // WorkerExecution.project_id — the run's own project, not the route param.
    expect(exec).toContain('const fileProjectId = exec?.projectId ?? "";');
    expect(fileRailMount(exec)).toContain("projectId={fileProjectId}");
    // ...and the Ask mount resolves it from the view's effective project.
    expect(fileRailMount(ask)).toContain("projectId={effectiveProjectId}");
  });

  it("neither page mounts the rail without a project or while it is closed", () => {
    // FileRail's root listing polls every 5 s with no enabled flag, so mounting
    // it while invisible is a permanent background poll.
    expect(ask).toContain("{fileVisible && (\n        <FileRail");
    expect(exec).toContain("{fileVisible && (\n              <FileRail");
    for (const src of [ask, exec]) {
      expect(src).toContain("const fileVisible = fileOpen && !!");
    }
  });
});

describe("the toggle: a visible control AND a non-colliding chord", () => {
  it("both pages render a toggle button beside the diff affordance", () => {
    for (const src of [ask, exec]) {
      expect(src).toContain('aria-label="Toggle file rail"');
      expect(src).toContain("aria-expanded={fileVisible}");
    }
    expect(ask).toContain('data-testid="ask-file-rail-trigger"');
    expect(exec).toContain('data-testid="execution-file-rail-trigger"');
  });

  it("each toggle follows its page's diff trigger", () => {
    expect(ask.indexOf('data-testid="ask-file-rail-trigger"')).toBeGreaterThan(
      ask.indexOf('data-testid="ask-diff-sidebar-trigger"'),
    );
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
      const start = src.indexOf('if (e.defaultPrevented || !isFileRailChord(e)) return;');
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
