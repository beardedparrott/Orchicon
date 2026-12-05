// @vitest-environment jsdom
// ToolCard.media.test.tsx — media a TOOL produced: MCP image results drawn as tiles outside the
// toggle, and the base64 behind them redacted out of the `<pre>` instead of flooding the transcript.
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import type { ParsedTool } from "@/components/executions/sessionItems";

import { ToolCard } from "@/components/chat/ToolCard";

afterEach(cleanup);

const tool = (over: Partial<ParsedTool>): ParsedTool => ({
  id: "t1",
  toolName: "screenshot",
  input: '{"target":"https://example.com"}',
  output: "",
  at: 0,
  ...over,
});

/** A 1x1 PNG payload — long enough to be obviously unreadable if it ever leaks into the view. */
const B64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

describe("ToolCard tool-produced media", () => {
  it("draws a tile for each of the five image types WITHOUT expanding the card", () => {
    const output = JSON.stringify(
      [
        { type: "image", data: B64, mimeType: "image/png" },
        { type: "image", data: B64, mimeType: "image/jpeg" },
        { type: "image", data: B64, mimeType: "image/webp" },
        { type: "image", data: B64, mimeType: "image/gif" },
        { type: "image", data: B64, mimeType: "image/svg+xml" },
      ].map((m, i) => ({ ...m, data: `${m.data}${i}` })), // de-dupe: identical srcs collapse
    );
    render(<ToolCard tool={tool({ output })} />);

    // THE POINT OF THE FEATURE: the images are visible before the operator clicks anything.
    const strip = screen.getByTestId("tool-media");
    expect(strip).toBeTruthy();
    expect(strip.querySelectorAll("img")).toHaveLength(5);
    // The header says how many images, not how many bytes.
    expect(screen.getByTestId("tool-media-count").textContent).toBe("5 images");
  });

  it("redacts the base64 out of the expanded output view", () => {
    const payload = "A".repeat(4000);
    render(
      <ToolCard
        tool={tool({ output: JSON.stringify({ type: "image", data: payload, mimeType: "image/png" }) })}
      />,
    );
    fireEvent.click(screen.getByText("view"));

    // There are TWO <pre> blocks once expanded (input, then output); the redaction claim is about
    // the OUTPUT one, so scope the query rather than taking the first.
    const outLabel = screen.getByText("output");
    const pre = outLabel.parentElement!.parentElement!.querySelector("pre")!;
    expect(pre.textContent).not.toContain(payload.slice(0, 200));
    // The operator can still read what the tool said around the pixels.
    expect(pre.textContent).toContain('"type":"image"');
    expect(pre.textContent).toMatch(/<image\/png, [\d.]+ (B|KB|MB)>/);
  });

  it("offers click-to-zoom and 'Open in Designer' for a tool image", () => {
    render(
      <ToolCard tool={tool({ output: JSON.stringify({ url: "/api/v1/blobs/shot", mimeType: "image/webp" }) })} />,
    );
    fireEvent.click(screen.getByAltText("screenshot #1"));
    const dialog = screen.getByRole("dialog");
    expect(dialog.getAttribute("aria-label")).toBe("Image preview");
    expect(screen.getByTestId("open-in-designer")).toBeTruthy();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("draws no media strip for an ordinary text result", () => {
    const { container } = render(<ToolCard tool={tool({ output: "wrote 3 files" })} />);
    expect(screen.queryByTestId("tool-media")).toBeNull();
    // The byte pill survives for a result with no media: that is the pre-existing summary.
    const pill = Array.from(document.querySelectorAll("span")).find((el) => /bytes$/.test(el.textContent ?? ""));
    expect(pill!.textContent).toBe(`${tool({ output: "wrote 3 files" }).output.length} bytes`);
    expect(container.querySelectorAll("img")).toHaveLength(0);
  });

  it("draws no tiles for a FAILED call, even if its output mentions an image", () => {
    // A refusal's output is a reason, not media; the text is already drawn in full above the toggle.
    render(
      <ToolCard
        tool={tool({ failed: true, output: `refused: mode gate declined — see data:image/png;base64,${B64}` })}
      />,
    );
    expect(screen.getByTestId("tool-refusal")).toBeTruthy();
    expect(screen.queryByTestId("tool-media")).toBeNull();
  });

  it("refuses a data:text/html payload rather than rendering it", () => {
    const { container } = render(
      <ToolCard
        tool={tool({ output: 'here: data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==' })}
      />,
    );
    expect(container.querySelectorAll("img")).toHaveLength(0);
    expect(screen.queryByTestId("tool-media")).toBeNull();
  });
});