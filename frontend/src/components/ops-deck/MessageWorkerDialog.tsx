// MessageWorkerDialog — send a mid-run human message to a live worker.
//
// A plain inline dialog rather than a modal library: the page already owns an
// Escape/keyboard model, and a second focus trap competing with the lane's modal
// is how Escape stops closing the right thing.
//
// The send is a callback (the page wires `useSendExecutionMessage`), so this file
// holds no client and no query — the same rule the rest of this folder follows.
import { useEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";

export interface MessageWorkerDialogProps {
  open: boolean;
  runId: string;
  workerName: string;
  onClose: () => void;
  onSend: (message: string) => void;
  busy?: boolean;
  error?: string | null;
}

export function MessageWorkerDialog({
  open,
  runId,
  workerName,
  onClose,
  onSend,
  busy,
  error,
}: MessageWorkerDialogProps) {
  const [text, setText] = useState("");
  const inputRef = useRef<HTMLTextAreaElement | null>(null);

  // Reset per open so a previous draft never leaks into another worker's message.
  useEffect(() => {
    if (open) {
      setText("");
      inputRef.current?.focus();
    }
  }, [open, runId]);

  if (!open) return null;

  const submit = () => {
    const trimmed = text.trim();
    if (!trimmed) return;
    onSend(trimmed);
  };

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label={`Message the worker on run ${runId}`}
      data-testid="ops-message-dialog"
      className="fixed inset-0 z-50 flex items-center justify-center bg-background/70 p-4"
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          onClose();
        }
      }}
    >
      <div className="glass-panel w-full max-w-md space-y-3 rounded-lg border p-4 shadow-lg">
        <header>
          <h3 className="text-sm font-semibold">Message worker</h3>
          <p className="text-xs text-muted-foreground">
            {workerName || "worker"} · run <span className="font-mono">{runId}</span>
          </p>
        </header>
        <textarea
          ref={inputRef}
          value={text}
          onChange={(e) => setText(e.target.value)}
          rows={4}
          placeholder="Say something to the worker — it arrives in the running session."
          aria-label="Message text"
          data-testid="ops-message-input"
          className="w-full rounded-md border bg-background p-2 text-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
        />
        {error ? (
          <p className="text-xs text-rose-600 dark:text-rose-400" role="alert">
            {error}
          </p>
        ) : null}
        <div className="flex justify-end gap-2">
          <Button size="sm" variant="ghost" onClick={onClose} aria-label="Cancel message">
            Cancel
          </Button>
          <Button
            size="sm"
            onClick={submit}
            disabled={busy || text.trim() === ""}
            aria-label="Send message to worker"
            data-testid="ops-message-send"
          >
            Send
          </Button>
        </div>
      </div>
    </div>
  );
}
