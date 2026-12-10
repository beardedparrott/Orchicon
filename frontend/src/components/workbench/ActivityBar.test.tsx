// @vitest-environment jsdom
// ActivityBar.test.tsx — the five toggle buttons, and the narrow-screen fallback.
//
// WHAT IS PINNED: the AC names exactly five buttons with exactly these labels, each toggling ITS OWN
// pane. That is a contract about identity as much as about count — a bar with five buttons that all
// open the same pane passes a count assertion, so every button is checked against the pane it is
// supposed to drive.
//
// The second half is the <768px fallback, where the bar stops being a set of toggles and becomes a
// tab strip: `aria-pressed` is a lie about a radio group, and `role="tablist"`/`aria-selected` is the
// honest description.
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import { ActivityBar } from "./ActivityBar";
import {
  DEFAULT_LAYOUT,
  PANE_IDS,
  PANE_LABELS,
  layoutReducer,
  visiblePanes,
  type PaneId,
  type WorkspaceLayout,
} from "./workspaceLayout";

afterEach(cleanup);

/** openOf — the default layout with exactly these panes open. */
function openOf(...ids: PaneId[]): WorkspaceLayout {
  let l = DEFAULT_LAYOUT;
  for (const id of PANE_IDS) l = layoutReducer(l, { type: "close", id });
  for (const id of ids) l = layoutReducer(l, { type: "open", id });
  return l;
}

describe("ActivityBar — the five buttons", () => {
  it("renders all five, in activity-bar order, each named by its pane label", () => {
    render(<ActivityBar layout={DEFAULT_LAYOUT} narrow={false} onToggle={vi.fn()} onSelect={vi.fn()} />);
    const buttons = screen.getAllByRole("button");
    expect(buttons.map((b) => b.getAttribute("aria-label"))).toEqual([
      "File View",
      "Chat",
      "Diff View",
      "Designer",
      "Conversations",
    ]);
    expect(buttons.map((b) => b.textContent?.trim())).toEqual(
      PANE_IDS.map((id) => PANE_LABELS[id]),
    );
  });

  it("is a vertical bar named for what it is", () => {
    render(<ActivityBar layout={DEFAULT_LAYOUT} narrow={false} onToggle={vi.fn()} onSelect={vi.fn()} />);
    const bar = screen.getByTestId("activity-bar");
    expect(bar.getAttribute("aria-label")).toBe("Workspace panes");
    expect(bar.getAttribute("data-orientation")).toBe("vertical");
    // Not a tablist: these are independent toggles, not an exclusive group.
    expect(bar.getAttribute("role")).toBeNull();
  });

  it("reports each pane's own open state, so a closed pane is visibly closed", () => {
    render(<ActivityBar layout={openOf("chat")} narrow={false} onToggle={vi.fn()} onSelect={vi.fn()} />);
    expect(screen.getByLabelText("Chat").getAttribute("aria-pressed")).toBe("true");
    expect(screen.getByLabelText("File View").getAttribute("aria-pressed")).toBe("false");
    expect(screen.getByLabelText("Designer").getAttribute("aria-pressed")).toBe("false");
  });

  it("dispatches to the button the operator clicked — not to a neighbour", () => {
    const onToggle = vi.fn();
    render(<ActivityBar layout={openOf("chat")} narrow={false} onToggle={onToggle} onSelect={vi.fn()} />);
    // Every button drives its OWN id; a bar wired to one constant would pass a count check.
    for (const id of PANE_IDS) {
      fireEvent.click(screen.getByLabelText(PANE_LABELS[id]));
      expect(onToggle).toHaveBeenLastCalledWith(id);
    }
    expect(onToggle).toHaveBeenCalledTimes(PANE_IDS.length);
  });

  it("carries a title so the label is reachable on hover as well as to a screen reader", () => {
    render(<ActivityBar layout={DEFAULT_LAYOUT} narrow={false} onToggle={vi.fn()} onSelect={vi.fn()} />);
    expect(screen.getByLabelText("Diff View").getAttribute("title")).toBe("Diff View");
  });
});

describe("ActivityBar — narrow (<768px) fallback", () => {
  it("becomes a horizontal tab strip and SELECTS rather than toggles", () => {
    const onSelect = vi.fn();
    const onToggle = vi.fn();
    render(
      <ActivityBar
        layout={openOf("chat", "files")}
        narrow
        onToggle={onToggle}
        onSelect={onSelect}
      />,
    );
    const bar = screen.getByTestId("activity-bar");
    expect(bar.getAttribute("data-orientation")).toBe("horizontal");
    expect(bar.getAttribute("role")).toBe("tablist");
    // aria-pressed on a radio group is a lie: one pane is SELECTED, not "on".
    expect(bar.querySelectorAll("[aria-pressed]").length).toBe(0);

    fireEvent.click(screen.getByLabelText("Designer"));
    expect(onSelect).toHaveBeenCalledWith("designer");
    expect(onToggle).not.toHaveBeenCalled();
  });

  it("marks the active pane as selected", () => {
    // `openOf` leaves `active` wherever the last close left it, so the active pane is chosen
    // explicitly here — the assertion is about aria-selected tracking `layout.active`, not about
    // which pane a helper happens to leave selected.
    const l = layoutReducer(layoutReducer(openOf("chat", "files"), { type: "setActive", id: "chat" }), {
      type: "open",
      id: "chat",
    });
    render(<ActivityBar layout={l} narrow onToggle={vi.fn()} onSelect={vi.fn()} />);
    expect(l.active).toBe("chat");
    expect(screen.getByRole("tab", { name: "Chat" }).getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("tab", { name: "Designer" }).getAttribute("aria-selected")).toBe("false");
  });
});

describe("ActivityBar — a close from the pane hides its button's pressed state", () => {
  it("flips aria-pressed when the layout closes a pane", () => {
    const { rerender } = render(
      <ActivityBar layout={openOf("chat")} narrow={false} onToggle={vi.fn()} onSelect={vi.fn()} />,
    );
    expect(screen.getByLabelText("Chat").getAttribute("aria-pressed")).toBe("true");
    rerender(
      <ActivityBar
        layout={layoutReducer(openOf("chat"), { type: "close", id: "chat" })}
        narrow={false}
        onToggle={vi.fn()}
        onSelect={vi.fn()}
      />,
    );
    expect(screen.getByLabelText("Chat").getAttribute("aria-pressed")).toBe("false");
  });

  it("keeps all five buttons when every pane is closed — the bar is how a pane comes back", () => {
    // The empty-state MESSAGE is the row's job (see the route); the bar must not disappear, or a
    // closed workspace could never be reopened.
    expect(visiblePanes(openOf())).toEqual([]);
    render(<ActivityBar layout={openOf()} narrow={false} onToggle={vi.fn()} onSelect={vi.fn()} />);
    expect(screen.getAllByRole("button")).toHaveLength(5);
    expect(screen.getByLabelText("File View").getAttribute("aria-pressed")).toBe("false");
  });
});

describe("ActivityBar — collapse toggle", () => {
  it("renders a Hide sidebar button when onCollapsedChange is provided and collapses to Show sidebar", () => {
    const onCollapsedChange = vi.fn();
    const { rerender } = render(
      <ActivityBar
        layout={DEFAULT_LAYOUT}
        narrow={false}
        onToggle={vi.fn()}
        onSelect={vi.fn()}
        collapsed={false}
        onCollapsedChange={onCollapsedChange}
      />,
    );
    fireEvent.click(screen.getByTestId("activity-bar-collapse"));
    expect(onCollapsedChange).toHaveBeenCalledWith(true);

    rerender(
      <ActivityBar
        layout={DEFAULT_LAYOUT}
        narrow={false}
        onToggle={vi.fn()}
        onSelect={vi.fn()}
        collapsed
        onCollapsedChange={onCollapsedChange}
      />,
    );
    expect(screen.queryByTestId("activity-bar")).toBeNull();
    fireEvent.click(screen.getByTestId("activity-bar-expand"));
    expect(onCollapsedChange).toHaveBeenCalledWith(false);
  });
});