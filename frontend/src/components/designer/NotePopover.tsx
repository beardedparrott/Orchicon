// NotePopover — the compact "Note to Agent" prompt box.
//
// WHY A POPUP AND NOT THE COMPOSER: the note is iterative feedback ABOUT A FILE the
// operator is looking at, and the whole point is that it should not require hunting
// for the composer or losing their place in the editor. It attaches the active file
// context (see lib/designer/note.ts) and sends on success.
//
// CONTRACT:
//  - `onSend` returns a promise; the box stays open on failure and KEEPS THE TEXT,
//    because losing a typed note to a transient error is the one unforgivable
//    behaviour here.
//  - Send is disabled while empty or in flight, so it cannot post a blank message.
//  - Escape closes, Cmd/Ctrl+Enter sends.

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";

/** The box's width, kept in step with its `w-72` class (Tailwind: 72 * 4px). */
const BOX_WIDTH = 288;
/** Gap between the anchor button and the box, and the viewport edge margin. */
const EDGE = 6;

export interface NotePopoverProps {
  open: boolean;
  onClose: () => void;
  /** Resolve true when the note was delivered; false keeps the popover open. */
  onSend: (text: string) => Promise<boolean>;
  /** "assets/hero.svg" — shown so the operator knows what is attached. */
  contextLabel?: string;
  /**
   * The element the box is anchored to — the Designer header's "Note" button.
   *
   * It exists because the box must be positioned against something the operator
   * just clicked, not against a container edge (see the portal note below).
   */
  anchorRef?: React.RefObject<HTMLElement | null>;
}

export function NotePopover({ open, onClose, onSend, contextLabel, anchorRef }: NotePopoverProps) {
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const areaRef = useRef<HTMLTextAreaElement>(null);
  const boxRef = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null);

  /**
   * measure — where the box goes, in viewport coordinates.
   *
   * Anchored to `anchorRef`'s bottom-right, then CLAMPED into the viewport: below
   * the button when there is room, above it when there is not (a Designer docked
   * at the bottom of a short window), and never past either horizontal edge.
   *
   * WHY MEASURE AT ALL instead of a CSS offset: the host pane is `overflow-hidden`,
   * so any CSS-positioned child is clipped by it. Fixed coordinates on a body
   * portal are the only placement the viewport — not the pane — decides.
   */
  const measure = useCallback(() => {
    if (typeof window === "undefined") return;
    const vw = window.innerWidth || 1024;
    const vh = window.innerHeight || 768;
    // The box's own height is unknown on the first pass (nothing rendered yet), so
    // fall back to the height it measures at once it exists.
    const h = boxRef.current?.offsetHeight || 160;
    const anchor = anchorRef?.current;

    let top: number;
    let left: number;
    if (anchor) {
      const r = anchor.getBoundingClientRect();
      top = r.bottom + EDGE;
      if (top + h > vh - EDGE) {
        // Flip above the anchor; if that also overflows (a very short window), pin
        // the box to the bottom edge so at least the buttons stay reachable.
        const above = r.top - EDGE - h;
        top = above >= EDGE ? above : vh - EDGE - h;
      }
      left = r.right - BOX_WIDTH;
    } else {
      // NO ANCHOR: a caller that renders the box standalone still has to get a box
      // that is ON SCREEN. Park it in the bottom-right corner — the clamps below
      // keep it inside the viewport either way.
      top = vh - EDGE - h;
      left = vw - BOX_WIDTH - EDGE;
    }
    // Clamp into the viewport on both axes. This is the guarantee the old CSS
    // offset could not make: the placement is decided by the window, not by the
    // pane the Designer happens to be rendered in.
    left = Math.max(EDGE, Math.min(left, vw - BOX_WIDTH - EDGE));
    top = Math.max(EDGE, Math.min(top, vh - EDGE - h));
    setPos({ top, left });
  }, [anchorRef]);

  // A layout effect, not an effect: measuring in an effect paints one frame with
  // the box at its placeholder position, which reads as a flicker from the corner.
  useLayoutEffect(() => {
    if (!open) {
      setPos(null);
      return;
    }
    measure();
    const recompute = () => measure();
    window.addEventListener("resize", recompute);
    // Capture phase: a scroll INSIDE the Designer pane bubbles past this listener
    // and would otherwise leave the box stranded over the wrong part of the file.
    window.addEventListener("scroll", recompute, true);
    return () => {
      window.removeEventListener("resize", recompute);
      window.removeEventListener("scroll", recompute, true);
    };
  }, [open, measure]);

  // Focus the textarea when the box opens, so the operator can type immediately.
  // Without this the popup is a box you have to click into.
  useEffect(() => {
    if (!open) return;
    setError(null);
    const t = window.setTimeout(() => areaRef.current?.focus(), 0);
    return () => window.clearTimeout(t);
  }, [open]);

  if (!open) return null;

  const trimmed = text.trim();
  const canSend = trimmed.length > 0 && !sending;

  const send = async () => {
    if (!canSend) return;
    setSending(true);
    setError(null);
    try {
      const ok = await onSend(trimmed);
      if (ok) {
        // Cleared only on success: a failed send must keep the draft.
        setText("");
        onClose();
      } else {
        setError("The note could not be sent. Your text is kept — try again.");
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "The note could not be sent.");
    } finally {
      setSending(false);
    }
  };

  const box = (
    <div
      ref={boxRef}
      role="dialog"
      aria-label="Note to agent"
      data-testid="designer-note-popover"
      data-anchored={pos ? "viewport" : "pending"}
      style={
        pos
          ? { position: "fixed", top: pos.top, left: pos.left }
          : { position: "fixed", top: 0, left: 0, visibility: "hidden" }
      }
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          onClose();
        } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
          e.preventDefault();
          void send();
        }
      }}
      className="z-[60] w-72 rounded-md border border-border/60 bg-popover p-2 shadow-lg"
    >
      {contextLabel && (
        <div data-testid="designer-note-context" className="truncate pb-1 text-[10px] text-muted-foreground">
          Attaching: <span className="font-medium text-foreground">{contextLabel}</span>
        </div>
      )}
      <textarea
        ref={areaRef}
        value={text}
        onChange={(e) => setText(e.target.value)}
        placeholder="What should change?"
        aria-label="Note to agent"
        data-testid="designer-note-input"
        rows={3}
        className="w-full resize-none rounded border border-border/60 bg-background px-2 py-1 text-xs outline-none focus:border-ring"
      />
      {error && (
        <div role="alert" className="pt-1 text-[10px] text-destructive">
          {error}
        </div>
      )}
      <div className="flex items-center justify-end gap-1 pt-1">
        <button
          type="button"
          onClick={onClose}
          data-testid="designer-note-cancel"
          className="rounded px-2 py-1 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          Cancel
        </button>
        <button
          type="button"
          onClick={() => void send()}
          disabled={!canSend}
          data-testid="designer-note-send"
          className="rounded bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground disabled:opacity-50"
        >
          {sending ? "Sending…" : "Send note"}
        </button>
      </div>
    </div>
  );

  // A PORTAL TO <body>, NOT `absolute` inside the Designer.
  //
  // The Designer pane is `overflow-hidden` (a tall pixel sheet has to scroll
  // inside the rail rather than stretch it), and `absolute … top-full` on a child
  // of that pane is clipped away by it: the box rendered BELOW the canvas, which
  // is below the visible area, so clicking "Note" appeared to do nothing at all.
  // Mounting on <body> with clamped fixed coordinates means the only thing that
  // can clip the box is the viewport — and the measure above keeps it inside.
  if (typeof document === "undefined") return box; // SSR: no body to portal into
  return createPortal(box, document.body);
}

export default NotePopover;
