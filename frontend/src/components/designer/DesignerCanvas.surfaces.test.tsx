// @vitest-environment jsdom
// DesignerCanvas.surfaces.test.tsx — the END-TO-END PROOF (AC3) for the wiring of the
// Markdown and Tabular surfaces into the Designer.
//
// WHAT THIS FILE IS FOR: the surfaces each have their own unit suite (SvgDesigner,
// MarkdownDesigner, TableDesigner) and the transport/save rules have theirs
// (useDesignerAsset.project, designerSave). What had no proof was the WIRING between them —
// that DesignerCanvas actually MOUNTS the right surface for the asset it was handed, feeds it
// the right half of the load result (text or bytes), and writes the result back through
// WriteProjectFile in the format the PATH asks for. That is an integration claim, and an
// integration claim is only worth an integration test.
//
// WHY A REAL WORKBOOK: the `.xlsx` case decodes through exceljs (`readXlsx`) and re-encodes
// through `encodeTable`, so a fake byte blob would prove nothing about the save. The fixture
// below is built with the production encoder, so an assertion on the saved bytes asserts a
// real round trip: workbook in → grid → edited cell → workbook out.
//
// THE API IS MOCKED, as in DesignerCanvas.draft.test.tsx: stubbing the module makes "the file
// was written as X bytes" an assertion on a spy argument rather than on network noise, and the
// negative assertions (an edit is NOT a write) need exactly that.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";

/**
 * readState — what the mocked project file API serves, per test.
 * `hoisted` so the vi.mock factory (which runs before the imports below) can see it.
 */
const readState = vi.hoisted(() => ({
  text: "",
  bytes: new Uint8Array(0) as Uint8Array,
  mediaCalls: [] as string[],
}));

vi.mock("@/api/projectFiles", () => ({
  useReadProjectFile: (_id: string, path: string) => ({
    isLoading: false,
    error: null,
    data: {
      path,
      content: new TextEncoder().encode(readState.text),
      isBinary: false,
      truncated: false,
    },
  }),
  useWriteProjectFile: () => ({ isPending: false, mutateAsync: writeSpy }),
  fetchProjectMediaBytes: async (_id: string, path: string) => {
    readState.mediaCalls.push(path);
    return readState.bytes;
  },
  fetchMediaSrcBytes: vi.fn(async () => new Uint8Array(0)),
}));

import { DesignerCanvas } from "./DesignerCanvas";
import { draftKey } from "./designerDraft";
import { encodeTable, readXlsx } from "@/lib/designer/xlsx";
import type { DesignerAsset } from "@/lib/designer/asset";

/** writeSpy — the ONLY WriteProjectFile caller. Untyped on purpose, as in the draft suite. */
const writeSpy = vi.fn(async () => ({ ok: true }) as never);

/** The write that landed, as the input object the canvas handed to WriteProjectFile. */
function written() {
  const [input] = writeSpy.mock.calls[0] as unknown as [{ id?: string; path?: string; content?: Uint8Array }];
  return input!;
}
const writtenText = () => new TextDecoder().decode(written().content!);

const project = (path: string): DesignerAsset => ({ source: "project", projectId: "p1", path });

/** The repo's own app icon — a real SVG asset, read from disk rather than invented. */
const APPLE_ICON = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><rect width="100" height="100" rx="20" fill="#0F1F1A"/></svg>`;
const NOTES_MD = "# Notes\n\nFirst line.\n";
const EDITED_MD = "# Notes\n\nFirst line, edited.\n";
const DATA_CSV = "name,qty\nwidget,3\n";
const XLSX_ROWS = [
  { name: "Sheet1", rows: [["name", "qty"], ["widget", "3"]] },
];

beforeEach(() => {
  localStorage.clear();
  writeSpy.mockClear();
  readState.text = "";
  readState.bytes = new Uint8Array(0);
  readState.mediaCalls = [];
  vi.useFakeTimers({ shouldAdvanceTime: true });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

function renderCanvas(asset: DesignerAsset | null) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0, staleTime: 0, refetchOnWindowFocus: false },
      mutations: { retry: false },
    },
  });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return render(<DesignerCanvas asset={asset} projectId="p1" />, { wrapper });
}

/** ready — wait for the canvas to stop loading and show a surface. */
async function ready() {
  await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
}

/** save — press the header's Save and wait for the single write. */
async function save() {
  fireEvent.click(screen.getByTestId("designer-save"));
  await waitFor(() => expect(writeSpy).toHaveBeenCalledTimes(1));
}

/** editCell — open a grid cell and type into it, the way an operator does. */
function editCell(testId: string, value: string) {
  fireEvent.doubleClick(screen.getByTestId(testId));
  const input = screen.getByTestId("table-cell-input");
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
}

describe("DesignerCanvas — the SVG surface (regression guard)", () => {
  it("opens frontend/public/apple-touch-icon.svg, edits it and saves text back", async () => {
    readState.text = APPLE_ICON;
    renderCanvas(project("frontend/public/apple-touch-icon.svg"));
    await ready();

    const source = screen.getByTestId("designer-svg-source") as HTMLTextAreaElement;
    expect(source.value).toBe(APPLE_ICON);

    fireEvent.change(source, { target: { value: `${APPLE_ICON}\n<!-- edited -->` } });
    await save();

    expect(written().path).toBe("frontend/public/apple-touch-icon.svg");
    expect(writtenText()).toContain("<!-- edited -->");
  });
});

describe("DesignerCanvas — the Markdown surface", () => {
  it("mounts MarkdownDesigner for a .md and saves the edited text", async () => {
    readState.text = NOTES_MD;
    renderCanvas(project("docs/NOTES.md"));
    await ready();

    expect(screen.getByTestId("markdown-designer")).toBeTruthy();
    const source = screen.getByTestId("designer-markdown-source") as HTMLTextAreaElement;
    expect(source.value).toBe(NOTES_MD);

    fireEvent.change(source, { target: { value: EDITED_MD } });
    await waitFor(() =>
      expect(screen.getByTestId("designer-draft-badge").textContent).toBe("Draft (unsaved)"),
    );
    // An edit is a DRAFT, never a write — the operator's file is untouched until they save.
    expect(writeSpy).not.toHaveBeenCalled();

    await save();
    expect(written().path).toBe("docs/NOTES.md");
    expect(writtenText()).toBe(EDITED_MD);
  });
});

describe("DesignerCanvas — the Table surface on a delimited file", () => {
  it("mounts TableDesigner for a .csv, edits a cell and saves csv text", async () => {
    readState.text = DATA_CSV;
    renderCanvas(project("data/export.csv"));
    await ready();

    expect(screen.getByTestId("table-designer")).toBeTruthy();
    // The header row renders as ROW 0 (flagged `data-header`), so the value cell is (1,1).
    expect(screen.getByTestId("table-cell-0-0").textContent).toBe("name");
    expect(screen.getByTestId("table-cell-1-1").textContent).toBe("3");

    editCell("table-cell-1-1", "42");
    await save();

    expect(written().path).toBe("data/export.csv");
    // The grid re-serialises, so the save is CSV text with the edit applied.
    expect(writtenText()).toContain("widget,42");
    expect(writtenText()).toContain("name,qty");
  });
});
describe("DesignerCanvas — the Table surface on a workbook", () => {
  it("loads .xlsx through the media endpoint, edits a cell and saves a workbook", async () => {
    readState.bytes = await encodeTable("xlsx", XLSX_ROWS);
    renderCanvas(project("art/book.xlsx"));
    await ready();

    expect(screen.getByTestId("table-designer")).toBeTruthy();
    // THE TRANSPORT CLAIM: a workbook is a zip, so it came from the media endpoint, not
    // ReadProjectFile (which returns an empty body for a binary).
    expect(readState.mediaCalls).toContain("art/book.xlsx");
    // And the bytes were really decoded into a grid.
    await waitFor(() => expect(screen.getByTestId("table-cell-0-0").textContent).toBe("name"));

    editCell("table-cell-1-1", "42");
    await waitFor(() =>
      expect(screen.getByTestId("designer-draft-badge").textContent).toBe("Draft (unsaved)"),
    );
    expect(writeSpy).not.toHaveBeenCalled();

    await save();

    expect(written().path).toBe("art/book.xlsx");
    const content = written().content!;
    // THE BYTE CLAIM: the save is a ZIP (a workbook), not UTF-8 text of a zip.
    expect(content[0]).toBe(0x50); // 'P'
    expect(content[1]).toBe(0x4b); // 'K'
    // …and it is a workbook the reader can decode again, with the edit in it.
    const reloaded = await readXlsx(content);
    expect(reloaded[0]!.rows[1]).toContain("42");
  });

  it("writes an UNEDITED workbook back as the bytes it loaded", async () => {
    // Nobody touched it, so nothing is re-encoded: `sheets` stays null and the frozen load
    // bytes go back. Re-encoding would silently rewrite a file the operator never edited.
    const original = await encodeTable("xlsx", XLSX_ROWS);
    readState.bytes = original;
    renderCanvas(project("art/book.xlsx"));
    await ready();
    await waitFor(() => expect(screen.getByTestId("table-cell-0-0").textContent).toBe("name"));

    await save();

    expect(writeSpy).toHaveBeenCalledTimes(1);
    expect(Array.from(written().content!)).toEqual(Array.from(original));
    // …and no draft was ever written, because there was no edit to keep.
    expect(localStorage.getItem(draftKey("p1", "art/book.xlsx"))).toBeNull();
  });
});
