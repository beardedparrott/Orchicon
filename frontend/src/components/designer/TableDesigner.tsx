// TableDesigner — an editable spreadsheet grid for `.csv`, `.tsv` and `.xlsx`.
//
// WHY SORT AND FILTER ARE VIEWS AND NOT MUTATIONS. Clicking a column header in a
// tool that edits a committed file must not reorder the file: the user has not
// saved, and a silent rewrite is the kind of surprise that loses work. So sorting
// and filtering only change `viewRowIndices`, which maps source rows to display
// rows; every edit is written back through the SOURCE index it came from. A user
// can therefore sort by score, then type into the row that happens to be first on
// screen, and land on the right record.
//
// WHY THE FIRST ROW IS A HEADER BY DEFAULT. Almost every CSV in a repository has
// one, and sorting a header into the body is the classic spreadsheet bug. The
// header row is still editable, but it is excluded from sort and filter, and the
// toggle is right there for files that have no header.
//
// WHY STATE IS SEEDED FROM THE PROP IT LAST EMITTED. `source` is controlled from
// the parent and this component emits a re-serialization of it on every edit, so
// naively re-parsing on prop change would tear down the caret mid-edit. The
// `lastEmittedRef` guard makes a round-trip through the parent a no-op while a
// genuinely new file still re-seeds.
//
// WHY XLSX IS VALUES ONLY. The grid edits text. Formulas are flattened to their
// cached results and formatting is dropped on export, so the UI says so in one
// line rather than letting a user find out from a ruined workbook.
//
// THREE-CLIENT CHECK. The Designer is a web-SPA surface. The desktop app wraps the
// same SPA and inherits this grid unchanged; the TUI has no Designer, so a
// graphical spreadsheet grid deliberately has no TUI analogue there.
//
// Wiring (DesignerCanvas rendering this component for `kind === "table"`, and the
// `table` value in `lib/designer/assetKind.ts`) lives in a separate task; this file
// is the surface only.

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";

import { cn } from "@/lib/utils";
import { FindInFileBar } from "../files/FindInFileBar";
import { findCellMatches } from "../files/findInFile";
import { useFindInFile } from "../files/useFindInFile";
import {
  detectEol,
  hasTrailingNewline,
  parseDelimited,
  serializeDelimited,
  type Delimiter,
} from "@/lib/designer/csv";
import { extOf } from "@/lib/designer/assetKind";
import {
  MAX_RENDERED_ROWS,
  ariaSort,
  columnCount,
  columnLabel,
  deleteColumn,
  deleteRow,
  insertColumn,
  insertRow,
  nextSort,
  normalizeRows,
  setCell,
  viewRowIndices,
  type SortState,
  type TableSheet,
} from "@/lib/designer/table";
import { encodeTable, readXlsx, type TableFormat } from "@/lib/designer/xlsx";

export type { TableFormat };

/**
 * tableFormatForPath — which table format a path implies, or null when it is not
 * one this surface handles.
 *
 * `.xlsx` is checked before the others only for clarity; the extension lookup goes
 * through `extOf`, so a query or fragment cannot confuse it.
 */
export function tableFormatForPath(path: string): TableFormat | null {
  const ext = extOf(path);
  if (ext === ".csv") return "csv";
  if (ext === ".tsv" || ext === ".tab") return "tsv";
  if (ext === ".xlsx") return "xlsx";
  return null;
}

export interface TableDesignerProps {
  format: TableFormat;
  /** csv/tsv source text. Ignored for xlsx. */
  source?: string;
  /** xlsx workbook bytes. Ignored for csv/tsv. */
  bytes?: Uint8Array | null;
  /** csv/tsv: the re-serialized text after every edit (feeds the draft store). */
  onChange?: (text: string) => void;
  /** Every format: the full sheet model after every edit. */
  onSheetsChange?: (sheets: TableSheet[]) => void;
  /** When provided, an Export button encodes the current workbook and reports it. */
  onExport?: (bytes: Uint8Array, format: TableFormat) => void;
  className?: string;
}

/** A grid coordinate, in SOURCE row indices. */
interface CellRef {
  r: number;
  c: number;
}

type Status = "ready" | "loading" | "error";

const EMPTY_SHEET: TableSheet = { name: "", rows: [] };

export function TableDesigner({
  format,
  source,
  bytes,
  onChange,
  onSheetsChange,
  onExport,
  className,
}: TableDesignerProps) {
  const [sheets, setSheets] = useState<TableSheet[]>([EMPTY_SHEET]);
  const [active, setActive] = useState(0);
  const [hasHeader, setHasHeader] = useState(true);
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState<SortState | null>(null);
  const [selected, setSelected] = useState<CellRef | null>(null);
  const [editing, setEditing] = useState<CellRef | null>(null);
  const [editValue, setEditValue] = useState("");
  const [status, setStatus] = useState<Status>("ready");
  const [error, setError] = useState<string | null>(null);

  // A delimited file's own line ending, so a LF file stays LF after an edit and a
  // CRLF file does not gain a stray one.
  const eolRef = useRef<"\r\n" | "\n">("\r\n");
  const trailingRef = useRef(true);
  const lastEmittedRef = useRef<string | null>(null);
  // The re-entrancy guard for commitEdit: blur and Enter can both fire for one
  // edit, and the second must be a no-op rather than a second write.
  const editingRef = useRef<CellRef | null>(null);
  const cellRefs = useRef(new Map<string, HTMLTableCellElement>());
  const pendingFocusRef = useRef<CellRef | null>(null);

  const delimiter: Delimiter = format === "tsv" ? "\t" : ",";
  const rows = sheets[active]?.rows ?? [];
  const cols = columnCount(rows);

  // --- seeding -------------------------------------------------------------

  // csv/tsv: parse the prop, unless it is text this component just emitted.
  useEffect(() => {
    if (format === "xlsx") return;
    const text = source ?? "";
    if (text === lastEmittedRef.current) return;
    lastEmittedRef.current = text;
    eolRef.current = detectEol(text);
    trailingRef.current = text === "" ? true : hasTrailingNewline(text);
    setSheets([{ name: "", rows: normalizeRows(parseDelimited(text, delimiter)) }]);
    setActive(0);
    setSort(null);
    setQuery("");
    setSelected(null);
    endEdit();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [format, source, delimiter]);

  // xlsx: the workbook is bytes, so reading it is async and must not land after an
  // unmount or a newer file.
  useEffect(() => {
    if (format !== "xlsx") return;
    let cancelled = false;
    endEdit();
    setSort(null);
    setQuery("");
    setSelected(null);
    if (!bytes || bytes.byteLength === 0) {
      setSheets([{ name: "Sheet1", rows: [] }]);
      setActive(0);
      setStatus("ready");
      setError(null);
      return;
    }
    setStatus("loading");
    setError(null);
    readXlsx(bytes)
      .then((loaded) => {
        if (cancelled) return;
        setSheets(loaded);
        setActive(0);
        setStatus("ready");
      })
      .catch((cause: unknown) => {
        if (cancelled) return;
        setStatus("error");
        setError(cause instanceof Error ? cause.message : String(cause));
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [format, bytes]);

  useLayoutEffect(() => {
    const pending = pendingFocusRef.current;
    if (!pending || editingRef.current) return;
    pendingFocusRef.current = null;
    cellRefs.current.get(key(pending.r, pending.c))?.focus();
  });

  // --- editing -------------------------------------------------------------

  function key(r: number, c: number): string {
    return `${r},${c}`;
  }

  function endEdit() {
    editingRef.current = null;
    setEditing(null);
    setEditValue("");
  }

  /** Write a new grid for the active sheet, then report it out. */
  const commit = useCallback(
    (nextRows: string[][]) => {
      const next = sheets.map((sheet, index) =>
        index === active ? { ...sheet, rows: nextRows } : sheet,
      );
      setSheets(next);
      if (format === "xlsx") {
        onSheetsChange?.(next);
        return;
      }
      const text = serializeDelimited(nextRows, delimiter, {
        eol: eolRef.current,
        trailingNewline: trailingRef.current,
      });
      lastEmittedRef.current = text;
      onChange?.(text);
      onSheetsChange?.(next);
    },
    [sheets, active, format, delimiter, onChange, onSheetsChange],
  );

  const startEdit = useCallback((r: number, c: number, initial?: string) => {
    const next = { r, c };
    editingRef.current = next;
    setEditing(next);
    setEditValue(initial ?? rows[r]?.[c] ?? "");
    setSelected(next);
  }, [rows]);

  /**
   * commitEdit — finish the open edit, optionally moving focus to `to`.
   * Idempotent: the ref guard makes a second call (blur after Enter) a no-op.
   */
  const commitEdit = useCallback(
    (to: CellRef | null) => {
      const current = editingRef.current;
      if (!current) return;
      editingRef.current = null;
      const value = editValue;
      setEditing(null);
      setEditValue("");
      const previous = sheets[active]?.rows[current.r]?.[current.c] ?? "";
      if (value !== previous) commit(setCell(rows, current.r, current.c, value));
      if (to) pendingFocusRef.current = to;
      setSelected(to ?? current);
    },
    [editValue, sheets, active, commit, rows],
  );

  const onCellKeyDown = useCallback(
    (event: React.KeyboardEvent<HTMLTableCellElement>, r: number, c: number) => {
      if (event.ctrlKey || event.metaKey || event.altKey) return;
      if (event.key === "Enter" || event.key === "F2") {
        event.preventDefault();
        startEdit(r, c);
        return;
      }
      if (event.key === "Delete" || event.key === "Backspace") {
        event.preventDefault();
        commit(setCell(rows, r, c, ""));
        return;
      }
      // Typing on a focused cell starts an edit seeded with that character — the
      // spreadsheet idiom, and the only way a keyboard user overwrites a cell.
      if (event.key.length === 1) {
        event.preventDefault();
        startEdit(r, c, event.key);
      }
    },
    [commit, rows, startEdit],
  );

  // --- mutations -----------------------------------------------------------

  const addRow = () => {
    endEdit();
    const at = selected ? selected.r + 1 : rows.length;
    commit(insertRow(rows, at));
    setSelected({ r: at, c: 0 });
  };

  const addColumn = () => {
    endEdit();
    commit(insertColumn(rows));
  };

  const removeRow = (r: number) => {
    endEdit();
    commit(deleteRow(rows, r));
    setSelected(null);
  };

  const removeColumn = (c: number) => {
    endEdit();
    commit(deleteColumn(rows, c));
    setSelected(null);
    // A sort pointing at a column that no longer exists would sort by nothing.
    setSort((current) => (current && current.col >= c - 1 ? null : current));
  };

  const exportWorkbook = async () => {
    try {
      const out = await encodeTable(format, sheets, {
        eol: eolRef.current,
        trailingNewline: trailingRef.current,
      });
      onExport?.(out, format);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    }
  };

  // --- the view ------------------------------------------------------------

  const view = useMemo(
    () => viewRowIndices(rows, { hasHeader, query, sort }),
    [rows, hasHeader, query, sort],
  );
  // Memoised: `view` is a fresh array each render, and the find controller memo
  // keys on it — without this every render would rebuild the match list.
  const displayed = useMemo(() => view.slice(0, MAX_RENDERED_ROWS), [view]);
  const bodyTotal = hasHeader && rows.length > 0 ? rows.length - 1 : rows.length;
  const bodyShown = displayed.filter((r) => !(hasHeader && r === 0)).length;
  const filtered = query.trim() !== "";
  const sheet = sheets[active];

  // In-file search (AC3): the row filter above stays untouched; find cycles over
  // the DISPLAYED (visible, display-order) rows and their cells.
  const search = useCallback(
    (q: string, cs: boolean) => findCellMatches(rows, displayed, cols, q, cs),
    [rows, displayed, cols],
  );
  const find = useFindInFile(search);

  // Active cell: select it and scroll it into view — but NEVER focus() it: focus
  // must stay in the find input so Enter keeps cycling (D12).
  useEffect(() => {
    const m = find.activeMatch;
    if (!m) return;
    setSelected({ r: m.r, c: m.c });
    cellRefs.current.get(key(m.r, m.c))?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [find.open, find.active, find.matches, find.activeMatch]);

  // Membership lookups for the cell decoration, keyed the same way cellRefs is.
  const matchSet = useMemo(
    () => new Set(find.matches.map((m) => key(m.r, m.c))),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [find.matches],
  );
  const activeKey = find.activeMatch ? key(find.activeMatch.r, find.activeMatch.c) : null;

  if (status === "loading") {
    return (
      <div
        data-testid="table-designer"
        data-format={format}
        className={cn("flex min-h-0 flex-1 items-center justify-center", className)}
      >
        <p data-testid="table-loading" className="text-xs text-muted-foreground">
          Loading workbook…
        </p>
      </div>
    );
  }

  return (
    <div
      data-testid="table-designer"
      data-format={format}
      className={cn("flex min-h-0 flex-1 flex-col gap-2 overflow-hidden", className)}
      // Cmd/Ctrl+F opens the find bar when focus is inside the grid. Verified:
      // onCellKeyDown already returns early for ctrl/meta/alt, so a cell's handler
      // lets the chord bubble up to here untouched.
      onKeyDown={(e) => {
        find.onPaneKeyDown(e);
      }}
    >
      {status === "error" && (
        <p role="alert" data-testid="table-error" className="text-xs text-destructive">
          {error}
        </p>
      )}

      <div className="flex flex-wrap items-center gap-2 text-[11px]">
        <input
          type="search"
          aria-label="Filter rows"
          data-testid="table-filter"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          placeholder="Filter rows"
          className="h-6 w-40 rounded border border-border bg-background px-2 text-[11px]"
        />
        <FindInFileBar find={find} />
        <button
          type="button"
          data-testid="table-add-row"
          onClick={addRow}
          className="rounded border border-border px-2 py-0.5 hover:bg-muted"
        >
          Add row
        </button>
        <button
          type="button"
          data-testid="table-add-column"
          onClick={addColumn}
          className="rounded border border-border px-2 py-0.5 hover:bg-muted"
        >
          Add column
        </button>
        <label className="flex items-center gap-1">
          <input
            type="checkbox"
            aria-label="Header row"
            data-testid="table-header-toggle"
            checked={hasHeader}
            onChange={(event) => setHasHeader(event.target.checked)}
          />
          Header row
        </label>
        <span data-testid="table-row-count" className="text-muted-foreground">
          {filtered ? `${bodyShown} of ${bodyTotal} rows` : `${bodyTotal} rows`}
        </span>
        {onExport && (
          <button
            type="button"
            data-testid="table-export"
            onClick={() => void exportWorkbook()}
            className="rounded border border-border px-2 py-0.5 hover:bg-muted"
          >
            Export
          </button>
        )}
      </div>

      {format === "xlsx" && (
        <p data-testid="table-xlsx-notice" className="text-[11px] text-muted-foreground">
          Values only — formulas and formatting are not kept on export.
        </p>
      )}

      {format === "xlsx" && sheets.length > 0 && (
        <div role="tablist" aria-label="Worksheets" className="flex gap-1">
          {sheets.map((item, index) => (
            <button
              key={`${item.name}-${index}`}
              type="button"
              role="tab"
              aria-selected={index === active}
              data-testid={`table-sheet-tab-${index}`}
              onClick={() => {
                endEdit();
                setActive(index);
                setSort(null);
                setQuery("");
                setSelected(null);
              }}
              className={cn(
                "rounded-t border border-b-0 px-2 py-0.5 text-[11px]",
                index === active ? "bg-muted font-medium" : "hover:bg-muted/50",
              )}
            >
              {item.name}
            </button>
          ))}
        </div>
      )}

      {rows.length === 0 ? (
        <p data-testid="table-empty" className="text-xs text-muted-foreground">
          Empty table — add a row or column to start.
        </p>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto border border-border">
          <table role="grid" data-testid="table-grid" className="border-collapse text-xs">
            <thead>
              <tr>
                <th className="w-10 border-b border-r border-border bg-muted px-1" aria-label="Row" />
                {Array.from({ length: cols }, (_, c) => {
                  const label = columnLabel(c);
                  const headerText = hasHeader ? (rows[0]?.[c] ?? "").trim() : "";
                  return (
                    <th
                      key={c}
                      scope="col"
                      aria-sort={ariaSort(sort, c)}
                      data-testid={`table-column-header-${c}`}
                      className="border-b border-r border-border bg-muted px-1 font-normal"
                    >
                      <div className="flex items-center gap-1">
                        <button
                          type="button"
                          aria-label={`Sort by column ${label}`}
                          data-testid={`table-sort-${c}`}
                          onClick={() => setSort((current) => nextSort(current, c))}
                          className="hover:underline"
                        >
                          {headerText === "" ? label : headerText}
                        </button>
                        <button
                          type="button"
                          aria-label={`Delete column ${label}`}
                          data-testid={`table-delete-column-${c}`}
                          onClick={() => removeColumn(c)}
                          className="text-muted-foreground hover:text-foreground"
                        >
                          ×
                        </button>
                      </div>
                    </th>
                  );
                })}
              </tr>
            </thead>
            <tbody>
              {displayed.map((r) => {
                const isHeaderRow = hasHeader && r === 0;
                return (
                  <tr key={r} data-header={isHeaderRow ? "true" : undefined}>
                    <th scope="row" className="border-b border-r border-border bg-muted px-1">
                      <div className="flex items-center gap-1">
                        <span>{r + 1}</span>
                        <button
                          type="button"
                          aria-label={`Delete row ${r + 1}`}
                          data-testid={`table-delete-row-${r}`}
                          onClick={() => removeRow(r)}
                          className="text-muted-foreground hover:text-foreground"
                        >
                          ×
                        </button>
                      </div>
                    </th>
                    {Array.from({ length: cols }, (_, c) => {
                      const value = rows[r]?.[c] ?? "";
                      const isEditing = editing?.r === r && editing.c === c;
                      return (
                        <td
                          key={c}
                          role="gridcell"
                          tabIndex={0}
                          data-testid={`table-cell-${r}-${c}`}
                          ref={(node) => {
                            const k = key(r, c);
                            if (node) cellRefs.current.set(k, node);
                            else cellRefs.current.delete(k);
                          }}
                          onClick={() => setSelected({ r, c })}
                          onDoubleClick={() => startEdit(r, c)}
                          onKeyDown={(event) => onCellKeyDown(event, r, c)}
                          data-find-match={matchSet.has(key(r, c)) ? "true" : undefined}
                          data-find-active={activeKey === key(r, c) ? "true" : undefined}
                          className={cn(
                            "max-w-64 truncate border-b border-r border-border px-1 align-top",
                            selected?.r === r && selected.c === c && "bg-accent/40",
                            matchSet.has(key(r, c)) && "bg-yellow-300/40",
                            activeKey === key(r, c) && "ring-1 ring-inset ring-orange-500",
                          )}
                        >
                          {isEditing ? (
                            <input
                              autoFocus
                              aria-label={`Cell ${columnLabel(c)}${r + 1}`}
                              data-testid="table-cell-input"
                              value={editValue}
                              onChange={(event) => setEditValue(event.target.value)}
                              onBlur={() => commitEdit(null)}
                              onKeyDown={(event) => {
                                // The editor owns its own keys. Without this the
                                // Enter that commits bubbles to the <td>'s handler,
                                // which reads it as "open the editor again" and
                                // silently re-opens the cell just committed.
                                event.stopPropagation();
                                if (event.key === "Enter") {
                                  event.preventDefault();
                                  // Down the VISIBLE rows, not the source ones: a
                                  // sorted grid must advance the way it looks.
                                  const at = displayed.indexOf(r);
                                  const nextRow = displayed[at + 1];
                                  commitEdit(nextRow === undefined ? null : { r: nextRow, c });
                                } else if (event.key === "Tab") {
                                  event.preventDefault();
                                  commitEdit({ r, c: c + 1 });
                                } else if (event.key === "Escape") {
                                  event.preventDefault();
                                  endEdit();
                                  setSelected({ r, c });
                                }
                              }}
                              className="w-full bg-transparent outline-none"
                            />
                          ) : (
                            value
                          )}
                        </td>
                      );
                    })}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {view.length > MAX_RENDERED_ROWS && (
        <p data-testid="table-truncated" className="text-[11px] text-muted-foreground">
          Showing {MAX_RENDERED_ROWS} of {rows.length} rows — filter to narrow.
        </p>
      )}

      {sheet && selected && (
        <p className="sr-only" aria-live="polite">
          {`Selected ${columnLabel(selected.c)}${selected.r + 1}`}
        </p>
      )}
    </div>
  );
}

export default TableDesigner;