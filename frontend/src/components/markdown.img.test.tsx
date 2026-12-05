// @vitest-environment jsdom
// markdown.img.test.tsx — the `img` renderer in COMPONENTS: what an inline image in prose draws,
// which srcs are refused, and the zoom / "Open in Designer" interaction.
//
// WHY THIS IS A SEPARATE FILE from chat/media.test.tsx: media.test.tsx tests the shared policy
// (the allow-list, extraction, redaction, the tile and lightbox themselves). This file tests the
// MARKDOWN WIRING — that react-markdown actually reaches our renderer, that urlTransform lets a
// data: URI through, and that a hostile src never becomes an <img>. Those are different failures:
// a bug here means the image silently never renders, which the media tests would pass straight past.
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import { Markdown } from "@/components/markdown";
import { OPEN_IN_DESIGNER_EVENT, type DesignerMedia } from "@/components/chat/media";

// This project sets no vitest `globals`, so @testing-library/react's automatic cleanup never runs;
// without this the previous test's DOM leaks into the next one's queries.
afterEach(cleanup);

const PNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

describe("Markdown img", () => {
  it("renders an /api/v1/ image inline, lazily, and opens the lightbox on click", () => {
    render(<Markdown>{`Here is the chart: ![sales chart](/api/v1/blobs/chart123)`}</Markdown>);

    const img = screen.getByAltText("sales chart") as HTMLImageElement;
    expect(img.getAttribute("src")).toBe("/api/v1/blobs/chart123");
    // A transcript can hold dozens of images; none should be fetched before it is scrolled to.
    expect(img.getAttribute("loading")).toBe("lazy");

    expect(screen.queryByRole("dialog")).toBeNull();
    fireEvent.click(img);
    expect(screen.getByRole("dialog")).toBeTruthy();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("renders an https image and a data:image PNG", () => {
    const { container } = render(
      <Markdown>{`a ![x](https://example.com/a.png) b ![y](${PNG})`}</Markdown>,
    );
    expect(container.querySelectorAll("img")).toHaveLength(2);
    expect(screen.getByAltText("x").getAttribute("src")).toBe("https://example.com/a.png");
    expect(screen.getByAltText("y").getAttribute("src")).toBe(PNG);
  });

  it("lets a data:image src survive react-markdown's URL sanitiser", () => {
    // This is the regression guard for the urlTransform wiring. react-markdown 10 drops every
    // non-http(s) URL by default, so WITHOUT `urlTransform={mediaUrlTransform}` this test finds no
    // <img> at all even though the allow-list above permits it — the failure is silent and the
    // feature simply appears not to work for images the model inlined.
    const { container } = render(<Markdown>{`![shot](${PNG})`}</Markdown>);
    expect(container.querySelector("img")).not.toBeNull();
  });

  it("REFUSES a javascript:, http:, relative and non-image data: src — no <img> is created", () => {
    const hostile = [
      "![x](javascript:alert(1))",
      "![x](http://example.com/a.png)",
      "![x](foo.png)",
      "![x](//evil.example.com/a.png)",
      "![x](data:text/html;base64,PHNjcmlwdD4=)",
      "![x](file:///etc/passwd)",
    ];
    for (const md of hostile) {
      const { container, unmount } = render(<Markdown>{md}</Markdown>);
      // The refusal must not create an <img> AT ALL: an <img src=""> or <img src="javascript:…">
      // is a fetch attempt and a broken-image icon in one.
      expect(container.querySelector("img"), md).toBeNull();
      expect(screen.getByTestId("markdown-img-refused")).toBeTruthy();
      unmount();
    }
  });

  it("does not let a refused image's alt text become markup", () => {
    const { container } = render(<Markdown>{`![<script>alert(1)</script>](javascript:alert(1))`}</Markdown>);
    expect(container.querySelector("script")).toBeNull();
    expect(container.textContent).toContain("[image not rendered:");
  });

  it("offers 'Open in Designer' from the lightbox, firing the documented event", () => {
    const events: DesignerMedia[] = [];
    const listener = (e: Event) => events.push((e as CustomEvent<DesignerMedia>).detail);
    window.addEventListener(OPEN_IN_DESIGNER_EVENT, listener);

    render(<Markdown>{`![chart](/api/v1/blobs/c1)`}</Markdown>);
    fireEvent.click(screen.getByAltText("chart"));
    fireEvent.click(screen.getByTestId("open-in-designer"));

    expect(events).toHaveLength(1);
    expect(events[0].src).toBe("/api/v1/blobs/c1");
    window.removeEventListener(OPEN_IN_DESIGNER_EVENT, listener);
  });

  it("threads a caller-supplied onOpenInDesigner instead of the default event", () => {
    const onOpenInDesigner = vi.fn();
    render(
      <Markdown onOpenInDesigner={onOpenInDesigner}>{`![chart](/api/v1/blobs/c2)`}</Markdown>,
    );
    fireEvent.click(screen.getByAltText("chart"));
    fireEvent.click(screen.getByTestId("open-in-designer"));
    expect(onOpenInDesigner).toHaveBeenCalledWith(
      expect.objectContaining({ src: "/api/v1/blobs/c2" }),
    );
  });

  it("leaves the rest of the document alone: links, code, emphasis and tables still render", () => {
    // The urlTransform hook is a global hook — it touches EVERY url in the document, so the
    // regression guard has to be broader than images.
    const { container } = render(
      <Markdown>{`[a link](https://example.com) and \`code\` and **bold**, plus

| h |
|---|
| v |

\`\`\`sh
echo hi
\`\`\`
`}</Markdown>,
    );
    expect(screen.getByRole("link").getAttribute("href")).toBe("https://example.com");
    expect(container.querySelector("code")).not.toBeNull();
    expect(container.querySelector("pre code")).not.toBeNull();
    expect(container.querySelector("strong")).not.toBeNull();
    expect(container.querySelector("table")).not.toBeNull();
  });

  it("still marks search hits inside a paragraph that also contains an image", () => {
    const { container } = render(
      <Markdown highlight="chart">{`see the chart ![chart](/api/v1/blobs/c3)`}</Markdown>,
    );
    expect(container.querySelector("mark")).not.toBeNull();
    expect(screen.getByAltText("chart")).toBeTruthy();
  });
});