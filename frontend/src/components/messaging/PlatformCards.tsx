// PlatformCards — the empty-state platform cards (epic 9/11, AC1/empty).
//
// Driven by ListConnectorKinds (ListConnectorKindsResponse.kinds): Slack is available today;
// Discord/Telegram render "Coming soon" until their connectors register (tasks 12-13) — the
// availability comes from the server, not a hard-coded frontend boolean.
import type { ConnectorKind } from "@/api/gen/orchicon/api/v1/messaging_service_pb";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";

export function PlatformCards({
  kinds,
  onPick,
}: {
  kinds: ConnectorKind[];
  onPick: (kind: string) => void;
}) {
  return (
    <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3" data-testid="platform-cards">
      {kinds.map((k) => (
        <Card key={k.kind} className={k.available ? "" : "opacity-70"}>
          <CardHeader>
            <div className="flex items-center justify-between gap-2">
              <CardTitle>{k.displayName}</CardTitle>
              {!k.available ? <Badge variant="secondary">Coming soon</Badge> : null}
            </div>
            <CardDescription>
              {k.available
                ? `Talk to Orchicon from ${k.displayName} DMs.`
                : `${k.displayName} support is on the way.`}
            </CardDescription>
          </CardHeader>
          <CardContent>
            {k.available ? (
              <button
                type="button"
                className="text-sm underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                onClick={() => onPick(k.kind)}
                data-testid={`pick-${k.kind}`}
              >
                Set up {k.displayName} →
              </button>
            ) : null}
          </CardContent>
        </Card>
      ))}
    </div>
  );
}