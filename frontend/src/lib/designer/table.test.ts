// table.test.ts — the grid model: cell addressing, row/column mutation, and the
// sort/filter VIEW.
//
// WHY THIS FILE EXISTS SEPARATELY FROM TableDesigner.test.tsx. These are array
// questions — does a sort stay stable, does an out-of-range delete no-op, does an
// edit while filtered land on the right SOURCE row. Answering them needs no DOM,
// so they are asserted here, cheaply and exhaustively. The component test only
// proves the wiring: a click reaches the model, a model change reaches the screen.
//
// Runs in the DEFAULT (node) environment: no DOM, no pragma.

import { describe, expect, it } from "vitest";

import {
  ariaSort,
  columnCount,
  columnLabel,
  compareCells,
  deleteColumn,
  deleteRow,
  insertColumn,
  insertRow,
  nextSort,
  normalizeRows,
  setCell,
  viewRowIndices,
} from "./table";

describe("columnLabel", () => {
  it("labels the first 27 columns A..Z, AA", () => {
    expect(columnLabel(0)).toBe("A");
    expect(columnLabel(1)).toBe("B");
    expect(columnLabel(25)).toBe("Z");
    expect(columnLabel(26)).toBe("AA");
    expect(columnLabel(27)).toBe("AB");
    expect(columnLabel(51)).toBe("AZ");
  });

  it("carries correctly past two letters (the usual off-by-one)", () => {
    expect(columnLabel(701)).toBe("ZZ");
    expect(columnLabel(702)).toBe("AAA");
  });

  it("is empty for a negative or non-finite index", () => {
    expect(columnLabel(-1)).toBe("");
    expect(columnLabel(Number.NaN)).toBe("");
  });
});

describe("columnCount / normalizeRows", () => {
  const ragged = [["a", "b", "c"], ["1"], ["2", "3"]];

  it("measures width as the widest row", () => {
    expect(columnCount(ragged)).toBe(3);
    expect(columnCount([])).toBe(0);
    expect(columnCount([["a"], []])).toBe(1);
  });

  it("pads short rows with empty strings, leaving the input untouched", () => {
    const padded = normalizeRows(ragged);
    expect(padded).toEqual([
      ["a", "b", "c"],
      ["1", "", ""],
      ["2", "3", ""],
    ]);
    // Immutability: the caller's array still holds ragged rows.
    expect(ragged[1]).toEqual(["1"]);
  });
});

describe("setCell", () => {
  it("writes a value without disturbing the rest of the grid", () => {
    const rows = [["a", "b"], ["c", "d"]];
    expect(setCell(rows, 1, 0, "X")).toEqual([
      ["a", "b"],
      ["X", "d"],
    ]);
    expect(rows[1]![0]).toBe("c");
  });

  it("grows the grid when the row or column is beyond the end", () => {
    // Header row OFF on an empty file: the very first edit is (0,0) of [].
    expect(setCell([], 0, 0, "first")).toEqual([["first"]]);
    expect(setCell([["a"]], 2, 0, "c")).toEqual([["a"], [""], ["c"]]);
    // A column beyond the end widens EVERY row and fills the gap; the cell written
    // keeps its own value.
    expect(setCell([["a"]], 0, 2, "c")).toEqual([["a", "", "c"]]);
    expect(setCell([["a", "b"]], 1, 1, "d")).toEqual([
      ["a", "b"],
      ["", "d"],
    ]);
  });

  it("ignores a negative coordinate rather than wrapping", () => {
    expect(setCell([["a"]], -1, 0, "x")).toEqual([["a"]]);
  });

  it("can write an empty string (clearing is not a no-op)", () => {
    expect(setCell([["a", "b"]], 0, 0, "")).toEqual([["", "b"]]);
  });
});

describe("insertRow / deleteRow", () => {
  const rows = [["a", "b"], ["c", "d"]];

  it("appends a blank row of the current width by default", () => {
    expect(insertRow(rows)).toEqual([
      ["a", "b"],
      ["c", "d"],
      ["", ""],
    ]);
  });

  it("inserts at the given index and clamps out-of-range values", () => {
    expect(insertRow(rows, 1)).toEqual([
      ["a", "b"],
      ["", ""],
      ["c", "d"],
    ]);
    expect(insertRow(rows, 0)[0]).toEqual(["", ""]);
    expect(insertRow(rows, 99).length).toBe(3);
  });

  it("deletes the row at the index, and no-ops out of range", () => {
    expect(deleteRow(rows, 0)).toEqual([["c", "d"]]);
    expect(deleteRow(rows, 1)).toEqual([["a", "b"]]);
    expect(deleteRow(rows, 5)).toEqual(rows);
    expect(deleteRow([], 0)).toEqual([]);
  });

  it("gives an empty grid a one-column blank row to type into", () => {
    expect(insertRow([])).toEqual([[""]]);
  });
});

describe("insertColumn / deleteColumn", () => {
  const rows = [["a", "b"], ["c", "d"]];

  it("appends a blank column of the current height by default", () => {
    expect(insertColumn(rows)).toEqual([
      ["a", "b", ""],
      ["c", "d", ""],
    ]);
  });

  it("inserts at the given index and clamps out-of-range values", () => {
    expect(insertColumn(rows, 0)).toEqual([
      ["", "a", "b"],
      ["", "c", "d"],
    ]);
    expect(insertColumn(rows, 1)[0]).toEqual(["a", "", "b"]);
  });

  it("deletes the column at the index, and no-ops out of range", () => {
    expect(deleteColumn(rows, 0)).toEqual([["b"], ["d"]]);
    expect(deleteColumn(rows, 1)).toEqual([["a"], ["c"]]);
    expect(deleteColumn(rows, 7)).toEqual(rows);
  });

  it("deleting every column leaves rows of width zero, not no rows", () => {
    expect(deleteColumn(deleteColumn(rows, 1), 0)).toEqual([[], []]);
    expect(columnCount([[], []])).toBe(0);
  });

  it("gives an empty grid a single blank column", () => {
    expect(insertColumn([])).toEqual([[""]]);
  });
});

describe("compareCells", () => {
  it("sorts numbers numerically, not lexically", () => {
    // Lexical would put "10" before "9"; a table must not.
    expect(compareCells("9", "10")).toBeLessThan(0);
    expect(compareCells("10", "9")).toBeGreaterThan(0);
    expect(compareCells("-1", "2")).toBeLessThan(0);
    expect(compareCells("2.5", "2.4")).toBeGreaterThan(0);
  });

  it("falls back to a locale compare for text", () => {
    expect(compareCells("apple", "banana")).toBeLessThan(0);
    expect(compareCells("banana", "apple")).toBeGreaterThan(0);
    expect(compareCells("Ada", "ada")).toBe(0);
  });

  it("treats a non-numeric pair as text even when one side is a number", () => {
    expect(compareCells("10px", "9")).toBeGreaterThan(0);
    expect(compareCells("10", "abc")).not.toBe(0);
  });
});

describe("viewRowIndices — sorting", () => {
  const rows = [
    ["name", "score"], // 0 header
    ["Ada", "30"], // 1
    ["Ada", "10"], // 2
    ["Grace", "20"], // 3
    ["Zoe", "40"], // 4
    ["Ada", ""], // 5 (empty sort key)
  ];
  const noQuery = { query: "", hasHeader: true };

  it("returns source order when there is no sort and no query", () => {
    expect(viewRowIndices(rows, { ...noQuery, sort: null })).toEqual([0, 1, 2, 3, 4, 5]);
  });

  it("sorts the body ascending, leaving the header pinned at index 0", () => {
    const view = viewRowIndices(rows, { ...noQuery, sort: { col: 1, dir: "asc" } });
    expect(view[0]).toBe(0);
    expect(view.slice(1)).toEqual([2, 3, 1, 4, 5]);
  });

  it("sorts descending, and still keeps empties last", () => {
    const view = viewRowIndices(rows, { ...noQuery, sort: { col: 1, dir: "desc" } });
    expect(view[0]).toBe(0);
    expect(view.slice(1)).toEqual([4, 1, 3, 2, 5]);
  });

  it("sorts ties in source order (stable), so an edit is not silently reordered", () => {
    const names = viewRowIndices(rows, { ...noQuery, sort: { col: 0, dir: "asc" } });
    // Three "Ada" rows: 1, 2, 5 — the order they appear in the file.
    const adas = names.filter((i) => rows[i]![0] === "Ada");
    expect(adas).toEqual([1, 2, 5]);
  });

  it("sorts every row when there is no header row", () => {
    const body = [["b"], ["a"], ["c"]];
    const view = viewRowIndices(body, { hasHeader: false, query: "", sort: { col: 0, dir: "asc" } });
    expect(view.map((i) => body[i]![0])).toEqual(["a", "b", "c"]);
  });

  it("treats row 0 as data when hasHeader is set on an empty grid", () => {
    expect(viewRowIndices([], { ...noQuery, sort: { col: 0, dir: "asc" } })).toEqual([]);
  });

  it("clamps a sort column beyond the grid instead of throwing", () => {
    // Every key is empty, so nothing reorders and no index is read out of bounds.
    const rows = [["a", "b"], ["c", "d"]];
    expect(() =>
      viewRowIndices(rows, { hasHeader: false, query: "", sort: { col: 9, dir: "asc" } }),
    ).not.toThrow();
    expect(
      viewRowIndices(rows, { hasHeader: false, query: "", sort: { col: 9, dir: "asc" } }),
    ).toEqual([0, 1]);
  });

  it("does not mutate the input rows", () => {
    const before = structuredClone(rows);
    viewRowIndices(rows, { ...noQuery, sort: { col: 0, dir: "desc" } });
    expect(rows).toEqual(before);
  });
});

describe("viewRowIndices — filtering", () => {
  const rows = [
    ["name", "city"],
    ["Ada", "London"],
    ["Grace", "New York"],
    ["Zoe", "LONDON"],
  ];
  const noSort = { hasHeader: true, sort: null };

  it("matches a substring of ANY cell, case-insensitively", () => {
    expect(viewRowIndices(rows, { ...noSort, query: "london" })).toEqual([0, 1, 3]);
    expect(viewRowIndices(rows, { ...noSort, query: "New" })).toEqual([0, 2]);
    expect(viewRowIndices(rows, { ...noSort, query: "ada" })).toEqual([0, 1]);
  });

  it("keeps the header row visible even when no body row matches", () => {
    // A grid showing only its header is still legible; hiding the header is not.
    expect(viewRowIndices(rows, { ...noSort, query: "zzz" })).toEqual([0]);
  });

  it("sorts and filters together, with the header still pinned", () => {
    // "london" keeps rows 1 (Ada) and 3 (Zoe); ascending by name puts Ada first.
    const view = viewRowIndices(rows, {
      hasHeader: true,
      query: "london",
      sort: { col: 0, dir: "asc" },
    });
    expect(view).toEqual([0, 1, 3]);
    // The reverse order is what proves the sort actually ran.
    expect(
      viewRowIndices(rows, { hasHeader: true, query: "london", sort: { col: 0, dir: "desc" } }),
    ).toEqual([0, 3, 1]);
  });

  it("filters every row when hasHeader is false", () => {
    // No header row, so row 0 is data and is filtered like the rest: "b" has no "a".
    const body = [["a"], ["b"], ["ab"]];
    expect(viewRowIndices(body, { hasHeader: false, query: "a", sort: null })).toEqual([0, 2]);
    expect(viewRowIndices(body, { hasHeader: false, query: "", sort: null })).toEqual([0, 1, 2]);
  });
});

describe("nextSort / ariaSort", () => {
  it("cycles the same column ascending → descending → off", () => {
    expect(nextSort(null, 1)).toEqual({ col: 1, dir: "asc" });
    expect(nextSort({ col: 1, dir: "asc" }, 1)).toEqual({ col: 1, dir: "desc" });
    expect(nextSort({ col: 1, dir: "desc" }, 1)).toBeNull();
    expect(nextSort(null, 1)).toEqual({ col: 1, dir: "asc" });
  });

  it("always starts a NEW column ascending", () => {
    expect(nextSort({ col: 0, dir: "desc" }, 2)).toEqual({ col: 2, dir: "asc" });
  });

  it("maps sort state onto aria-sort for the header", () => {
    expect(ariaSort(null, 0)).toBe("none");
    expect(ariaSort({ col: 0, dir: "asc" }, 0)).toBe("ascending");
    expect(ariaSort({ col: 0, dir: "desc" }, 0)).toBe("descending");
    expect(ariaSort({ col: 1, dir: "asc" }, 0)).toBe("none");
  });
});