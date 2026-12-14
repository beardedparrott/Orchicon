// @vitest-environment jsdom
// media.test.tsx — the shared media policy: what is safe to fetch, what a tool result's images
// extract to, and the zoom/lightbox/Designer interaction every consumer inherits.
//
// The pure half (allow-list, extraction, redaction) needs no DOM; the interaction half does, which
// is why this file opts into jsdom rather than the node default (vite.config.ts sets no `environment`,
// so each DOM test asks for it — same pattern as ops-deck/opsDeckLane.test.tsx).
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";

import { Attachment } from "@/api/gen/orchicon/api/v1/ask_orchicon_pb";

import {
  OPEN_IN_DESIGNER_EVENT,
  AttachmentList,
  MediaImage,
  extractToolMedia,
  formatBytes,
  isImageAttachment,
  isSafeMediaSrc,
  mediaUrlTransform,
  redactMediaPayload,
  type DesignerMedia,
} from "./media";

// THIS PROJECT SETS NO VITEST `globals` (vite.config.ts), so @testing-library/react cannot find a
// global afterEach and its automatic cleanup never runs: without this, a second render's DOM leaks
// into the first test's assertions and every getByAltText call finds two images.
afterEach(cleanup);

// --------------------------------------------------------------------------------------------
// 1. THE URL ALLOW-LIST
// --------------------------------------------------------------------------------------------

describe("isSafeMediaSrc", () => {
  it("allows plane blobs, https and image data URIs", () => {
    for (const src of [
      "/api/v1/blobs/abc123",
      "/api/v1/projects/p1/media/shot.png",
      "https://example.com/cat.png",
      "https://example.com/anim.GIF",
      "data:image/png;base64,iVBORw0KGgo=",
      "data:image/jpeg;base64,/9j/4AAQ",
      "data:image/webp;base64,UklGR",
      "data:image/gif;base64,R0lGOD",
      "data:image/svg+xml;base64,PHN2Zw==",
      "data:image/png,%89PNG",
    ]) {
      expect(isSafeMediaSrc(src), src).toBe(true);
    }
  });

  it("rejects everything else", () => {
    for (const src of [
      "http://example.com/cat.png", // mixed content on an https plane
      "javascript:alert(1)",
      "vbscript:msgbox",
      "data:text/html,<script>alert(1)</script>",
      "data:image/svg+xml,<svg onload=alert(1)>", // a raw SVG document, not base64 — still refused here
      "//evil.example.com/x.png", // protocol-relative
      "foo.png", // relative to whatever route the operator is on
      "../secret.png",
      "/assets/logo.png", // same-origin but NOT a plane media route
      "file:///etc/passwd",
      "blob:https://example.com/uuid",
      "",
      "   ",
    ]) {
      expect(isSafeMediaSrc(src), src).toBe(false);
    }
  });

  it("rejects non-strings without throwing", () => {
    expect(isSafeMediaSrc(undefined)).toBe(false);
    expect(isSafeMediaSrc(null)).toBe(false);
    expect(isSafeMediaSrc(42)).toBe(false);
    expect(isSafeMediaSrc({})).toBe(false);
  });
});

describe("mediaUrlTransform", () => {
  it("passes a safe src through and blanks an unsafe one", () => {
    expect(mediaUrlTransform("/api/v1/blobs/x", "src")).toBe("/api/v1/blobs/x");
    expect(mediaUrlTransform("data:image/png;base64,AA==", "src")).toBe("data:image/png;base64,AA==");
    expect(mediaUrlTransform("javascript:alert(1)", "src")).toBe("");
  });

  it("delegates every other key to react-markdown's own transform", () => {
    // An href is untouched by the media rule: a link is not a media fetch.
    expect(mediaUrlTransform("https://example.com", "href")).toBe("https://example.com");
    expect(mediaUrlTransform("javascript:alert(1)", "href")).not.toBe("javascript:alert(1)");
  });
});

describe("isImageAttachment", () => {
  const att = (over: Partial<ConstructorParameters<typeof Attachment>[0]>) => new Attachment(over);

  it("is true when the server says image, or the MIME is an image", () => {
    expect(isImageAttachment(att({ attachmentType: "image", mimeType: "" }))).toBe(true);
    expect(isImageAttachment(att({ attachmentType: "file", mimeType: "image/png" }))).toBe(true);
    expect(isImageAttachment(att({ attachmentType: "file", mimeType: "IMAGE/SVG+XML" }))).toBe(true);
    expect(isImageAttachment(att({ attachmentType: "", mimeType: "image/jpg" }))).toBe(true);
  });

  it("is false for audio, pdf and unknown types", () => {
    expect(isImageAttachment(att({ attachmentType: "audio", mimeType: "audio/mpeg" }))).toBe(false);
    expect(isImageAttachment(att({ attachmentType: "pdf", mimeType: "application/pdf" }))).toBe(false);
    expect(isImageAttachment(att({ attachmentType: "file", mimeType: "text/plain" }))).toBe(false);
  });
});

describe("formatBytes", () => {
  it("matches the TUI's B/KB/MB shape", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(12_600)).toBe("12.6 KB");
    expect(formatBytes(1_500_000)).toBe("1.5 MB");
  });
  it("renders an unknown size as ?", () => {
    expect(formatBytes(-1)).toBe("?");
    expect(formatBytes(Number.NaN)).toBe("?");
  });
});

// --------------------------------------------------------------------------------------------
// 2. MEDIA A TOOL PRODUCED
// --------------------------------------------------------------------------------------------

describe("extractToolMedia", () => {
  it("reads an MCP image content block", () => {
    const out = extractToolMedia(
      JSON.stringify({ type: "image", data: "iVBORw0KGgo=", mimeType: "image/png" }),
    );
    expect(out).toHaveLength(1);
    expect(out[0].src).toBe("data:image/png;base64,iVBORw0KGgo=");
    expect(out[0].mimeType).toBe("image/png");
    expect(out[0].bytes).toBeGreaterThan(0);
  });

  it("reads images inside .content[] and a bare array", () => {
    const wrapped = extractToolMedia(
      JSON.stringify({ content: [{ type: "image", data: "AAAA", mimeType: "image/png" }] }),
    );
    expect(wrapped).toHaveLength(1);
    const bare = extractToolMedia(
      JSON.stringify([{ type: "image", data: "BBBB", mimeType: "image/gif" }]),
    );
    expect(bare).toHaveLength(1);
    expect(bare[0].mimeType).toBe("image/gif");
  });

  it("reads a URL object and refuses an unsafe URL in one", () => {
    const ok = extractToolMedia(JSON.stringify({ url: "/api/v1/blobs/x", mimeType: "image/webp" }));
    expect(ok).toHaveLength(1);
    expect(ok[0].src).toBe("/api/v1/blobs/x");

    const bad = extractToolMedia(JSON.stringify({ url: "javascript:alert(1)", mimeType: "image/png" }));
    expect(bad).toHaveLength(0);
  });

  it("reads a data URI embedded in non-JSON output", () => {
    const out = extractToolMedia(
      'screenshot saved: data:image/png;base64,aGVsbG8gd29ybGQ= done',
    );
    expect(out).toHaveLength(1);
    expect(out[0].mimeType).toBe("image/png");
  });

  it("returns nothing for garbage and for ordinary text", () => {
    expect(extractToolMedia("")).toEqual([]);
    expect(extractToolMedia("no media here")).toEqual([]);
    expect(extractToolMedia('{"ok":true,"bytes":12}')).toEqual([]);
    expect(extractToolMedia("{not json")).toEqual([]);
  });

  it("caps at eight images per card", () => {
    const many = JSON.stringify(
      Array.from({ length: 12 }, (_, i) => ({ type: "image", data: `d${i}`, mimeType: "image/png" })),
    );
    expect(extractToolMedia(many)).toHaveLength(8);
  });
});

describe("redactMediaPayload", () => {
  it("replaces every base64 run with a short label and leaves the JSON readable", () => {
    const payload = JSON.stringify({
      type: "image",
      data: "A".repeat(4000),
      mimeType: "image/png",
    });
    const red = redactMediaPayload(payload);
    expect(red).not.toContain("AAAA");
    expect(red).toMatch(/<image\/png, [\d.]+ (B|KB|MB)>/);
    // The rest of the result survives, so an operator can still read what the tool said.
    expect(red).toContain('"type"');
    expect(red).toContain('"mimeType":"image/png"');
  });
});

// --------------------------------------------------------------------------------------------
// 3. THE TILE, THE LIGHTBOX AND THE DESIGNER SEAM
// --------------------------------------------------------------------------------------------

describe("MediaImage", () => {
  it("renders nothing at all for a rejected src", () => {
    const { container } = render(<MediaImage src="javascript:alert(1)" />);
    expect(container.querySelector("img")).toBeNull();
  });

  it("opens the lightbox on click, closes on Escape, and fires the Designer event", () => {
    const events: DesignerMedia[] = [];
    const listener = (e: Event) => events.push((e as CustomEvent<DesignerMedia>).detail);
    window.addEventListener(OPEN_IN_DESIGNER_EVENT, listener);

    render(<MediaImage src="/api/v1/blobs/1" alt="chart" name="chart.png" mimeType="image/png" />);
    const img = screen.getByAltText("chart") as HTMLImageElement;
    expect(img.getAttribute("src")).toBe("/api/v1/blobs/1");
    expect(img.getAttribute("loading")).toBe("lazy");

    // Not zoomed yet.
    expect(screen.queryByRole("dialog")).toBeNull();

    fireEvent.click(img);
    const dialog = screen.getByRole("dialog");
    expect(dialog.getAttribute("aria-modal")).toBe("true");
    expect(screen.getByTestId("open-in-designer")).toBeTruthy();

    // The Designer seam fires the documented event with the image's own payload.
    fireEvent.click(screen.getByTestId("open-in-designer"));
    expect(events).toHaveLength(1);
    expect(events[0].src).toBe("/api/v1/blobs/1");
    expect(events[0].name).toBe("chart.png");

    // Escape closes.
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    window.removeEventListener(OPEN_IN_DESIGNER_EVENT, listener);
  });

  it("closes on a backdrop click", () => {
    render(<MediaImage src="https://example.com/x.png" alt="x" />);
    fireEvent.click(screen.getByAltText("x"));
    expect(screen.getByTestId("media-lightbox")).toBeTruthy();
    fireEvent.click(screen.getByTestId("media-lightbox-close"));
    expect(screen.queryByTestId("media-lightbox")).toBeNull();
  });

  it("takes an explicit onOpenInDesigner instead of the default event", () => {
    const onOpenInDesigner = vi.fn();
    render(
      <MediaImage src="/api/v1/blobs/2" alt="y" name="y.png" onOpenInDesigner={onOpenInDesigner} />,
    );
    fireEvent.click(screen.getByAltText("y"));
    fireEvent.click(within(screen.getByRole("dialog")).getByTestId("open-in-designer"));
    expect(onOpenInDesigner).toHaveBeenCalledWith({
      src: "/api/v1/blobs/2",
      name: "y.png",
      mimeType: undefined,
    });
  });
});

describe("AttachmentList", () => {
  const image = (name: string, mime: string, url: string) =>
    new Attachment({ name, mimeType: mime, url, attachmentType: "image", size: BigInt(2048) });

  it("draws one tile per image attachment", () => {
    render(
      <AttachmentList
        attachments={[
          image("a.png", "image/png", "/api/v1/blobs/a"),
          image("b.jpg", "image/jpeg", "/api/v1/blobs/b"),
          image("c.webp", "image/webp", "/api/v1/blobs/c"),
          image("d.gif", "image/gif", "/api/v1/blobs/d"),
          image("e.svg", "image/svg+xml", "/api/v1/blobs/e"),
        ]}
      />,
    );
    expect(screen.getAllByRole("img")).toHaveLength(5);
  });

  it("demotes a non-image attachment to a metadata chip with no <img>", () => {
    render(
      <AttachmentList
        attachments={[
          image("a.png", "image/png", "/api/v1/blobs/a"),
          new Attachment({
            name: "notes.txt",
            mimeType: "text/plain",
            url: "/api/v1/blobs/t",
            attachmentType: "file",
            size: BigInt(1500),
          }),
        ]}
      />,
    );
    expect(screen.getAllByRole("img")).toHaveLength(1);
    const chip = screen.getByText(/notes\.txt/);
    expect(chip.textContent).toContain("text/plain");
    expect(chip.textContent).toContain("1.5 KB");
    // A chip links out only when its URL survives the allow-list — it is a plane blob here.
    expect((chip.closest("a") as HTMLAnchorElement).getAttribute("href")).toBe("/api/v1/blobs/t");
  });

  it("renders a chip with NO link when the attachment URL fails the allow-list", () => {
    render(
      <AttachmentList
        attachments={[
          new Attachment({
            name: "notes.txt",
            mimeType: "text/plain",
            url: "javascript:alert(1)",
            attachmentType: "file",
            size: BigInt(0),
          }),
        ]}
      />,
    );
    // getAllByRole THROWS on zero matches; queryAllByRole is the right query for "draws none".
    expect(screen.queryAllByRole("img")).toHaveLength(0);
    const chip = screen.getByText(/notes\.txt/);
    expect(chip.closest("a")).toBeNull();
  });

  // Task 4/11 AC4: a turn's FILE attachment (a PDF produced by a tool) renders as a DOWNLOAD CHIP
  // with a 📎 label — never as a broken <img>. The chip's <a> carries the download attribute so
  // the click saves the blob instead of navigating to it.
  it("renders a turn's PDF/zip/log as a download chip, never an <img>", () => {
    const { container } = render(
      <AttachmentList
        attachments={[
          new Attachment({
            name: "report.pdf",
            mimeType: "application/pdf",
            url: "/api/v1/blobs/ask_orchicon/t/c/m/report.pdf",
            attachmentType: "pdf",
            size: BigInt(1500),
          }),
          new Attachment({
            name: "logs.zip",
            mimeType: "application/zip",
            url: "/api/v1/blobs/ask_orchicon/t/c/m/logs.zip",
            attachmentType: "file",
            size: BigInt(2048),
          }),
          new Attachment({
            name: "app.log",
            mimeType: "text/plain",
            url: "/api/v1/blobs/ask_orchicon/t/c/m/app.log",
            attachmentType: "file",
            size: BigInt(100),
          }),
        ]}
      />,
    );
    expect(container.querySelector("img")).toBeNull();
    const links = Array.from(container.querySelectorAll("a"));
    expect(links).toHaveLength(3);
    const pdf = links.find((a) => (a.getAttribute("href") || "").endsWith("report.pdf"));
    expect(pdf).toBeTruthy();
    expect(pdf!.getAttribute("download")).toBe("report.pdf");
    expect(pdf!.textContent).toContain("📎");
    expect(pdf!.textContent).toContain("report.pdf");
    const zip = links.find((a) => (a.getAttribute("href") || "").endsWith("logs.zip"));
    expect(zip!.getAttribute("download")).toBe("logs.zip");
    const log = links.find((a) => (a.getAttribute("href") || "").endsWith("app.log"));
    expect(log!.getAttribute("download")).toBe("app.log");
  });

  it("opens the lightbox from an attachment tile", () => {
    render(<AttachmentList attachments={[image("a.png", "image/png", "/api/v1/blobs/a")]} />);
    fireEvent.click(screen.getByAltText("a.png"));
    expect(screen.getByRole("dialog")).toBeTruthy();
  });
});