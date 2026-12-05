import { memo, useState } from "react";
import { Markdown } from "@/components/markdown";
import { cn } from "@/lib/utils";
import type { Attachment } from "@/api/gen/orchicon/api/v1/ask_orchicon_pb";
import type { DesignerMedia } from "./media";
import { AttachmentList } from "./media";
import { CopyButton } from "./CopyButton";

interface AssistantBubbleProps {
  text: string;
  at?: number;
  label?: string;
  className?: string;
  /** The active transcript-search query, so hits are marked where they are. */
  highlight?: string;
  /**
   * attachments is `ChatMessage.attachments` — the images and files the operator attached to the
   * turn this reply answers, or that the server recorded against it.
   *
   * OPTIONAL AND ABSENT BY DEFAULT, which is the honest shape of today's data: Feature 1 (the
   * media endpoints that fill this field) is not on this branch, so every row carries an empty
   * list and renders exactly as it did before. Passing nothing costs one `undefined` check.
   *
   * IT IS DRAWN INSIDE THE `open` BLOCK AND IN BOTH THE MARKDOWN AND RAW VIEWS, because an
   * attachment is not part of the text: collapsing a long reply or switching it to raw should not
   * make the operator's own screenshot disappear from the transcript.
   */
  attachments?: Attachment[];
  /**
   * onOpenInDesigner is forwarded to each attachment tile. UNDEFINED by default, in which case the
   * tile fires OPEN_IN_DESIGNER_EVENT — the documented seam Task 2.2 listens on (see chat/media.tsx).
   */
  onOpenInDesigner?: (m: DesignerMedia) => void;
}

export const AssistantBubble = memo(function AssistantBubble({
  text,
  at,
  label = "Orchicon",
  className,
  highlight = "",
  attachments,
  onOpenInDesigner,
}: AssistantBubbleProps) {
  const [open, setOpen] = useState(true);
  const [raw, setRaw] = useState(false);
  const long = text.length > 900;

  return (
    <div className={`flex justify-start ${className ?? ""}`}>
      <div
        className={cn(
          "max-w-[88%] overflow-hidden rounded-2xl rounded-tl-sm border shadow-sm",
          "border-sky-300/30 bg-sky-50/20 dark:border-sky-950/40 dark:bg-sky-950/10",
        )}
      >
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className="flex w-full items-center gap-2 px-4 py-2 text-left"
        >
          <span className="inline-block h-1.5 w-1.5 shrink-0 rounded-full bg-sky-500" />
          <span className="truncate text-xs font-medium uppercase tracking-wide text-muted-foreground">
            {label}
          </span>
          {at && (
            // LOCAL + ZONED, to match the TUI. screenkit/format.go carries the operator's rule ("all times in
            // orch to actually show local time and print the time zone by the time") because a bare clock
            // reading was misread across time zones. The TUI honors it via FmtClock; this is the browser's
            // equivalent, so the two clients stamp a transcript the same way.
            <span className="shrink-0 text-xs tabular-nums text-muted-foreground/60">
              {new Date(at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit", timeZoneName: "short" })}
            </span>
          )}
          <span className="ml-auto shrink-0 text-xs text-muted-foreground/60">
            {text.length.toLocaleString()} chars
          </span>
          <span className="shrink-0 text-xs text-muted-foreground/60">
            {open ? "collapse" : "expand"}
          </span>
        </button>
        {open && (
          <div className="border-t border-border/40 px-4 py-3">
            <div className="mb-1 flex items-center justify-end gap-2">
              <button
                type="button"
                className="rounded px-1.5 py-0.5 text-xs font-medium text-muted-foreground hover:bg-accent hover:text-accent-foreground"
                onClick={() => setRaw((v) => !v)}
              >
                {raw ? "Render markdown" : "Raw text"}
              </button>
              <CopyButton text={text} />
            </div>
            <div className="break-words text-sm leading-relaxed [overflow-wrap:anywhere]">
              {raw ? (
                <pre className="whitespace-pre-wrap font-mono text-[13px] leading-relaxed">
                  {text}
                </pre>
              ) : (
                <Markdown highlight={highlight}>{text}</Markdown>
              )}
            </div>
            {/* THE ATTACHMENTS, BELOW THE PROSE. Image ones become zoomable tiles, everything else a
                metadata chip — the GUI and the TUI's `[media: …]` line both acknowledge every
                attachment rather than dropping the ones they cannot play. */}
            {attachments && attachments.length > 0 && (
              <AttachmentList attachments={attachments} onOpenInDesigner={onOpenInDesigner} />
            )}
          </div>
        )}
        {long && !open && (
          <div className="px-4 pb-2 text-xs text-muted-foreground/60">
            {text.length.toLocaleString()} chars — click to expand
          </div>
        )}
      </div>
    </div>
  );
});
