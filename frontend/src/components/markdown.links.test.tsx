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

  it("opens a non-design project file in File View, relative and ./-rooted alike", () => {
    for (const [path, resolved] of [
      ["src/main.ts", "src/main.ts"],
      ["./README.md", "README.md"],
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
    renderWith(`[x](README.md#L3-L7)`, makeProject());
    expect(screen.getByTestId("markdown-file-link").getAttribute("title")).toBe(
      "Open README.md lines 3-7 in File View",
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