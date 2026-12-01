// /files — the page-level wiring contract.
//
// The route is deliberately thin: it mounts the SHARED FileRail in page mode and
// adds chrome. Every assertion below is a rule that a plausible-looking edit
// could break while still typechecking green:
//  - a route that imported FileTree/FileContent itself would BE the "second
//    file browser" this task forbids;
//  - a route that reached for useListProjectDir/readProjectFile directly would
//    bypass the rail's containment and state handling;
//  - an "up"/parent control, or building paths with "..", would be an escape
//    from project_dir;
//  - a project selector held in plain useState would forget the operator's
//    choice on every visit.
//
// Repo idiom for route-level contracts is a source assertion (there is no jsdom
// in this Vitest setup); the live desktop-width proof is Task 7's Playwright
// pass.

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const SRC = fs.readFileSync(path.join(__dirname, "files.tsx"), "utf8");

/** Comments are stripped: this file DOCUMENTS the rules by name (e.g. "does not
 *  import FileTree"), so asserting on the raw source would fail on its own notes. */
const CODE = SRC.replace(/\/\*[\s\S]*?\*\//g, "").replace(/^\s*\/\/.*$/gm, "");

const STATE_SRC = fs.readFileSync(
  path.join(__dirname, "..", "components", "files-page", "filesPageState.ts"),
  "utf8",
);

const ROUTE_TREE = fs.readFileSync(
  path.join(__dirname, "..", "routeTree.gen.ts"),
  "utf8",
);

/** The `<FileRail … />` JSX slice — `<FileRail` alone would also match a type import. */
function fileRailMount(src: string): string {
  const start = src.search(/<FileRail[\s/>]/);
  expect(start).toBeGreaterThan(-1);
  const end = src.indexOf("/>", start);
  expect(end).toBeGreaterThan(start);
  return src.slice(start, end);
}

describe("/files — mounts the SHARED FileRail, not a second browser", () => {
  it("imports FileRail from the shared components/files barrel", () => {
    expect(CODE).toContain('from "@/components/files"');
    expect(CODE).toMatch(/import\s*\{[^}]*\bFileRail\b[^}]*\}\s*from\s*"@\/components\/files"/);
    // Not a relative deep import that could drift to a private copy.
    expect(CODE).not.toContain('from "@/components/FileBrowser"');
  });

  it("mounts it in page mode", () => {
    const mount = fileRailMount(CODE);
    expect(mount).toContain('layout="page"');
    expect(mount).toContain("projectId={projectId}");
    expect(mount).toContain("open");
  });

  it("never re-implements the browser: no tree, no content, no direct RPC", () => {
    for (const forbidden of [
      "FileTree",
      "FileContent",
      "useListProjectDir",
      "useReadProjectFile",
      "listProjectFiles",
      "readProjectFile",
      "classifyDirState",
      "classifyFileState",
      "HighlightedCode",
    ]) {
      expect(CODE, `files.tsx must not use ${forbidden}`).not.toContain(forbidden);
    }
  });

  it("offers no escape from the project root", () => {
    // No parent/up affordance and no ".." path construction: containment is the
    // rail's (rooted at project_dir), and the page adds nothing above it.
    expect(CODE).not.toContain("parentPath");
    expect(CODE).not.toContain("..");
    expect(CODE).not.toMatch(/\bonUp\b|goUp|NavigateUp|ArrowUp/);
    // No free-text path input at all — the only control is the project select.
    expect(CODE).not.toContain("<input");
  });
});

describe("/files — page state and persistence", () => {
  it("persists the project selection with usePersistentState", () => {
    expect(CODE).toContain("usePersistentState<string>(FILES_PAGE_KEYS.projectId");
    expect(STATE_SRC).toContain('"files-page:projectId"');
    // The page's keys are its own family, out of the rail's way.
    expect(STATE_SRC).toContain('"files-page:tab"');
    expect(STATE_SRC).toContain('"files-page:selectedPath"');
    expect(CODE).not.toContain('"ask-orchicon:');
  });

  it("reconciles a deleted saved project and a stale file selection", () => {
    // A saved project that no longer exists falls back to no-selection instead
    // of browsing whatever happens to be first.
    expect(CODE).toContain("reconcileProjectId(projectId, projects)");
    expect(CODE).toContain("reconcileSelectedPath(selectedPath, state.project.projectDir)");
    expect(CODE).toContain("setSelectedPath(\"\")");
    expect(CODE).toContain("setTab(\"tree\")");
  });

  it("classifies the page through the pure helper and renders the notice for every non-ready state", () => {
    expect(CODE).toContain("classifyFilesPage({ isLoading, error, projects, projectId })");
    expect(CODE).toContain("<FilesPageNotice state={state} />");
    expect(CODE).toContain('state.kind === "ready"');
  });

  it("registers the route and the generated tree knows about it", () => {
    expect(CODE).toContain('path: "/files"');
    expect(CODE).toContain("getParentRoute: () => rootRoute");
    // The generator output, not a hand-written entry.
    expect(ROUTE_TREE).toContain("'/files'");
    expect(ROUTE_TREE).toContain("from './routes/files'");
    // ...and the ignored-test prefix discipline still holds for this route.
    expect(fs.existsSync(path.join(__dirname, "-files-page-wiring.test.ts"))).toBe(true);
  });
});
