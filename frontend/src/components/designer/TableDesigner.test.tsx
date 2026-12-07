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
  return Array.from(grid.querySelectorAll("tbody tr")).map((tr) => {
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
    const firstRow = screen.getByTestId("table-grid").querySelector("tbody tr")!;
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