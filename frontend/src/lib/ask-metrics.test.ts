// ask-metrics.test.ts — AC 8, the CLIENT-side rule for the Ask composer's
// context-window lookup: THE ADAPTER SEGMENT PICKS THE SOURCE AND IS NEVER
// CROSSED.
//
// The real occurrence this pins: the composer strip's window lookup fell back
// from the native providers view to AIGatewayService.ListOpenCodeModels — which
// SHELLS OUT TO THE OPENCODE BINARY. On a box with no opencode that lookup
// cannot answer at all, so for an `orchicon` ref the cross-source fallback
// silently reintroduces the exact dependency the native adapter exists to
// remove. It was caught by the operator, not by any test.
//
// The three data hooks are MOCKED, so the assertions are about WHICH SOURCE the
// hook ENABLES for a given ref — the exact decision under audit. The probe is
// rendered with react-dom/server, which runs render synchronously with no DOM
// and never fires the (mocked) queries.
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";

const spy = vi.hoisted(() => ({
  provider: [] as Array<{ providerId: string; enabled: boolean }>,
  cli: [] as Array<{ adapter?: string; provider?: string; enabled: boolean }>,
  // Mutable sourcing_kinds answer so each case can stage the server state it pins.
  sourcingKinds: undefined as string[] | undefined,
}));

vi.mock("@/api/clients", () => ({ aiGatewayClient: {} }));
vi.mock("@/api/providers", () => ({
  useProviderModels: (providerId: string, enabled = true) => {
    spy.provider.push({ providerId, enabled });
    return { data: { models: [{ id: "deepseek-flash" }, { id: "gemini-4-neon-high", context: 1048576 }] } };
  },
}));
vi.mock("@/api/aigateway", () => ({
  useListAdapterKinds: () => ({ data: spy.sourcingKinds === undefined ? undefined : { sourcingKinds: spy.sourcingKinds } }),
  useListOpenCodeModels: (adapter?: string, provider?: string, enabled = true) => {
    spy.cli.push({ adapter, provider, enabled });
    return {
      data: [{ id: "claude-sonnet-4", modelRef: "anthropic/claude-sonnet-4", limits: { context: 200000 } }],
    };
  },
}));

import { isCatalogSourced, useModelContextWindow } from "@/lib/ask-metrics";

function Probe({ modelRef }: { modelRef: string }) {
  useModelContextWindow(modelRef);
  return null;
}

function render(ref: string) {
  spy.provider.length = 0;
  spy.cli.length = 0;
  renderToStaticMarkup(createElement(Probe, { modelRef: ref }));
}

describe("isCatalogSourced — the routing rule itself", () => {
  it("trusts the server's sourcing_kinds when loaded", () => {
    expect(isCatalogSourced("antigravity", ["orchicon", "claude", "antigravity"])).toBe(true);
    expect(isCatalogSourced("agentic", ["orchicon", "claude", "antigravity"])).toBe(false);
  });

  it("falls back to the known catalog-sourced kinds before the kinds query resolves", () => {
    expect(isCatalogSourced("orchicon", undefined)).toBe(true);
    expect(isCatalogSourced("claude", undefined)).toBe(true);
    expect(isCatalogSourced("antigravity", undefined)).toBe(true);
    expect(isCatalogSourced("opencode", undefined)).toBe(false);
  });
});

describe("useModelContextWindow source selection (AC 8)", () => {
  beforeEach(() => {
    spy.provider.length = 0;
    spy.cli.length = 0;
    spy.sourcingKinds = undefined;
  });

  it("enables ONLY the native providers view for an orchicon ref — never the CLI", () => {
    render("orchicon/deepseek/deepseek-flash");
    // The native source is the one read, with the ref's own provider.
    expect(spy.provider).toEqual([{ providerId: "deepseek", enabled: true }]);
    // The CLI-backed source is DISABLED — an orchicon ref must never reach it.
    expect(spy.cli.every((c) => c.enabled === false)).toBe(true);
  });

  it("routes antigravity AND claude refs through the providers sourcing view (never the CLI)", () => {
    // Staged WITHOUT sourcingKinds: the old code sent both of these to
    // ListOpenCodeModels even before the kinds query resolved. The fallback
    // must already keep them on the catalog path.
    for (const ref of ["antigravity/google/gemini-4-neon-high", "claude/anthropic/claude-sonnet-4"]) {
      render(ref);
      expect(spy.provider.some((c) => c.enabled)).toBe(true);
      expect(spy.cli.every((c) => c.enabled === false)).toBe(true);
    }
  });

  it("routes antigravity through the providers view when the server says so", () => {
    spy.sourcingKinds = ["orchicon", "claude", "antigravity"];
    render("antigravity/google/gemini-4-neon-high");
    expect(spy.provider).toEqual([{ providerId: "google", enabled: true }]);
    expect(spy.cli.every((c) => c.enabled === false)).toBe(true);
  });

  it("routes a CLI-owned kind through the CLI even when sourcing_kinds is loaded", () => {
    spy.sourcingKinds = ["orchicon", "claude", "antigravity"];
    render("opencode/anthropic/claude-sonnet-4");
    expect(spy.cli).toEqual([{ adapter: "opencode", provider: "anthropic", enabled: true }]);
    expect(spy.provider.every((c) => c.enabled === false)).toBe(true);
  });

  it("enables CLI discovery for a legacy opencode ref (the recorded exception)", () => {
    render("opencode/anthropic/claude-sonnet-4");
    // For the opencode adapter the CLI is the authority on its own models.
    expect(spy.cli).toEqual([{ adapter: "opencode", provider: "anthropic", enabled: true }]);
    // …and the native source is the one disabled.
    expect(spy.provider.every((c) => c.enabled === false)).toBe(true);
  });

  it("resolves the Antigravity context window from the sourcing view (1048576, never 0)", () => {
    spy.sourcingKinds = ["orchicon", "claude", "antigravity"];
    let window = -1;
    function WindowProbe({ modelRef }: { modelRef: string }) {
      window = useModelContextWindow(modelRef);
      return null;
    }
    renderToStaticMarkup(createElement(WindowProbe, { modelRef: "antigravity/google/gemini-4-neon-high" }));
    expect(window).toBe(1048576);
  });

  it("enables NEITHER source for a ref with no resolvable provider/model", () => {
    render("llama3");
    expect(spy.provider.every((c) => c.enabled === false)).toBe(true);
    expect(spy.cli.every((c) => c.enabled === false)).toBe(true);
  });
});
