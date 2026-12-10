// @vitest-environment jsdom
// BitmapToolbar — the tool strip's contract.
//
// The toolbar owns only "which tool is armed, with what settings"; the surface owns the
// document. That split is what makes this testable without a canvas at all: every
// assertion here is about what the operator can reach and what gets reported upward.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import { BitmapToolbar, DEFAULT_TOOL, type BitmapToolbarProps } from "./BitmapToolbar";

afterEach(cleanup);

function props(over: Partial<BitmapToolbarProps> = {}): BitmapToolbarProps {
  return {
    settings: DEFAULT_TOOL,
    onChange: vi.fn(),
    onCrop: vi.fn(),
    onResize: vi.fn(),
    onRotate: vi.fn(),
    onFlip: vi.fn(),
    onUndo: vi.fn(),
    onRedo: vi.fn(),
    canUndo: false,
    canRedo: false,
    hasSelection: false,
    ...over,
  };
}

describe("BitmapToolbar — tool selection", () => {
  it("offers every tool the surface implements", () => {
    render(<BitmapToolbar {...props()} />);
    for (const t of ["brush", "eraser", "fill", "eyedropper", "select", "move"]) {
      expect(screen.getByTestId(`bitmap-tool-${t}`), t).toBeTruthy();
    }
  });

  it("marks the armed tool, and only that one", () => {
    render(<BitmapToolbar {...props({ settings: { ...DEFAULT_TOOL, tool: "fill" } })} />);
    expect(screen.getByTestId("bitmap-tool-fill").getAttribute("aria-pressed")).toBe("true");
    expect(screen.getByTestId("bitmap-tool-brush").getAttribute("aria-pressed")).toBe("false");
  });

  it("reports a tool change with the settings preserved", () => {
    const onChange = vi.fn();
    render(<BitmapToolbar {...props({ onChange })} />);
    fireEvent.click(screen.getByTestId("bitmap-tool-eraser"));
    expect(onChange).toHaveBeenCalledWith({ ...DEFAULT_TOOL, tool: "eraser" });
  });
});

describe("BitmapToolbar — size and softness are tool-specific", () => {
  it("shows size/softness for the painting tools", () => {
    render(<BitmapToolbar {...props({ settings: { ...DEFAULT_TOOL, tool: "brush" } })} />);
    expect(screen.queryByTestId("bitmap-size")).not.toBeNull();
    expect(screen.queryByTestId("bitmap-softness")).not.toBeNull();
  });

  it("hides them for tools that have no brush tip", () => {
    // A size slider next to the eyedropper invites the operator to set something that
    // cannot apply to what they are about to do.
    for (const tool of ["fill", "eyedropper", "select", "move"] as const) {
      const { unmount } = render(
        <BitmapToolbar {...props({ settings: { ...DEFAULT_TOOL, tool } })} />,
      );
      expect(screen.queryByTestId("bitmap-size"), tool).toBeNull();
      unmount();
    }
  });

  it("reports a size change as a number", () => {
    const onChange = vi.fn();
    render(<BitmapToolbar {...props({ onChange })} />);
    fireEvent.change(screen.getByTestId("bitmap-size"), { target: { value: "42" } });
    expect(onChange).toHaveBeenCalledWith({ ...DEFAULT_TOOL, size: 42 });
  });
});

describe("BitmapToolbar — actions that depend on state", () => {
  it("disables undo/redo when there is no history", () => {
    render(<BitmapToolbar {...props({ canUndo: false, canRedo: false })} />);
    expect((screen.getByTestId("bitmap-undo") as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByTestId("bitmap-redo") as HTMLButtonElement).disabled).toBe(true);
  });

  it("enables them when history exists", () => {
    render(<BitmapToolbar {...props({ canUndo: true, canRedo: true })} />);
    expect((screen.getByTestId("bitmap-undo") as HTMLButtonElement).disabled).toBe(false);
    expect((screen.getByTestId("bitmap-redo") as HTMLButtonElement).disabled).toBe(false);
  });

  it("disables crop without a selection, because there is nothing to crop to", () => {
    render(<BitmapToolbar {...props({ hasSelection: false })} />);
    expect((screen.getByTestId("bitmap-crop") as HTMLButtonElement).disabled).toBe(true);
  });

  it("enables crop once a selection exists", () => {
    const onCrop = vi.fn();
    render(<BitmapToolbar {...props({ hasSelection: true, onCrop })} />);
    fireEvent.click(screen.getByTestId("bitmap-crop"));
    expect(onCrop).toHaveBeenCalled();
  });

  it("fires rotate and flip", () => {
    const onRotate = vi.fn();
    const onFlip = vi.fn();
    render(<BitmapToolbar {...props({ onRotate, onFlip })} />);
    fireEvent.click(screen.getByTestId("bitmap-rotate"));
    fireEvent.click(screen.getByTestId("bitmap-flip-h"));
    expect(onRotate).toHaveBeenCalledWith(90);
    expect(onFlip).toHaveBeenCalledWith("h");
  });
});
