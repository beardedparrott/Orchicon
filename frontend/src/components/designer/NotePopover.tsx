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

import { useEffect, useRef, useState } from "react";

export interface NotePopoverProps {
  open: boolean;
  onClose: () => void;
  /** Resolve true when the note was delivered; false keeps the popover open. */
  onSend: (text: string) => Promise<boolean>;
  /** "assets/hero.svg" — shown so the operator knows what is attached. */
  contextLabel?: string;
}

export function NotePopover({ open, onClose, onSend, contextLabel }: NotePopoverProps) {
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const areaRef = useRef<HTMLTextAreaElement>(null);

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

  return (
    <div
      role="dialog"
      aria-label="Note to agent"
      data-testid="designer-note-popover"
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          onClose();
        } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
          e.preventDefault();
          void send();
        }
      }}
      className="absolute right-0 top-full z-40 mt-1 w-72 rounded-md border border-border/60 bg-popover p-2 shadow-lg"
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
}

export default NotePopover;
