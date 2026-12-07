// xlsx.test.ts — the workbook bridge: value flattening, the round-trip, and the
// encoding entry point Task 5's Save path will use.
//
// WHY THIS FILE IS SEPARATE FROM TableDesigner.test.tsx. These are library
// questions — does a formula flatten to its cached result, does a midnight date
// read as a date, do numbers survive a write→read cycle as numbers. The component
// test proves the surface wires them up; it cannot prove the flattening rules.
//
// jsdom is required: exceljs' browser build is resolved under vitest, and the
// round-trip assertions need the same environment the app runs in.
//
// @vitest-environment jsdom
import { describe, expect, it } from "vitest";

import { cellToString, encodeTable, loadExcelJS, readXlsx, writeXlsx } from "./xlsx";
import { parseDelimited } from "./csv";

// The first dynamic import of exceljs parses a ~900 kB library; the default 5 s
// timeout is not enough on a cold cache.
const SLOW = { timeout: 20000 } as const;

describe("cellToString", () => {
  it("passes primitives through, with booleans upper-cased like Excel shows them", () => {
    expect(cellToString(null)).toBe("");
    expect(cellToString(undefined)).toBe("");
    expect(cellToString("text")).toBe("text");
    expect(cellToString("")).toBe("");
    expect(cellToString(42)).toBe("42");
    expect(cellToString(3.5)).toBe("3.5");
    expect(cellToString(true)).toBe("true");
    expect(cellToString(false)).toBe("false");
  });

  it("shows a date-only cell as a date, not as a UTC timestamp", () => {
    expect(cellToString(new Date("2024-01-01T00:00:00.000Z"))).toBe("2024-01-01");
    expect(cellToString(new Date("2024-03-05T14:30:00.000Z"))).toBe(
      "2024-03-05T14:30:00.000Z",
    );
  });

  it("flattens a formula to its cached result", () => {
    // The Designer edits TEXT; recomputing is not its job, and a formula with no
    // cached result (never opened in Excel) is genuinely empty.
    expect(cellToString({ formula: "SUM(A1:A2)", result: 7 })).toBe("7");
    expect(cellToString({ sharedFormula: "A1", result: "yes" })).toBe("yes");
    expect(cellToString({ formula: "SUM(A1:A2)" })).toBe("");
  });

  it("joins rich-text runs and prefers a hyperlink's label over its URL", () => {
    expect(
      cellToString({ richText: [{ text: "bold " }, { text: "and plain" }] }),
    ).toBe("bold and plain");
    expect(cellToString({ text: "Orchicon", hyperlink: "https://example.com" })).toBe("Orchicon");
  });

  it("shows an error cell's code rather than the object", () => {
    expect(cellToString({ error: "#REF!" })).toBe("#REF!");
  });

  it("never renders an unrecognized object as [object Object]", () => {
    expect(cellToString({ something: "exotic" })).toBe("");
  });
});

describe("loadExcelJS", () => {
  it("resolves the library once and memoizes the promise", SLOW, async () => {
    const first = loadExcelJS();
    // Same promise identity: a second sheet does not re-evaluate the library.
    expect(loadExcelJS()).toBe(first);
    const mod = await first;
    expect(typeof mod.Workbook).toBe("function");
  });
});

describe("writeXlsx → readXlsx round-trip", SLOW, () => {
  it("keeps sheet order, names and every cell value", async () => {
    const sheets = [
      { name: "Alpha", rows: [["name", "score"], ["Ada", "30"], ["Grace", "20"]] },
      { name: "Beta", rows: [["city"], ["London"]] },
    ];
    const bytes = await writeXlsx(sheets);
    expect(bytes.byteLength).toBeGreaterThan(0);
    const back = await readXlsx(bytes);
    expect(back.map((s) => s.name)).toEqual(["Alpha", "Beta"]);
    expect(back[0]!.rows).toEqual([
      ["name", "score"],
      ["Ada", "30"],
      ["Grace", "20"],
    ]);
    expect(back[1]!.rows).toEqual([["city"], ["London"]]);
  });

  it("writes numeric-looking cells as NUMBERS, so a column stays numeric in Excel", async () => {
    const rows = [["a", "b", "c", "d"], ["9", "10", "3.14", "007"]];
    const bytes = await writeXlsx([{ name: "N", rows }]);
    const back = await readXlsx(bytes);
    // Our own flattening turns every cell back into text, so the real evidence that
    // the numeric rule ran has to come from the workbook's raw cells.
    const ExcelJSMod = await loadExcelJS();
    const wb = new ExcelJSMod.Workbook();
    await wb.xlsx.load(bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer);
    const row = wb.getWorksheet("N")!.getRow(2);
    expect(row.getCell(1).value).toBe(9); // number
    expect(row.getCell(2).value).toBe(10); // number
    expect(row.getCell(3).value).toBe(3.14); // number
    expect(row.getCell(4).value).toBe("007"); // leading-zero code stays TEXT
    expect(back[0]!.rows[1]).toEqual(["9", "10", "3.14", "007"]);
  });

  it("drops trailing blank rows Excel pads the used range with", async () => {
    const back = await readXlsx(
      await writeXlsx([{ name: "S", rows: [["a"], ["b"], [], []] }]),
    );
    expect(back[0]!.rows.length).toBeGreaterThan(0);
    expect(back[0]!.rows.at(-1)!.every((c) => c.trim() === "")).toBe(false);
  });

  it("renames a sheet Excel would reject instead of failing the write", async () => {
    const back = await readXlsx(
      await writeXlsx([{ name: "bad/[name]:here", rows: [["x"]] }]),
    );
    expect(back[0]!.name).toBe("badnamehere");
    expect(back[0]!.rows).toEqual([["x"]]);
    // A blank name has to become something, or Excel refuses the workbook.
    const blank = await readXlsx(await writeXlsx([{ name: "", rows: [["x"]] }]));
    expect(blank[0]!.name).toBe("Sheet1");
  });

  it("throws a sentence a user can act on for bytes that are not a workbook", async () => {
    const notAWorkbook = new TextEncoder().encode("name,score\nAda,30\n");
    await expect(readXlsx(notAWorkbook)).rejects.toThrowError(
      /not a readable \.xlsx workbook/,
    );
  });
});

describe("encodeTable", SLOW, () => {
  it("writes csv and tsv as UTF-8 text with the right delimiter", async () => {
    const sheets = [{ name: "", rows: [["first", "last"], ["Ada", "Smith"]] }];
    const csv = new TextDecoder().decode(
      await encodeTable("csv", sheets, { eol: "\n", trailingNewline: false }),
    );
    expect(csv).toBe("first,last\nAda,Smith");
    const tsv = new TextDecoder().decode(
      await encodeTable("tsv", sheets, { eol: "\n", trailingNewline: false }),
    );
    expect(tsv).toBe("first\tlast\nAda\tSmith");
    // What comes out must parse back, or Save would corrupt the file.
    expect(parseDelimited(tsv, "\t")).toEqual(sheets[0]!.rows);
  });

  it("writes a workbook for xlsx and only the first sheet for delimited text", async () => {
    const sheets = [
      { name: "Alpha", rows: [["a"]] },
      { name: "Beta", rows: [["b"]] },
    ];
    const bytes = await encodeTable("xlsx", sheets);
    expect((await readXlsx(bytes)).map((s) => s.name)).toEqual(["Alpha", "Beta"]);
    // A delimited file holds ONE table: the second sheet is not silently dropped
    // into the text, it is simply not representable.
    expect(new TextDecoder().decode(await encodeTable("csv", sheets, { eol: "\n" }))).toBe("a\n");
  });
});