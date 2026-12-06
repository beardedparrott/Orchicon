// THE MULTI-PANE WORKSPACE'S ROUTE WIRING.
//
// WHY SOURCE ASSERTIONS: this repo's idiom for route-level contracts is to read the route's source
// and assert on the JSX (there is no jsdom in this Vitest setup). The LAYOUT MATHS is proven in
// workspaceLayout.test.ts, the chrome and separator in WorkspacePane.test.tsx, and the bar in
// ActivityBar.test.tsx — what only the ROUTE can prove is that all of them are wired to each other.
//
// WHAT WOULD BREAK SILENTLY: a pane rendered without a separator (resizable in tests, not in the
// app), a separator clamped against the wrong node (a drag that squeezes a neighbour out of sight),
// or the bar dispatching to a constant (five buttons, one pane). Those are all "it renders", so
// none of them show up as a failing screenshot.
import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const ask = fs.readFileSync(path.join(__dirname, "ask-orchicon.tsx"), "utf8");
const bar = fs.readFileSync(
  path.join(__dirname, "../components/workbench/ActivityBar.tsx"),
  "utf8",
);

describe("the five panes are all rendered through one chrome", () => {
  it("renders a WorkspacePane for each of the five ids", () => {
    for (const id of ["files", "chat", "diffs", "designer", "conversations"]) {
      expect(ask, id).toContain(`"${id}",`);
      expect(ask).toContain(`renderPane(\n          "${id}"`);
    }
  });

  it("mounts each pane's own component inside it", () => {
    // A pane that renders the WRONG body would still pass a count assertion, so each id is tied to
    // the component that is supposed to be in it.
    expect(ask).toContain("<FileRail");
    expect(ask).toContain("<DiffSidebar");
    expect(ask).toContain("<DesignerCanvas");
    expect(ask).toContain('id="conversation-history-panel"');
    expect(ask).toContain('data-testid="ask-chat-column"');
  });

  it("gates every pane on showPane, so a closed pane is NOT mounted", () => {
    // FileRail's root listing polls every 5 s with no enabled flag: mounting a closed pane would be
    // a permanent background poll, which is the reason the old rail passed `open={railOpen && tab}`.
    expect(ask).toContain("showPane(id) ? (");
    expect(ask).toContain("const showPane = useCallback(");
    expect(ask).not.toContain("<WorkbenchRail");
  });
});

describe("the activity bar drives the layout", () => {
  it("renders the bar before the pane row, and hands it the whole layout", () => {
    const barIdx = ask.indexOf("<ActivityBar");
    const rowIdx = ask.indexOf('data-testid="workspace-row"');
    expect(barIdx).toBeGreaterThan(-1);
    expect(rowIdx).toBeGreaterThan(barIdx);
    expect(ask).toContain("layout={workspace}");
    expect(ask).toContain("narrow={narrow}");
  });

  it("toggles on a click and selects on a narrow screen — two dispatches, not one", () => {
    // One handler for both would either close a pane on a phone or fail to open one on desktop.
    expect(ask).toContain('onToggle={(id) => workspaceDispatch({ type: "toggle", id })}');
    expect(ask).toContain('onSelect={(id) => workspaceDispatch({ type: "setActive", id })}');
    // ...and the bar itself dispatches to the button's OWN id, not a constant.
    expect(bar).toContain("onClick={() => (narrow ? onSelect(id) : onToggle(id))}");
    expect(bar).not.toMatch(/onToggle\(("|')[a-z]+\1\)/);
  });

  it("reads the narrow breakpoint from the SHARED hook, not a private copy", () => {
    // A third private MOBILE_BREAKPOINT is exactly the copy that drifts (see useIsNarrow's header).
    expect(ask).toContain('import { useIsNarrow } from "@/lib/diff/useIsNarrow"');
    expect(ask).not.toContain("MOBILE_BREAKPOINT");
  });

  it("is vertical in wide mode and a horizontal tab strip below 768px", () => {
    expect(bar).toContain('data-orientation={narrow ? "horizontal" : "vertical"}');
    expect(bar).toContain('role: "tablist"');
  });
});

describe("panes are placed by CSS order and separated by a real handle", () => {
  it("places a pane with CSS order, so a reorder never remounts it", () => {
    expect(ask).toContain("cssOrder: i * 2");
    // A DOM move would reload the Designer's iframe and drop the file tree — the old rail's own
    // header argued against reordering for exactly this reason.
    expect(ask).not.toMatch(/key=\{\[?id\]?\}\s*\.sort/);
  });

  it("puts a separator between ADJACENT visible panes, keyed by the pair", () => {
    expect(ask).toContain("<PaneSeparator");
    expect(ask).toContain("cssOrder={i * 2 - 1}");
    // The pairs are DERIVED from the row's own pane list. See the next test for why a pair named at
    // a call site is the defect this replaces.
    expect(ask).toContain("separatorPairs(rowPanes)");
    expect(ask).toContain("{rowPairs.map((pair) => separatorFor(pair))}");
  });

  it("derives the separators from the row, never from hardcoded pane pairs", () => {
    // REGRESSION (PR review, AC1): the handles used to be four call sites naming pairs —
    // separatorBetween(visible[0] ?? "files", "chat"), ("chat", "conversations"),
    // ("conversations", "designer"), ("designer", "diffs"). The helper began
    // `const i = visible.indexOf(rightId); if (i <= 0) return null;`, so ONE reorder (chat moved to
    // the row's first position) made every handle return null and the row lost resizing entirely;
    // and a pair whose left pane had moved away drew a handle in a gap it was not between.
    expect(ask).not.toContain("separatorBetween(");
    expect(ask).not.toMatch(/separatorFor\(\s*"[a-z]+"/);
    // The pair list is derived from what the row ACTUALLY DRAWS — one pane below 768px, so no
    // handle is drawn for a pane the operator cannot see.
    expect(ask).toContain("const rowPanes = useMemo<PaneId[]>");
    expect(ask).toContain(
      "narrow ? (showPane(workspace.active) ? [workspace.active] : []) : visible",
    );
  });

  it("clamps every separator against the ROW it is a child of", () => {
    // The clamp reserves the other panes' minimums out of THIS node's measured width, so the row
    // must be the element that holds all of them side by side. `separatorBetween` is a helper above
    // the return, so the assertion is that the ONE measured width from that row is what every
    // dispatch and every ceiling reads — not where it appears in source.
    expect(ask).toContain("ref={workspaceRowRef}");
    expect(ask).toContain("const rowWidth = useRailWidth(workspaceRowRef)");
    expect(ask).toContain("containerWidth: rowWidth");
    expect(ask).toContain("maxWidthFor(workspace, target.id, rowWidth)");
    // And the separator itself is rendered once per adjacent pair, not once per pane.
    expect(ask).toContain("<PaneSeparator");
    expect(ask).toContain("const separatorFor = (pair: SeparatorPair) => {");
  });

  it("takes the fill pane's own width from the layout, not from state", () => {
    expect(ask).toContain("const fill = fillPane(workspace)");
    expect(ask).toContain("width: id === fill ? undefined : (rowWidths[id] ?? minWidthFor(id))");
    // effectiveWidths shrinks at RENDER time; the operator's own widths live in state untouched.
    expect(ask).toContain("effectiveWidths(workspace, rowWidth)");
  });

  it("derives the move buttons from the visible order, with the ends disabled", () => {
    expect(ask).toContain("canMoveLeft: i > 0");
    expect(ask).toContain("canMoveRight: i >= 0 && i < visible.length - 1");
    expect(ask).toContain('onMove: (dir: -1 | 1) => workspaceDispatch({ type: "move", id, dir })');
  });

  it("reorders by dropping a pane onto another pane's header", () => {
    expect(ask).toContain(
      `onDropPane: (dragged: PaneId) => {`,
    );
    expect(ask).toContain(
      `workspaceDispatch({ type: "reorder", id: dragged, toIndex: i })`,
    );
  });
});

describe("the row's states", () => {
  it("has an empty state that says so and offers a way back", () => {
    // A blank page with no affordance reads as a broken app rather than a closed workspace.
    expect(ask).toContain("visible.length === 0 && (");
    expect(ask).toContain('data-testid="workspace-empty"');
    // Through showPaneAction: with every pane closed, `active` still names one that is now closed,
    // so a bare `open` would reopen Chat while a narrow row keeps drawing nothing — the way back
    // would be a no-op on a phone.
    expect(ask).toContain('workspaceDispatch(showPaneAction("chat", narrow))');
  });

  it("shows exactly one pane below 768px and every open pane above it", () => {
    expect(ask).toContain("narrow ? workspace.active === id : workspace.open[id]");
  });
});

describe("the opening the AC describes", () => {
  it("opens the Designer WITHOUT closing another pane", () => {
    // The rule lives in the reducer and is unit-tested; what the route must prove is that it uses
    // it rather than re-implementing a close-then-open.
    expect(ask).toContain("claimDesignerAutoOpen(");
    expect(ask).not.toContain('setWorkbenchOpen(false)');
    // The claim's own result is dispatched as `autoOpenDesigner` — the action that opens the
    // Designer AND makes it the active pane below 768px. A bare `open` there opens a pane the narrow
    // row is not drawing, so the AC's "auto-open Designer" would be invisible on a phone.
    expect(ask).toContain('workspaceDispatch({ type: "autoOpenDesigner", narrow })');
  });

  it("shows a pane it opens, on narrow and wide screens alike", () => {
    // Every "show me this pane" call site goes through showPaneAction, so none of them can forget
    // that below 768px the row draws only the ACTIVE pane. The two bare `open` dispatches are the
    // defect this replaces, so they are asserted absent rather than merely unreferenced.
    expect(ask).toContain("showPaneAction(");
    expect(ask).not.toContain('workspaceDispatch({ type: "open", id: "designer" })');
    expect(ask).not.toContain('workspaceDispatch({ type: "open", id: "files" })');
    expect(ask).not.toContain('workspaceDispatch({ type: "open", id: "chat" })');
  });

  it("MOD+SHIFT+E toggles the File View + Chat pair rather than one rail", () => {
    expect(ask).toContain("const bothOpen = workspace.open.files && workspace.open.chat");
    expect(ask).toContain("isFileRailChord");
  });

  it("provides the markdown project context to every pane", () => {
    // Without the provider, inline images and in-app file links fall back to the refusal path —
    // which is correct on a page with no project, and wrong on THIS page.
    expect(ask).toContain("<MarkdownProjectContext.Provider value={markdownProject}>");
    expect(ask).toContain("projectDir: projectDirFor(effectiveProjectId, projects)");
    expect(ask).toContain("onOpenFile: openInFileView");
    expect(ask).toContain("onOpenInDesigner: openInDesignerAt");
  });
});

describe("the old rail is gone, not merely hidden", () => {
  it("no longer references any of its four persisted keys", () => {
    for (const key of ["WORKBENCH_OPEN_KEY", "WORKBENCH_TAB_KEY", "WORKBENCH_SIDE_KEY", "WORKBENCH_WIDTH_KEY"]) {
      expect(ask, key).not.toContain(key);
    }
    expect(ask).not.toContain('ask-workbench-trigger');
    // The pane's own sub-tabs and selection DO survive — those are the pane's state, not the rail's.
    expect(ask).toContain('"ask-orchicon:fileTab"');
    expect(ask).toContain('"ask-orchicon:fileSelectedPath"');
  });

  it("replaced the conversations aside's own collapse control with the pane's close", () => {
    // Two controls for one thing is the exact problem the rail's single trigger was introduced to
    // fix; the pane header's top-right × is the only one now.
    expect(ask).not.toContain("panelCollapsed");
    expect(ask).not.toContain("togglePanel");
    expect(ask).toContain('onClose: () => workspaceDispatch({ type: "close", id })');
  });
});
