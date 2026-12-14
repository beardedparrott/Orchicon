// ErrorPanel — RPC error with a Retry button (epic 9/11, AC7).
import { Button } from "@/components/ui/button";

export function ErrorPanel({
  message,
  onRetry,
}: {
  message: string;
  onRetry: () => void;
}) {
  return (
    <div
      role="alert"
      className="flex flex-col items-start gap-3 rounded-2xl border border-destructive/40 bg-destructive/10 p-4 text-sm"
      data-testid="messaging-error"
    >
      <span className="font-medium text-destructive">Could not load Messaging</span>
      <span className="text-muted-foreground">{message}</span>
      <Button variant="outline" size="sm" onClick={onRetry}>
        Retry
      </Button>
    </div>
  );
}