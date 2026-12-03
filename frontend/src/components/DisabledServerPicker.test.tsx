import { describe, expect, it, vi } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

vi.mock("@/api/mcpServers", () => ({
  useMCPServerList: () => ({
    isLoading: false,
    data: [
      { id: "s1", name: "aseprite", enabled: true },
      { id: "s2", name: "pixellab", enabled: false },
      { id: "s3", name: "github", enabled: true },
    ],
  }),
}));

import { MCPServerDenyPicker } from "./DisabledServerPicker";

const render = (value: string[]) =>
  renderToStaticMarkup(createElement(MCPServerDenyPicker, { projectId: "p1", value, onChange: () => {} }));

describe("MCPServerDenyPicker", () => {
  it("lists the project's servers and checks the denied ones case-insensitively", () => {
    const html = render(["ASEPRITE"]);
    expect(html).toContain("Disabled MCP servers");
    expect(html).toContain("aseprite");
    expect(html).toContain("pixellab");
    expect(html).toContain("(disabled in project)");
    expect((html.match(/checked=""/g) ?? []).length).toBe(1);
  });

  it("shows a stale entry as removable 'not in project'", () => {
    const html = render(["gone-server"]);
    expect(html).toContain("gone-server");
    expect(html).toContain("not in project");
    expect(html).toContain('aria-label="Remove gone-server"');
    expect(html).not.toContain('checked=""');
  });

  it("renders nothing without a project", () => {
    expect(
      renderToStaticMarkup(createElement(MCPServerDenyPicker, { projectId: "", value: [], onChange: () => {} })),
    ).toBe("");
  });
});
