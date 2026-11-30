// DiffSidebar's half of the SHARED TWO-RAIL CLAMP (AC3).
//
// Kept in its OWN file on purpose: `DiffSidebar.railHandle.test.tsx` is a
// protected pre-existing contract that this task must leave byte-identical, so
// the new assertions live here instead of being appended there. Same repo idiom
// (renderToStaticMarkup + source assertions, no jsdom).

import { describe, expect, it } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import fs from "node:fs";
import path from "node:path";

import { DiffSidebar } from "./DiffSidebar";

const SRC = fs.readFileSync(path.join(__dirname, "DiffSidebar.tsx"), "utf8");
const HOOK_SRC = fs.readFileSync(
  path.join(__dirname, "../../lib/diff/useRailResize.ts"),
  "utf8",
);

function render(overrides: Record<string, unknown> = {}) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false } },
  });
  return renderToStaticMarkup(
    createElement(
      QueryClientProvider,
      { client },
      createElement(DiffSidebar, {
        open: true,
        onClose: () => {},
        ownerKind: "execution",
        ownerId: "exec-1",
        tab: "diff",
        onTabChange: () => {},
        selectedPath: "",
        onSelectPath: () => {},
        ...overrides,
      }),
    ),
  );
}

describe("DiffSidebar — the shared two-rail clamp (AC3)", () => {
  it("marks itself as a RESIZABLE RAIL, not a fixed sibling of the row", () => {
    // The FILE rail's clamp measures the row's children to reserve its fixed
    // siblings. Without this marker the diff rail's width would be counted as
    // fixed AND passed as `pairedWidth` — double-booked, so the file rail's
    // reservation would shrink every time the diff rail was dragged.
    expect(render()).toContain('data-resizable-rail="diff"');
    expect(SRC).toContain('data-resizable-rail="diff"');
  });

  it("accepts the other rail's width and passes it to the shared clamp", () => {
    expect(SRC).toContain("pairedWidth?: number | null;");
    expect(SRC).toContain("pairedWidth: pairedWidth ?? null,");
    // `side: "left"` is explicit so the hook's right-side geometry (which
    // measures from the rail's own right edge) can never be selected here.
    expect(SRC).toContain('side: "left",');
  });

  it("still derives its ceiling from the shared clamp, not a local one", () => {
    // The single source of truth is clampTwoRails in lib/diff/railResize; a hook
    // that clamped on its own would re-introduce the squeeze while every pure
    // test stayed green (proven in lib/diff/useRailResize.test.ts).
    expect(HOOK_SRC).toContain("clampTwoRails({");
  });
});
