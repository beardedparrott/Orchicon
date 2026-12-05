// workbenchState — the rail's docking, tab and auto-open rules. These are the
// behaviours the acceptance criteria name, and they are pure, so they are pinned here
// rather than through a click.

import { describe, expect, it } from "vitest";

import {
  WORKBENCH_SIDE_KEY,
  applyAutoOpen,
  isWorkbenchSide,
  isWorkbenchTab,
  normaliseSide,
  normaliseTab,
  railBorder,
  readSide,
  sideLabel,
  writeSide,
} from "./workbenchState";

/** A minimal Storage stand-in: a Map with the Storage surface we use. */
function fakeStorage(initial: Record<string, string> = {}) {
  const map = new Map(Object.entries(initial));
  return {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => void map.set(k, v),
    map,
  };
}

describe("the persisted side key", () => {
  it("is the key the acceptance criteria name", () => {
    // If this string drifts, the operator's saved docking position is lost and a
    // wiring test that re-reads it would still pass — so it is pinned here.
    expect(WORKBENCH_SIDE_KEY).toBe("ask-orchicon:workbenchSide");
  });
});

describe("normaliseSide / normaliseTab", () => {
  it("accepts only the two valid sides", () => {
    expect(normaliseSide("left")).toBe("left");
    expect(normaliseSide("right")).toBe("right");
    expect(normaliseSide("middle")).toBe("right");
    expect(normaliseSide(null)).toBe("right");
    expect(normaliseSide(undefined)).toBe("right");
    expect(normaliseSide(42)).toBe("right");
  });

  it("accepts only the three valid tabs", () => {
    expect(normaliseTab("files")).toBe("files");
    expect(normaliseTab("diffs")).toBe("diffs");
    expect(normaliseTab("designer")).toBe("designer");
    expect(normaliseTab("nope")).toBe("files");
    expect(normaliseTab(undefined)).toBe("files");
  });

  it("exposes the guards the route uses to sanitise persisted values", () => {
    expect(isWorkbenchSide("left")).toBe(true);
    expect(isWorkbenchSide("x")).toBe(false);
    expect(isWorkbenchTab("designer")).toBe(true);
    expect(isWorkbenchTab("designer ")).toBe(false);
  });
});

describe("readSide / writeSide", () => {
  it("reads the persisted side back", () => {
    expect(readSide(fakeStorage({ [WORKBENCH_SIDE_KEY]: "left" }))).toBe("left");
    expect(readSide(fakeStorage({ [WORKBENCH_SIDE_KEY]: "right" }))).toBe("right");
  });

  it("defaults to right when nothing is persisted or the value is garbage", () => {
    // "right" is where the file rail already lived, so an operator's existing
    // position and muscle memory survive the merge.
    expect(readSide(fakeStorage())).toBe("right");
    expect(readSide(fakeStorage({ [WORKBENCH_SIDE_KEY]: "nonsense" }))).toBe("right");
  });

  it("survives a storage that throws", () => {
    // A disabled localStorage must not take the rail down with it.
    const hostile = {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("denied");
      },
    };
    expect(readSide(hostile)).toBe("right");
    expect(() => writeSide("left", hostile)).not.toThrow();
  });

  it("round-trips a write", () => {
    const s = fakeStorage();
    writeSide("left", s);
    expect(s.map.get(WORKBENCH_SIDE_KEY)).toBe("left");
    expect(readSide(s)).toBe("left");
  });
});

describe("applyAutoOpen", () => {
  it("opens the rail on the DESIGNER tab", () => {
    // AC4: the rail must open ON the Designer tab, not on Files.
    expect(applyAutoOpen({ open: false, tab: "files" }, { kind: "pixel" })).toEqual({
      open: true,
      tab: "designer",
    });
  });

  it("moves a closed rail from Files to Designer too", () => {
    expect(applyAutoOpen({ open: true, tab: "files" }, { kind: "svg" })).toEqual({
      open: true,
      tab: "designer",
    });
  });

  it("does nothing when already open on Designer", () => {
    // A second asset in the same turn must not re-dispatch a redundant open, which
    // would remount the editor and drop an unsaved edit.
    const state = { open: true, tab: "designer" as const };
    expect(applyAutoOpen(state, { kind: "pixel" })).toBe(state);
  });

  it("is a no-op with no asset", () => {
    const state = { open: false, tab: "files" as const };
    expect(applyAutoOpen(state, null)).toBe(state);
  });
});

describe("railBorder", () => {
  it("separates a right rail from the chat on its LEFT edge", () => {
    expect(railBorder("right")).toBe("border-l border-border/60");
    expect(railBorder("left")).toBe("border-r border-border/60");
  });
});

describe("sideLabel", () => {
  it("names the ACTION, not the current state", () => {
    // A toggle called "Right" has to be read twice to know what a click does.
    expect(sideLabel("right")).toBe("Dock left");
    expect(sideLabel("left")).toBe("Dock right");
  });
});
