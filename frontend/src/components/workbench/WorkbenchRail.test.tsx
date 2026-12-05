// @vitest-environment jsdom
// WorkbenchRail — AC1's rendered contract: the three tabs, the dock toggle, and the
// mobile drawer fallback.
//
// jsdom has no layout, so `useRailResize`'s measured width resolves to its default;
// what is asserted here is the STRUCTURE (which tabs exist, which pane is mounted,
// what the dock control does), which is the part that regresses silently.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, fireEvent } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { TAB_LABELS, WorkbenchRail } from "./WorkbenchRail";

afterEach(cleanup);

/**
 * Render the rail, starting from a clean DOM.
 *
 * `cleanup()` runs in `afterEach`, NOT between two renders inside one test — so a
 * test that renders twice (a right rail and a left rail, say) would otherwise find
 * two of every element and every getByTestId would throw. Cleaning first makes each
 * call independent, which is what these assertions need.
 */
function renderRail(overrides: Partial<React.ComponentProps<typeof WorkbenchRail>> = {}) {
  cleanup();
  const props: React.ComponentProps<typeof WorkbenchRail> = {
    open: true,
    onClose: () => {},
    tab: "files",
    onTabChange: () => {},
    side: "right",
    onSideChange: () => {},
    containerRef: { current: null },
    width: 480,
    onWidthChange: () => {},
    filePane: <div data-testid="pane-files">files</div>,
    diffPane: <div data-testid="pane-diffs">diffs</div>,
    projectId: "p1",
    designerAsset: null,
    ...overrides,
  };
  // DesignerCanvas reads through react-query, so it needs a provider even when the
  // Designer tab is not the one under test: the rail renders it on that tab.
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <WorkbenchRail {...props} />
    </QueryClientProvider>,
  );
}

describe("the tab bar", () => {
  it("renders all three tabs, in order, labelled Files | Diffs | Designer", () => {
    renderRail();
    const tabs = screen.getAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual([
      TAB_LABELS.files,
      TAB_LABELS.diffs,
      TAB_LABELS.designer,
    ]);
  });

  it("marks only the active tab as selected", () => {
    renderRail({ tab: "designer" });
    const tabs = screen.getAllByRole("tab");
    expect(tabs[0]!.getAttribute("aria-selected")).toBe("false");
    expect(tabs[2]!.getAttribute("aria-selected")).toBe("true");
  });

  it("switching tabs asks the host to change the tab", () => {
    const onTabChange = vi.fn();
    renderRail({ onTabChange });
    fireEvent.click(screen.getByTestId("workbench-tab-designer"));
    expect(onTabChange).toHaveBeenCalledWith("designer");
  });
});

describe("only the active pane is mounted", () => {
  it("renders the Files pane on the files tab", () => {
    renderRail({ tab: "files" });
    expect(screen.getByTestId("pane-files")).toBeTruthy();
    expect(screen.queryByTestId("pane-diffs")).toBeNull();
  });

  it("renders the Diffs pane on the diffs tab", () => {
    renderRail({ tab: "diffs" });
    expect(screen.getByTestId("pane-diffs")).toBeTruthy();
    expect(screen.queryByTestId("pane-files")).toBeNull();
  });

  it("mounts the Designer surface on the designer tab", () => {
    renderRail({ tab: "designer" });
    // The empty-state card stands in for DesignerCanvas (no asset was passed).
    expect(screen.getByTestId("designer-empty")).toBeTruthy();
    expect(screen.queryByTestId("pane-files")).toBeNull();
  });

  it("the pane slot is named after the active tab", () => {
    renderRail({ tab: "diffs" });
    expect(screen.getByTestId("workbench-pane-diffs")).toBeTruthy();
  });
});

describe("docking", () => {
  it("exposes a dock toggle that names the ACTION, not the state", () => {
    // A control labelled "Right" has to be read twice to know what a click does.
    renderRail({ side: "right" });
    expect(screen.getByTestId("workbench-dock-toggle").getAttribute("aria-label")).toBe(
      "Dock left",
    );
    renderRail({ side: "left" });
    expect(screen.getByTestId("workbench-dock-toggle").getAttribute("aria-label")).toBe(
      "Dock right",
    );
  });

  it("flips the side through the host handler", () => {
    const onSideChange = vi.fn();
    renderRail({ side: "right", onSideChange });
    fireEvent.click(screen.getByTestId("workbench-dock-toggle"));
    expect(onSideChange).toHaveBeenCalledWith("left");
  });

  it("records the side on the rail so a test can see where it is docked", () => {
    renderRail({ side: "left" });
    expect(screen.getByTestId("workbench-rail").getAttribute("data-side")).toBe("left");
  });

  it("separates a right-docked rail from the chat on its LEFT edge", () => {
    // Getting this backwards puts a double border between the rail and the chat.
    renderRail({ side: "right" });
    expect(screen.getByTestId("workbench-rail").className).toContain("border-l");
    renderRail({ side: "left" });
    expect(screen.getByTestId("workbench-rail").className).toContain("border-r");
  });

  it("carries the flex order the host passes, so docking is not a remount", () => {
    // Two conditional mounts would remount the rail on every dock flip and drop the
    // Files tree and any unsaved Designer edit.
    renderRail({ side: "left", order: -1 });
    const rail = screen.getByTestId("workbench-rail") as HTMLElement;
    expect(rail.style.order).toBe("-1");
    // The handle moves WITH the rail, or docking left leaves it behind.
    expect((screen.getByTestId("workbench-resize-handle") as HTMLElement).style.order).toBe(
      "-1",
    );
  });
});

describe("the close affordance", () => {
  it("one close button, not one per pane", () => {
    // The panes are embedded and render no header of their own, so the rail owns the
    // only close control.
    renderRail({ tab: "files" });
    expect(screen.getAllByTestId("workbench-close")).toHaveLength(1);
  });

  it("calls the host's onClose", () => {
    const onClose = vi.fn();
    renderRail({ onClose });
    fireEvent.click(screen.getByTestId("workbench-close"));
    expect(onClose).toHaveBeenCalled();
  });

  it("renders nothing while closed", () => {
    renderRail({ open: false });
    expect(screen.queryByTestId("workbench-rail")).toBeNull();
    expect(screen.queryByTestId("workbench-tab-files")).toBeNull();
  });
});
