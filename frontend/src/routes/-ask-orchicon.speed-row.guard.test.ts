// -ask-orchicon.speed-row.guard.test.ts — WHERE THE SPEED FIGURES SIT, WHICH JSdom CANNOT SEE.
//
// The `-` PREFIX IS LOAD-BEARING (TanStack Router's routeFileIgnorePrefix, the convention every other
// route-side test already follows). Without it the router plugin treats this file as a ROUTE and warns
// on every `vite build`.
//
// AskSpeedStats.test.tsx already pins what the component renders and how it is allowed to lay out.
// What it cannot pin is that the composer actually puts it in a place where wrapping cannot push the
// CONTROLS off-screen — a fact that exists only as wiring in a 5,000-line route this test setup
// cannot render. So: the figures must sit ABOVE the toolbar row, the toolbar's actions group must be
// shrink-proof, and the figures must not be hidden behind a responsive `hidden sm:inline` (the
// existing stat strip's rule, which would hide the sample count on a phone).
import fs from "node:fs";
import path from "node:path";

import { describe, expect, it } from "vitest";

const SRC = fs.readFileSync(path.join(__dirname, "ask-orchicon.tsx"), "utf8");

const SPEED_MARK = "<AskSpeedStats";
const TOOLBAR_MARK = "{/* Bottom toolbar — send/stop on left, mode dropdown on the right */}";

describe("ask-orchicon composer — the speed row wiring", () => {
  it("renders the figures at all, from the conversation-scoped hook", () => {
    expect(SRC).toContain(SPEED_MARK);
    // Session + model ref + the turn-completion trigger: the same three inputs the stat strip uses,
    // so the two rows can never describe different conversations.
    expect(SRC).toContain("useAskSpeedLive(convId, modelRef, isStreaming)");
  });

  it("sits ABOVE the toolbar, not inside it", () => {
    const at = SRC.indexOf(SPEED_MARK);
    const toolbar = SRC.indexOf(TOOLBAR_MARK);
    expect(at).toBeGreaterThan(-1);
    expect(toolbar).toBeGreaterThan(-1);
    expect(at).toBeLessThan(toolbar);
    // The toolbar's own container must come after the figures: inside it, the figures would compete
    // with Send for one line.
    const toolbarDiv = SRC.indexOf(
      '<div className="flex items-center justify-between gap-2 border-t border-border/40 px-3 py-2.5">',
      toolbar,
    );
    expect(at).toBeLessThan(toolbarDiv);
  });

  it("keeps the toolbar's action group shrink-proof so Send cannot be squeezed off-screen", () => {
    const toolbar = SRC.indexOf(TOOLBAR_MARK);
    const group = SRC.slice(toolbar, toolbar + 1400);
    expect(group).toContain('<div className="flex shrink-0 items-center gap-1.5">');
  });

  it("is gated on a conversation existing (no figures on the hero)", () => {
    const at = SRC.indexOf(SPEED_MARK);
    const before = SRC.slice(Math.max(0, at - 900), at);
    expect(before).toContain("{convId && (");
  });
});
