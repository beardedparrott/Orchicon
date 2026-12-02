// FileRail's half of the SHARED TWO-RAIL CLAMP (AC3).
//
// A separate file on purpose: `FileRail.test.tsx` is Task 2's contract for the
// component and this task extends it rather than editing it. Same repo idiom
// (renderToStaticMarkup + source assertions, no jsdom).

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { FileRail } from "./FileRail";

const SRC = fs.readFileSync(path.join(__dirname, "FileRail.tsx"), "utf8");

function render(over: Partial<Parameters<typeof FileRail>[0]> = {}): string {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false, staleTime: Infinity } },
  });
  return renderToStaticMarkup(
    createElement(
      QueryClientProvider,
      { client: qc },
      createElement(FileRail, {
        projectId: "p1",
        open: true,
        onClose: () => {},
        tab: "tree",
        onTabChange: () => {},
        selectedPath: "",
        onSelectPath: () => {},
        side: "right",
        ...over,
      }),
    ),
  );
}

describe("FileRail — the shared two-rail clamp (AC3)", () => {
  it("marks itself as a RESIZABLE RAIL, not a fixed sibling of the row", () => {
    // The DIFF rail's clamp measures the row's children to reserve its fixed
    // siblings. Without this marker the file rail's width would be counted as
    // fixed AND passed as `pairedWidth` — double-booked, and the diff rail's
    // reservation would then depend on the file rail's live drag.
    expect(render()).toContain('data-resizable-rail="file"');
    expect(SRC).toContain('data-resizable-rail="file"');
  });

  it("accepts the other rail's width for the shared two-rail clamp", () => {
    // AC3: two independently-clamped rails each reserve MIN_CHAT_WIDTH out of the
    // same row and squeeze the chat column between them. The rail takes the
    // other rail's stored width and hands it to the shared clamp.
    expect(SRC).toContain("pairedWidth?: number | null;");
    expect(SRC).toContain("pairedWidth: pairedWidth ?? null,");
  });

});
