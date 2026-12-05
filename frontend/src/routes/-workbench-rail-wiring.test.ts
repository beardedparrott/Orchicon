// WORKBENCH-RAIL wiring on the Ask page (Task 1.1's unified rail).
//
// The Ask page used to mount TWO independent rails — a diff sidebar and a file
// rail — each with its own open flag, its own width and its own header toggle.
// They are now ONE dockable, tabbed WorkbenchRail (Files | Diffs | Designer).
//
// This file pins the contract that replaced them, because every part of it is easy
// to regress silently:
//  - the two rails' own keys (`ask-orchicon:open`, `:railWidth`, `:fileOpen`,
//    `:fileRailWidth`) must be GONE, or a stale persisted value would keep a dead
//    rail alive;
//  - the rail's three keys must be the SHARED constants from workbenchState, not
//    re-typed literals — one source of truth for each string;
//  - docking must be a flex ORDER on a SINGLE mount, not two conditional mounts:
//    mounting the rail twice remounts it on every dock flip and drops the Files
//    tree and any unsaved Designer edit;
//  - the two lookalike header buttons must be replaced by ONE toggle naming the
//    active tab;
//  - the panes must be EMBEDDED, or the operator gets two close buttons and two
//    resize handles inside one rail;
//  - auto-open must be wired to the transcript, and the Note loop must send through
//    the conversation's own send path.
//
// THE EXECUTION PAGE IS DELIBERATELY NOT COVERED HERE. It still mounts two separate
// rails (its own two-rail clamp is proven in the two files below), and its
// assertions there are unchanged by this task.
//
// Repo idiom for route-level contracts is a source assertion (this Vitest setup has
// no jsdom for routes); the rail's own behaviour is proven in
// components/workbench/workbenchState.test.ts and the browser is the rendered proof.

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const ask = fs.readFileSync(path.join(__dirname, "ask-orchicon.tsx"), "utf8");
const exec = fs.readFileSync(path.join(__dirname, "executions_.$id.tsx"), "utf8");
const state = fs.readFileSync(
  path.join(__dirname, "../components/workbench/workbenchState.ts"),
  "utf8",
);

/**
 * The `<WorkbenchRail … />` JSX slice of a page, or "" when it has none.
 *
 * The slice runs to the mount's OWN closing "/>", which sits AFTER the nested
 * `filePane`/`diffPane` JSX. Stopping at the first "/>" would end inside the
 * `<FileRail … />` and every pane assertion below would silently test a slice
 * that never contained the panes.
 */
function workbenchMount(src: string): string {
  const start = src.search(/<WorkbenchRail[\s/>]/);
  if (start < 0) return "";
  const end = src.indexOf("\n      />", start);
  expect(end).toBeGreaterThan(start);
  return src.slice(start, end);
}

describe("the Ask page mounts ONE unified rail, and only the execution page keeps two", () => {
  it("Ask renders a single <WorkbenchRail> mount", () => {
    // Two mounts would remount the rail on every dock flip.
    const matches = ask.match(/<WorkbenchRail[\s/>]/g) ?? [];
    expect(matches).toHaveLength(1);
  });

  it("the execution page is untouched by the merge", () => {
    // Its two-rail clamp is a separate, still-live contract; asserting it here is
    // what proves this change did not reach into it.
    expect(workbenchMount(exec)).toBe("");
    expect(exec).toContain("<DiffSidebar");
    expect(exec).toContain("pairedWidth={fileVisible ? fileRailWidth : null}");
    expect(exec).toContain("pairedWidth={diffOpen ? railWidth : null}");
  });
});

describe("the rail's state is persisted under the SHARED constants", () => {
  it("workbenchState.ts owns each key's literal exactly once", () => {
    // The literals live HERE, and this file pins them; the route imports the
    // constants. A re-typed literal in the route would be a second source of truth.
    expect(state).toContain('export const WORKBENCH_SIDE_KEY = "ask-orchicon:workbenchSide";');
    expect(state).toContain('export const WORKBENCH_OPEN_KEY = "ask-orchicon:workbenchOpen";');
    expect(state).toContain('export const WORKBENCH_TAB_KEY = "ask-orchicon:workbenchTab";');
    expect(state).toContain('export const WORKBENCH_WIDTH_KEY = "ask-orchicon:workbenchWidth";');
  });

  it("Ask imports all four and uses them at its usePersistentState call sites", () => {
    for (const name of [
      "WORKBENCH_OPEN_KEY",
      "WORKBENCH_TAB_KEY",
      "WORKBENCH_SIDE_KEY",
      "WORKBENCH_WIDTH_KEY",
    ]) {
      expect(ask).toContain(name);
    }
    // Each is passed to usePersistentState as a bare identifier, not a string.
    for (const name of ["WORKBENCH_OPEN_KEY", "WORKBENCH_TAB_KEY", "WORKBENCH_SIDE_KEY"]) {
      expect(ask).toMatch(new RegExp(`usePersistentState[^;]*\\(\\s*\\n?\\s*${name}`));
    }
  });

  it("Ask no longer persists the two rails' own open flags or widths", () => {
    // A stale value here would keep a dead rail alive across a reload — the exact
    // residue of the merge. The DIFF pane's own keys (tab/selectedPath) survive
    // because the PANE survived, and are asserted below.
    for (const dead of [
      '"ask-orchicon:open"',
      '"ask-orchicon:railWidth"',
      '"ask-orchicon:fileOpen"',
      '"ask-orchicon:fileRailWidth"',
    ]) {
      expect(ask).not.toContain(dead);
    }
  });

  it("the PANES keep their own keys, so a reload still restores sub-tab and selection", () => {
    // The rails merged; the panes did not. These four are the panes' state.
    expect(ask).toContain('"ask-orchicon:tab"');
    expect(ask).toContain('"ask-orchicon:selectedPath"');
    expect(ask).toContain('"ask-orchicon:fileTab"');
    expect(ask).toContain('"ask-orchicon:fileSelectedPath"');
  });

  it("the Ask and execution key families still cannot collide", () => {
    // The execution keys are templates carrying the id; Ask's are either literals
    // or shared constants. A shared literal would make one page clobber the other.
    expect(ask).not.toContain("execution:${id}:");
    expect(exec).not.toContain("ask-orchicon:workbench");
    expect(exec).not.toContain("ask-orchicon:fileTab");
  });
});

describe("docking is a flex ORDER on a single mount", () => {
  it("the rail receives the side and a change handler", () => {
    const mount = workbenchMount(ask);
    expect(mount).toContain("side={safeWorkbenchSide}");
    expect(mount).toContain("onSideChange={setWorkbenchSide}");
  });

  it("the rail receives the row, width and setter", () => {
    const mount = workbenchMount(ask);
    expect(mount).toContain("containerRef={diffRowRef}");
    expect(mount).toContain("width={workbenchWidth}");
    expect(mount).toContain("onWidthChange={setWorkbenchWidth}");
  });

  it("the order flips with the side rather than mounting a second rail", () => {
    const mount = workbenchMount(ask);
    // -1 puts the rail BEFORE the chat column, 0 after it.
    expect(mount).toContain('order={safeWorkbenchSide === "left" ? -1 : 0}');
    // ...and there is still exactly one mount (asserted above).
  });

  it("the persisted side is sanitised on read, so a bad value falls back", () => {
    // usePersistentState hands back whatever is in localStorage; an old build or a
    // hand-edited key must not render no tab at all.
    expect(ask).toContain("normaliseSide(workbenchSide)");
    expect(ask).toContain("normaliseTab(workbenchTab)");
  });
});

describe("the panes are EMBEDDED slots, not standalone rails", () => {
  it("the Files pane renders FileRail with the embedded layout", () => {
    const mount = workbenchMount(ask);
    expect(mount).toContain("<FileRail");
    expect(mount).toContain('layout="embedded"');
    // Gated on the rail being open AND the Files tab being selected, so its 5s root
    // listing poll stops when the tab is not looking at it.
    expect(mount).toContain('open={workbenchOpen && safeWorkbenchTab === "files"}');
  });

  it("the Files pane offers the Designer action", () => {
    expect(workbenchMount(ask)).toContain("onOpenInDesigner={openInDesignerAt}");
  });

  it("the Diffs pane renders DiffSidebar as embedded", () => {
    const mount = workbenchMount(ask);
    expect(mount).toContain("<DiffSidebar");
    expect(mount).toContain("embedded");
    // It keeps its conversation owner and live flag: those are the pane's data.
    expect(mount).toContain('ownerKind="ask_conversation"');
    expect(mount).toContain("ownerId={activeConvId ?? \"\"}");
    expect(mount).toContain("isLive={isStreaming}");
    expect(mount).toContain('open={workbenchOpen && safeWorkbenchTab === "diffs"}');
  });

  it("the rail passes the conversation's send path to the Designer's Note loop", () => {
    const mount = workbenchMount(ask);
    expect(mount).toContain("onSendNote={sendDesignerNote}");
    expect(ask).toContain("const sendDesignerNote = useCallback(");
    // The note goes through the SAME send the composer uses, so an interjection
    // mid-turn behaves exactly like a typed message.
    expect(ask).toMatch(/sendDesignerNote[\s\S]{0,120}handleSendMessage\(text\)/);
  });

  it("the Designer's asset is the manual pick when there is one, else the auto-open", () => {
    expect(workbenchMount(ask)).toContain("designerAsset={designerAsset}");
    // A manual "Open in Designer" must win: the operator asked for that file.
    expect(ask).toContain("const designerAsset = manualAsset ?? autoOpen.asset;");
  });
});

describe("the header: ONE toggle replacing two lookalikes", () => {
  it("Ask renders a single workbench trigger", () => {
    expect(ask).toContain('data-testid="ask-workbench-trigger"');
    expect(ask.match(/ask-workbench-trigger/g)).toHaveLength(1);
  });

  it("the two lookalike rail triggers are gone from Ask", () => {
    // PanelLeft + PanelRight side by side told the operator nothing about which of
    // the two rails they controlled. One button, labelled with the ACTIVE TAB.
    expect(ask).not.toContain('data-testid="ask-diff-sidebar-trigger"');
    expect(ask).not.toContain('data-testid="ask-file-rail-trigger"');
  });

  it("the trigger names the active tab and reports the rail's open state", () => {
    const start = ask.indexOf('data-testid="ask-workbench-trigger"');
    expect(start).toBeGreaterThan(-1);
    const slice = ask.slice(Math.max(0, start - 900), start + 200);
    expect(slice).toContain("aria-expanded={workbenchOpen}");
    expect(slice).toContain("aria-label={`Toggle workbench (${TAB_LABELS[safeWorkbenchTab]})`}");
    // The chord stays discoverable now that one chord drives the whole rail.
    expect(slice).toContain("aria-keyshortcuts={FILE_RAIL_ARIA_KEYSHORTCUTS}");
  });

  it("the execution page keeps BOTH of its own triggers", () => {
    // Untouched by this task — asserted so a future merge does not silently reach
    // into the execution page and drop a control.
    expect(exec).toContain('data-testid="execution-diff-sidebar-trigger"');
    expect(exec).toContain('data-testid="execution-file-rail-trigger"');
  });
});

describe("the toggle chord keeps its collision audit", () => {
  it("MOD+SHIFT+E drives the unified rail through the shared predicate", () => {
    // The predicate and its audit live in components/files/fileRailChord.ts; the
    // route must not re-implement or shadow either.
    expect(ask).toContain("isFileRailChord");
    expect(ask).toContain("if (e.defaultPrevented || !isFileRailChord(e)) return;");
    expect(ask).toContain("toggleWorkbench();");
    expect(ask).toContain("document.addEventListener(\"keydown\", onKeyDown)");
    expect(ask).toContain("e.preventDefault();");
  });

  it("the rail listener still carries none of the chords it must not collide with", () => {
    // Cmd/Ctrl+F is transcript search and Escape denies a pending ask: the rail's
    // effect must not re-implement or shadow either. Asserted on the
    // comment-stripped slice, because the effect's own comment names them.
    const start = ask.indexOf("if (e.defaultPrevented || !isFileRailChord(e)) return;");
    expect(start).toBeGreaterThan(-1);
    const slice = ask
      .slice(start - 400, start + 200)
      .replace(/\/\*[\s\S]*?\*\//g, "")
      .replace(/\/\/.*$/gm, "");
    expect(slice).not.toContain('e.key !== "f"');
    expect(slice).not.toContain("Escape");
    expect(slice).not.toContain('toLowerCase() === "f"');
  });

  it("the transcript search's own marker survives", () => {
    // The rail merge must not have eaten the Find chord's documentation.
    expect(ask).toContain("// CMD/CTRL+F IS FIND, NOT THE BROWSER'S.");
    expect(ask).toContain('e.key !== "f"');
  });
});

describe("auto-open on a model asset (AC4)", () => {
  it("the route watches the transcript and the turn state", () => {
    expect(ask).toContain("useDesignerAutoOpen(messages, turnInFlight, effectiveProjectId)");
  });

  it("a finished turn opens the rail on the Designer tab", () => {
    // claimAutoOpen is the pure rule (tested in workbenchState.test.ts); the route
    // must call it and must route the result into the rail's open + tab state.
    expect(ask).toContain("claimAutoOpen(");
    expect(ask).toContain("setWorkbenchTabRaw(nextTab)");
    expect(ask).toContain("setWorkbenchOpen(nextOpen)");
  });

  it("the auto-open is claimed once per asset, so it cannot fight a tab click", () => {
    // REGRESSION (reviewer blocker #2): the effect used to re-apply on every render
    // with the ACTIVE TAB as a dependency, so clicking Files after an auto-open put
    // the operator straight back on Designer — the rail had no working tab bar.
    // The claim is held in a ref keyed by the asset, and the early return is what
    // stops the second application. Asserted at the source because this setup has
    // no jsdom for routes; the pure half is proven in workbenchState.test.ts.
    const start = ask.indexOf("const [manualAsset, setManualAsset]");
    expect(start).toBeGreaterThan(-1);
    const slice = ask.slice(start, start + 2400);
    expect(slice).toContain("const autoOpenClaim = useRef<string | null>(null);");
    expect(slice).toContain("autoOpenClaim.current");
    // The claim must be keyed by the ASSET, not by the tab.
    expect(slice).toContain("{ key: assetKey(a), kind }");
  });

  it("closing the rail clears an auto-open asset, so the next turn can re-open", () => {
    // Without this the rail would reopen on a stale file forever after one close.
    expect(ask).toContain("setManualAsset(null);");
  });

  it("\"Open in Designer\" from a chat bubble is wired to the media module's event", () => {
    // The chat's media.tsx dispatches OPEN_IN_DESIGNER_EVENT; the hook that listens
    // for it is the same one that auto-opens, so both paths land on one asset.
    const hook = fs.readFileSync(
      path.join(__dirname, "../components/designer/useDesignerAutoOpen.ts"),
      "utf8",
    );
    expect(hook).toContain("OPEN_IN_DESIGNER_EVENT");
    expect(hook).toContain('window.addEventListener(OPEN_IN_DESIGNER_EVENT, onOpen)');
  });

  it("the Files pane's Designer action switches tab and loads the file", () => {
    // openInDesignerAt must set the tab to designer AND open the rail, or the
    // button would appear to do nothing.
    const start = ask.indexOf("const openInDesignerAt = useCallback(");
    expect(start).toBeGreaterThan(-1);
    const slice = ask.slice(start, start + 600);
    expect(slice).toContain('setWorkbenchTabRaw("designer")');
    expect(slice).toContain("setWorkbenchOpen(true)");
    expect(slice).toContain("setManualAsset(");
  });
});

describe("the Designer's surfaces are reachable from the rail", () => {
  it("WorkbenchRail renders DesignerCanvas for the designer tab", () => {
    const rail = fs.readFileSync(
      path.join(__dirname, "../components/workbench/WorkbenchRail.tsx"),
      "utf8",
    );
    expect(rail).toContain("<DesignerCanvas");
    expect(rail).toContain('tab === "designer"');
  });

  it("all three tabs are declared, in render order", () => {
    expect(state).toContain(
      'export const WORKBENCH_TABS: readonly WorkbenchTab[] = ["files", "diffs", "designer"]',
    );
  });

  it("the HTML preview is sandboxed WITHOUT allow-same-origin", () => {
    // The two flags TOGETHER would let the previewed page reach back through
    // parent.document and read this app's session. That is the whole point of the
    // sandbox, so it is asserted at the source rather than trusted.
    const html = fs.readFileSync(
      path.join(__dirname, "../components/designer/HtmlDesigner.tsx"),
      "utf8",
    );
    // Asserted on the ATTRIBUTE, not on a substring: the file explains the omission
    // in two comments, and a `not.toContain` would fail on its own documentation.
    const sandboxAttr = html.match(/sandbox="([^"]*)"/g) ?? [];
    expect(sandboxAttr.length).toBeGreaterThan(0);
    for (const attr of sandboxAttr) {
      expect(attr).toContain("allow-scripts");
      expect(attr).not.toContain("allow-same-origin");
    }
  });

  it("the pixel canvas renders pixelated, not browser-smoothed", () => {
    const editor = fs.readFileSync(
      path.join(__dirname, "../components/designer/PixelEditor.tsx"),
      "utf8",
    );
    expect(editor).toContain('imageRendering: "pixelated"');
  });

  it("saving does not send a chat message — only the Note button does", () => {
    // AC3: the whole point of the loop is that iterating on a sprite must not make
    // the conversation reply to the operator's own save.
    const canvas = fs.readFileSync(
      path.join(__dirname, "../components/designer/DesignerCanvas.tsx"),
      "utf8",
    );
    // The save path calls the write mutation...
    expect(canvas).toContain("write.mutateAsync(");
    // ...and never the send path. onSendNote appears only in the Note popover.
    const saveFn = canvas.slice(canvas.indexOf("const doSave = useCallback("));
    const saveBody = saveFn.slice(0, saveFn.indexOf("}, ["));
    expect(saveBody).not.toContain("onSendNote");
    expect(saveBody).not.toContain("handleSendMessage");
  });
});