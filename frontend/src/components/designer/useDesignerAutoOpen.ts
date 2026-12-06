// useDesignerAutoOpen — open the Designer when a turn produces an asset.
//
// THE RULE lives in lib/designer/autoOpen.ts (pure, tested). This hook is the DOM
// half: it watches the transcript for a turn that FINISHED, hands the finished
// turn's text and tool output to that rule, and returns the asset to load.
//
// WHY SCAN THE FINISHED TURN AND NOT EVERY STREAM CHUNK: a streaming reply is
// half-written, so a path mentioned mid-sentence would open the rail on a file the
// model has not finished naming. Waiting for `turnInFlight` to go false costs one
// render and is correct.
//
// WHY THE RAW JSON: the transcript's blocks are a union the route already reduces,
// and the file paths this needs live inside TOOL OUTPUTS (a WriteProjectFile result,
// a tool result's image attachment). Re-reducing the blocks here would duplicate
// the route's own grouping for no gain, so the scan reads the serialised turn and
// lets `autoOpenDecision` decide. That keeps the DECISION in one tested place.

import { useEffect, useMemo, useRef, useState } from "react";

import type { DesignerAsset } from "@/lib/designer/asset";
import { OPEN_IN_DESIGNER_EVENT, type DesignerMedia } from "@/components/chat/media";
import { autoOpenDecision } from "@/lib/designer/autoOpen";

/** How many trailing messages a finished turn's scan looks at. */
const SCAN_TAIL = 3;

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

/**
 * useDesignerAutoOpen — the asset + open flag for a finished turn.
 *
 * `messages` is the transcript as the route holds it (anything JSON-serialisable);
 * `turnInFlight` gates the scan so a half-written reply never triggers it.
 * `projectId` scopes a found path to a project asset.
 */
export function useDesignerAutoOpen(
  messages: unknown[] | undefined,
  turnInFlight: boolean,
  projectId: string,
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

    const tail = messages.slice(-SCAN_TAIL);
    const text = safeStringify(tail);
    if (!text) return;

    const decision = autoOpenDecision({
      path: undefined,
      text,
      images: imagesInText(text),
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
  }, [messages, turnInFlight, projectId]);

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

/**
 * safeStringify — JSON with cycles tolerated.
 *
 * Transcript objects are plain data in practice, but a query cache holding a
 * circular reference would otherwise throw inside an effect and take the render
 * with it. Falling back to "" means "no scan this turn", which is safe.
 */
function safeStringify(value: unknown): string {
  try {
    return JSON.stringify(value) ?? "";
  } catch {
    return "";
  }
}
