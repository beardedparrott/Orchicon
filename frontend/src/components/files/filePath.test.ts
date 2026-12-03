import { describe, expect, it } from "vitest";

import {
  containedEntries,
  dirnameOf,
  hasParentEscape,
  isWithinRoot,
  relativeTo,
  rootOfEntries,
} from "./filePath";

describe("isWithinRoot", () => {
  it("accepts the root itself and its descendants", () => {
    expect(isWithinRoot("/repo/proj", "/repo/proj")).toBe(true);
    expect(isWithinRoot("/repo/proj", "/repo/proj/a.go")).toBe(true);
    expect(isWithinRoot("/repo/proj", "/repo/proj/a/b/go.go")).toBe(true);
  });

  it("rejects a sibling with a shared prefix (no string-prefix bug)", () => {
    // "/repo/proj-other" startsWith "/repo/proj" but is NOT inside it.
    expect(isWithinRoot("/repo/proj", "/repo/proj-other/a.go")).toBe(false);
    expect(isWithinRoot("/repo/proj", "/repo/other")).toBe(false);
    expect(isWithinRoot("/repo/proj", "/etc/passwd")).toBe(false);
  });

  it("rejects any path that spells a parent escape, even if it resolves back inside", () => {
    expect(hasParentEscape("/repo/proj/../../etc/passwd")).toBe(true);
    expect(isWithinRoot("/repo/proj", "/repo/proj/../../etc/passwd")).toBe(false);
    // The subtle one: it lexically resolves back inside, and is still refused.
    expect(isWithinRoot("/repo/proj", "/repo/proj/a/../b")).toBe(false);
  });

  it("tolerates trailing slashes and Windows separators", () => {
    expect(isWithinRoot("/repo/proj/", "/repo/proj/a.go")).toBe(true);
    expect(isWithinRoot("C:\\repo\\proj", "C:\\repo\\proj\\a.go")).toBe(true);
  });

  it("is false for empty inputs", () => {
    expect(isWithinRoot("", "/a")).toBe(false);
    expect(isWithinRoot("/a", "")).toBe(false);
  });
});

describe("relativeTo", () => {
  it("returns the path below the root", () => {
    expect(relativeTo("/repo/proj", "/repo/proj/a/b.go")).toBe("a/b.go");
    expect(relativeTo("/repo/proj", "/repo/proj")).toBe("");
  });

  it("returns null outside the root", () => {
    expect(relativeTo("/repo/proj", "/etc/passwd")).toBeNull();
  });
});

describe("rootOfEntries", () => {
  it("derives the shared parent of a listing", () => {
    expect(rootOfEntries([{ path: "/repo/proj/a.go" }, { path: "/repo/proj/b" }])).toBe(
      "/repo/proj",
    );
  });

  it("has no root for an empty listing", () => {
    expect(rootOfEntries([])).toBe("");
  });

  it("takes the majority parent, so one rogue row cannot re-root the tree", () => {
    // A real listing is homogeneous; this is the contract-violation case.
    expect(
      rootOfEntries([
        { path: "/etc/passwd" },
        { path: "/repo/proj/a.go" },
        { path: "/repo/proj/b.go" },
      ]),
    ).toBe("/repo/proj");
    // ...and the rogue row is then dropped by containment, not rendered.
    const rogue = [{ path: "/etc/passwd" }, { path: "/repo/proj/a.go" }, { path: "/repo/proj/b.go" }];
    expect(
      containedEntries(rootOfEntries(rogue), rogue).map((e) => e.path),
    ).toEqual(["/repo/proj/a.go", "/repo/proj/b.go"]);
  });
});

describe("containedEntries", () => {
  it("drops an entry that is not under the root", () => {
    const kept = containedEntries("/repo/proj", [
      { path: "/repo/proj/a.go" },
      { path: "/etc/passwd" },
      { path: "/repo/proj-other/x.go" },
    ]);
    expect(kept.map((e) => e.path)).toEqual(["/repo/proj/a.go"]);
  });

  it("passes everything through when there is no root to check", () => {
    const all = [{ path: "/a" }, { path: "/b" }];
    expect(containedEntries("", all)).toHaveLength(2);
  });
});

describe("dirnameOf", () => {
  it("handles posix, windows and bare names", () => {
    expect(dirnameOf("/a/b/c.go")).toBe("/a/b");
    expect(dirnameOf("/a")).toBe("/");
    expect(dirnameOf("c.go")).toBe("");
    expect(dirnameOf("C:\\a\\b.go")).toBe("C:/a");
  });
});
