// projectFiles.media.test.ts — the Designer Mode media/blob helpers.
//
// WHAT THESE ASSERT, AND WHY IT MATTERS:
//   1. The Authorization header is present. <img src> cannot carry a bearer,
//      so these helpers fetch WITH the header and hand back an object URL. A
//      regression that drops the header turns every protected image into a 401.
//   2. URL encoding is right in BOTH directions: a blob ref is a PATH (its
//      slashes must survive — the route is GET /api/v1/blobs/{ref...}), while a
//      media path is a QUERY parameter (its slashes must be encoded). Mixing the
//      two up 404s every request, and the failure is silent in the UI.
//   3. A non-2xx response rejects instead of returning an object URL over an
//      error body.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  blobRefUrl,
  fetchBlobObjectURL,
  fetchProjectMediaObjectURL,
  mediaUrl,
} from "@/api/projectFiles";
import { clearAccessToken, setAccessToken } from "@/auth/session";

// fetch spy: records the URL + init of every call and answers with a Blob.
let fetchCalls: Array<{ url: string; init?: RequestInit }> = [];

beforeEach(() => {
  fetchCalls = [];
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    fetchCalls.push({ url, init });
    return {
      ok: true,
      status: 200,
      blob: async () => new Blob([new Uint8Array([1, 2, 3])], { type: "image/png" }),
    };
  });
  // Node (>=18) ships a native URL.createObjectURL that returns blob:nodedata:…,
  // so the conditional stub would never install. Override it UNCONDITIONALLY with
  // a deterministic token so the assertions below are about the helper's contract
  // (it returns whatever createObjectURL gives back), not the platform's format.
  Object.defineProperty(URL, "createObjectURL", {
    configurable: true,
    value: (b: Blob) => `object:${b.size}`,
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
  clearAccessToken();
});

describe("URL construction", () => {
  it("blob refs keep their slashes (they are a path, not a query)", () => {
    const url = blobRefUrl("ask_orchicon/tnt_a/conv1/sprite.png");
    expect(url.endsWith("/api/v1/blobs/ask_orchicon/tnt_a/conv1/sprite.png")).toBe(true);
    expect(url).not.toContain("%2F"); // whole-string encoding would 404 the route
  });

  it("blob ref segments that need it are still percent-encoded", () => {
    const url = blobRefUrl("ask_orchicon/tnt_a/conv1/a b.png");
    expect(url).toContain("a%20b.png");
    expect(url).toContain("/conv1/"); // slashes survive around it
  });

  it("media paths are encoded as a query parameter (slashes included)", () => {
    const url = mediaUrl("p 1", "assets/img 主.png");
    expect(url).toContain("/api/v1/projects/p%201/media?path=");
    expect(url).toContain(encodeURIComponent("assets/img 主.png"));
  });
});

describe("authed fetch helpers", () => {
  it("fetchBlobObjectURL sends the bearer header and returns an object URL", async () => {
    setAccessToken("tok-123");
    const objUrl = await fetchBlobObjectURL("ask_orchicon/tnt_a/conv1/sprite.png");
    expect(objUrl).toMatch(/^object:/);
    expect(fetchCalls).toHaveLength(1);
    const headers = fetchCalls[0].init?.headers as Record<string, string>;
    expect(headers.Authorization).toBe("Bearer tok-123");
  });

  it("fetchProjectMediaObjectURL sends the bearer header and returns an object URL", async () => {
    setAccessToken("tok-456");
    const objUrl = await fetchProjectMediaObjectURL("p1", "assets/a.png");
    expect(objUrl).toMatch(/^object:/);
    expect(fetchCalls).toHaveLength(1);
    expect(fetchCalls[0].url).toContain("/api/v1/projects/p1/media?path=assets%2Fa.png");
    const headers = fetchCalls[0].init?.headers as Record<string, string>;
    expect(headers.Authorization).toBe("Bearer tok-456");
  });

  it("rejects on a non-2xx response instead of object-URLing an error body", async () => {
    vi.stubGlobal("fetch", async () => ({ ok: false, status: 403, blob: async () => new Blob() }));
    await expect(
      fetchBlobObjectURL("ask_orchicon/tnt_a/conv1/secret.png"),
    ).rejects.toThrow(/403/);
    await expect(
      fetchProjectMediaObjectURL("p1", "a.png"),
    ).rejects.toThrow(/403/);
  });
});