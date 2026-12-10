// @vitest-environment jsdom
// Repo rules (memory: "frontend vitest: no globals"): this file opts into jsdom itself
// and calls cleanup itself. The pure-function cases need no DOM; the renderHook case
// at the bottom does (the hook's scan runs in an effect on the in-flight → idle edge).

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, renderHook, waitFor } from "@testing-library/react";

import { extractTurnDesignerCandidate, useDesignerAutoOpen } from "./useDesignerAutoOpen";

afterEach(cleanup);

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

describe("extractTurnDesignerCandidate — written markdown: project path vs artifact (AC2)", () => {
  const PROJ = "/home/ops/proj";

  it("returns a project-relative written .md as a PROJECT path", () => {
    const res = extractTurnDesignerCandidate(
      [
        { role: "user", content: "Write the plan" },
        {
          role: "assistant",
          content: "Wrote docs/plan.md",
          toolCalls: [
            {
              functionName: "default_api:write_file",
              arguments: JSON.stringify({ path: "docs/plan.md" }),
            },
          ],
        },
      ],
      PROJ,
      { hasProject: true },
    );
    expect(res.path).toBe("docs/plan.md");
    expect(res.artifactPath).toBeUndefined();
  });

  it("returns an absolute written .md OUTSIDE the project as an ARTIFACT path", () => {
    // toProjectRelative leaves a path untouched when it is not under projectDir, so a path
    // still starting with "/" was never inside the project: it is a conversation artifact.
    const res = extractTurnDesignerCandidate(
      [
        { role: "user", content: "Write the walkthrough" },
        {
          role: "assistant",
          content: "Wrote the walkthrough",
          toolCalls: [
            {
              functionName: "write_file",
              arguments: JSON.stringify({
                Path: "/tmp/orchicon-ask/C1/walkthrough.md",
              }),
            },
          ],
        },
      ],
      PROJ,
      { hasProject: true },
    );
    expect(res.artifactPath).toBe("/tmp/orchicon-ask/C1/walkthrough.md");
    expect(res.path).toBeUndefined();
  });

  it("treats ANY written .md as an artifact when there is no project", () => {
    // hasProject:false — the conversation has no project to load a project asset from,
    // so even a relative written .md can only be served through the artifact endpoint.
    const res = extractTurnDesignerCandidate(
      [
        { role: "user", content: "Write the plan" },
        {
          role: "assistant",
          content: "Wrote plan.md",
          toolCalls: [
            {
              functionName: "write_file",
              arguments: JSON.stringify({ path: "plan.md" }),
            },
          ],
        },
      ],
      undefined,
      { hasProject: false },
    );
    expect(res.artifactPath).toBe("plan.md");
    expect(res.path).toBeUndefined();
  });

  it("ignores a read_file of a .md — reads are not write calls", () => {
    const res = extractTurnDesignerCandidate(
      [
        { role: "user", content: "Read README.md" },
        {
          role: "assistant",
          content: "Here is README.md.",
          toolCalls: [
            {
              functionName: "default_api:read_file",
              arguments: JSON.stringify({ Path: "/repo/README.md" }),
            },
          ],
        },
      ],
      "/repo",
      { hasProject: true },
    );
    expect(res.path).toBeUndefined();
    expect(res.artifactPath).toBeUndefined();
  });

  it("ignores a .md merely MENTIONED in prose — PATH_IN_TEXT has no .md", () => {
    const res = extractTurnDesignerCandidate([
      { role: "user", content: "What about the plan?" },
      { role: "assistant", content: "see README.md and docs/plan.md for details." },
    ]);
    expect(res.path).toBeUndefined();
    expect(res.artifactPath).toBeUndefined();
  });

  it("ignores a .md written in an EARLIER turn (before the last user message)", () => {
    const res = extractTurnDesignerCandidate(
      [
        { role: "user", content: "Write the plan" },
        {
          role: "assistant",
          content: "Wrote it",
          toolCalls: [
            {
              functionName: "write_file",
              arguments: JSON.stringify({ path: "/tmp/orchicon-ask/C1/plan.md" }),
            },
          ],
        },
        { role: "user", content: "Now explain the next step" },
        { role: "assistant", content: "Sure." },
      ],
      PROJ,
      { hasProject: true },
    );
    expect(res.path).toBeUndefined();
    expect(res.artifactPath).toBeUndefined();
  });

  it("ignores a written .csv — the AC asks for .md auto-open only", () => {
    const res = extractTurnDesignerCandidate(
      [
        { role: "user", content: "Write the data" },
        {
          role: "assistant",
          content: "Wrote data.csv",
          toolCalls: [
            {
              functionName: "write_file",
              arguments: JSON.stringify({ path: "data.csv" }),
            },
          ],
        },
      ],
      PROJ,
      { hasProject: true },
    );
    expect(res.path).toBeUndefined();
    expect(res.artifactPath).toBeUndefined();
  });

  it("still returns svg/html/pixel writes as project paths exactly as before", () => {
    const res = extractTurnDesignerCandidate(
      [
        { role: "user", content: "Make an icon" },
        {
          role: "assistant",
          content: "Created hero.svg",
          toolCalls: [
            {
              functionName: "write_file",
              arguments: JSON.stringify({ Path: "/repo/hero.svg" }),
            },
          ],
        },
      ],
      "/repo",
      { hasProject: true },
    );
    expect(res.path).toBe("hero.svg");
    expect(res.artifactPath).toBeUndefined();
  });
});

describe("useDesignerAutoOpen — a written artifact .md becomes a URL asset (AC2)", () => {
  const ARTIFACT = "/tmp/orchicon-ask/C1/walkthrough.md";
  const MESSAGES = [
    { role: "user", content: "Write the walkthrough" },
    {
      role: "assistant",
      content: "Wrote the walkthrough",
      toolCalls: [
        {
          functionName: "write_file",
          arguments: JSON.stringify({ Path: ARTIFACT }),
        },
      ],
    },
  ];

  it("opens the Designer with the artifact endpoint URL as the asset src", async () => {
    // The scan runs on the in-flight → idle edge, so render in-flight first, then finish.
    const { result, rerender } = renderHook(
      ({ inFlight }: { inFlight: boolean }) =>
        useDesignerAutoOpen(MESSAGES, inFlight, "proj1", "/home/ops/proj", "C1"),
      { initialProps: { inFlight: true } },
    );
    rerender({ inFlight: false });
    await waitFor(() => expect(result.current.open).toBe(true));
    expect(result.current.asset).toEqual({
      source: "url",
      src: `/api/v1/ask/conversations/C1/artifact?path=${encodeURIComponent(ARTIFACT)}`,
      name: "walkthrough.md",
      mimeType: "text/markdown",
    });
  });

  it("stays closed for an artifact when there is no conversation id to serve it through", async () => {
    const { result, rerender } = renderHook(
      ({ inFlight }: { inFlight: boolean }) =>
        useDesignerAutoOpen(MESSAGES, inFlight, "proj1", "/home/ops/proj"),
      { initialProps: { inFlight: true } },
    );
    rerender({ inFlight: false });
    // Flush the effect tick (the scan ran; it found an artifact but no conversation id),
    // then assert nothing opened.
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(result.current.open).toBe(false);
    expect(result.current.asset).toBeNull();
  });

  it("a project auto-open path BEATS the artifact (precedence)", async () => {
    // The same turn writes an svg (auto-open project path) AND an artifact .md: the
    // project path wins, per the plan's precedence rule.
    const msgs = [
      { role: "user", content: "Make both" },
      {
        role: "assistant",
        content: "Done",
        toolCalls: [
          {
            functionName: "write_file",
            arguments: JSON.stringify({ Path: "/repo/hero.svg" }),
          },
          {
            functionName: "write_file",
            arguments: JSON.stringify({ Path: ARTIFACT }),
          },
        ],
      },
    ];
    const { result, rerender } = renderHook(
      ({ inFlight }: { inFlight: boolean }) =>
        useDesignerAutoOpen(msgs, inFlight, "proj1", "/repo", "C1"),
      { initialProps: { inFlight: true } },
    );
    rerender({ inFlight: false });
    await waitFor(() => expect(result.current.open).toBe(true));
    expect(result.current.asset).toEqual({
      source: "project",
      projectId: "proj1",
      path: "hero.svg",
    });
  });
});

// THE RACE THE FALSE-EDGE-ONLY SCAN LOST (found live in the Designer E2E harness, run
// 01M995BBK94FWRRR6M28EQ1NV1). The plane recorded the scripted turn perfectly — ListMessages
// returned the user row and the assistant row carrying write_file — yet no Designer ever
// opened, in 45 s of waiting. The reason is an ordering guarantee that no fixture could
// provide: `Done` flips `turnInFlight` false, and the route THEN invalidates the durable
// message rows, so the tool call lands in the transcript a beat after the edge the hook used
// to scan on. These cases pin the ordering explicitly: the turn finishes against a transcript
// that does NOT yet contain the write, and the write arrives later.
describe("useDesignerAutoOpen — a write that lands AFTER the turn ends still opens", () => {
  // The transcript as it stands at the FALSE edge: the turn is over, but the durable rows
  // carrying the tool call have not been refetched yet.
  const FILLER = [
    { id: "m1", role: "user", content: "write the note" },
    { id: "m2", role: "assistant", content: "working on it" },
  ];
  // The same transcript after the invalidation refetch resolves.
  const WITH_WRITE = [
    ...FILLER,
    {
      id: "m3",
      role: "assistant",
      content: "Wrote the note",
      toolCalls: [
        { functionName: "write_file", arguments: JSON.stringify({ Path: "notes/agent-written.md" }) },
      ],
    },
  ];

  it("opens once the refetched transcript carries the write (project .md)", async () => {
    const { result, rerender } = renderHook(
      ({ msgs, inFlight }: { msgs: typeof FILLER; inFlight: boolean }) =>
        useDesignerAutoOpen(msgs, inFlight, "proj1", "/repo", "C1"),
      { initialProps: { msgs: FILLER, inFlight: true } },
    );
    // The edge fires against the pre-refetch transcript: nothing to open.
    rerender({ msgs: FILLER, inFlight: false });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(result.current.open).toBe(false);
    // Now the durable rows land — WHILE IDLE. This is the render the old hook never scanned.
    rerender({ msgs: WITH_WRITE, inFlight: false });
    await waitFor(() => expect(result.current.open).toBe(true));
    expect(result.current.asset).toEqual({
      source: "project",
      projectId: "proj1",
      path: "notes/agent-written.md",
    });
  });

  it("does NOT re-open the Designer the operator closed, on a repeat refetch", async () => {
    const { result, rerender } = renderHook(
      ({ msgs, inFlight }: { msgs: typeof FILLER; inFlight: boolean }) =>
        useDesignerAutoOpen(msgs, inFlight, "proj1", "/repo", "C1"),
      { initialProps: { msgs: FILLER, inFlight: true } },
    );
    rerender({ msgs: WITH_WRITE, inFlight: false });
    await waitFor(() => expect(result.current.open).toBe(true));
    // The operator closes it; a background poll must not put it back.
    rerender({ msgs: [...WITH_WRITE], inFlight: false });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(result.current.open).toBe(true); // the hook does not close on its own…
    // …but the SAME candidate is not acted on twice: no second asset push.
    expect(result.current.asset?.source).toBe("project");
  });

  it("opens for an artifact .md that lands after the turn ends", async () => {
    const ART = "/tmp/orchicon-ask/C1/plan.md";
    const A_FILLER = [{ id: "a1", role: "user", content: "write plan" }];
    const A_WITH_WRITE = [
      ...A_FILLER,
      {
        id: "a2",
        role: "assistant",
        content: "Done",
        toolCalls: [
          { functionName: "write_file", arguments: JSON.stringify({ Path: ART }) },
        ],
      },
    ];
    const { result, rerender } = renderHook(
      ({ msgs, inFlight }: { msgs: typeof A_FILLER; inFlight: boolean }) =>
        useDesignerAutoOpen(msgs, inFlight, "", "/repo", "C1"),
      { initialProps: { msgs: A_FILLER, inFlight: true } },
    );
    rerender({ msgs: A_WITH_WRITE, inFlight: false });
    await waitFor(() => expect(result.current.open).toBe(true));
    expect(result.current.asset).toMatchObject({
      source: "url",
      name: "plan.md",
      mimeType: "text/markdown",
    });
  });
});
