// csv.ts — RFC-4180 delimited-text parsing and serialization for the tabular
// Designer surface (.csv and .tsv).
//
// WHY THIS IS NOT A LIBRARY DEPENDENCY. The Designer needs to read and rewrite the
// CSV/TSV files that already live in a project, and the RFC-4180 grammar is small
// enough to hold in one function. A dependency would also pull a Node-flavoured
// parser into a browser bundle for a job this file does in one pass.
//
// WHY THE PARSER IS LENIENT. Real files are not strict: an unterminated quote, a
// stray `"` inside an unquoted field, characters after a closing quote. Strict
// parsers throw, and a Designer that throws cannot open the file at all — so
// `parseDelimited` never throws, it recovers (see parseDelimited's doc comment for
// the exact recovery rules). `serializeDelimited` is the strict half: it quotes only
// what RFC-4180 requires, so round-tripping a well-formed file reproduces it.
//
// THREE-CLIENT CHECK. The Designer is a web-SPA surface; the desktop app wraps the
// same SPA and inherits it. The TUI has no Designer, so there is deliberately no
// TUI analogue of this module.

import { extOf } from "./assetKind";

/** The two delimiters this surface supports: comma (CSV) and tab (TSV). */
export type Delimiter = "," | "\t";

/** The line endings a serialized document may use. */
export type Eol = "\r\n" | "\n";

export interface SerializeOptions {
  /** Record separator; defaults to RFC-4180's `\r\n`. Pass `detectEol(source)` to keep a file LF. */
  eol?: Eol;
  /** Append a final record separator; defaults to true (a text file should end with a newline). */
  trailingNewline?: boolean;
}

/**
 * delimiterForPath — the delimiter a path implies.
 *
 * `.tsv`/`.tab` mean tab; everything else (including `.csv`) means comma. The
 * extension lookup goes through `extOf`, which strips a query/fragment first, so a
 * chat-attachment style `data.tsv?download=1` still resolves.
 */
export function delimiterForPath(path: string): Delimiter {
  const ext = extOf(path);
  return ext === ".tsv" || ext === ".tab" ? "\t" : ",";
}

/**
 * detectEol — the dominant line ending of `text`, or `fallback` when it has none.
 *
 * The first line break decides, not a tally: files in a repo are internally
 * consistent, and a single stray CRLF at the end of an LF file should not rewrite
 * the whole document. `\r` alone counts as LF (older Mac exports).
 */
export function detectEol(text: string, fallback: Eol = "\r\n"): Eol {
  const crlf = text.indexOf("\r\n");
  const lf = text.indexOf("\n");
  const cr = text.indexOf("\r");
  if (crlf === -1 && lf === -1 && cr === -1) return fallback;
  // CRLF wins when a CRLF break comes at or before the first bare LF/CR.
  if (crlf !== -1 && (lf === -1 || crlf < lf)) return "\r\n";
  return "\n";
}

/** hasTrailingNewline — true when `text` ends with a record separator. */
export function hasTrailingNewline(text: string): boolean {
  if (text === "") return false;
  const last = text.charCodeAt(text.length - 1);
  return last === 10 /* \n */ || last === 13 /* \r */;
}

/** True when a field must be wrapped in quotes to survive a round-trip. */
function needsQuotes(field: string, delimiter: Delimiter): boolean {
  return (
    field.includes(delimiter) ||
    field.includes('"') ||
    field.includes("\n") ||
    field.includes("\r")
  );
}

/**
 * parseDelimited — split delimited text into rows of fields.
 *
 * Grammar (RFC-4180, plus the leniencies below):
 *  - a field is QUOTED when it starts with `"`; inside quotes `""` is a literal `"`
 *    and any character, including the delimiter and a line break, is literal;
 *  - records end at `\r\n`, `\n` or a lone `\r`;
 *  - a leading UTF-8 BOM is stripped;
 *  - an empty document is `[]`, and a single trailing record separator does NOT
 *    produce an empty last row (`"a\n"` → `[["a"]]`, `"a\n\n"` → `[["a"],[""]]`).
 *
 * Lenient recoveries — these never throw, because a Designer must open a broken
 * file rather than refuse it:
 *  - an unterminated quote consumes to end of input;
 *  - a `"` inside an unquoted field is a literal character;
 *  - characters after a closing quote, before the delimiter, are appended to the
 *    field rather than discarded (`"a"b` → `ab`).
 *
 * Ragged rows are returned as parsed: padding to a rectangular grid is the table
 * model's job (`normalizeRows`), not the parser's.
 */
export function parseDelimited(text: string, delimiter: Delimiter = ","): string[][] {
  // A BOM at offset 0 is a encoding artefact, not data: it would otherwise land
  // inside the first field of the first header cell.
  let src = text;
  if (src.charCodeAt(0) === 0xfeff) src = src.slice(1);
  if (src === "") return [];

  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  // FIELD_START: nothing yet in this field, so a leading `"` means QUOTED.
  // QUOTED: inside quotes. UNQUOTED: an ordinary field.
  // QUOTE_IN_QUOTED: a `"` seen inside quotes — either an escape (next is `"`)
  // or the field's closing quote (anything else follows).
  let state: "FIELD_START" | "UNQUOTED" | "QUOTED" | "QUOTE_IN_QUOTED" = "FIELD_START";
  // True once a record separator has closed the current row, so EOF does not emit
  // a spurious extra empty row.
  let rowEnded = false;
  const d = delimiter.charCodeAt(0);

  for (let i = 0; i < src.length; i++) {
    const ch = src[i]!;
    const code = src.charCodeAt(i);

    if (state === "QUOTED") {
      if (code === 34 /* " */) {
        state = "QUOTE_IN_QUOTED";
      } else {
        field += ch;
      }
      continue;
    }

    if (state === "QUOTE_IN_QUOTED") {
      if (code === 34 /* " */) {
        // Escaped quote: back inside the quoted run, and the quote is data.
        field += '"';
        state = "QUOTED";
      } else if (code === d) {
        row.push(field);
        field = "";
        state = "FIELD_START";
        rowEnded = false;
      } else if (code === 10 /* \n */ || code === 13 /* \r */) {
        // A break right after a closing quote still ends the record.
        row.push(field);
        field = "";
        state = "FIELD_START";
        if (code === 13 && src[i + 1] === "\n") i += 1;
        rows.push(row);
        row = [];
        rowEnded = true;
      } else {
        // Characters after a closing quote are not valid, but dropping them
        // silently loses data; appending keeps the file's text.
        field += ch;
        state = "UNQUOTED";
      }
      continue;
    }

    // FIELD_START / UNQUOTED
    if (code === d) {
      row.push(field);
      field = "";
      state = "FIELD_START";
      rowEnded = false;
      continue;
    }
    if (code === 10 /* \n */ || code === 13 /* \r */) {
      row.push(field);
      field = "";
      state = "FIELD_START";
      rowEnded = true;
      if (code === 13 && src[i + 1] === "\n") i += 1;
      rows.push(row);
      row = [];
      continue;
    }
    if (code === 34 /* " */ && state === "FIELD_START") {
      state = "QUOTED";
      rowEnded = false;
      continue;
    }
    // A quote mid-field is literal (`a"b` stays `a"b`).
    field += ch;
    state = "UNQUOTED";
    rowEnded = false;
  }

  // EOF: flush whatever is in flight, unless a record separator already closed it.
  if (field !== "" || row.length > 0 || (!rowEnded && rows.length === 0)) {
    row.push(field);
    rows.push(row);
  }
  return rows;
}

/**
 * serializeDelimited — join rows back into delimited text.
 *
 * A field is quoted ONLY when it contains the delimiter, a double quote, or a
 * line break; every other field is written bare, so the output stays readable and
 * round-trips. Quotes inside a quoted field are doubled. Rows may be ragged — the
 * caller's grid is padded, and a short row simply ends early.
 */
export function serializeDelimited(
  rows: readonly (readonly string[])[],
  delimiter: Delimiter = ",",
  opts: SerializeOptions = {},
): string {
  const eol = opts.eol ?? "\r\n";
  const trailingNewline = opts.trailingNewline ?? true;
  if (rows.length === 0) return "";
  const lines = rows.map(
    (row) =>
      row
        .map((f) => {
          const value = f ?? "";
          return needsQuotes(value, delimiter) ? `"${value.replace(/"/g, '""')}"` : value;
        })
        .join(delimiter),
  );
  return lines.join(eol) + (trailingNewline ? eol : "");
}