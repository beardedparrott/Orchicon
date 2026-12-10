// @vitest-environment jsdom
// markdown.links.test.tsx — the `a` renderer on a page WITH a project bound.
//
// WHY SEPARATE from markdown.img.test.tsx: that file pins the image policy. This one pins the LINK
// policy, which is the other half of the same feature and fails differently — an image refusal is
// visible (a `[image not rendered: …]` chip), whereas a bad link is a silent navigation to a 404
// that looks like a broken transcript.
//
// THE ONE ASSERTION THAT MATTERS MOST is the last one: NO element in the document ever carries an
// href starting with `file:`. Every other rule in MarkdownLink exists to guarantee that, and a
// regression here would put the operator's directory layout in front of a browser that cannot open
// it — or worse, hand it a URL that leaks the path to a destination the model chose.
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import { Markdown } from "@/components/markdown";
import {
  MarkdownProjectContext,
  type MarkdownProjectValue,
} from "@/components/markdownProjectContext";

afterEach(cleanup);

const PROJECT_DIR = "/proj";

/** project — a bound project whose callbacks are spied on by the caller. */
function makeProject(overrides: Partial<MarkdownProjectValue> = {}): MarkdownProjectValue {
  return {
    projectId: "p1",
    projectDir: PROJECT_DIR,
    onOpenFile: vi.fn(),
    onOpenInDesigner: vi.fn(),
    ...overrides,
  };
}

/** renderWith — <Markdown> inside a MarkdownProjectContext.Provider, as the Ask route does. */
function renderWith(children: string, project: MarkdownProjectValue | null) {
  return render(
    <MarkdownProjectContext.Provider value={project}>
      <Markdown>{children}</Markdown>
    </MarkdownProjectContext.Provider>,
  );
}

describe("Markdown links with a project bound — file links become in-app actions", () => {
  it("renders a file:// link as a button that opens File View with its line range", () => {
    const project = makeProject();
    renderWith(`[the entry point](file://${PROJECT_DIR}/src/a.ts#L10-L20)`, project);

    const btn = screen.getByTestId("markdown-file-link");
    expect(btn.getAttribute("data-path")).toBe("src/a.ts");
    expect(btn.getAttribute("data-target")).toBe("files");
    fireEvent.click(btn);
    expect(project.onOpenFile).toHaveBeenCalledWith("src/a.ts", { start: 10, end: 20 });
    expect(project.onOpenInDesigner).not.toHaveBeenCalled();
  });

  it("opens a design-format link in the Designer instead", () => {
    for (const [path, ext] of [
      ["art/hero.png", ".png"],
      ["art/hero.jpg", ".jpg"],
      ["art/hero.jpeg", ".jpeg"],
      ["art/hero.webp", ".webp"],
      ["art/hero.gif", ".gif"],
      ["art/hero.svg", ".svg"],
      ["art/sprite.aseprite", ".aseprite"],
      ["page/index.html", ".html"],
      ["page/index.htm", ".htm"],
    ] as const) {
      const project = makeProject();
      const { unmount } = renderWith(`[open](${path})`, project);
      const btn = screen.getByTestId("markdown-file-link");
      expect(btn.getAttribute("data-target"), ext).toBe("designer");
      fireEvent.click(btn);
      expect(project.onOpenInDesigner, ext).toHaveBeenCalledWith(path);
      unmount();
    }
  });

  it("opens a markdown link in the Designer's document surface", () => {
    // `.md`/`.mdx` used to land in File View (read-only render). The Designer renders the
    // document AND exposes its source, so a clicked document belongs there.
    for (const path of ["README.md", "./docs/guide.mdx", "notes/spec.md"] as const) {
      const project = makeProject();
      const { unmount } = renderWith(`[doc](${path})`, project);
      const btn = screen.getByTestId("markdown-file-link");
      expect(btn.getAttribute("data-target"), path).toBe("designer");
      fireEvent.click(btn);
      expect(project.onOpenInDesigner, path).toHaveBeenCalledWith(
        path.replace(/^\.\//, ""),
      );
      expect(project.onOpenFile, path).not.toHaveBeenCalled();
      unmount();
    }
  });

  it("opens a non-design project file in File View, relative and ./-rooted alike", () => {
    for (const [path, resolved] of [
      ["src/main.ts", "src/main.ts"],
      ["notes.txt", "notes.txt"],
    ] as const) {
      const project = makeProject();
      const { unmount } = renderWith(`[see](${path})`, project);
      const btn = screen.getByTestId("markdown-file-link");
      expect(btn.getAttribute("data-target"), path).toBe("files");
      fireEvent.click(btn);
      expect(project.onOpenFile, path).toHaveBeenCalledWith(resolved, null);
      unmount();
    }
  });

  it("names the path, the range and the destination in the tooltip", () => {
    // A markdown link now names the Designer, because that is where it opens.
    renderWith(`[x](README.md#L3-L7)`, makeProject());
    expect(screen.getByTestId("markdown-file-link").getAttribute("title")).toBe(
      "Open README.md lines 3-7 in Designer",
    );
    // A source file still names File View — the label follows the destination, not the link.
    renderWith(`[y](src/a.ts#L3-L7)`, makeProject());
    expect(screen.getAllByTestId("markdown-file-link").at(-1)!.getAttribute("title")).toBe(
      "Open src/a.ts lines 3-7 in File View",
    );
  });
});

describe("Markdown links — what stays a real anchor", () => {
  it("keeps an https link as an anchor opening in a new tab", () => {
    renderWith(`[docs](https://example.com/a)`, makeProject());
    const a = screen.getByRole("link");
    expect(a.getAttribute("href")).toBe("https://example.com/a");
    expect(a.getAttribute("target")).toBe("_blank");
  });

  it("keeps an in-app SPA route as an anchor WITHOUT target=_blank (the router owns it)", () => {
    // Opening /work-items/1 in a new tab would lose the SPA's state for no reason — it is a route
    // in this app, not somewhere else.
    renderWith(`[the item](/work-items/123)`, makeProject());
    const a = screen.getByRole("link");
    expect(a.getAttribute("href")).toBe("/work-items/123");
    expect(a.getAttribute("target")).toBeNull();
  });

  it("keeps a bare #fragment as an anchor", () => {
    renderWith(`[jump](#section)`, makeProject());
    expect(screen.getByRole("link").getAttribute("href")).toBe("#section");
  });
});

describe("Markdown links — what must never be a link", () => {
  it("renders a file:// OUTSIDE projectDir as inert text, never an anchor", () => {
    renderWith(`[secret](file:///etc/passwd)`, makeProject());
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.getByTestId("markdown-file-link-unavailable").textContent).toBe("secret");
  });

  it("renders a path that escapes projectDir as inert text", () => {
    renderWith(`[up](../outside.ts)`, makeProject());
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.getByTestId("markdown-file-link-unavailable")).toBeTruthy();
  });

  it("renders a project-ish link as plain text when NO project is bound", () => {
    // Without a project there is nothing to resolve against, so the honest rendering is text. The
    // important half is that it is still not <a href="file://…">.
    renderWith(`[secret](file://${PROJECT_DIR}/a.ts)`, null);
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.getByTestId("markdown-file-link-unavailable")).toBeTruthy();
  });

  it("NEVER puts a file: href in the document, with or without a project", () => {
    // The whole feature is "no literal file:// links". This is the assertion that survives a
    // refactor of every branch above it.
    const md = [
      `[a](file://${PROJECT_DIR}/a.ts)`,
      `[b](file:///etc/passwd)`,
      `[c](src/a.ts)`,
      `[d](art/hero.png)`,
      `[e](/work-items/1)`,
      `[f](https://example.com)`,
    ].join(" ");
    for (const project of [makeProject(), null]) {
      const { container, unmount } = renderWith(md, project);
      const hrefs = [...container.querySelectorAll("a")].map((a) => a.getAttribute("href") ?? "");
      expect(hrefs.filter((h) => h.toLowerCase().startsWith("file:")), String(project)).toEqual([]);
      unmount();
    }
  });
});

describe("Markdown links — conversation artifact links open the Designer (AC2)", () => {
  // An artifact is an absolute markdown path OUTSIDE projectDir — the conversation's Ask
  // directory — served by GET /api/v1/ask/conversations/{id}/artifact. The branch is gated on
  // the page supplying onOpenArtifact, and resolveArtifactLink refuses everything inside the
  // project, so project links, SPA routes and non-markdown files are unaffected. It runs
  // BEFORE the SPA-route branch, because an absolute path outside projectDir would otherwise
  // be mistaken for an in-app route.
  const ART = "/tmp/orchicon-ask/C1/plan.md";

  it("renders an artifact link as a button that opens it in the Designer", () => {
    const onOpenArtifact = vi.fn();
    const project = makeProject({ onOpenArtifact });
    renderWith(`[the plan](file://${ART})`, project);

    const btn = screen.getByTestId("markdown-artifact-link");
    expect(btn.getAttribute("data-path")).toBe(ART);
    expect(btn.getAttribute("title")).toBe(`Open ${ART} in Designer`);
    fireEvent.click(btn);
    expect(onOpenArtifact).toHaveBeenCalledWith(ART);
    expect(project.onOpenFile).not.toHaveBeenCalled();
    expect(project.onOpenInDesigner).not.toHaveBeenCalled();
  });

  it("accepts the raw absolute path form too, and .mdx as well", () => {
    for (const [md, path] of [
      [`[p](${ART})`, ART],
      [`[g](file:///tmp/orchicon-ask/C1/guide.mdx)`, "/tmp/orchicon-ask/C1/guide.mdx"],
    ] as const) {
      const onOpenArtifact = vi.fn();
      const { unmount } = renderWith(md, makeProject({ onOpenArtifact }));
      fireEvent.click(screen.getByTestId("markdown-artifact-link"));
      expect(onOpenArtifact).toHaveBeenCalledWith(path);
      unmount();
    }
  });

  it("stays inert when the page provides no onOpenArtifact (every other page keeps today's behavior)", () => {
    renderWith(`[the plan](file://${ART})`, makeProject());
    expect(screen.queryByTestId("markdown-artifact-link")).toBeNull();
    expect(screen.getByTestId("markdown-file-link-unavailable")).toBeTruthy();
  });

  it("never steals a project .md, a non-markdown file or a SPA route", () => {
    const onOpenArtifact = vi.fn();
    const project = makeProject({ onOpenArtifact });

    // A .md inside (or relative to) projectDir is a PROJECT link, not an artifact.
    renderWith(`[readme](README.md)`, project);
    expect(screen.queryByTestId("markdown-artifact-link")).toBeNull();
    expect(screen.getByTestId("markdown-file-link").getAttribute("data-path")).toBe("README.md");
    cleanup();

    // A non-markdown file outside the project is inert text, as before.
    renderWith(`[notes](file:///tmp/orchicon-ask/C1/notes.txt)`, project);
    expect(screen.queryByTestId("markdown-artifact-link")).toBeNull();
    expect(screen.getByTestId("markdown-file-link-unavailable")).toBeTruthy();
    cleanup();

    // A SPA route is still the router's anchor — resolveArtifactLink refuses it (no .md ext).
    renderWith(`[item](/work-items/123)`, project);
    expect(screen.queryByTestId("markdown-artifact-link")).toBeNull();
    expect(screen.getByRole("link").getAttribute("href")).toBe("/work-items/123");
  });
});

describe("Markdown link props override the context", () => {
  it("uses the projectId prop's media route for an image when the context has none", () => {
    // A page that wraps itself in no provider can still resolve images by passing props.
    render(<Markdown projectId="p9" projectDir={PROJECT_DIR}>{`![x](art/hero.png)`}</Markdown>);
    const img = screen.getByAltText("x") as HTMLImageElement;
    expect(img.getAttribute("src")).toBe(
      "/api/v1/projects/p9/media?path=art%2Fhero.png",
    );
  });
});