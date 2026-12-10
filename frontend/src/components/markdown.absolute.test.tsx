// @vitest-environment jsdom
// A markdown link to an agent's own directory must open, not 404.
//
// The reported symptom: a link in a transcript to a file antigravity wrote under
// ~/.gemini/... opened the Designer and said "asset fetch failed: 404" — because it was
// routed to the CONVERSATION ARTIFACT endpoint, which can only serve the conversation's Ask
// directory. This asserts the link becomes an absolute-link button instead.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import { Markdown } from "./markdown";
import { MarkdownProjectContext, type MarkdownProjectValue } from "./markdownProjectContext";

afterEach(cleanup);

// A PLACEHOLDER HOME, deliberately — see the note in projectLinks.absolute.test.ts.
const PLAN =
  "/home/ops/.gemini/antigravity-cli/brain/4d8b548e-2355-45ff-b03e-eb73a9e25061/plan.md";

function project(over: Partial<MarkdownProjectValue> = {}): MarkdownProjectValue {
  return {
    projectId: "p1",
    projectDir: "/home/ops/game",
    onOpenFile: vi.fn(),
    onOpenInDesigner: vi.fn(),
    onOpenArtifact: vi.fn(),
    onOpenAbsolute: vi.fn(),
    ...over,
  };
}

function renderWith(src: string, value: MarkdownProjectValue) {
  render(
    <MarkdownProjectContext.Provider value={value}>
      <Markdown>{src}</Markdown>
    </MarkdownProjectContext.Provider>,
  );
  return value;
}

describe("a link to an agent-written plan", () => {
  it("renders as an ABSOLUTE link, not an artifact link", () => {
    renderWith(`[the plan](${PLAN})`, project());
    const btn = screen.getByTestId("markdown-absolute-link");
    expect(btn.getAttribute("data-path")).toBe(PLAN);
    // And emphatically NOT the artifact route, which is what 404ed.
    expect(screen.queryByTestId("markdown-artifact-link")).toBeNull();
  });

  it("calls onOpenAbsolute with the path", () => {
    const v = renderWith(`[the plan](${PLAN})`, project());
    fireEvent.click(screen.getByTestId("markdown-absolute-link"));
    expect(v.onOpenAbsolute).toHaveBeenCalledWith(PLAN);
  });

  it("stays inert text when the page offers no absolute opener", () => {
    // A host that cannot edit outside projects (the TUI) omits the callback; the link must
    // not become a dead button.
    renderWith(`[the plan](${PLAN})`, project({ onOpenAbsolute: undefined }));
    expect(screen.queryByTestId("markdown-absolute-link")).toBeNull();
  });

  it("still routes an Ask-directory link through onOpenAbsolute's sibling unchanged", () => {
    // An artifact link is absolute too, so it resolves as both; the click must go to ONE
    // handler and it must be the absolute one, because the artifact endpoint cannot serve a
    // path outside its directory either.
    const v = renderWith("[a](/tmp/orchicon-ask/c1/notes.md)", project());
    const btn = screen.getByTestId("markdown-absolute-link");
    fireEvent.click(btn);
    expect(v.onOpenAbsolute).toHaveBeenCalledWith("/tmp/orchicon-ask/c1/notes.md");
  });
});
