// Per-page rail-width wiring on BOTH mounts.
//
// The rail's width is host-owned and persisted per page (the same discipline
// as open/tab/selectedPath). This is acceptance-critical and easy to regress
// silently: a single shared key would let the Ask page and an execution page
// overwrite each other's width, and a mount that forgot to pass containerRef
// would lose the container clamp (back to squeezing the chat column). Repo
// idiom for route-level contracts is a source assertion (no jsdom here).
//
// SINCE TASK 1.1 THE TWO PAGES DIFFER. The execution page still mounts two
// independent rails, each with its own width key. The Ask page mounts ONE
// WorkbenchRail, so it has ONE width key — `WORKBENCH_WIDTH_KEY` from
// workbenchState — and the two rails' old keys are gone from it entirely. Both
// contracts are asserted below, because the interesting failure mode is a change
// that fixes one page and silently drops the other's clamp.
import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const ask = fs.readFileSync(path.join(__dirname, "ask-orchicon.tsx"), "utf8");
const exec = fs.readFileSync(path.join(__dirname, "executions_.$id.tsx"), "utf8");

describe("rail width is persisted per page under distinct keys", () => {
  it("the Ask page persists the unified rail's width under the shared constant", () => {
    // One rail now, so one width key — and it is the shared constant rather than a
    // re-typed literal, so the rail, its tests and this file cannot drift.
    expect(ask).toContain("WORKBENCH_WIDTH_KEY");
    expect(ask).toMatch(
      /usePersistentState<number>\(\s*\n?\s*WORKBENCH_WIDTH_KEY,\s*RAIL_DEFAULT_WIDTH,/,
    );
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
  });

  it("both mounts seed the width from the shared default constant", () => {
    // A literal here would drift from RAIL_DEFAULT_WIDTH and from the clamp's
    // expectation of what a default rail reserves.
    expect(ask).toContain("RAIL_DEFAULT_WIDTH");
    expect(exec).toContain("RAIL_DEFAULT_WIDTH");
  });
});

describe("both mounts give the rail its container clamp + width", () => {
  it("the Ask page row is the rail's container and drives the width", () => {
    expect(ask).toMatch(/<div ref=\{diffRowRef\}[^>]*>/);
    expect(ask).toContain("containerRef={diffRowRef}");
    expect(ask).toContain("width={workbenchWidth}");
    expect(ask).toContain("onWidthChange={setWorkbenchWidth}");
  });

  it("the execution page row is the rail's container and drives the width", () => {
    expect(exec).toMatch(/<div ref=\{diffRowRef\}[^>]*>/);
    expect(exec).toContain("containerRef={diffRowRef}");
    expect(exec).toContain("width={railWidth}");
    expect(exec).toContain("onWidthChange={setRailWidth}");
  });

  it("clamps against the row each rail is a child of", () => {
    // The clamp reserves MIN_CHAT_WIDTH out of THIS node's width, so the row must
    // be the element that holds rail + chat side by side. On Ask the rail is moved
    // by flex `order` rather than by DOM position, but it is still a child of the
    // same row, so the assertion is about containment, not source order.
    for (const [src, needle] of [
      [ask, "<WorkbenchRail"],
      [exec, "<DiffSidebar"],
    ] as const) {
      const refIdx = src.indexOf("ref={diffRowRef}");
      const railIdx = src.indexOf(needle, refIdx);
      expect(refIdx).toBeGreaterThan(-1);
      expect(railIdx).toBeGreaterThan(refIdx);
    }
  });

  it("the Ask rail is docked by ORDER, not by a second mount", () => {
    // Two conditional mounts would remount the rail on every dock flip and drop the
    // Files tree and any unsaved Designer edit.
    expect(ask.match(/<WorkbenchRail[\s/>]/g)).toHaveLength(1);
    expect(ask).toContain('order={safeWorkbenchSide === "left" ? -1 : 0}');
  });

  it("the execution page still pairs its two rails' widths", () => {
    // The pairing only makes sense while two rails share the row; asserting it is
    // what proves the merge left this page alone.
    expect(exec).toContain("pairedWidth={fileVisible ? fileRailWidth : null}");
    expect(exec).toContain("pairedWidth={diffOpen ? railWidth : null}");
  });
});
