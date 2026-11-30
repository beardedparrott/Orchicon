// FilesPageNotice — markup contract of the page-level states (no jsdom: these
// are rendered to static markup, which is all a "role" / "data-state" assertion
// needs).

import { describe, expect, it } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { FilesPageNotice } from "./FilesPageNotice";
import type { FilesPageState } from "./filesPageState";

type NoticeState = Exclude<FilesPageState, { kind: "ready" }>;

function render(state: NoticeState): string {
  return renderToStaticMarkup(createElement(FilesPageNotice, { state }));
}

describe("FilesPageNotice", () => {
  it("renders a distinct block for every page-level state", () => {
    const html = render({ kind: "projects-loading" });
    expect(html).toContain('data-state="projects-loading"');
    expect(html).toContain('role="status"');
    expect(html).toContain("Loading projects…");
  });

  it("is the ONLY state that alerts: a failed project list is the real failure", () => {
    const error = render({ kind: "projects-error", message: "connection refused" });
    expect(error).toContain('role="alert"');
    expect(error).toContain('data-state="projects-error"');
    expect(error).toContain("connection refused");
    // Destructive tone, so it cannot be mistaken for one of the muted states.
    expect(error).toContain("text-destructive");

    for (const state of [
      { kind: "projects-loading" },
      { kind: "no-projects" },
      { kind: "no-selection" },
    ] as NoticeState[]) {
      expect(render(state)).not.toContain('role="alert"');
    }
  });

  it("sends an empty account somewhere useful instead of dead-ending", () => {
    const html = render({ kind: "no-projects" });
    expect(html).toContain('data-state="no-projects"');
    expect(html).toContain('href="/projects/new"');
  });

  it("prompts for a selection when projects exist but none is chosen", () => {
    const html = render({ kind: "no-selection" });
    expect(html).toContain('data-state="no-selection"');
    expect(html).toContain("Select a project");
    // Not the empty-account copy.
    expect(html).not.toContain("No projects yet");
  });

  it("states are mutually distinct in what they render", () => {
    const states: NoticeState[] = [
      { kind: "projects-loading" },
      { kind: "projects-error", message: "x" },
      { kind: "no-projects" },
      { kind: "no-selection" },
    ];
    const markers = states.map((s) => {
      const html = render(s);
      const m = /data-state="([^"]+)"/.exec(html);
      return m?.[1];
    });
    expect(new Set(markers).size).toBe(states.length);
  });
});
