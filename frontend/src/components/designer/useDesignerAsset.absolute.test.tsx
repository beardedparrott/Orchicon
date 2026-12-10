// @vitest-environment jsdom
// An ABSOLUTE text asset must decode to text — not render as empty.
//
// THE BUG: needsBinaryTransport returned true for EVERY absolute asset, on the reasoning
// that "there is no project text reader for it, so its bytes always come from the
// absolute-file endpoint". That confused the TRANSPORT with the FORMAT. The fetch then
// succeeded and the bytes were decoded to "" because `!binary` was false, so a perfectly
// valid 1.6 KB markdown file showed as "Empty Markdown file" in the Designer.
//
// The distinction these tests pin: an absolute asset is binary only when its KIND is binary,
// exactly as a project asset is. Transport is where bytes come from; kind is what they are.

import { afterEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";

const PLAN = "# Plan\n\nA real document, with content.\n";

vi.mock("@/api/projectFiles", () => ({
  useReadProjectFile: () => ({ isLoading: false, error: null, data: undefined }),
  useWriteProjectFile: () => ({ isPending: false, mutateAsync: vi.fn() }),
  fetchProjectMediaBytes: vi.fn(async () => new Uint8Array(0)),
  fetchMediaSrcBytes: vi.fn(async () => new Uint8Array(0)),
  // The absolute endpoint returns the file's REAL bytes.
  fetchAbsoluteFileBytes: vi.fn(async () => new TextEncoder().encode(PLAN)),
}));

import { needsBinaryTransport, useDesignerAsset } from "./useDesignerAsset";

afterEach(cleanup);

function wrapper({ children }: { children: ReactNode }) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } },
  });
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

const absoluteMd = { source: "absolute" as const, path: "/tmp/agent-work/designer_test_plan.md" };

describe("needsBinaryTransport — transport is not format", () => {
  it("an absolute MARKDOWN file is NOT binary", () => {
    // The one-line cause of the empty editor.
    expect(needsBinaryTransport(absoluteMd)).toBe(false);
  });

  it("an absolute PNG IS binary", () => {
    expect(needsBinaryTransport({ source: "absolute", path: "/tmp/shot.png" })).toBe(true);
  });

  it("an absolute xlsx is binary, like a project one", () => {
    expect(needsBinaryTransport({ source: "absolute", path: "/tmp/book.xlsx" })).toBe(true);
  });

  it("an absolute .csv is text, not binary", () => {
    expect(needsBinaryTransport({ source: "absolute", path: "/tmp/data.csv" })).toBe(false);
  });
});

describe("useDesignerAsset — an absolute markdown file has its content", () => {
  it("reaches ready with the decoded TEXT, not an empty string", async () => {
    const { result } = renderHook(() => useDesignerAsset(absoluteMd), { wrapper });

    await waitFor(() => expect(result.current.status).toBe("ready"));
    // THE ASSERTION THE OPERATOR CARES ABOUT: the document is not empty.
    expect(result.current.text).toBe(PLAN);
    expect(result.current.text.length).toBeGreaterThan(0);
    expect(result.current.text).toContain("# Plan");
  });

  it("classifies it as markdown, so the document surface renders", async () => {
    const { result } = renderHook(() => useDesignerAsset(absoluteMd), { wrapper });
    await waitFor(() => expect(result.current.status).toBe("ready"));
    expect(result.current.kind).toBe("markdown");
  });

  it("still carries the raw bytes, for the save path", async () => {
    const { result } = renderHook(() => useDesignerAsset(absoluteMd), { wrapper });
    await waitFor(() => expect(result.current.status).toBe("ready"));
    expect(result.current.bytes).not.toBeNull();
    expect(result.current.bytes!.length).toBe(PLAN.length);
  });
});
