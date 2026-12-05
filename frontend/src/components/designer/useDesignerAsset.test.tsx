// @vitest-environment jsdom
// useDesignerAsset.test.tsx — the LOAD path for a URL-sourced asset, which is what
// "Open in Designer" on a chat tile and an MCP/tool image block hand the Designer.
//
// WHY THIS FILE EXISTS: QA found these assets opening BLANK (empty editor, broken
// preview). The bytes arrived and were never turned into a document — the byte
// branch of `useDesignerAsset` returned `text: ""` for a text asset, so SvgDesigner
// and HtmlDesigner were handed an empty source. Every test below asserts the DECODED
// TEXT, because "it loaded" and "it is empty" look identical from `status: ready`
// alone, which is exactly how the bug survived the first pass.
//
// A `data:` URI is used for the text cases on purpose: it exercises the real
// `fetchMediaSrcBytes` → `dataUriToBytes` transport with no network and no fetch
// stub, so what is asserted is the production decoding path, not a mock's.
//
// Two repo-specific test rules apply (see memory: "frontend vitest: no globals"):
// this file opts into jsdom itself and calls `cleanup` itself.

import { afterEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";

import type { DesignerAsset } from "@/lib/designer/asset";

import { useDesignerAsset } from "./useDesignerAsset";

afterEach(cleanup);
afterEach(() => {
  vi.unstubAllGlobals();
});

const SVG = `<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"><rect width="8" height="8" fill="#38bdf8"/></svg>`;
const HTML = `<!doctype html><html><body><h1>Hero</h1></body></html>`;

/** A real `data:` URI, so the base64 leg of `dataUriToBytes` is what is tested. */
function dataUri(mime: string, text: string): string {
  return `data:${mime};base64,${btoa(text)}`;
}

/** A query client with retries and cache timers off, per the repo's test harness. */
function makeWrapper() {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0, staleTime: 0, refetchOnWindowFocus: false },
      mutations: { retry: false },
    },
  });
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
}

function load(asset: DesignerAsset | null) {
  const wrapper = makeWrapper();
  const view = renderHook(() => useDesignerAsset(asset), { wrapper });
  return view.result;
}

describe("useDesignerAsset — URL assets (chat attachment / MCP image)", () => {
  it("decodes a URL SVG attachment into editable text", async () => {
    const result = load({
      source: "url",
      src: dataUri("image/svg+xml", SVG),
      name: "hero.svg",
      mimeType: "image/svg+xml",
    });

    await waitFor(() => expect(result.current.status).toBe("ready"));
    expect(result.current.kind).toBe("svg");
    // THE REGRESSION: this was "" while `bytes` held the document.
    expect(result.current.text).toBe(SVG);
    expect(result.current.bytes?.length).toBeGreaterThan(0);
    expect(result.current.error).toBeNull();
  });

  it("decodes a URL HTML attachment into editable text", async () => {
    const result = load({
      source: "url",
      src: dataUri("text/html", HTML),
      name: "index.html",
      mimeType: "text/html",
    });

    await waitFor(() => expect(result.current.status).toBe("ready"));
    expect(result.current.kind).toBe("html");
    expect(result.current.text).toBe(HTML);
  });

  it("decodes a MIME-only src with no extension — the MCP/tool image block", async () => {
    // An MCP image block carries a src and a MIME type but a name that is not a
    // path (`image.png`, an opaque blob ref), so the kind can only come from the
    // MIME type. The text must still be decoded.
    const result = load({
      source: "url",
      src: dataUri("image/svg+xml", SVG),
      name: "attachment",
      mimeType: "image/svg+xml",
    });

    await waitFor(() => expect(result.current.status).toBe("ready"));
    expect(result.current.kind).toBe("svg");
    expect(result.current.text).toBe(SVG);
  });

  it("keeps bytes and does NOT decode text for a binary URL asset", async () => {
    // A png is a pixel document: the bytes are for the editor, and a latin-1-ish
    // string of them would be nonsense in a code pane.
    const bytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3]);
    let binary = "";
    for (const b of bytes) binary += String.fromCharCode(b);
    const result = load({
      source: "url",
      src: `data:image/png;base64,${btoa(binary)}`,
      name: "sprite.png",
      mimeType: "image/png",
    });

    await waitFor(() => expect(result.current.status).toBe("ready"));
    expect(result.current.kind).toBe("pixel");
    expect(result.current.bytes).not.toBeNull();
    expect(result.current.text).toBe("");
  });

  it("surfaces a failed fetch as an error, never as an empty document", async () => {
    vi.stubGlobal("fetch", async () => ({ ok: false, status: 404 }));
    const result = load({
      source: "url",
      src: "https://example.test/hero.svg",
      name: "hero.svg",
      mimeType: "image/svg+xml",
    });

    await waitFor(() => expect(result.current.status).toBe("error"));
    expect(result.current.text).toBe("");
    expect(result.current.error).toMatch(/404/);
  });

  it("stays idle for no asset and issues no query", async () => {
    const result = load(null);
    expect(result.current.status).toBe("idle");
    expect(result.current.kind).toBeNull();
    expect(result.current.bytes).toBeNull();
  });
});