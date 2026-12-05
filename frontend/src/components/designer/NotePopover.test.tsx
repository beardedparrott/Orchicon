// @vitest-environment jsdom
// NotePopover — AC3's popup contract. The behaviour worth pinning is the failure
// path: a note that cannot be sent must KEEP ITS TEXT, because losing a typed note
// to a transient error is the one unforgivable outcome here.
//
// Two repo-specific test rules apply (see memory: "frontend vitest: no globals"):
// this file sets its own jsdom environment and calls `cleanup` itself, because
// `globals:false` means RTL's auto-cleanup never registers.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, fireEvent, act } from "@testing-library/react";
import fs from "node:fs";
import path from "node:path";

import { NotePopover } from "./NotePopover";

afterEach(cleanup);

describe("NotePopover", () => {
  it("renders nothing while closed", () => {
    render(
      <NotePopover open={false} onClose={() => {}} onSend={async () => true} />,
    );
    expect(screen.queryByTestId("designer-note-popover")).toBeNull();
  });

  it("renders the box, its input and the attached-file label when open", () => {
    render(
      <NotePopover
        open
        onClose={() => {}}
        onSend={async () => true}
        contextLabel="assets/hero.svg"
      />,
    );
    expect(screen.getByTestId("designer-note-popover")).toBeTruthy();
    expect(screen.getByTestId("designer-note-input")).toBeTruthy();
    // The operator must be able to see WHICH file the note is about.
    expect(screen.getByTestId("designer-note-context").textContent).toContain(
      "assets/hero.svg",
    );
  });

  it("disables Send while the text is empty, so it cannot post a blank note", () => {
    render(<NotePopover open onClose={() => {}} onSend={async () => true} />);
    const send = screen.getByTestId("designer-note-send") as HTMLButtonElement;
    expect(send.disabled).toBe(true);
    fireEvent.change(screen.getByTestId("designer-note-input"), {
      target: { value: "   " },
    });
    // Whitespace-only is still nothing to say.
    expect((screen.getByTestId("designer-note-send") as HTMLButtonElement).disabled).toBe(
      true,
    );
  });

  it("enables Send once there is text and delivers the TRIMMED note", async () => {
    const onSend = vi.fn(async () => true);
    render(<NotePopover open onClose={() => {}} onSend={onSend} />);
    fireEvent.change(screen.getByTestId("designer-note-input"), {
      target: { value: "  make the cape longer  " },
    });
    const send = screen.getByTestId("designer-note-send") as HTMLButtonElement;
    expect(send.disabled).toBe(false);
    await act(async () => {
      fireEvent.click(send);
    });
    expect(onSend).toHaveBeenCalledWith("make the cape longer");
  });

  it("KEEPS THE TEXT and shows an error when the send fails", async () => {
    // The critical contract: a failed note must not cost the operator their words.
    const onSend = vi.fn(async () => false);
    render(<NotePopover open onClose={() => {}} onSend={onSend} />);
    const input = screen.getByTestId("designer-note-input");
    fireEvent.change(input, { target: { value: "fix the eyes" } });
    await act(async () => {
      fireEvent.click(screen.getByTestId("designer-note-send"));
    });
    expect(onSend).toHaveBeenCalled();
    expect((input as HTMLTextAreaElement).value).toBe("fix the eyes");
    expect(screen.getByRole("alert").textContent).toMatch(/could not be sent/i);
    // The box stays open so the retry is one click away.
    expect(screen.getByTestId("designer-note-popover")).toBeTruthy();
  });

  it("survives onSend throwing", async () => {
    const onSend = vi.fn(async () => {
      throw new Error("network down");
    });
    render(<NotePopover open onClose={() => {}} onSend={onSend} />);
    fireEvent.change(screen.getByTestId("designer-note-input"), {
      target: { value: "hello" },
    });
    await act(async () => {
      fireEvent.click(screen.getByTestId("designer-note-send"));
    });
    expect(screen.getByRole("alert").textContent).toMatch(/network down/);
  });

  it("clears and closes only on success", async () => {
    const onClose = vi.fn();
    render(<NotePopover open onClose={onClose} onSend={async () => true} />);
    fireEvent.change(screen.getByTestId("designer-note-input"), {
      target: { value: "done" },
    });
    await act(async () => {
      fireEvent.click(screen.getByTestId("designer-note-send"));
    });
    expect((screen.getByTestId("designer-note-input") as HTMLTextAreaElement).value).toBe("");
    expect(onClose).toHaveBeenCalled();
  });

  it("Cancel closes without sending", async () => {
    const onClose = vi.fn();
    const onSend = vi.fn(async () => true);
    render(<NotePopover open onClose={onClose} onSend={onSend} />);
    fireEvent.click(screen.getByTestId("designer-note-cancel"));
    expect(onClose).toHaveBeenCalled();
    expect(onSend).not.toHaveBeenCalled();
  });

  it("Escape closes, and Cmd/Ctrl+Enter sends", async () => {
    const onClose = vi.fn();
    const onSend = vi.fn(async () => true);
    render(<NotePopover open onClose={onClose} onSend={onSend} />);
    const box = screen.getByTestId("designer-note-popover");
    fireEvent.keyDown(box, { key: "Escape" });
    expect(onClose).toHaveBeenCalled();

    fireEvent.change(screen.getByTestId("designer-note-input"), {
      target: { value: "via keyboard" },
    });
    await act(async () => {
      fireEvent.keyDown(box, { key: "Enter", metaKey: true });
    });
    expect(onSend).toHaveBeenCalledWith("via keyboard");
  });

  it("PORTALS TO <body>, so the Designer pane's overflow-hidden cannot clip it", () => {
    // REGRESSION (reviewer blocker #1). The box used to be `absolute right-0
    // top-full` INSIDE the Designer pane, which is `overflow-hidden`: it rendered
    // below a full-height canvas, off the bottom of the pane, so clicking "Note"
    // appeared to do nothing. A body portal is the fix; assert the box is a direct
    // child of <body> rather than of the render container.
    const { container } = render(
      <NotePopover open onClose={() => {}} onSend={async () => true} />,
    );
    const box = screen.getByTestId("designer-note-popover");
    expect(box.parentElement).toBe(document.body);
    expect(container.contains(box)).toBe(false);
  });

  it("is positioned by VIEWPORT coordinates, never by a pane-relative offset", () => {
    // `top-full` and `absolute` are exactly what got clipped before, so the box's
    // own CLASS LIST must not carry them; its placement is inline `position: fixed`
    // computed from the anchor button's measured rect.
    //
    // Asserted on the className ATTRIBUTE, not on the whole file: this component's
    // comments necessarily name the old classes to explain the fix, and a
    // whole-file `not.toContain` would fail on its own documentation.
    const src = fs.readFileSync(path.join(__dirname, "NotePopover.tsx"), "utf8");
    expect(src).toContain("createPortal(box, document.body)");
    const className = src.match(/className="([^"]*)"/g) ?? [];
    expect(className.length).toBeGreaterThan(0);
    for (const attr of className) {
      expect(attr).not.toContain("absolute");
      expect(attr).not.toContain("top-full");
      expect(attr).not.toContain("bottom-full");
    }
  });

  it("anchors to the Note button's rect, and clamps INSIDE the viewport", () => {
    // jsdom has no layout (every rect is 0), so the anchor is a real element with a
    // stubbed rect: a button flush against the BOTTOM edge, which is the case that
    // used to place the box off-screen. The clamp must flip it upward and keep both
    // coordinates within the window.
    const anchor = document.createElement("button");
    anchor.getBoundingClientRect = () =>
      ({
        bottom: window.innerHeight,
        right: window.innerWidth,
        top: window.innerHeight - 32,
        left: window.innerWidth - 80,
        width: 80,
        height: 32,
      }) as DOMRect;
    document.body.appendChild(anchor);
    const anchorRef = { current: anchor };
    try {
      render(<NotePopover open onClose={() => {}} onSend={async () => true} anchorRef={anchorRef} />);
      const box = screen.getByTestId("designer-note-popover") as HTMLElement;
      // Measured, not pending: the layout effect ran and produced coordinates.
      expect(box.dataset.anchored).toBe("viewport");
      const top = parseInt(box.style.top, 10);
      const left = parseInt(box.style.left, 10);
      expect(box.style.position).toBe("fixed");
      expect(Number.isFinite(top)).toBe(true);
      expect(Number.isFinite(left)).toBe(true);
      // No room BELOW the anchor (it is flush with the bottom), so it must not be
      // placed there; it is clamped back into the window instead.
      expect(top).toBeGreaterThanOrEqual(0);
      expect(top).toBeLessThanOrEqual(window.innerHeight);
      expect(left).toBeGreaterThanOrEqual(0);
      expect(left).toBeLessThanOrEqual(window.innerWidth);
    } finally {
      anchor.remove();
      cleanup();
    }
  });

  it("exposes itself as a dialog named for its purpose", () => {
    // A screen-reader user opening this from the Designer header needs to know what
    // appeared, not just that something did.
    render(<NotePopover open onClose={() => {}} onSend={async () => true} />);
    const dialog = screen.getByRole("dialog");
    expect(dialog.getAttribute("aria-label")).toBe("Note to agent");
  });
});
