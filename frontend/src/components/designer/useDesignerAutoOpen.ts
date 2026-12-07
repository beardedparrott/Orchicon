// useDesignerAutoOpen — open the Designer ONLY when the finished turn actually
// produced a Designer asset (wrote/edited a Designer file or emitted an image
// attachment), or when the operator clicks "Open in Designer".
//
// WHY NOT JSON.stringify(messages.slice(-3)): scanning raw serialised transcript
// text matched filenames inside user prompts, read-only tool calls (read_file,
// grep, git status), and previous turns — popping the Designer open after every
// ordinary turn. Inspecting only the current turn's write/create tool calls and
// image attachments keeps the Designer closed unless the agent actually created
// or generated something for the user to see.

import { useEffect, useMemo, useRef, useState } from "react";

import type { DesignerAsset } from "@/lib/designer/asset";
import { isAutoOpenPath } from "@/lib/designer/assetKind";
import { OPEN_IN_DESIGNER_EVENT, type DesignerMedia } from "@/components/chat/media";
import { autoOpenDecision, type ToolImage } from "@/lib/designer/autoOpen";

/** Tool names that create or modify a file (never read/search/shell tools). */
const WRITE_TOOL_NAMES = new Set([
  "write_file",
  "edit_file",
  "batch_write",
  "create_file",
  "save_file",
  "write",
  "edit",
  "write_project_file",
  "writeprojectfile",
  "create_or_update_file",
  "replace_file_content",
  "multi_replace_file_content",
]);

/** The image attachments (data: URIs) in a blob of tool output. */
export function imagesInText(text: string): Array<{ src: string; mimeType: string }> {
  const out: Array<{ src: string; mimeType: string }> = [];
  const re = /data:(image\/[a-z+.-]+);base64,[A-Za-z0-9+/=]+/gi;
  let m: RegExpExecArray | null;
  while ((m = re.exec(text)) !== null) {
    out.push({ src: m[0], mimeType: m[1]! });
    if (out.length >= 4) break; // a cap: one asset opens, not four
  }
  return out;
}

export interface AutoOpenResult {
  /** The asset to load, or null when the Designer should stay as it is. */
  asset: DesignerAsset | null;
  /** True when the rail should open. */
  open: boolean;
}

function normalizeToolName(raw: string): string {
  const noPrefix = raw.includes(":") ? raw.slice(raw.lastIndexOf(":") + 1) : raw;
  const segments = noPrefix.split("__");
  return (segments[segments.length - 1] ?? noPrefix).trim().toLowerCase();
}

function toProjectRelative(rawPath: string, projectDir?: string): string {
  const trimmed = rawPath.trim();
  if (!trimmed) return "";
  if (projectDir) {
    const base = projectDir.replace(/\/+$/, "");
    if (trimmed === base) return "";
    if (trimmed.startsWith(`${base}/`)) {
      return trimmed.slice(base.length + 1);
    }
  }
  return trimmed;
}

function extractPathsFromArgs(argsText: string, projectDir?: string): string[] {
  if (!argsText) return [];
  let parsed: unknown;
  try {
    parsed = JSON.parse(argsText);
  } catch {
    return [];
  }
  if (!parsed || typeof parsed !== "object") return [];
  const rec = parsed as Record<string, unknown>;
  const candidates: string[] = [];
  for (const key of ["path", "Path", "file_path", "filePath", "target_file", "TargetFile"]) {
    const val = rec[key];
    if (typeof val === "string" && val.trim()) {
      candidates.push(toProjectRelative(val, projectDir));
    }
  }
  if (Array.isArray(rec.files)) {
    for (const f of rec.files) {
      if (f && typeof f === "object") {
        const p = (f as Record<string, unknown>).path ?? (f as Record<string, unknown>).Path;
        if (typeof p === "string" && p.trim()) {
          candidates.push(toProjectRelative(p, projectDir));
        }
      }
    }
  }
  return candidates.filter(Boolean);
}

/**
 * extractTurnDesignerCandidate — inspect ONLY the current finished turn's
 * assistant/tool messages (everything after the last user message) for:
 *  1) a file-write tool call whose target is a Designer asset, or
 *  2) an image attachment / data:image URI produced by the assistant or its tools.
 */
export function extractTurnDesignerCandidate(
  messages: unknown[],
  projectDir?: string,
): { path?: string; images: ToolImage[] } {
  // Find the last user message so we never re-trigger on earlier turns or user uploads.
  let startIdx = 0;
  for (let i = messages.length - 1; i >= 0; i--) {
    const msg = messages[i] as Record<string, unknown> | null | undefined;
    if (msg?.role === "user") {
      startIdx = i + 1;
      break;
    }
  }

  let writtenDesignerPath: string | undefined;
  const images: ToolImage[] = [];

  for (let i = startIdx; i < messages.length; i++) {
    const msg = messages[i] as Record<string, unknown> | null | undefined;
    if (!msg || (msg.role !== "assistant" && msg.role !== "tool")) continue;

    // 1. Structured write/edit tool calls in this turn.
    const toolCalls = (msg.toolCalls ?? msg.tool_calls) as Array<Record<string, unknown>> | undefined;
    if (Array.isArray(toolCalls)) {
      for (const tc of toolCalls) {
        const fn = String(tc?.functionName ?? tc?.function_name ?? "");
        if (!WRITE_TOOL_NAMES.has(normalizeToolName(fn))) continue;
        const args = String(tc?.arguments ?? "");
        for (const p of extractPathsFromArgs(args, projectDir)) {
          // Only an AUTO-OPEN kind: a turn that wrote README.md or data.csv must not
          // pop the Designer open, because those open on request from the Files rail.
          if (isAutoOpenPath(p)) {
            writtenDesignerPath = p;
          }
        }
      }
    }

    // 2. Assistant message attachments (e.g. generated images).
    const attachments = msg.attachments as Array<Record<string, unknown>> | undefined;
    if (Array.isArray(attachments)) {
      for (const att of attachments) {
        const url = String(att?.url ?? att?.src ?? "").trim();
        const name = String(att?.name ?? "").trim();
        const mimeType = String(att?.mimeType ?? att?.mime_type ?? "").trim();
        const attType = String(att?.attachmentType ?? att?.attachment_type ?? "").trim();
        if (url && (attType === "image" || isAutoOpenPath(name, mimeType))) {
          images.push({ url, name: name || undefined, mimeType: mimeType || undefined });
        }
      }
    }

    // 3. Inline data:image/... URIs inside tool results or assistant content.
    const toolResults = (msg.toolResults ?? msg.tool_results) as Array<Record<string, unknown>> | undefined;
    if (Array.isArray(toolResults)) {
      for (const tr of toolResults) {
        const out = String(tr?.output ?? "");
        if (out) images.push(...imagesInText(out));
      }
    }
    const content = typeof msg.content === "string" ? msg.content : "";
    if (content) {
      images.push(...imagesInText(content));
    }
  }

  return { path: writtenDesignerPath, images };
}

/**
 * useDesignerAutoOpen — the asset + open flag for a finished turn.
 *
 * `messages` is the transcript as the route holds it;
 * `turnInFlight` gates the scan so a half-written reply never triggers it;
 * `projectId` scopes a found path to a project asset;
 * `projectDir` normalizes absolute write_file paths to project-relative paths.
 */
export function useDesignerAutoOpen(
  messages: unknown[] | undefined,
  turnInFlight: boolean,
  projectId: string,
  projectDir?: string,
): AutoOpenResult {
  const [asset, setAsset] = useState<DesignerAsset | null>(null);
  const [open, setOpen] = useState(false);
  // The last turn state we scanned, so the scan runs on the FALSE edge only.
  const wasInFlight = useRef(false);

  useEffect(() => {
    // Scan on the transition from in-flight to idle: the moment a turn finishes.
    const justFinished = wasInFlight.current && !turnInFlight;
    wasInFlight.current = turnInFlight;
    if (!justFinished || !messages || messages.length === 0) return;

    const candidate = extractTurnDesignerCandidate(messages, projectDir);
    if (!candidate.path && candidate.images.length === 0) return;

    const decision = autoOpenDecision({
      path: candidate.path,
      images: candidate.images,
    });
    if (!decision.open) return;

    if (decision.path) {
      if (!projectId) return; // nowhere to load a project asset from
      setAsset({ source: "project", projectId, path: decision.path });
    } else {
      setAsset({
        source: "url",
        src: decision.src,
        name: "attachment",
        mimeType: "image/png",
      });
    }
    setOpen(true);
  }, [messages, turnInFlight, projectId, projectDir]);

  // "Open in Designer" from a chat bubble: the media module dispatches this on
  // window, and it must work even mid-turn (an operator looking at an image wants
  // it open now, not after the reply finishes).
  useEffect(() => {
    if (typeof window === "undefined") return;
    const onOpen = (e: Event) => {
      const detail = (e as CustomEvent<DesignerMedia>).detail;
      if (!detail?.src) return;
      setAsset({
        source: "url",
        src: detail.src,
        name: detail.name ?? "image",
        mimeType: detail.mimeType ?? "image/png",
      });
      setOpen(true);
    };
    window.addEventListener(OPEN_IN_DESIGNER_EVENT, onOpen);
    return () => window.removeEventListener(OPEN_IN_DESIGNER_EVENT, onOpen);
  }, []);

  return useMemo(() => ({ asset, open }), [asset, open]);
}
