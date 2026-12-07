// csv.test.ts — the delimited-text parser and serializer, held to RFC-4180 on
// the well-formed cases and to "never throws, never loses text" on the broken ones.
//
// WHY THE EDGE CASES ARE SO NUMEROUS. This module rewrites files people committed
// by hand: mixed line endings, BOMs from Excel, quotes inside unquoted fields.
// Each `it` below is one such real-world file shape, so a regression names the file
// it broke rather than "csv parsing is off".
//
// Runs in the DEFAULT (node) environment — no DOM, no pragma: this is pure text.

import { describe, expect, it } from "vitest";

import {
  delimiterForPath,
  detectEol,
  hasTrailingNewline,
  parseDelimited,
  serializeDelimited,
} from "./csv";

describe("parseDelimited — CSV", () => {
  it("splits simple comma rows", () => {
    expect(parseDelimited("a,b,c\n1,2,3")).toEqual([
      ["a", "b", "c"],
      ["1", "2", "3"],
    ]);
  });

  it("treats a quoted field's delimiter as data", () => {
    expect(parseDelimited('name,note\n"Ada, the countess","x"')).toEqual([
      ["name", "note"],
      ["Ada, the countess", "x"],
    ]);
  });

  it("unescapes doubled quotes inside a quoted field", () => {
    // Single-quoted JS literal, so the quotes inside are data and need no escaping here.
    expect(parseDelimited('"he said ""hi"""')).toEqual([['he said "hi"']]);
  });

  it("preserves embedded LF and CRLF inside quotes verbatim", () => {
    expect(parseDelimited('"two\nlines","cr\r\nlrf"')).toEqual([["two\nlines", "cr\r\nlrf"]]);
  });

  it("handles a quoted field that spans a record boundary", () => {
    // The newline inside quotes is DATA, so this is one row of two fields.
    const rows = parseDelimited('"a\nb",c\n"d",e');
    expect(rows).toEqual([["a\nb", "c"], ["d", "e"]]);
  });

  it("treats CRLF, LF and a lone CR alike as record separators", () => {
    expect(parseDelimited("a,b\r\nc,d")).toEqual([
      ["a", "b"],
      ["c", "d"],
    ]);
    expect(parseDelimited("a,b\nc,d")).toEqual([
      ["a", "b"],
      ["c", "d"],
    ]);
    // Old-Mac CR-only files: a lone CR must not leave a stray \r in the field.
    expect(parseDelimited("a,b\rc,d")).toEqual([
      ["a", "b"],
      ["c", "d"],
    ]);
  });

  it("does not turn a single trailing newline into an empty row", () => {
    expect(parseDelimited("a\n")).toEqual([["a"]]);
    // Two breaks, though, ARE a row: the blank line is data.
    expect(parseDelimited("a\n\n")).toEqual([["a"], [""]]);
  });

  it("keeps empty fields, and a quoted empty field is an empty string", () => {
    expect(parseDelimited("a,,b")).toEqual([["a", "", "b"]]);
    expect(parseDelimited(",")).toEqual([["", ""]]);
    expect(parseDelimited('"",x')).toEqual([["", "x"]]);
    expect(parseDelimited("a,\n")).toEqual([["a", ""]]);
  });

  it("strips a leading UTF-8 BOM instead of putting it in the first header cell", () => {
    // Excel writes BOM-prefixed CSV; without the strip the header reads "\uFEFFname".
    expect(parseDelimited("\uFEFFname,age\nAda,36")).toEqual([
      ["name", "age"],
      ["Ada", "36"],
    ]);
  });

  it("returns [] for empty input", () => {
    expect(parseDelimited("")).toEqual([]);
    // A BOM alone is nothing but an encoding artefact, not a row of one empty field.
    expect(parseDelimited("\uFEFF")).toEqual([]);
  });

  it("recovers from an unterminated quote by consuming to end of input", () => {
    // A Designer must still open a half-written export rather than throw.
    expect(() => parseDelimited('a,"unterminated\nb,c')).not.toThrow();
    expect(parseDelimited('a,"unterminated')).toEqual([["a", "unterminated"]]);
  });

  it("treats a quote inside an unquoted field as a literal character", () => {
    expect(parseDelimited('a"b,c')).toEqual([['a"b', "c"]]);
  });

  it("keeps characters that follow a closing quote instead of dropping them", () => {
    expect(parseDelimited('"a"b,c')).toEqual([["ab", "c"]]);
  });

  it("preserves ragged rows as parsed (padding is the model's job)", () => {
    expect(parseDelimited("a,b,c\n1\n2,3")).toEqual([
      ["a", "b", "c"],
      ["1"],
      ["2", "3"],
    ]);
  });
});

describe("parseDelimited — TSV", () => {
  it("splits on tab and leaves a comma inside a field unquoted", () => {
    // The whole point of TSV: a comma is ordinary text, so no quoting is needed.
    expect(parseDelimited("a\tb\n1\t2", "\t")).toEqual([
      ["a", "b"],
      ["1", "2"],
    ]);
    expect(parseDelimited("Smith, Ada\t36", "\t")).toEqual([["Smith, Ada", "36"]]);
  });

  it("does not split on comma when the delimiter is tab", () => {
    expect(parseDelimited("x,y\tz", "\t")).toEqual([["x,y", "z"]]);
  });

  it("unescapes doubled quotes in a TSV field too", () => {
    expect(parseDelimited('"a\tb"\tc', "\t")).toEqual([['a\tb', "c"]]);
  });
});

describe("serializeDelimited", () => {
  it("quotes only the fields that need it", () => {
    const out = serializeDelimited([['plain', 'has,comma'], ['say "hi"', "ok"]]);
    // `plain`/`ok` stay bare; the comma and the quote force quoting.
    expect(out).toBe("plain,\"has,comma\"\r\n\"say \"\"hi\"\"\",ok\r\n");
  });

  it("doubles embedded quotes inside the quoted field", () => {
    expect(serializeDelimited([['say "hi"']])).toBe('"say ""hi"""\r\n');
  });

  it("quotes a field containing the delimiter for THAT format only", () => {
    const rows = [["Smith, Ada", "36"]];
    // TSV: the comma is safe, the tab is not — and there is no tab here, so bare.
    expect(serializeDelimited(rows, "\t", { eol: "\n" })).toBe("Smith, Ada\t36\n");
    expect(serializeDelimited([["a\tb", "c"]], "\t", { eol: "\n" })).toBe('"a\tb"\tc\n');
    // CSV: the comma forces quoting even though a tab would be fine.
    expect(serializeDelimited([["a\tb", "c"]], ",", { eol: "\n" })).toBe("a\tb,c\n");
  });

  it("quotes a field containing a line break", () => {
    expect(serializeDelimited([["two\nlines"]], ",", { eol: "\n" })).toBe('"two\nlines"\n');
    expect(serializeDelimited([["two\r\nlines"]], ",", { eol: "\n" })).toBe('"two\r\nlines"\n');
  });

  it("defaults to CRLF with a trailing newline (RFC-4180)", () => {
    expect(serializeDelimited([["a", "b"], ["c", "d"]])).toBe("a,b\r\nc,d\r\n");
  });

  it("honours eol and trailingNewline options", () => {
    expect(serializeDelimited([["a", "b"]], ",", { eol: "\n", trailingNewline: false })).toBe(
      "a,b",
    );
    expect(serializeDelimited([["a"]], ",", { eol: "\n" })).toBe("a\n");
  });

  it("writes nothing for no rows, and tolerates ragged rows", () => {
    expect(serializeDelimited([])).toBe("");
    expect(serializeDelimited([["a", "b"], ["c"]], ",", { eol: "\n" })).toBe("a,b\nc\n");
  });

  it("treats a missing field as empty rather than emitting `undefined`", () => {
    // A JS array hole would otherwise reach the file as the text "undefined".
    expect(serializeDelimited([["a", undefined as unknown as string]], ",", { eol: "\n" })).toBe(
      "a,\n",
    );
  });
});

describe("round-trip", () => {
  const matrix: string[][] = [
    ["plain", "", "  spaced  "],
    ["has,comma", 'has"quote', "both,\"and\""],
    ["two\nlines", "crlf\r\nhere", "tab\tinside"],
    ["unicode: café ✓ 日本", "emoji 🎉", "back\\slash"],
    ["leading quote\"", "trailing\"", ""],
    ["-1", "0", "3.14"],
  ];

  it("parse(serialize(rows)) deep-equals rows for both delimiters", () => {
    for (const d of [",", "\t"] as const) {
      const text = serializeDelimited(matrix, d, { eol: "\n", trailingNewline: true });
      expect(parseDelimited(text, d)).toEqual(matrix);
    }
  });

  it("round-trips a trailing-newline-free document without gaining one", () => {
    const text = serializeDelimited(matrix, ",", { eol: "\n", trailingNewline: false });
    expect(text.endsWith("\n")).toBe(false);
    expect(parseDelimited(text)).toEqual(matrix);
  });

  it("preserves the source EOL of a CRLF document", () => {
    const src = 'name,note\r\nAda,"a, b"\r\n';
    const rows = parseDelimited(src);
    const out = serializeDelimited(rows, ",", {
      eol: detectEol(src),
      trailingNewline: hasTrailingNewline(src),
    });
    expect(out).toBe(src);
  });

  it("round-trips a TSV file whose fields contain commas", () => {
    // The comma is why this file is TSV: it must survive as data, unquoted.
    const src = "first\tlast\nAda\tSmith\nGrace\tHopper\n";
    expect(parseDelimited(src, "\t")).toEqual([
      ["first", "last"],
      ["Ada", "Smith"],
      ["Grace", "Hopper"],
    ]);
    expect(serializeDelimited(parseDelimited(src, "\t"), "\t", { eol: "\n" })).toBe(src);
    // And a comma-only field stays one field, not two.
    expect(parseDelimited("a,b\tc\n", "\t")).toEqual([["a,b", "c"]]);
  });
});

describe("delimiterForPath / detectEol / hasTrailingNewline", () => {
  it("maps .tsv and .tab to tab, everything else to comma", () => {
    expect(delimiterForPath("data/exports/people.tsv")).toBe("\t");
    expect(delimiterForPath("data/exports/people.TSV")).toBe("\t");
    expect(delimiterForPath("data/exports/people.csv")).toBe(",");
    expect(delimiterForPath("data/exports/people.CSV")).toBe(",");
    expect(delimiterForPath("data/exports/people")).toBe(",");
  });

  it("strips a query or fragment before reading the extension", () => {
    expect(delimiterForPath("x.csv?raw=1")).toBe(",");
    expect(delimiterForPath("x.tsv#L3")).toBe("\t");
  });

  it("detects CRLF, LF and CR-only documents, with a fallback when there is no break", () => {
    expect(detectEol("a\r\nb\r\n")).toBe("\r\n");
    expect(detectEol("a\nb\n")).toBe("\n");
    expect(detectEol("a\rb\r")).toBe("\n");
    // No line break at all: the RFC-4180 default is used unless told otherwise.
    expect(detectEol("a,b")).toBe("\r\n");
    expect(detectEol("a,b", "\n")).toBe("\n");
    expect(detectEol("")).toBe("\r\n");
  });

  it("prefers the FIRST break's style so a stray CRLF does not rewrite an LF file", () => {
    expect(detectEol("a,b\nc,d\r\n")).toBe("\n");
    expect(detectEol("a,b\r\nc,d\n")).toBe("\r\n");
  });

  it("reports whether a document ends with a record separator", () => {
    expect(hasTrailingNewline("a\n")).toBe(true);
    expect(hasTrailingNewline("a\r\n")).toBe(true);
    expect(hasTrailingNewline("a\r")).toBe(true);
    expect(hasTrailingNewline("a")).toBe(false);
    expect(hasTrailingNewline("a,b\r\n")).toBe(true);
    expect(hasTrailingNewline("")).toBe(false);
  });
});
