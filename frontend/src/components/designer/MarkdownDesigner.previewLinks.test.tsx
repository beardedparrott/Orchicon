// @vitest-environment jsdom
// Does the Designer's markdown PREVIEW resolve project links?
//
// This file exists to answer one question with evidence instead of reasoning:
// MarkdownDesigner renders a bare <Markdown>{source}</Markdown>, and <Markdown>
// reads MarkdownProjectContext itself (components/markdown.tsx). The Designer pane
// is rendered INSIDE the page's provider (routes/ask-orchicon.tsx), so the context
// may already reach the preview without MarkdownDesigner threading anything.
//
// If it does, a relative link in a previewed document is already a clickable
// markdown-file-link and there is nothing to build. If it does not, this test is
// the failing proof that the context has to be wired through.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import { MarkdownDesigner } from "./MarkdownDesigner";
import {
  MarkdownProjectContext,
  type MarkdownProjectValue,
} from "@/components/markdownProjectContext";

afterEach(cleanup);

function project(): MarkdownProjectValue {
  return {
    projectId: "p1",
    projectDir: "/home/ops/game",
    onOpenFile: vi.fn(),
    onOpenInDesigner: vi.fn(),
  };
}

/** Render the designer in PREVIEW layout — the pane the operator asked about. */
function renderPreview(source: string, value: MarkdownProjectValue) {
  render(
    <MarkdownProjectContext.Provider value={value}>
      <MarkdownDesigner source={source} onChange={() => {}} />
    </MarkdownProjectContext.Provider>,
  );
  // Default layout is "split"; switch to preview so only the rendered pane shows.
  fireEvent.click(screen.getByRole("button", { name: /preview/i }));
  return value;
}

describe("MarkdownDesigner preview — does it inherit the project context?", () => {
  it("renders the preview pane at all", () => {
    renderPreview("# Title\n\nbody", project());
    const preview = screen.getByTestId("designer-markdown-preview");
    expect(preview.textContent).toContain("Title");
    // The source pane must be GONE in preview mode.
    expect(screen.queryByTestId("designer-markdown-source")).toBeNull();
  });

  it("shows a relative link as a clickable in-app action when a project is bound", () => {
    renderPreview("[the hero](art/hero.png)", project());
    // THIS IS THE ASSERTION THAT MATTERS. A non-clickable link renders as ordinary
    // text (markdown-file-link-unavailable, or a bare <span>), which is the gap.
    const link = screen.queryByTestId("markdown-file-link");
    expect(link, "a relative link in the preview should resolve against the bound project").not.toBeNull();
    expect(link!.getAttribute("data-path")).toBe("art/hero.png");
  });

  it("routes that link through the project's Designer callback when clicked", () => {
    const value = renderPreview("[the hero](art/hero.png)", project());
    const link = screen.getByTestId("markdown-file-link");
    fireEvent.click(link);
    // A .png is a Designer target, so this proves the whole chain works from the
    // preview pane: context → linkTarget → the page's openInDesigner.
    expect(value.onOpenInDesigner).toHaveBeenCalledWith("art/hero.png");
  });

  it("leaves links inert when NO project is bound", () => {
    // The context is null on a project-less page; a relative path cannot be resolved,
    // and guessing would be worse than showing plain text.
    render(
      <MarkdownDesigner source={"[the hero](art/hero.png)"} onChange={() => {}} />,
    );
    fireEvent.click(screen.getByRole("button", { name: /preview/i }));
    expect(screen.queryByTestId("markdown-file-link")).toBeNull();
  });
});
