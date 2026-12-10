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
import {
  baseName,
  designerKindFor,
  isAutoOpenPath,
  isWrittenAutoOpenPath,
} from "@/lib/designer/assetKind";
import { OPEN_IN_DESIGNER_EVENT, type DesignerMedia } from "@/components/chat/media";
import { conversationArtifactUrl } from "@/lib/projectLinks";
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
 *
 * A WRITTEN markdown file is split two ways: project-relative → `path` (a project
 * asset, loaded through the project media route); absolute and outside `projectDir`
 * (or any path when the conversation has no project) → `artifactPath` (a conversation
 * artifact, served through GET /api/v1/ask/conversations/{id}/artifact). `read_file`
 * and prose mentions are not write calls, so they reach neither branch.
 */
export function extractTurnDesignerCandidate(
  messages: unknown[],
  projectDir?: string,
  opts?: { hasProject?: boolean },
): { path?: string; artifactPath?: string; images: ToolImage[] } {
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
  let writtenArtifactPath: string | undefined;
  const images: ToolImage[] = [];
  // Default true: a caller that does not say otherwise has a project bound.
  const hasProject = opts?.hasProject ?? true;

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
          // Only a WRITTEN file the Designer can open: a `.md` mentioned in prose or
          // read by read_file never reaches here (only WRITE_TOOL_NAMES are scanned),
          // and tables (.csv/.tsv/.xlsx) are not auto-opened on write — the AC asks
          // for `.md` only.
          if (!isWrittenAutoOpenPath(p)) continue;
          if (designerKindFor(p) === "markdown" && (p.startsWith("/") || !hasProject)) {
            // `toProjectRelative` already stripped the project prefix, so a path still
            // starting with "/" was never inside the project: it is a conversation
            // artifact. So is any path when there is no project to load from.
            writtenArtifactPath = p;
          } else {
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

  return { path: writtenDesignerPath, artifactPath: writtenArtifactPath, images };
}

/**
 * useDesignerAutoOpen — the asset + open flag for a finished turn.
 *
 * `messages` is the transcript as the route holds it;
 * `turnInFlight` gates the scan so a half-written reply never triggers it;
 * `projectId` scopes a found path to a project asset;
 * `projectDir` normalizes absolute write_file paths to project-relative paths;
 * `conversationId` is what a WRITTEN markdown artifact is served through
 * (GET /api/v1/ask/conversations/{id}/artifact?path=...). Without it, an artifact
 * path cannot become an asset and the Designer stays closed for that turn.
 */
export function useDesignerAutoOpen(
  messages: unknown[] | undefined,
  turnInFlight: boolean,
  projectId: string,
  projectDir?: string,
  conversationId?: string,
): AutoOpenResult {
  const [asset, setAsset] = useState<DesignerAsset | null>(null);
  const [open, setOpen] = useState(false);
  // Has a turn been in flight yet? Set once, never cleared, so a page that mounts on an
  // ALREADY-finished conversation does not pop the Designer open (that behaviour is unchanged).
  const sawTurn = useRef(false);
  // The candidate the last scan acted on. A refetch that re-finds the SAME candidate must not
  // re-open a Designer the operator has since closed; a NEW write is a different key.
  const actedOn = useRef("");

  useEffect(() => {
    if (turnInFlight) {
      sawTurn.current = true;
      return; // never scan a half-written reply
    }
    // WHY NOT THE FALSE EDGE ALONE — this is the bug the two `if`s above replace.
    // The stream's `Done` flips `turnInFlight` to false and the route then invalidates the
    // durable message rows, so the transcript carrying the turn's `write_file` tool call
    // ARRIVES AFTER the edge. Scanning only at the edge therefore always scanned a transcript
    // that predated the tool call, found no candidate, and returned — the Designer never opened
    // for an agent-written `.md`, however correctly the plane recorded the turn. So: scan on the
    // edge AND on every later transcript change while idle. Both are still gated by `sawTurn`
    // (no scan before a turn) and by `extractTurnDesignerCandidate`, which only ever reads
    // WRITE tool calls after the last user message — a prose mention or a read_file still finds
    // nothing, which is what the FALSE-edge gate was originally protecting.
    if (!sawTurn.current || !messages || messages.length === 0) return;

    const candidate = extractTurnDesignerCandidate(messages, projectDir, {
      hasProject: !!projectId,
    });
    // Idempotence: same candidate as the last scan (a background refetch, or a re-render of an
    // unchanged transcript) is a no-op, so the Designer the operator closed stays closed.
    const lastMsg = messages[messages.length - 1] as Record<string, unknown> | null | undefined;
    const signature = [
      candidate.path ?? "",
      candidate.artifactPath ?? "",
      candidate.images.length,
      typeof lastMsg?.id === "string" ? lastMsg.id : "",
    ].join("\u0000");
    const nothingToOpen =
      !candidate.path && !candidate.artifactPath && candidate.images.length === 0;
    if (nothingToOpen) return;
    if (signature === actedOn.current) return;
    actedOn.current = signature;

    // Every `path` below comes from a WRITE tool call in this turn, so `written: true`
    // is what lets a project-relative `.md` open the Markdown surface; a mention never
    // reaches this point (the prose scan has no `.md`), and read_file is not scanned.
    const decision = autoOpenDecision({
      path: candidate.path,
      written: true,
      images: candidate.images,
    });

    // Precedence: a project auto-open path beats an artifact, and an artifact beats images.
    if (decision.open && decision.path) {
      if (!projectId) return; // nowhere to load a project asset from
      setAsset({ source: "project", projectId, path: decision.path });
      setOpen(true);
      return;
    }

    // A markdown file the turn WROTE outside the project: serve it through the
    // conversation artifact endpoint as a URL asset (useDesignerAsset already decodes
    // URL text kinds, markdown included).
    if (candidate.artifactPath && conversationId) {
      setAsset({
        source: "url",
        src: conversationArtifactUrl(conversationId, candidate.artifactPath),
        name: baseName(candidate.artifactPath),
        mimeType: "text/markdown",
      });
      setOpen(true);
      return;
    }

    if (decision.open) {
      setAsset({
        source: "url",
        src: decision.src,
        name: "attachment",
        mimeType: "image/png",
      });
      setOpen(true);
    }
  }, [messages, turnInFlight, projectId, projectDir, conversationId]);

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
