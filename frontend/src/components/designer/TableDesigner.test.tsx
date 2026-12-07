// @vitest-environment jsdom
// TableDesigner.test.tsx — the spreadsheet grid, tested through the same controlled-
// component contract the app uses: a parent feeds `source`, the surface emits the
// re-serialized text on every edit.
//
// WHY THE ASSERTIONS ARE ON EMITTED TEXT AND NOT ON DOM STATE. The emitted CSV *is*
// the deliverable — it is what gets saved. A test that only checked "the cell now
// shows X" would pass while the serialization dropped a quote or rewrote the file's
// line endings. So each edit case drives a real interaction and then compares the
// last `onChange` string.
//
// WHY XLSX USES THE REAL LIBRARY. The acceptance criterion asks for `.xlsx`
// rendering and export; mocking exceljs would prove nothing about the workbook. The
// cost is one slow dynamic import per suite, which is why the xlsx cases carry an
// explicit timeout.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { readFileSync, readdirSync } from "node:fs";
import { relative, resolve, sep } from "node:path";

import { TableDesigner, tableFormatForPath } from "./TableDesigner";
import { readXlsx, writeXlsx, type TableFormat } from "@/lib/designer/xlsx";
import type { TableSheet } from "@/lib/designer/table";

afterEach(cleanup);

/** The first dynamic import of exceljs parses a ~900 kB library on a cold cache. */
const SLOW = { timeout: 30000 } as const;

const PEOPLE = "name,score\nAda,30\nGrace,10\nZoe,9\n";

/**
 * Harness — the controlled wiring the DesignerCanvas will use: `onChange` feeds
 * straight back into `source`, so a bug that emits text which does not re-parse
 * (a lost quote, a mangled newline) shows up as the grid losing the edit.
 */
function Harness({
  format,
  initial,
  onChange,
  onExport,
  bytes,
}: {
  format: TableFormat;
  initial?: string;
  onChange?: (text: string) => void;
  onExport?: (bytes: Uint8Array, format: TableFormat) => void;
  bytes?: Uint8Array;
}) {
  const [source, setSource] = useState(initial ?? "");
  return (
    <TableDesigner
      format={format}
      source={source}
      bytes={bytes}
      onChange={(text) => {
        setSource(text);
        onChange?.(text);
      }}
      onExport={onExport}
    />
  );
}

/**
 * The values of one column IN DOM ORDER — the order the user actually sees.
 *
 * This matters because sort and filter are views: the source rows keep their own
 * test ids wherever they move to, so reading `table-cell-1-1` would always return the
 * same record and a broken sort would look like a passing one.
 */
function visibleColumn(col: number): (string | null)[] {
  const grid = screen.getByTestId("table-grid");
  const rows: HTMLTableRowElement[] = Array.from(
    grid.querySelectorAll<HTMLTableRowElement>("tbody tr"),
  );
  return rows.map((tr) => {
    const anyCell = tr.querySelector("[data-testid^='table-cell-']")!;
    const sourceRow = anyCell.getAttribute("data-testid")!.slice("table-cell-".length).split("-")[0];
    return within(tr).getByTestId(`table-cell-${sourceRow}-${col}`).textContent;
  });
}

describe("tableFormatForPath", () => {
  it("maps the three supported extensions and rejects everything else", () => {
    expect(tableFormatForPath("data/people.csv")).toBe("csv");
    expect(tableFormatForPath("data/people.CSV")).toBe("csv");
    expect(tableFormatForPath("data/people.tsv")).toBe("tsv");
    expect(tableFormatForPath("data/people.xlsx")).toBe("xlsx");
    expect(tableFormatForPath("data/people.txt")).toBeNull();
    expect(tableFormatForPath("data/people")).toBeNull();
    expect(tableFormatForPath("data/x.csv?raw=1")).toBe("csv");
  });
});

describe("CSV rendering and inline editing", () => {
  it("renders the header and body cells, and counts the body rows", () => {
    render(<Harness format="csv" initial={PEOPLE} />);
    expect(screen.getByTestId("table-designer").dataset.format).toBe("csv");
    expect(screen.getByTestId("table-cell-0-0").textContent).toBe("name");
    expect(screen.getByTestId("table-cell-1-0").textContent).toBe("Ada");
    expect(screen.getByTestId("table-cell-2-1").textContent).toBe("10");
    // Four rows total, one of them the header: three DATA rows.
    expect(screen.getByTestId("table-row-count").textContent).toBe("3 rows");
    // The header row is marked so a reader can tell it apart from data.
    expect(screen.getByTestId("table-cell-0-0").closest("tr")!.dataset.header).toBe("true");
  });

  it("edits a cell inline and emits CSV that QUOTES the field and keeps the LF", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);

    fireEvent.doubleClick(screen.getByTestId("table-cell-1-1"));
    const input = screen.getByTestId("table-cell-input");
    expect(input.getAttribute("aria-label")).toBe("Cell B2");
    fireEvent.change(input, { target: { value: "x, y" } });
    fireEvent.keyDown(input, { key: "Enter" });

    // The comma forces quoting (an unquoted `x, y` would read as two fields), and the
    // file's own LF endings are preserved.
    expect(onChange).toHaveBeenLastCalledWith('name,score\nAda,"x, y"\nGrace,10\nZoe,9\n');
    expect(screen.getByTestId("table-cell-1-1").textContent).toBe("x, y");
  });

  it("keeps CRLF endings and the trailing newline of a CRLF file", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={"name,score\r\nAda,30\r\n"} onChange={onChange} />);
    fireEvent.doubleClick(screen.getByTestId("table-cell-0-1"));
    const input = screen.getByTestId("table-cell-input");
    fireEvent.change(input, { target: { value: "points" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenLastCalledWith("name,points\r\nAda,30\r\n");
  });

  it("Escape cancels an edit without emitting anything", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);
    fireEvent.doubleClick(screen.getByTestId("table-cell-1-1"));
    const input = screen.getByTestId("table-cell-input");
    fireEvent.change(input, { target: { value: "discarded" } });
    fireEvent.keyDown(input, { key: "Escape" });

    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByTestId("table-cell-1-1").textContent).toBe("30");
    expect(screen.queryByTestId("table-cell-input")).toBeNull();
  });

  it("blurring an editor commits it exactly once", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);
    fireEvent.doubleClick(screen.getByTestId("table-cell-1-0"));
    const input = screen.getByTestId("table-cell-input");
    fireEvent.change(input, { target: { value: "Ada L" } });
    fireEvent.blur(input);
    // Blur and any follow-up key must not write twice.
    expect(onChange).toHaveBeenCalledTimes(1);
    expect(onChange.mock.calls[0]![0]).toContain("Ada L,30");
  });

  it("a character typed on a focused cell opens the editor seeded with it", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);
    fireEvent.keyDown(screen.getByTestId("table-cell-1-0"), { key: "x" });
    // The spreadsheet idiom: typing replaces the cell, and the character is already
    // in the editor so the user does not type it twice.
    const input = screen.getByTestId("table-cell-input");
    expect(input.getAttribute("value")).toBe("x");
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenLastCalledWith("name,score\nx,30\nGrace,10\nZoe,9\n");
  });

  it("clears a cell with Delete", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);
    fireEvent.keyDown(screen.getByTestId("table-cell-1-0"), { key: "Delete" });
    expect(onChange).toHaveBeenLastCalledWith("name,score\n,30\nGrace,10\nZoe,9\n");
  });

  it("an unchanged edit emits nothing", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);
    fireEvent.doubleClick(screen.getByTestId("table-cell-1-0"));
    const input = screen.getByTestId("table-cell-input");
    expect(input.getAttribute("value")).toBe("Ada");
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).not.toHaveBeenCalled();
  });
});

describe("row and column mutation", () => {
  it("adds a row and a column, widening every record", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);

    fireEvent.click(screen.getByTestId("table-add-row"));
    expect(onChange).toHaveBeenLastCalledWith("name,score\nAda,30\nGrace,10\nZoe,9\n,\n");
    expect(screen.getByTestId("table-cell-4-0").textContent).toBe("");

    fireEvent.click(screen.getByTestId("table-add-column"));
    // A new column is appended to EVERY row, header included — the blank row already
    // added above becomes three empty fields (`,,`).
    expect(onChange).toHaveBeenLastCalledWith(
      "name,score,\nAda,30,\nGrace,10,\nZoe,9,\n,,\n",
    );
    expect(screen.getByTestId("table-cell-0-2").textContent).toBe("");
    expect(screen.getByTestId("table-column-header-2")).toBeTruthy();
  });

  it("deletes a row by its aria-label, and a column by its letter", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);

    // "Delete row 2" is the FIRST DATA row (row 1 in the grid's 1-based numbering).
    fireEvent.click(screen.getByRole("button", { name: "Delete row 2" }));
    expect(onChange).toHaveBeenLastCalledWith("name,score\nGrace,10\nZoe,9\n");

    fireEvent.click(screen.getByRole("button", { name: "Delete column B" }));
    expect(onChange).toHaveBeenLastCalledWith("name\nGrace\nZoe\n");
    expect(screen.queryByTestId("table-cell-0-1")).toBeNull();
  });

  it("starts an empty file with a usable grid the user can type into", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial="" onChange={onChange} />);
    // Nothing parsed, so the surface invites the first row rather than showing a
    // dead grid.
    fireEvent.click(screen.getByTestId("table-add-row"));
    expect(screen.getByTestId("table-cell-0-0").textContent).toBe("");
    fireEvent.keyDown(screen.getByTestId("table-cell-0-0"), { key: "Enter" });
    const input = screen.getByTestId("table-cell-input");
    fireEvent.change(input, { target: { value: "a,b" } });
    fireEvent.keyDown(input, { key: "Enter" });
    // The comma the user typed is DATA, so it comes back quoted. There was no source
    // text to copy a line ending from, so the RFC-4180 default (CRLF) applies.
    expect(onChange).toHaveBeenLastCalledWith('"a,b"\r\n');
  });
});

describe("sorting", () => {
  it("cycles asc → desc → off, numerically, without touching the file", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);
    const scores = () => visibleColumn(1);

    // Source order, header first: Ada 30, Grace 10, Zoe 9.
    expect(scores()).toEqual(["score", "30", "10", "9"]);

    fireEvent.click(screen.getByRole("button", { name: "Sort by column B" }));
    // Numeric, so 9 comes before 10 — lexical order would give "10","9".
    expect(scores()).toEqual(["score", "9", "10", "30"]);
    expect(screen.getByTestId("table-column-header-1").getAttribute("aria-sort")).toBe("ascending");

    fireEvent.click(screen.getByRole("button", { name: "Sort by column B" }));
    expect(scores()).toEqual(["score", "30", "10", "9"]);
    expect(screen.getByTestId("table-column-header-1").getAttribute("aria-sort")).toBe("descending");

    // Third click clears the sort, back to source order — asserted by NAME too, since
    // descending and unsorted can show the same score column.
    fireEvent.click(screen.getByRole("button", { name: "Sort by column B" }));
    expect(visibleColumn(0)).toEqual(["name", "Ada", "Grace", "Zoe"]);
    expect(screen.getByTestId("table-column-header-1").getAttribute("aria-sort")).toBe("none");

    // Sorting is a VIEW: the file must not be rewritten by a header click.
    expect(onChange).not.toHaveBeenCalled();
  });

  it("keeps the header row pinned at the top while sorted", () => {
    render(<Harness format="csv" initial={PEOPLE} />);
    fireEvent.click(screen.getByRole("button", { name: "Sort by column B" }));
    const firstRow = screen
      .getByTestId("table-grid")
      .querySelector<HTMLTableRowElement>("tbody tr")!;
    expect(firstRow.dataset.header).toBe("true");
    expect(within(firstRow).getByTestId("table-cell-0-0").textContent).toBe("name");
  });

  it("counts the header row out of the row count", () => {
    render(<Harness format="csv" initial={PEOPLE} />);
    fireEvent.click(screen.getByTestId("table-header-toggle"));
    // With the toggle off every row is data, so the count is all four.
    expect(screen.getByTestId("table-row-count").textContent).toBe("4 rows");
  });
});

describe("filtering", () => {
  it("shows only matching rows, reports the count, and edits the right source row", () => {
    const onChange = vi.fn();
    render(<Harness format="csv" initial={PEOPLE} onChange={onChange} />);

    fireEvent.change(screen.getByTestId("table-filter"), { target: { value: "grace" } });
    expect(screen.getByTestId("table-row-count").textContent).toBe("1 of 3 rows");
    expect(screen.getByTestId("table-cell-2-0").textContent).toBe("Grace");
    expect(screen.queryByTestId("table-cell-1-0")).toBeNull();

    // The filter matched case-insensitively; the edit still lands on SOURCE row 2.
    fireEvent.doubleClick(screen.getByTestId("table-cell-2-1"));
    const input = screen.getByTestId("table-cell-input");
    fireEvent.change(input, { target: { value: "100" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenLastCalledWith("name,score\nAda,30\nGrace,100\nZoe,9\n");
  });

  it("keeps the header visible and shows zero rows when nothing matches", () => {
    render(<Harness format="csv" initial={PEOPLE} />);
    fireEvent.change(screen.getByTestId("table-filter"), { target: { value: "nobody" } });
    expect(screen.getByTestId("table-cell-0-0").textContent).toBe("name");
    expect(screen.queryByTestId("table-cell-1-0")).toBeNull();
    expect(screen.getByTestId("table-row-count").textContent).toBe("0 of 3 rows");
  });
});

describe("TSV", () => {
  it("parses tabs and emits tab-delimited text with commas left alone", () => {
    const onChange = vi.fn();
    render(<Harness format="tsv" initial={"first\tlast\nAda\tSmith\n"} onChange={onChange} />);
    expect(screen.getByTestId("table-cell-1-0").textContent).toBe("Ada");
    expect(screen.getByTestId("table-cell-1-1").textContent).toBe("Smith");

    fireEvent.doubleClick(screen.getByTestId("table-cell-1-1"));
    const input = screen.getByTestId("table-cell-input");
    // A comma is ordinary text in a TSV, so it must NOT be quoted.
    fireEvent.change(input, { target: { value: "Smith, Ada" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenLastCalledWith("first\tlast\nAda\tSmith, Ada\n");
  });
});
describe("multi-sheet .xlsx", SLOW, () => {
  /** A real two-sheet workbook, built with the library the surface itself uses. */
  async function workbook(): Promise<Uint8Array> {
    return writeXlsx([
      { name: "People", rows: [["name", "score"], ["Ada", "30"], ["Zoe", "9"]] },
      { name: "Cities", rows: [["city"], ["London"], ["New York"]] },
    ]);
  }

  it("renders one tab per worksheet and shows the active sheet's cells", async () => {
    render(<Harness format="xlsx" bytes={await workbook()} />);
    // The workbook is read from bytes asynchronously, so the first paint is the
    // loading state; every assertion waits for the grid.
    await screen.findByTestId("table-cell-1-0");
    const tabs = screen.getAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual(["People", "Cities"]);
    expect(tabs[0]!.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("table-cell-1-0").textContent).toBe("Ada");
    // The surface says what it will not keep, rather than letting the user find out.
    expect(screen.getByTestId("table-xlsx-notice").textContent).toMatch(/Values only/);
  });

  it("switches sheets on a tab click, showing that sheet's own grid", async () => {
    render(<Harness format="xlsx" bytes={await workbook()} />);
    await screen.findByRole("tab", { name: "Cities" });
    fireEvent.click(screen.getByRole("tab", { name: "Cities" }));
    expect(screen.getByRole("tab", { name: "Cities" }).getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("table-cell-0-0").textContent).toBe("city");
    expect(screen.getByTestId("table-cell-1-0").textContent).toBe("London");
    expect(screen.queryByTestId("table-cell-1-0")!.textContent).not.toBe("Ada");
    expect(screen.getByTestId("table-row-count").textContent).toBe("2 rows");
  });

  it("edits the active sheet and reports every sheet out", async () => {
    const onSheetsChange = vi.fn();
    render(
      <TableDesigner
        format="xlsx"
        bytes={await workbook()}
        onSheetsChange={onSheetsChange}
      />,
    );
    await screen.findByTestId("table-cell-2-1");
    fireEvent.doubleClick(screen.getByTestId("table-cell-2-1"));
    const input = screen.getByTestId("table-cell-input");
    fireEvent.change(input, { target: { value: "12" } });
    fireEvent.keyDown(input, { key: "Enter" });

    expect(onSheetsChange).toHaveBeenCalledTimes(1);
    const sheets = onSheetsChange.mock.calls[0]![0] as TableSheet[];
    expect(sheets.map((s) => s.name)).toEqual(["People", "Cities"]);
    expect(sheets[0]!.rows[2]).toEqual(["Zoe", "12"]);
    // The untouched sheet is passed through unchanged.
    expect(sheets[1]!.rows).toEqual([["city"], ["London"], ["New York"]]);
  });

  it("exports workbook bytes that read back as the edited workbook", async () => {
    const onExport = vi.fn();
    render(
      <TableDesigner
        format="xlsx"
        bytes={await workbook()}
        onExport={onExport}
      />,
    );
    await screen.findByTestId("table-export");
    fireEvent.click(screen.getByTestId("table-export"));
    // The button is async, so let the microtasks (exceljs writeBuffer) drain.
    await vi.waitFor(() => expect(onExport).toHaveBeenCalledTimes(1));

    const [bytes, format] = onExport.mock.calls[0]!;
    expect(format).toBe("xlsx");
    const back = await readXlsx(bytes as Uint8Array);
    expect(back.map((s) => s.name)).toEqual(["People", "Cities"]);
    // Row 0 is the header, row 1 Ada's record: both sheets came out whole.
    expect(back[0]!.rows[0]).toEqual(["name", "score"]);
    expect(back[0]!.rows[1]).toEqual(["Ada", "30"]);
    expect(back[1]!.rows).toEqual([["city"], ["London"], ["New York"]]);
  });

  it("surfaces a message a user can act on for bytes that are not a workbook", async () => {
    render(
      <Harness
        format="xlsx"
        bytes={new TextEncoder().encode("name,score\nAda,30\n")}
      />,
    );
    // The read is async, so the error lands a tick after the first paint.
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/not a readable \.xlsx workbook/);
  });
});

describe("csv export", () => {
  it("encodes the current grid as csv bytes the caller can save", async () => {
    const onExport = vi.fn();
    render(
      <Harness format="csv" initial={PEOPLE} onExport={onExport} />,
    );
    fireEvent.click(screen.getByTestId("table-export"));
    await vi.waitFor(() => expect(onExport).toHaveBeenCalledTimes(1));

    const [bytes, format] = onExport.mock.calls[0]!;
    expect(format).toBe("csv");
    // The file's own LF endings are what comes back out, not a forced CRLF.
    expect(new TextDecoder().decode(bytes as Uint8Array)).toBe(PEOPLE);
  });
});

describe("the .xlsx dependency stays out of the main bundle", () => {
  // WHY A SOURCE-LEVEL GUARD AND NOT A BUNDLER ASSERTION. The rule "exceljs is
  // reached only through a dynamic import in lib/designer/xlsx.ts" is what keeps a
  // ~900 kB library out of the first-paint bundle. A dist-size check can only fail at
  // build time and on an artifact a unit test cannot read; this one runs in `npm test`
  // and names the offending file, so the regression is caught before a build.
  //
  // It walks `src/` looking for any import of exceljs and requires exactly one, in
  // the bridge, in the `await import(...)` form. `import type` is allowed anywhere:
  // the compiler erases types, so it costs nothing at runtime.
  it("has exactly one dynamic import of exceljs, in lib/designer/xlsx.ts", () => {
    const srcDir = resolve(process.cwd(), "src");
    const walk = (dir: string): string[] =>
      readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
        const full = resolve(dir, entry.name);
        if (entry.isDirectory()) return walk(full);
        return /\.(ts|tsx)$/.test(entry.name) ? [full] : [];
      });

    const offenders: string[] = [];
    let dynamicImports = 0;
    for (const file of walk(srcDir)) {
      const isBridge = file.endsWith(`${sep}designer${sep}xlsx.ts`);
      for (const raw of readFileSync(file, "utf8").split("\n")) {
        // Strip comments first: this test file and the bridge both EXPLAIN the rule
        // in prose that quotes `import("exceljs")`, and scanning prose would make the
        // guard fail on its own documentation.
        const line = raw.replace(/\/\/.*$/, "");
        if (line.trim() === "" || /^\s*[*/]/.test(raw)) continue;
        if (!/["']exceljs["']/.test(line)) continue;
        // DYNAMIC call syntax `import("exceljs")` — the only form Vite splits into
        // its own chunk. A static `import ... from "exceljs"` never matches here and
        // lands in `offenders`, whichever file it is in.
        if (isBridge && /\bimport\(\s*["']exceljs["']\s*\)/.test(line)) {
          dynamicImports += 1;
          continue;
        }
        // `import type` is erased by the compiler and costs nothing at runtime, so it
        // is allowed anywhere — the bridge uses it to type the namespace.
        if (/import\s+type\b/.test(line)) continue;
        offenders.push(`${relative(process.cwd(), file)}: ${line.trim()}`);
      }
    }
    expect(offenders).toEqual([]);
    expect(dynamicImports).toBe(1);
  });
});


// ---- in-file search (AC3) ---------------------------------------------------

describe("TableDesigner — in-file search (AC3)", () => {
  // PEOPLE = "name,score\nAda,30\nGrace,10\nZoe,9\n". A case-insensitive "a"
  // matches three CELLS in the displayed grid: "name" (0,0), "Ada" (1,0),
  // "Grace" (2,0). The row filter is untouched, so all four rows stay visible.
  it("Ctrl+F on the grid opens the bar; typing counts matching cells", () => {
    render(<Harness format="csv" initial={PEOPLE} />);
    fireEvent.keyDown(screen.getByTestId("table-designer"), { key: "f", ctrlKey: true });
    expect(screen.getByTestId("find-in-file-bar")).toBeTruthy();
    fireEvent.change(screen.getByTestId("find-in-file-input"), { target: { value: "a" } });
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("1 / 3");
  });

  it("marks matching cells, and Enter moves the active cell selection", () => {
    render(<Harness format="csv" initial={PEOPLE} />);
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    const input = screen.getByTestId("find-in-file-input");
    fireEvent.change(input, { target: { value: "a" } });

    const matched = (id: string): HTMLElement => screen.getByTestId(`table-cell-${id}`);
    // The three matching cells are flagged; non-matching cells are not.
    expect(matched("0-0").dataset.findMatch).toBe("true");
    expect(matched("1-0").dataset.findMatch).toBe("true");
    expect(matched("2-0").dataset.findMatch).toBe("true");
    expect(matched("0-1").dataset.findMatch).toBeUndefined();
    expect(matched("3-0").dataset.findMatch).toBeUndefined();

    // First match active.
    expect(matched("0-0").dataset.findActive).toBe("true");

    // Enter -> next matching cell.
    fireEvent.keyDown(input, { key: "Enter" });
    expect(matched("0-0").dataset.findActive).toBeUndefined();
    expect(matched("1-0").dataset.findActive).toBe("true");

    // Wrap forward -> back to the first.
    fireEvent.keyDown(input, { key: "Enter" });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(matched("0-0").dataset.findActive).toBe("true");
  });

  it("the case toggle narrows the cell match set", () => {
    render(<Harness format="csv" initial={PEOPLE} />);
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    fireEvent.change(screen.getByTestId("find-in-file-input"), { target: { value: "a" } });
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("1 / 3");
    // Case-sensitive "a": only "Ada" and "name"... actually "name" and "Ada" both
    // contain lowercase a; "Grace" also has lowercase a. Use "A" (uppercase) to
    // isolate the single uppercase-A cell ("Ada").
    fireEvent.change(screen.getByTestId("find-in-file-input"), { target: { value: "A" } });
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("1 / 3");
    fireEvent.click(screen.getByTestId("find-in-file-case"));
    // Case-sensitive "A": only "Ada" (1,0) has an uppercase A.
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("1 / 1");
  });
});
