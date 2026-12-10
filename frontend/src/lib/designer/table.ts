// table.ts — the grid MODEL behind the tabular Designer surface: the mutations,
// the sort/filter view, and the column labels. Pure data, zero DOM, zero deps.
//
// WHY THE MODEL IS NOT IN THE COMPONENT. Every edge here (which row a delete
// removes, whether a sort is stable, where an out-of-range edit lands) is a
// decision about ARRAYS, and arrays are testable without a DOM. The component's
// job is then only to turn a click into a call and a row index into a `<tr>`.
//
// SORT AND FILTER ARE VIEWS, NOT MUTATIONS. `viewRowIndices` returns SOURCE row
// indices in display order; nothing here rewrites `rows`. That is deliberate:
// clicking a column header must never silently reorder the file a user has not
// saved, and an edit made while filtered has to land on the right source row.
//
// THREE-CLIENT CHECK. Web-SPA surface, inherited by the desktop wrapper; the TUI
// has no Designer, so there is deliberately no TUI analogue.

/** One workbook sheet: a name and a rectangular-enough grid of cell text. */
export interface TableSheet {
  name: string;
  rows: string[][];
}

export type SortDir = "asc" | "desc";

/** The active sort: one column and a direction. `null` means source order. */
export interface SortState {
  col: number;
  dir: SortDir;
}

/**
 * MAX_RENDERED_ROWS — how many BODY rows the grid renders before it says so.
 *
 * A 200k-row CSV would freeze the tab, and this surface is not virtualized (the
 * Designer's other surfaces are not either). The cap keeps the file openable and
 * tells the user how to narrow it, which is the honest trade until someone needs
 * virtualization.
 */
export const MAX_RENDERED_ROWS = 1000;

/**
 * columnLabel — the spreadsheet-style name of a column index.
 *
 * Base-26 but WITHOUT a zero digit: 0 → A … 25 → Z, 26 → AA, 701 → ZZ, 702 → AAA.
 * The usual off-by-one (treating 0 as "AA") is why the loop treats every position
 * but the leading one as 1-based.
 */
export function columnLabel(index: number): string {
  if (!Number.isFinite(index) || index < 0) return "";
  let n = Math.trunc(index);
  let out = "";
  while (n >= 0) {
    // Every position after the first must map to A..Z with a carry, because there
    // is no "0" digit: ...Z → AA, ...ZZ → AAA.
    out = String.fromCharCode(65 + (n % 26)) + out;
    n = Math.floor(n / 26) - 1;
  }
  return out;
}

/** columnCount — the widest row, i.e. how many columns the grid has. */
export function columnCount(rows: readonly (readonly string[])[]): number {
  let max = 0;
  for (const row of rows) if (row.length > max) max = row.length;
  return max;
}

/**
 * normalizeRows — pad every row out to `columnCount` so the grid is rectangular.
 *
 * The parser deliberately returns ragged rows (a short line is a short line in the
 * source file); the model needs a rectangle to address `cell(r, c)`.
 */
export function normalizeRows(rows: readonly (readonly string[])[]): string[][] {
  const width = columnCount(rows);
  return rows.map((row) =>
    row.length === width
      ? [...row]
      : [...row, ...Array<string>(width - row.length).fill("")],
  );
}

/**
 * setCell — the value at (r, c), growing the grid when the coordinates are beyond it.
 *
 * Growing matters: with "Header row" off and an empty file, the first edit is at
 * (0, 0) of a `[]` grid. Out-of-range coordinates CLAMP rather than throw, so a
 * click on a stale index cannot crash the surface.
 */
export function setCell(
  rows: readonly string[][],
  r: number,
  c: number,
  value: string,
): string[][] {
  const next = normalizeRows(rows);
  if (r < 0 || c < 0) return next;
  while (next.length <= r) next.push(Array<string>(columnCount(next) || 1).fill(""));
  const width = columnCount(next);
  if (c >= width) {
    const target = c + 1;
    for (const row of next) {
      while (row.length < target) row.push("");
    }
  }
  next[r]![c] = value;
  return next;
}

/** insertRow — a blank row of the current width, inserted at `at` (clamped, default append). */
export function insertRow(
  rows: readonly string[][],
  at: number = rows.length,
): string[][] {
  const next = normalizeRows(rows);
  const width = Math.max(columnCount(next), 1);
  const blank = Array<string>(width).fill("");
  const index = Math.min(Math.max(Math.trunc(at) || 0, 0), next.length);
  next.splice(index, 0, blank);
  return next;
}

/** deleteRow — drop the row at `at`. Out of range is a no-op. */
export function deleteRow(rows: readonly string[][], at: number): string[][] {
  const next = normalizeRows(rows);
  if (at < 0 || at >= next.length) return next;
  next.splice(at, 1);
  return next;
}

/**
 * insertColumn — a blank column at `at`, widening every row.
 *
 * `[]` (no rows at all) becomes `[[""]]`: a column needs somewhere to live, and a
 * table the user can type into is more useful than an invisible one.
 */
export function insertColumn(
  rows: readonly string[][],
  at: number = columnCount(rows),
): string[][] {
  if (rows.length === 0) return [[""]];
  const next = normalizeRows(rows);
  const width = columnCount(next);
  const index = Math.min(Math.max(Math.trunc(at) || 0, 0), width);
  for (const row of next) row.splice(index, 0, "");
  return next;
}

/**
 * deleteColumn — drop the column at `at`.
 *
 * Deleting the LAST column leaves rows of length 0 rather than `[]` rows: the
 * grid still has a row per record, and `columnCount` correctly reports 0.
 */
export function deleteColumn(rows: readonly string[][], at: number): string[][] {
  const next = normalizeRows(rows);
  if (at < 0 || at >= columnCount(next)) return next;
  for (const row of next) row.splice(at, 1);
  return next;
}

/**
 * compareCells — the ordering inside one column.
 *
 * Numbers sort numerically when BOTH sides parse as finite numbers, so 10 comes
 * after 9 (lexically it comes before). Otherwise the comparison is a base-
 * sensitivity locale compare, which is what a reader expects of names. Callers
 * handle empties-last; this function only orders two non-empty values.
 */
export function compareCells(a: string, b: string): number {
  const na = a.trim();
  const nb = b.trim();
  if (na !== "" && nb !== "") {
    const parsedA = Number(na);
    const parsedB = Number(nb);
    if (Number.isFinite(parsedA) && Number.isFinite(parsedB)) {
      if (parsedA !== parsedB) return parsedA < parsedB ? -1 : 1;
      return 0;
    }
  }
  return a.localeCompare(b, undefined, { numeric: true, sensitivity: "base" });
}

export interface ViewOptions {
  /** When true, source row 0 is the header and is neither sorted nor filtered. */
  hasHeader: boolean;
  /** Case-insensitive substring match over every cell of a body row. */
  query: string;
  /** The active sort, or null for source order. */
  sort: SortState | null;
}

/** True when a row's cells match the query (every cell is searched). */
function matchesQuery(row: readonly string[], query: string): boolean {
  if (query === "") return true;
  const needle = query.toLowerCase();
  return row.some((cell) => cell.toLowerCase().includes(needle));
}

/**
 * viewRowIndices — the SOURCE row indices to render, in display order.
 *
 * Order of operations is load-bearing: the header row (row 0) is emitted first and
 * never filtered or sorted, then the body rows are filtered, then stably sorted.
 * `sort` uses `Array#sort` on a fresh index array, which is stable in every
 * runtime this ships to, so ties keep source order.
 */
export function viewRowIndices(
  rows: readonly string[][],
  opts: ViewOptions,
): number[] {
  const hasHeader = opts.hasHeader && rows.length > 0;
  const indices: number[] = [];
  if (hasHeader) indices.push(0);

  const body: number[] = [];
  for (let i = hasHeader ? 1 : 0; i < rows.length; i++) {
    if (matchesQuery(rows[i]!, opts.query)) body.push(i);
  }

  const sort = opts.sort;
  if (sort) {
    // Empties sink to the bottom in BOTH directions: "no data" is not "sorts
    // first", and reversing a column must not put the blanks on top.
    const empties: number[] = [];
    const nonEmpty: number[] = [];
    for (const i of body) {
      const cell = rows[i]?.[sort.col] ?? "";
      if (cell.trim() === "") empties.push(i);
      else nonEmpty.push(i);
    }
    nonEmpty.sort((a, b) => {
      const ca = rows[a]?.[sort.col] ?? "";
      const cb = rows[b]?.[sort.col] ?? "";
      const cmp = compareCells(ca, cb);
      return sort.dir === "asc" ? cmp : -cmp;
    });
    body.length = 0;
    body.push(...nonEmpty, ...empties);
  }

  indices.push(...body);
  return indices;
}

/**
 * nextSort — the sort state after clicking a column header.
 *
 * The same column cycles ascending → descending → off (back to source order);
 * clicking a DIFFERENT column always starts ascending, because a descending sort
 * on a column the user has never sorted is never what they meant.
 */
export function nextSort(current: SortState | null, col: number): SortState | null {
  if (current && current.col === col) {
    if (current.dir === "asc") return { col, dir: "desc" };
    return null;
  }
  return { col, dir: "asc" };
}

/**
 * ariaSort — the `aria-sort` value for a column header.
 * Kept here so the component and its tests agree on the spelling.
 */
export function ariaSort(sort: SortState | null, col: number): "ascending" | "descending" | "none" {
  if (!sort || sort.col !== col) return "none";
  return sort.dir === "asc" ? "ascending" : "descending";
}