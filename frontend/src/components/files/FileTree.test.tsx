import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { Code, ConnectError } from "@connectrpc/connect";

import type { FileTreeEntry } from "@/api/gen/orchicon/api/v1/project_pb";
import { FileTree } from "./FileTree";
import type { ListDirHook } from "./FileTree";

const ROOT = "/repo/proj";

function entry(name: string, isDir: boolean, parent = ROOT): FileTreeEntry {
  return {
    name,
    path: `${parent}/${name}`,
    isDir,
    children: [],
    size: BigInt(0),
    isBinary: false,
  } as unknown as FileTreeEntry;
}

function renderTree(opts: {
  projectId?: string;
  entries?: FileTreeEntry[];
  error?: unknown;
}): string {
  // The tree takes its listing hook as a prop (production default:
  // useListProjectDir). Driving it directly is the only way to reach the error
  // state in a synchronous static render — react-query's server render does not
  // surface a seeded query error to an observer, which was verified directly.
  const listDir: ListDirHook = () => {
    if (opts.error) return { isLoading: false, error: opts.error };
    return {
      isLoading: false,
      error: null,
      data: { parentPath: "", dirName: "proj", entries: opts.entries ?? [] },
    };
  };
  return renderToStaticMarkup(
    createElement(FileTree, {
      projectId: opts.projectId ?? "p1",
      selectedPath: `${ROOT}/main.go`,
      onSelectPath: () => {},
      listDir,
    }),
  );
}

describe("FileTree — rooted at project_dir (AC3a)", () => {
  it("declares the project root it is rooted at", () => {
    const html = renderTree({ entries: [entry("main.go", false), entry("src", true)] });
    expect(html).toContain(`data-rooted-at="${ROOT}"`);
    expect(html).toContain("proj");
  });

  it("renders the listed entries as rows, directories first", () => {
    const html = renderTree({
      entries: [entry("main.go", false), entry("src", true), entry("README.md", false)],
    });
    expect(html).toContain("main.go");
    expect(html).toContain("README.md");
    expect(html).toContain('data-kind="dir"');
    expect(html).toContain('data-kind="file"');
    // `src` is a directory, so it precedes the files in the markup.
    expect(html.indexOf("src")).toBeLessThan(html.indexOf("main.go"));
  });

  it("offers NO parent-above-root control, in markup or in source", () => {
    const html = renderTree({ entries: [entry("main.go", false), entry("src", true)] });
    // No ".."/"up"/parent affordance anywhere in the rendered tree.
    expect(html).not.toContain("&gt;..");
    expect(html).not.toContain('>".."');
    expect(html.toLowerCase()).not.toContain("go up");
    expect(html.toLowerCase()).not.toContain("parent directory");
    // The directory rows carry no navigation outside the tree either.
    expect(html).not.toContain('href="/etc');
    expect(html).toContain('data-component="file-tree"');

    // And the SOURCE has no parent-path machinery at all: no "..", no parent
    // listing path, no root-override prop.
    const src = fs.readFileSync(path.join(__dirname, "FileTree.tsx"), "utf8");
    expect(src).not.toContain('".."');
    expect(src).not.toContain("'..'");
    expect(src).not.toContain("onNavigateUp");
    // `parentPath` appears ONLY in the RPC response's declared shape (and is
    // never read): nothing navigates to it, so no row above the root can exist.
    expect(src.match(/parentPath/g)?.length ?? 0).toBe(1);
    expect(src).not.toContain(".parentPath");
  });

  it("roots itself with the derived project_dir, never a caller-supplied path", () => {
    const src = fs.readFileSync(path.join(__dirname, "FileTree.tsx"), "utf8");
    // The root is DERIVED from the listing (rootOfEntries), not passed in — a
    // host therefore cannot point the tree above project_dir.
    expect(src).toContain("rootOfEntries(");
    // Every rendered row is containment-filtered before it becomes a row.
    expect(src).toContain("containedEntries(root, state.entries)");
  });

  it("drops an entry that is not under the root", () => {
    const html = renderTree({
      entries: [
        entry("main.go", false),
        { name: "passwd", path: "/etc/passwd", isDir: false } as FileTreeEntry,
      ],
    });
    expect(html).toContain("main.go");
    expect(html).not.toContain("/etc/passwd");
  });
});

describe("FileTree — list states are distinct (AC3d)", () => {
  it("an empty project directory says so", () => {
    const html = renderTree({ entries: [] });
    expect(html).toContain('data-state="empty"');
    expect(html).toContain("This project directory is empty");
  });

  it("a failed root listing is announced and never rendered as empty", () => {
    const html = renderTree({
      error: new ConnectError("list directory: permission denied", Code.Internal),
    });
    expect(html).toContain('role="alert"');
    expect(html).toContain('data-state="error"');
    expect(html).toContain("permission denied");
    expect(html).not.toContain("This project directory is empty");
  });

  it("a missing project_dir is its own state", () => {
    const html = renderTree({
      error: new ConnectError("project_dir is not set on this project", Code.FailedPrecondition),
    });
    expect(html).toContain('data-state="no-project-dir"');
    expect(html).toContain("No project directory configured");
  });
});
