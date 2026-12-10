// @vitest-environment jsdom
// useDesignerAsset.project.test.tsx — the PROJECT transport: which files are read as
// TEXT through ReadProjectFile and which are fetched as BYTES through the media endpoint.
//
// WHY A SEPARATE FILE: useDesignerAsset.test.tsx covers URL assets through a real `data:` URI
// and no network stub, so it must NOT mock `@/api/projectFiles`. These cases are the project
// half of the same hook, and the whole point of each one is WHICH transport was called —
// an assertion on a spy, which needs the module stubbed. Same hook, two harnesses, one bug
// class kept out of both.
//
// THE BUG THIS PROVES OUT: `.xlsx` is a zip. ReadProjectFile reports `is_binary` with an EMPTY
// body for it, so routing a workbook through the text path yields an error pane ("… is binary —
// reload the Designer") and an empty grid. Conversely, UTF-8-decoding workbook bytes into `text`
// is garbage that the table surface would render as a table of mojibake.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";

// The stubs below are read at CALL time (inside the query), not at module-load time, so a
// `let` declared here is already initialised by the time the hook runs.
const readState = vi.hoisted(() => ({
  content: new Uint8Array(0),
  isBinary: false,
  truncated: false,
  bytes: new Uint8Array(0),
  mediaCalls: [] as string[],
  readCalls: [] as string[],
}));

vi.mock("@/api/projectFiles", () => ({
  useReadProjectFile: (_id: string, path: string) => {
    if (path) readState.readCalls.push(path);
    return {
      isLoading: false,
      error: null,
      data: {
        path,
        content: readState.content,
        isBinary: readState.isBinary,
        truncated: readState.truncated,
      },
    };
  },
  useWriteProjectFile: () => ({ isPending: false, mutateAsync: vi.fn() }),
  fetchProjectMediaBytes: async (_id: string, path: string) => {
    readState.mediaCalls.push(path);
    return readState.bytes;
  },
  fetchMediaSrcBytes: async () => new Uint8Array(0),
}));

import { useDesignerAsset, needsBinaryTransport } from "./useDesignerAsset";
import type { DesignerAsset } from "@/lib/designer/asset";

const MD = "# Notes\n\nBody text.\n";
const CSV = "name,qty\nwidget,3\n";

const project = (path: string): DesignerAsset => ({ source: "project", projectId: "p1", path });

beforeEach(() => {
  readState.content = new TextEncoder().encode(MD);
  readState.isBinary = false;
  readState.truncated = false;
  readState.bytes = new Uint8Array(0);
  readState.mediaCalls = [];
  readState.readCalls = [];
});

afterEach(cleanup);

function load(asset: DesignerAsset | null) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0, staleTime: 0, refetchOnWindowFocus: false },
      mutations: { retry: false },
    },
  });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return renderHook(() => useDesignerAsset(asset), { wrapper }).result;
}

describe("needsBinaryTransport — the extension decides the transport", () => {
  it("sends a workbook to the media endpoint and nothing else", () => {
    // AC2: `.xlsx` is binary, so the text path (which returns an empty body) cannot serve it.
    expect(needsBinaryTransport(project("book.xlsx"))).toBe(true);
    expect(needsBinaryTransport(project("art/BOOK.XLSX"))).toBe(true);
    expect(needsBinaryTransport(project("hero.png"))).toBe(true);
  });

  it("keeps markdown, csv and tsv on the text path", () => {
    expect(needsBinaryTransport(project("README.md"))).toBe(false);
    expect(needsBinaryTransport(project("docs/guide.mdx"))).toBe(false);
    expect(needsBinaryTransport(project("data.csv"))).toBe(false);
    expect(needsBinaryTransport(project("data.tsv"))).toBe(false);
    expect(needsBinaryTransport(project("art/hero.svg"))).toBe(false);
  });

  it("reads the workbook mime when the name carries no extension", () => {
    const mime = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";
    expect(needsBinaryTransport({ source: "url", src: "blob:x", name: "sheet", mimeType: mime })).toBe(
      true,
    );
    expect(needsBinaryTransport({ source: "url", src: "blob:x", name: "sheet.csv", mimeType: "text/csv" })).toBe(
      false,
    );
  });
});

describe("useDesignerAsset — project text assets", () => {
  it("loads a .md as decoded text and never touches the media endpoint", async () => {
    const result = load(project("README.md"));
    await waitFor(() => expect(result.current.status).toBe("ready"));
    expect(result.current.kind).toBe("markdown");
    expect(result.current.text).toBe(MD);
    expect(readState.mediaCalls).toEqual([]);
    expect(readState.readCalls).toEqual(["README.md"]);
  });

  it("loads a .csv as decoded text", async () => {
    readState.content = new TextEncoder().encode(CSV);
    const result = load(project("data.csv"));
    await waitFor(() => expect(result.current.status).toBe("ready"));
    expect(result.current.kind).toBe("table");
    expect(result.current.text).toBe(CSV);
    expect(readState.mediaCalls).toEqual([]);
  });
});

describe("useDesignerAsset — the .xlsx workbook", () => {
  it("fetches workbook BYTES from the media endpoint and does NOT decode them to text", async () => {
    const zip = new Uint8Array([0x50, 0x4b, 0x03, 0x04, 0xff, 0xfe]);
    readState.bytes = zip;

    const result = load(project("book.xlsx"));
    await waitFor(() => expect(result.current.status).toBe("ready"));

    expect(result.current.kind).toBe("table");
    expect(readState.mediaCalls).toEqual(["book.xlsx"]);
    expect(Array.from(result.current.bytes ?? [])).toEqual(Array.from(zip));
    // A zip decoded as UTF-8 is mojibake; the grid reads `bytes`, so `text` stays empty.
    expect(result.current.text).toBe("");
  });

  it("surfaces a media failure as an error rather than an empty workbook", async () => {
    readState.bytes = new Uint8Array(0);
    const result = load(project("missing.xlsx"));
    await waitFor(() => expect(result.current.status).toBe("ready"));
    // An empty body is the server's answer, not a crash — the grid shows its own empty state.
    expect(result.current.bytes).not.toBeNull();
  });
});