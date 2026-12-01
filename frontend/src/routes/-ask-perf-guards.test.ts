import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

const ROOT = resolve(__dirname, "..");

function readSrc(relPath: string): string {
  return readFileSync(resolve(ROOT, relPath), "utf8");
}

describe("GUI performance regression guards", () => {
  it("AskOrchicon forwards AbortSignal to watchTurnStream, chatStream, and interjectConversationTurn and aborts on visibility/unmount", () => {
    const src = readSrc("routes/ask-orchicon.tsx");
    expect(src).toMatch(/watchTurnStream\(\s*\{[\s\S]*?\},\s*\{\s*signal:\s*ac\.signal\s*\}/);
    expect(src).toMatch(/interjectConversationTurn\(\s*\{[\s\S]*?\},\s*\{\s*signal:\s*ac\.signal\s*\}/);
    expect(src).toMatch(/chatStream\(\s*\{[\s\S]*?\},\s*\{\s*signal:\s*ac\.signal\s*\}/);
    expect(src).toContain('document.addEventListener("visibilitychange", onVisibilityChange)');
    expect(src).toContain("ac.abort()");
    expect(src).toContain("appendStreamItem(");
    expect(src).toContain("const MessageBubble = memo(");
  });

  it("DiffSidebar gates useSessionFileEdits on open so closed sidebars open zero streams", () => {
    const src = readSrc("components/diffs/DiffSidebar.tsx");
    expect(src).toMatch(/useSessionFileEdits\(\s*ownerKind,\s*ownerId,\s*open && isLive,\s*open\s*\)/);
  });

  it("HeadsUpExpandedModal does not invalidate full executionKeys.session on live stream chunks", () => {
    const src = readSrc("components/workflow-runs/HeadsUpExpandedModal.tsx");
    const m = src.match(/useDebouncedInvalidation\(\[([\s\S]*?)\]\)/);
    expect(m).not.toBeNull();
    expect(m![1]).not.toContain("executionKeys.session(");
    expect(m![1]).toContain("executionKeys.todos(");
  });

  it("useNotifications uses a single tenant-wide recurring work-item query instead of N per-project fetches", () => {
    const src = readSrc("components/notifications/useNotifications.ts");
    expect(src).not.toContain("useListProjects");
    expect(src).toContain('projectId: ""');
    expect(src).toContain("RecurringFilter.ONLY_RECURRING");
  });

  it("Markdown hoists remark plugins to module scope and wraps Markdown in memo", () => {
    const src = readSrc("components/markdown.tsx");
    expect(src).toContain("const REMARK_PLUGINS");
    expect(src).toMatch(/export const Markdown = memo\(/);
  });
});
