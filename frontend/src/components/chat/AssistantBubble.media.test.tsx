// @vitest-environment jsdom
// AssistantBubble.media.test.tsx — `ChatMessage.attachments` rendered in the assistant bubble:
// image tiles (one per PNG/JPEG/WebP/GIF/SVG), a metadata chip for anything that is not an image,
// click-to-zoom, and the "Open in Designer" action.
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import { Attachment } from "@/api/gen/orchicon/api/v1/ask_orchicon_pb";

import { AssistantBubble } from "@/components/chat/AssistantBubble";

afterEach(cleanup);

const att = (name: string, mimeType: string, size: number) =>
  new Attachment({
    name,
    mimeType,
    size: BigInt(size),
    url: `/api/v1/blobs/${name}`,
    attachmentType: "image",
  });

describe("AssistantBubble attachments", () => {
  it("draws one zoomable tile for each of the five image types", () => {
    render(
      <AssistantBubble
        text="Here is the mockup."
        attachments={[
          att("a.png", "image/png", 2048),
          att("b.jpg", "image/jpeg", 4096),
          att("c.webp", "image/webp", 1024),
          att("d.gif", "image/gif", 8192),
          att("e.svg", "image/svg+xml", 512),
        ]}
      />,
    );

    const imgs = screen.getAllByRole("img");
    expect(imgs).toHaveLength(5);
    expect(imgs.map((i) => i.getAttribute("src"))).toEqual([
      "/api/v1/blobs/a.png",
      "/api/v1/blobs/b.jpg",
      "/api/v1/blobs/c.webp",
      "/api/v1/blobs/d.gif",
      "/api/v1/blobs/e.svg",
    ]);
  });

  it("renders a non-image attachment as a metadata chip, never as an <img>", () => {
    render(
      <AssistantBubble
        text="And the notes."
        attachments={[
          new Attachment({
            name: "spec.pdf",
            mimeType: "application/pdf",
            size: BigInt(1_500_000),
            url: "/api/v1/blobs/spec.pdf",
            attachmentType: "pdf",
          }),
        ]}
      />,
    );
    expect(screen.queryAllByRole("img")).toHaveLength(0);
    const chip = screen.getByText(/spec\.pdf/);
    expect(chip.textContent).toContain("application/pdf");
    expect(chip.textContent).toContain("1.5 MB");
  });

  it("opens the lightbox on click and offers 'Open in Designer' in it", () => {
    render(<AssistantBubble text="x" attachments={[att("a.png", "image/png", 100)]} />);
    expect(screen.queryByRole("dialog")).toBeNull();

    fireEvent.click(screen.getByAltText("a.png"));
    const dialog = screen.getByRole("dialog");
    expect(dialog.getAttribute("aria-label")).toBe("Image preview");

    // The action button is in the lightbox (the tile itself is just a thumbnail).
    expect(screen.getByTestId("open-in-designer")).toBeTruthy();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("keeps the attachments when the bubble is collapsed and when it is in raw mode", () => {
    render(<AssistantBubble text={"line\n".repeat(400)} attachments={[att("a.png", "image/png", 100)]} />);
    // The bubble starts expanded; the toggle in the header collapses the BODY.
    fireEvent.click(screen.getByText("collapse"));
    expect(screen.queryAllByRole("img")).toHaveLength(0);
    fireEvent.click(screen.getByText("expand"));
    expect(screen.getAllByRole("img")).toHaveLength(1);

    // Raw mode shows the text as typed but must not drop the attachment.
    fireEvent.click(screen.getByText("Raw text"));
    expect(screen.getAllByRole("img")).toHaveLength(1);
  });

  it("renders nothing media-shaped when there are no attachments", () => {
    const { container } = render(<AssistantBubble text="plain reply" />);
    expect(container.querySelectorAll("img")).toHaveLength(0);
    expect(screen.queryByTestId("attachment-list")).toBeNull();
  });
});