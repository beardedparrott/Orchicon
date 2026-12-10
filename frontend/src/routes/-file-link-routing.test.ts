// THE TRANSCRIPT FILE-LINK → FILE-RAIL WIRING.
//
// WHY SOURCE ASSERTIONS: routes/ask-orchicon.tsx has no jsdom test (this Vitest setup has no DOM for
// route files), and this repo's idiom for route-level contracts is to read the source and assert on
// it — see -workspace-layout-wiring.test.ts beside this file. The behaviour being protected here is
// not a render, it is an ORDER OF CALLS inside a callback, which is exactly what a source assertion
// can prove and a unit test of the pieces cannot.
//
// THE BUG THIS PINS: clicking a file link in the transcript called setFilePath() and opened the
// "files" pane, but never set the rail's own TAB. FileRail picks its body from `tab`, and that state
// is PERSISTED ("ask-orchicon:fileTab"). An operator whose rail was last left on the tree therefore
// got the tree: the link opened the file MANAGER and nothing else, which is the reported symptom.
// The tree click never had the bug because FileRail.selectFile calls onTabChange("file") itself —
// the link path never went through it.

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const ask = fs.readFileSync(path.join(__dirname, "ask-orchicon.tsx"), "utf8");

/** The body of one useCallback, from its signature to the dependency array that closes it. */
function callbackBody(name: string): string {
  const start = ask.indexOf(`const ${name} = useCallback(`);
  expect(start, `${name} must exist`).toBeGreaterThan(-1);
  const end = ask.indexOf("\n  );", start);
  expect(end, `${name} must be a useCallback with a dependency array`).toBeGreaterThan(start);
  return ask.slice(start, end);
}

describe("a transcript file link opens the FILE, not just the rail", () => {
  it("selects the path AND switches the rail to its file tab", () => {
    const body = callbackBody("openInFileView");
    expect(body).toContain("setFilePath(path)");
    // THE FIX: without this the rail renders whichever tab it was persisted on.
    expect(body).toContain('setFileTab("file")');
  });

  it("sets the tab BEFORE opening the pane, so the pane is never opened on the wrong body", () => {
    const body = callbackBody("openInFileView");
    const tabAt = body.indexOf('setFileTab("file")');
    const paneAt = body.indexOf('showPaneAction("files"');
    expect(tabAt).toBeGreaterThan(-1);
    expect(paneAt).toBeGreaterThan(-1);
    expect(tabAt).toBeLessThan(paneAt);
  });

  it("declares setFileTab as a dependency, so the callback cannot close over a stale setter", () => {
    const body = callbackBody("openInFileView");
    expect(body).toContain("setFileTab, workspaceDispatch]");
  });

  it("still carries the line range through, which is the other half of the link", () => {
    // The range must not be lost to the tab fix: it is reported in the toast below.
    const body = callbackBody("openInFileView");
    expect(body).toContain("range");
    expect(body).toContain("lines ${range.start}-${range.end}");
  });

  it("routes a Designer-capable link to the Designer instead of File View", () => {
    // linkTarget() decides; markdown.tsx branches on it. If that branch were ever removed, every
    // link would land in the rail and the Designer would only be reachable from the tree.
    const body = callbackBody("openInDesignerAt");
    expect(body).toContain('setManualAsset({ source: "project"');
    expect(body).toContain('showPaneAction("designer"');
  });
});
