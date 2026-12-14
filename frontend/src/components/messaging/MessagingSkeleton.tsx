// MessagingSkeleton — loading state for the Messaging screen (epic 9/11, AC7).
export function MessagingSkeleton() {
  return (
    <div className="space-y-4" data-testid="messaging-skeleton" aria-busy="true" aria-label="Loading messaging">
      <div className="h-8 w-56 animate-pulse rounded bg-muted motion-reduce:animate-none" />
      <div className="grid gap-4 md:grid-cols-2">
        <div className="h-32 animate-pulse rounded-2xl bg-muted motion-reduce:animate-none" />
        <div className="h-32 animate-pulse rounded-2xl bg-muted motion-reduce:animate-none" />
      </div>
      <div className="h-24 animate-pulse rounded-2xl bg-muted motion-reduce:animate-none" />
    </div>
  );
}