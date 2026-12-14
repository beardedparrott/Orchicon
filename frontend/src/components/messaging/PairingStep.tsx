// PairingStep — wizard step 3: link the operator's account (epic 9/11, AC3).
//
// Generate code (CreatePairingCode) shows the 6-digit code large with a copy button and an
// mm:ss countdown from expiresAt. Status is polled via usePairingStatus (every 2 s while
// pending, plan D1): linked ⇒ "✅ Linked as @name"; expired OR the countdown hitting zero ⇒
// Regenerate. The "Open DM in Slack" deep link needs the team/bot ids from the last
// validation; without them the button is hidden (the text says where to find the app).
import { useEffect, useState } from "react";

import { useCreatePairingCode, usePairingStatus } from "@/api/messaging";
import type { GetPairingStatusResponse } from "@/api/gen/orchicon/api/v1/messaging_service_pb";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { slackDmUrl } from "./setupState";

function mmss(msLeft: number): string {
  const total = Math.max(0, Math.ceil(msLeft / 1000));
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

export function PairingStep({
  connectionId,
  teamId,
  botUserId,
  onLinked,
  canPair = true,
  readOnly = false,
}: {
  connectionId: string;
  /** From the last ValidateCredentials (auth.test); empty ⇒ no deep link button. */
  teamId: string;
  botUserId: string;
  onLinked: (status: GetPairingStatusResponse) => void;
  canPair: boolean;
  readOnly?: boolean;
}) {
  const createCode = useCreatePairingCode();
  const [codeId, setCodeId] = useState<string | undefined>();
  const [code, setCode] = useState("");
  const [expiresAtMs, setExpiresAtMs] = useState(0);
  const [now, setNow] = useState(() => Date.now());
  const [copied, setCopied] = useState(false);
  const status = usePairingStatus(codeId, !!codeId);

  // 1 s countdown ticker, cleared on unmount.
  useEffect(() => {
    if (!expiresAtMs) return;
    const t = setInterval(() => setNow(Date.now()), 1_000);
    return () => clearInterval(t);
  }, [expiresAtMs]);

  // Surface a linked status once, and stop the countdown there.
  const data = status.data;
  useEffect(() => {
    if (data?.state === "linked") {
      setExpiresAtMs(0);
      onLinked(data);
    }
  }, [data, onLinked]);

  const expired =
    data?.state === "expired" || (expiresAtMs > 0 && now >= expiresAtMs && data?.state !== "linked");

  const generate = async () => {
    const res = await createCode.mutateAsync(connectionId);
    setCodeId(res.codeId);
    setCode(res.code);
    const exp = res.expiresAt;
    setExpiresAtMs(exp ? Number(exp.seconds) * 1000 + Math.floor(exp.nanos / 1_000_000) : 0);
    setNow(Date.now());
  };

  const dmUrl = slackDmUrl(teamId, botUserId);

  return (
    <Card>
      <CardHeader>
        <CardTitle>Link your account</CardTitle>
        <CardDescription>
          Generate a code, then send <code className="font-mono">/link</code> with it to Orchicon in
          Slack DMs.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {!canPair ? (
          <p role="alert" className="text-sm text-destructive">
            You do not have the messaging:pair entitlement, so you cannot generate pairing codes.
            Ask an admin for it.
          </p>
        ) : null}

        {!codeId ? (
          <Button onClick={generate} disabled={createCode.isPending || !canPair || readOnly} data-testid="generate-code">
            {createCode.isPending ? "Generating…" : "Generate code"}
          </Button>
        ) : null}

        {createCode.isError ? (
          <p role="alert" className="text-sm text-destructive">
            {createCode.error.message}
          </p>
        ) : null}

        {codeId && code && !expired ? (
          <div className="space-y-3" data-testid="pairing-code">
            <p className="text-4xl font-mono font-bold tracking-widest" data-testid="pairing-code-value">
              {code}
            </p>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(code);
                    setCopied(true);
                    setTimeout(() => setCopied(false), 2_000);
                  } catch {
                    // clipboard unavailable; the code is on screen.
                  }
                }}
              >
                {copied ? "Copied!" : "Copy code"}
              </Button>
              {dmUrl ? (
                <Button asChild variant="outline" size="sm">
                  <a href={dmUrl} target="_blank" rel="noopener noreferrer">
                    Open DM in Slack
                  </a>
                </Button>
              ) : (
                <span className="text-xs text-muted-foreground">
                  Open Slack and find the app under Apps to send it the code.
                </span>
              )}
            </div>
            <p className="text-sm text-muted-foreground" data-testid="pairing-instruction">
              Send <code className="font-mono">/link {code}</code>
            </p>
            <p className="text-xs text-muted-foreground" data-testid="pairing-countdown">
              Expires in {mmss(expiresAtMs - now)}
            </p>
          </div>
        ) : null}

        {codeId && data?.state === "pending" && !expired ? (
          <p className="text-sm text-muted-foreground" data-testid="pairing-pending">
            Waiting for you to send /link in Slack…
          </p>
        ) : null}

        {data?.state === "linked" ? (
          <p className="text-sm font-medium text-emerald-600" data-testid="pairing-linked">
            ✅ Linked as @{data.platformDisplayName}
          </p>
        ) : null}

        {expired ? (
          <div className="space-y-2" data-testid="pairing-expired">
            <p className="text-sm text-destructive">Code expired.</p>
            <Button variant="outline" size="sm" onClick={generate} disabled={!canPair || readOnly}>
              Regenerate
            </Button>
          </div>
        ) : null}
      </CardContent>
    </Card>
  );
}