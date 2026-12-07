// xlsx.ts — the ONLY module in the app that touches exceljs, and the only way to
// read or write a binary .xlsx workbook.
//
// WHY THE DEPENDENCY IS BEHIND A DYNAMIC IMPORT. exceljs is roughly 900 kB minified
// and most Designer sessions never open a workbook. Reaching it through
// `await import("exceljs")` makes Vite emit its own chunk, so the entry bundle a
// user downloads on first paint does not grow. Every other reference to exceljs in
// the tree MUST be `import type` (types are erased, so they cost nothing) — a
// static value import anywhere would hoist the chunk back into the entry, and the
// lazy-load guard test in TableDesigner.test.tsx exists to catch exactly that.
//
// WHY IT IS MEMOIZED. Opening the second sheet, or exporting after an edit, would
// otherwise re-evaluate the library. `loadExcelJS` returns the same promise, so the
// library is evaluated once per page load and concurrent callers share the work.
//
// WHY VALUES ONLY. exceljs can carry formulas, styles, merges and images; this
// surface edits TEXT in a grid. On export a formula's cached result is written as a
// plain value and formatting is dropped, so the component says so in the UI rather
// than letting a user discover it. Numbers that look like numbers are written as
// numbers, so a numeric column stays numeric in Excel.

import type * as ExcelJS from "exceljs";

import { serializeDelimited, type Delimiter } from "./csv";
import { normalizeRows, type TableSheet } from "./table";

let loader: Promise<typeof ExcelJS> | null = null;

/**
 * loadExcelJS — the library itself, loaded on first use and reused afterwards.
 *
 * The interop dance is not paranoia: exceljs ships CJS (`main: ./excel.js`) with an
 * ESM browser field, and depending on the bundler the namespace either IS the
 * module or wraps it in `default`. Both shapes are accepted here so the call sites
 * never have to care.
 */
export function loadExcelJS(): Promise<typeof ExcelJS> {
  if (!loader) {
    loader = import("exceljs").then((mod) => {
      const candidate: unknown = mod;
      // A CJS module reached through an ESM import has its exports under `default`.
      if (
        candidate &&
        typeof candidate === "object" &&
        "default" in candidate &&
        typeof (candidate as { default: unknown }).default === "object"
      ) {
        return (candidate as { default: typeof ExcelJS }).default;
      }
      return mod as typeof ExcelJS;
    });
  }
  return loader;
}

/** True when a whole row is empty — used to drop the padding rows Excel writes. */
function rowIsEmpty(row: readonly string[]): boolean {
  return row.every((cell) => cell.trim() === "");
}

/**
 * cellToString — flatten one cell value to display text.
 *
 * Every branch here is a cell shape a real workbook contains: a formula (we take
 * its CACHED result, because recomputing is not this surface's job), a hyperlink
 * (the label, not the URL), rich text runs (concatenated), an error value (its
 * code), a date (a date-only cell must not read as `2024-01-01T00:00:00.000Z`),
 * and boolean. Anything unrecognized is `""` — an unknown shape is not worth a
 * crash in a grid cell.
 */
export function cellToString(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  if (value instanceof Date) {
    // A midnight UTC date is a DATE, not a timestamp: show the date part.
    const iso = value.toISOString();
    return iso.endsWith("T00:00:00.000Z") ? iso.slice(0, 10) : iso;
  }
  if (typeof value !== "object") return "";

  const obj = value as Record<string, unknown>;
  // Formula results: `result` may itself be any cell shape, so recurse.
  if ("formula" in obj || "sharedFormula" in obj) return cellToString(obj["result"]);
  const rich = obj["richText"];
  if (Array.isArray(rich)) {
    return rich
      .map((run) => {
        const text = (run as { text?: unknown } | null)?.text;
        return typeof text === "string" ? text : "";
      })
      .join("");
  }
  if (typeof obj["text"] === "string") return obj["text"];
  if (typeof obj["error"] === "string") return obj["error"];
  // exceljs Date objects arrive as `Date`; a hyperlinked/rich object we do not
  // recognize stays empty rather than printing "[object Object]".
  return "";
}

/** The sheet name Excel will accept, falling back to `Sheet{n}` when it will not. */
function safeSheetName(name: string, index: number): string {
  const fallback = `Sheet${index + 1}`;
  // Excel's rules: 1–31 characters, none of [ ] : * ? / \, and never blank.
  const cleaned = name.replace(/[\[\]:*?/\\]/g, "").slice(0, 31).trim();
  return cleaned === "" ? fallback : cleaned;
}

/**
 * looksNumeric — whether a cell should be WRITTEN as a number.
 *
 * Deliberately narrow: an optional sign, digits, an optional fraction, an optional
 * exponent. `1e5`, `-2` and `3.14` are numbers; `1,000`, `007`, `NaN` and `12abc`
 * are text. The leading-zero case is the one that matters: turning a zip code, a
 * part number or an employee ID into a number destroys information the user can
 * never recover, and no amount of numeric tidiness is worth that.
 */
function looksNumeric(text: string): boolean {
  const trimmed = text.trim();
  if (trimmed === "") return false;
  // A leading zero means a CODE, not a number: "007" written as 7 is data the user
  // cannot get back. `0` and `0.5` are ordinary numbers and still qualify.
  if (/^-?0\d/.test(trimmed)) return false;
  return /^-?\d+(\.\d+)?([eE][+-]?\d+)?$/.test(trimmed);
}

/** The value written for one cell, under the values-only rule above. */
function toCellValue(text: string): string | number {
  const trimmed = text.trim();
  if (trimmed !== "" && looksNumeric(trimmed)) return Number(trimmed);
  return text;
}

/**
 * readXlsx — every worksheet of a workbook, in tab order, as grids of text.
 *
 * A workbook with no worksheets yields one empty `Sheet1`: a Designer with no grid
 * to show is a Designer the user cannot type into, and an empty grid they can.
 * A file that is not a workbook at all (a CSV renamed, a truncated download) throws
 * with a sentence a user can act on, keeping the underlying cause for the console.
 */
export async function readXlsx(bytes: Uint8Array): Promise<TableSheet[]> {
  const ExcelJSMod = await loadExcelJS();
  const workbook = new ExcelJSMod.Workbook();
  // exceljs wants an ArrayBuffer. The slice is NOT optional: `bytes.buffer` may be
  // a larger pool than `bytes` (a view into it), and handing the pool over reads
  // unrelated bytes as part of the zip.
  const buffer = bytes.buffer.slice(
    bytes.byteOffset,
    bytes.byteOffset + bytes.byteLength,
  ) as ArrayBuffer;

  try {
    await workbook.xlsx.load(buffer);
  } catch (cause) {
    throw new Error("This file is not a readable .xlsx workbook.", { cause });
  }

  const sheets: TableSheet[] = workbook.worksheets.map((ws, index) => {
    const rowCount = ws.rowCount;
    const width = Math.max(ws.columnCount, ws.actualColumnCount, 0);
    const rows: string[][] = [];
    for (let r = 1; r <= rowCount; r++) {
      const row = ws.getRow(r);
      const cells: string[] = [];
      for (let c = 1; c <= width; c++) cells.push(cellToString(row.getCell(c).value));
      rows.push(cells);
    }
    const normalized = normalizeRows(rows);
    // Excel records the sheet's USED range, so a sheet with one stray formatted cell
    // 200 rows down would otherwise render 200 blank rows. Trailing blanks go.
    while (normalized.length > 0 && rowIsEmpty(normalized[normalized.length - 1]!)) {
      normalized.pop();
    }
    return { name: ws.name || `Sheet${index + 1}`, rows: normalized };
  });

  return sheets.length > 0 ? sheets : [{ name: "Sheet1", rows: [] }];
}

/**
 * writeXlsx — the grids back into workbook bytes.
 *
 * Sheet names are sanitized because Excel rejects the illegal ones and a workbook
 * that will not open is worse than a renamed sheet. Duplicates are left alone: the
 * component's own sheets are unique in practice, and Excel repairs a renamed
 * duplicate on open.
 */
export async function writeXlsx(sheets: readonly TableSheet[]): Promise<Uint8Array> {
  const ExcelJSMod = await loadExcelJS();
  const workbook = new ExcelJSMod.Workbook();
  sheets.forEach((sheet, index) => {
    const ws = workbook.addWorksheet(safeSheetName(sheet.name, index));
    for (const row of sheet.rows) {
      // exceljs skips a wholly-empty `addRow` silently in some versions; writing an
      // explicit blank row keeps a deliberate blank line in the grid.
      ws.addRow(row.map((cell) => toCellValue(cell)));
    }
  });
  const buf = await workbook.xlsx.writeBuffer();
  return new Uint8Array(buf as ArrayBuffer);
}

export type TableFormat = "csv" | "tsv" | "xlsx";

export interface EncodeOptions {
  /** csv/tsv line ending; defaults to RFC-4180 CRLF. */
  eol?: "\r\n" | "\n";
  /** csv/tsv: append a final record separator; defaults to true. */
  trailingNewline?: boolean;
}

/**
 * encodeTable — the single encoding entry point for the Designer's Save and Export.
 *
 * It lives here rather than in the component so the wiring task (Task 5) can save a
 * workbook WITHOUT importing exceljs itself, and so both paths agree on what "the
 * current content" means. csv and tsv share one sheet by construction — a delimited
 * file has one table — so only `sheets[0]` is written.
 */
export async function encodeTable(
  format: TableFormat,
  sheets: readonly TableSheet[],
  opts: EncodeOptions = {},
): Promise<Uint8Array> {
  if (format === "xlsx") return writeXlsx(sheets);
  const delimiter: Delimiter = format === "tsv" ? "\t" : ",";
  const text = serializeDelimited(sheets[0]?.rows ?? [], delimiter, {
    eol: opts.eol,
    trailingNewline: opts.trailingNewline,
  });
  return new TextEncoder().encode(text);
}