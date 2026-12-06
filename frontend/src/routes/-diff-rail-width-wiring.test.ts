// Per-page rail-width wiring on BOTH mounts.
//
// The rail's width is host-owned and persisted per page (the same discipline
// as open/tab/selectedPath). This is acceptance-critical and easy to regress
// silently: a single shared key would let the Ask page and an execution page
// overwrite each other's width, and a mount that forgot to pass containerRef
// would lose the container clamp (back to squeezing the chat column). Repo
// idiom for route-level contracts is a source assertion (no jsdom here).
//
// THE TWO PAGES NOW DIFFER MORE THAN EVER. The execution page still mounts two
// independent rails, each with its own width key and its own two-rail clamp.
// The Ask page has NO rail at all: it mounts five panes in one row (see
// -workspace-layout-wiring.test.ts), each pane's width coming from the shared
// layout module and every separator clamping against the row. So the Ask side
// of this file asserts the WORKSPACE's contract, and the execution side asserts
// the old one — because the interesting failure mode is a change that fixes one
// page and silently drops the other's clamp.
import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const ask = fs.readFileSync(path.join(__dirname, "ask-orchicon.tsx"), "utf8");
const exec = fs.readFileSync(path.join(__dirname, "executions_.$id.tsx"), "utf8");

describe("rail width is persisted per page under distinct keys", () => {
  it("the Ask page persists pane widths through the workspace layout module", () => {
    // Five panes share ONE layout object, so there is no per-pane width key at all — see
    // workspaceLayout.ts. The route must not invent a second source of truth for a width.
    expect(ask).toContain("useWorkspaceLayout()");
    expect(ask).not.toContain("WORKBENCH_WIDTH_KEY");
    expect(ask).not.toContain("RAIL_DEFAULT_WIDTH");
  });

  it("the Ask page no longer persists the two dead rails' widths", () => {
    // A stale value here would keep a rail that no longer renders alive, and would
    // imply to the next reader that a pairing still exists.
    expect(ask).not.toContain('"ask-orchicon:railWidth"');
    expect(ask).not.toContain('"ask-orchicon:fileRailWidth"');
  });

  it("the execution page namespaces its key by execution id", () => {
    expect(exec).toContain("`execution:${id}:railWidth`");
    expect(exec).toContain("`execution:${id}:fileRailWidth`");
  });

  it("the two keys cannot collide", () => {
    // The execution key is a template carrying the id; the Ask key is a constant.
    // A shared literal key would make one page clobber the other.
    expect(ask).not.toContain("execution:${id}:railWidth");
    expect(exec).not.toContain("ask-orchicon:railWidth");
    expect(exec).not.toContain("WORKBENCH_WIDTH_KEY");
    expect(ask).not.toContain("WORKBENCH_WIDTH_KEY");
  });

  it("the execution mount seeds its width from the shared default constant", () => {
    // A literal here would drift from RAIL_DEFAULT_WIDTH and from the clamp's
    // expectation of what a default rail reserves.
    expect(exec).toContain("RAIL_DEFAULT_WIDTH");
  });
});

describe("both mounts give the rail its container clamp + width", () => {
  it("the Ask pane row is every separator's container and drives their clamp", () => {
    // The rail's containerRef is replaced by the row every separator measures: one node, read
    // through useRailWidth, passed as the clamp denominator for all of them.
    expect(ask).toMatch(/<div\s*\n?\s*ref=\{workspaceRowRef\}[^>]*>/);
    expect(ask).toContain("const rowWidth = useRailWidth(workspaceRowRef)");
    expect(ask).toContain("containerWidth: rowWidth");
    expect(ask).not.toContain("containerRef={diffRowRef}");
    expect(ask).not.toContain("width={workbenchWidth}");
  });

  it("the execution page row is the rail's container and drives the width", () => {
    expect(exec).toMatch(/<div ref=\{diffRowRef\}[^>]*>/);
    expect(exec).toContain("containerRef={diffRowRef}");
    expect(exec).toContain("width={railWidth}");
    expect(exec).toContain("onWidthChange={setRailWidth}");
  });

  it("the execution diff rail clamps against the row it is a child of", () => {
    // The clamp reserves MIN_CHAT_WIDTH out of THIS node's width, so the row must
    // be the element that holds rail + chat side by side.
    const refIdx = exec.indexOf("ref={diffRowRef}");
    const railIdx = exec.indexOf("<DiffSidebar", refIdx);
    expect(refIdx).toBeGreaterThan(-1);
    expect(railIdx).toBeGreaterThan(refIdx);
  });

  it("the Ask panes are placed by flex order inside the row, not by DOM position", () => {
    // Five panes reorder at runtime; a DOM move would remount them. Their position is CSS `order`,
    // and the helper that renders them is defined above the return, so the assertion is that the
    // row owns the ref and the helper's chrome carries the order — not that it follows it in source.
    expect(ask).toContain("ref={workspaceRowRef}");
    expect(ask).toContain("<WorkspacePane key={id} {...chromeOf(id)}>");
    expect(ask).toContain("cssOrder: i * 2");
  });

  it("the Ask page has no rail to dock", () => {
    // Docking a rail by flex `order` was the old answer to "reordering remounts it". The panes
    // are ALL placed by CSS order now, so there is no side to dock and no second mount.
    expect(ask).not.toContain("<WorkbenchRail");
    expect(ask).not.toContain("safeWorkbenchSide");
    expect(ask).toContain("cssOrder: i * 2");
  });

  it("the execution page still pairs its two rails' widths", () => {
    // The pairing only makes sense while two rails share the row; asserting it is
    // what proves the merge left this page alone.
    expect(exec).toContain("pairedWidth={fileVisible ? fileRailWidth : null}");
    expect(exec).toContain("pairedWidth={diffOpen ? railWidth : null}");
  });
});
