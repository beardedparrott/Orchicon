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

  it("exposes itself as a dialog named for its purpose", () => {
    // A screen-reader user opening this from the Designer header needs to know what
    // appeared, not just that something did.
    render(<NotePopover open onClose={() => {}} onSend={async () => true} />);
    const dialog = screen.getByRole("dialog");
    expect(dialog.getAttribute("aria-label")).toBe("Note to agent");
  });
});
