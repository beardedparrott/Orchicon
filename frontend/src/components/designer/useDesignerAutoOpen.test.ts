import { describe, expect, it } from "vitest";
import { extractTurnDesignerCandidate } from "./useDesignerAutoOpen";

describe("extractTurnDesignerCandidate", () => {
  it("ignores Designer filenames mentioned only in assistant prose", () => {
    const res = extractTurnDesignerCandidate([
      { role: "user", content: "Check the icon" },
      { role: "assistant", content: "I checked frontend/public/apple-touch-icon.svg and index.html." },
    ]);
    expect(res.path).toBeUndefined();
    expect(res.images).toEqual([]);
  });

  it("ignores read-only tool calls referencing Designer files", () => {
    const res = extractTurnDesignerCandidate([
      { role: "user", content: "Read index.html" },
      {
        role: "assistant",
        content: "Here is what index.html contains.",
        toolCalls: [
          {
            functionName: "default_api:read_file",
            arguments: JSON.stringify({ Path: "/repo/frontend/index.html" }),
          },
          {
            functionName: "run_command",
            arguments: JSON.stringify({ CommandLine: "rg favicon.svg frontend/" }),
          },
        ],
      },
    ], "/repo");
    expect(res.path).toBeUndefined();
    expect(res.images).toEqual([]);
  });

  it("ignores user-uploaded image attachments when the assistant only replies in text", () => {
    const res = extractTurnDesignerCandidate([
      {
        role: "user",
        content: "Look at this screenshot",
        attachments: [
          { name: "screenshot.jpg", mimeType: "image/jpeg", url: "/api/v1/blobs/123", attachmentType: "image" },
        ],
      },
      { role: "assistant", content: "I see the issue in your screenshot." },
    ]);
    expect(res.path).toBeUndefined();
    expect(res.images).toEqual([]);
  });

  it("ignores Designer writes from earlier turns once a new user turn starts", () => {
    const res = extractTurnDesignerCandidate([
      { role: "user", content: "Make an html demo" },
      {
        role: "assistant",
        content: "Created designer-demo.html",
        toolCalls: [
          {
            functionName: "write_file",
            arguments: JSON.stringify({ Path: "/repo/designer-demo.html" }),
          },
        ],
      },
      { role: "user", content: "Now explain what port the server uses" },
      { role: "assistant", content: "It listens on port 8080." },
    ], "/repo");
    expect(res.path).toBeUndefined();
    expect(res.images).toEqual([]);
  });

  it("returns the project-relative path when the current turn writes a Designer file", () => {
    const res = extractTurnDesignerCandidate([
      { role: "user", content: "Generate an html page" },
      {
        role: "assistant",
        content: "Created designer-demo.html",
        toolCalls: [
          {
            functionName: "default_api:write_file",
            arguments: JSON.stringify({ Path: "/repo/designer-demo.html" }),
          },
        ],
      },
    ], "/repo");
    expect(res.path).toBe("designer-demo.html");
    expect(res.images).toEqual([]);
  });

  it("ignores write_file calls to non-Designer code files", () => {
    const res = extractTurnDesignerCandidate([
      { role: "user", content: "Fix the bug" },
      {
        role: "assistant",
        content: "Fixed DesignerCanvas.tsx",
        toolCalls: [
          {
            functionName: "edit_file",
            arguments: JSON.stringify({ Path: "/repo/frontend/src/components/designer/DesignerCanvas.tsx" }),
          },
        ],
      },
    ], "/repo");
    expect(res.path).toBeUndefined();
    expect(res.images).toEqual([]);
  });

  it("captures generated image attachments and data URIs from the current turn", () => {
    const res = extractTurnDesignerCandidate([
      { role: "user", content: "Generate a sprite" },
      {
        role: "assistant",
        content: "Here is your sprite",
        attachments: [
          { name: "hero.png", mimeType: "image/png", url: "/api/v1/blobs/abc", attachmentType: "image" },
        ],
      },
    ]);
    expect(res.path).toBeUndefined();
    expect(res.images).toEqual([
      { url: "/api/v1/blobs/abc", name: "hero.png", mimeType: "image/png" },
    ]);
  });
});
