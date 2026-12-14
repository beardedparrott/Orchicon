// SelfTestStep — wizard step 5 and the status page's Test section (epic 9/11, AC5).
//
// "Send test message" runs the basic RunSelfTest steps (includeUserSteps=false). The
// "Advanced → Automated self-test" section stores a write-only Slack test-user token (xoxp-)
// via UpdateConnection.credentialValues and runs the FULL self-test (includeUserSteps=true).
// The report renders as a checklist: ✓/✗/– per step, durations, and a failed step's detail.
import { useState } from "react";

import { useRunSelfTest, useUpdateConnection } from "@/api/messaging";
import type { RunSelfTestResponse } from "@/api/gen/orchicon/api/v1/messaging_service_pb";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { validateTokenPrefix } from "./setupState";

function durationMs(d: { seconds: bigint | number; nanos: number } | undefined): number {
  if (!d) return 0;
  return Number(d.seconds) * 1000 + d.nanos / 1_000_000;
}

function humanDuration(ms: number): string {
  if (ms <= 0) return "0 ms";
  if (ms < 1_000) return `${Math.round(ms)} ms`;
  return `${(ms / 1_000).toFixed(1)} s`;
}

export function SelfTestStep({
  connectionId,
  onFinished,
  readOnly = false,
}: {
  connectionId: string;
  /** Called after the wizard's final step so the connection can be enabled. */
  onFinished?: () => void;
  readOnly?: boolean;
}) {
  const run = useRunSelfTest();
  const updateConn = useUpdateConnection();
  const [report, setReport] = useState<RunSelfTestResponse | undefined>();
  const [testUserToken, setTestUserToken] = useState("");
  const [tokenSaved, setTokenSaved] = useState(false);

  const tokenError = validateTokenPrefix("bot", testUserToken) === null && testUserToken !== "" && !testUserToken.startsWith("xoxp-")
    ? "Slack user tokens start with xoxp-."
    : testUserToken.startsWith("xoxb-") || testUserToken.startsWith("xapp-")
      ? "That is not a user token — the full self-test needs an xoxp- user token."
      : null;

  const runTest = async (includeUserSteps: boolean) => {
    const res = await run.mutateAsync({ connectionId, includeUserSteps });
    setReport(res);
    if (res.ok) onFinished?.();
  };

  const saveToken = async () => {
    await updateConn.mutateAsync({
      id: connectionId,
      credentialValues: { test_user_token: testUserToken },
    });
    // Write-only: clear the field right after sending (D8).
    setTestUserToken("");
    setTokenSaved(true);
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle>Test</CardTitle>
        <CardDescription>Send a test message to prove the connection end to end.</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <Button
          onClick={() => runTest(false)}
          disabled={run.isPending || readOnly}
          data-testid="send-test-message"
        >
          {run.isPending ? "Running…" : "Send test message"}
        </Button>

        <details className="rounded-xl border border-border">
          <summary className="cursor-pointer px-3 py-2 text-sm font-medium">
            Advanced → Automated self-test
          </summary>
          <div className="space-y-3 px-3 pb-3">
            <div className="space-y-1.5">
              <Label htmlFor="msg-test-user-token">Slack test-user token (xoxp-)</Label>
              <Input
                id="msg-test-user-token"
                type="password"
                autoComplete="off"
                spellCheck={false}
                placeholder="xoxp-…"
                value={testUserToken}
                disabled={readOnly}
                aria-invalid={tokenError ? true : undefined}
                onChange={(e) => setTestUserToken(e.target.value)}
              />
              {tokenError ? (
                <p role="alert" className="text-xs text-destructive" data-testid="test-user-token-error">
                  {tokenError}
                </p>
              ) : null}
              <div className="flex items-center gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  onClick={saveToken}
                  disabled={testUserToken === "" || !!tokenError || updateConn.isPending || readOnly}
                >
                  Save token
                </Button>
                {tokenSaved ? (
                  <span className="text-xs text-muted-foreground" data-testid="test-user-token-saved">
                    •••• saved
                  </span>
                ) : null}
              </div>
            </div>
            <Button
              variant="outline"
              size="sm"
              onClick={() => runTest(true)}
              disabled={run.isPending || readOnly}
              data-testid="run-full-self-test"
            >
              Run full self-test
            </Button>
          </div>
        </details>

        {run.isError ? (
          <p role="alert" className="text-sm text-destructive">
            {run.error.message}
          </p>
        ) : null}

        {report ? (
          <ul className="space-y-1" aria-label="Self-test steps" data-testid="selftest-report">
            {report.steps.map((s, i) => (
              <li key={`${s.step}-${i}`} className="text-sm" data-testid={`selftest-step-${s.step}`}>
                <span className="flex items-center gap-2">
                  <span aria-hidden className={s.skipped ? "text-muted-foreground" : s.ok ? "text-emerald-600" : "text-destructive"}>
                    {s.skipped ? "–" : s.ok ? "✓" : "✗"}
                  </span>
                  <span className="font-medium">{s.step}</span>
                  {!s.skipped ? (
                    <span className="text-xs text-muted-foreground">({humanDuration(durationMs(s.duration))})</span>
                  ) : null}
                </span>
                {!s.ok && !s.skipped && s.detail ? (
                  <p className="pl-6 text-xs text-destructive" data-testid={`selftest-detail-${s.step}`}>
                    {s.detail}
                  </p>
                ) : null}
              </li>
            ))}
          </ul>
        ) : null}
      </CardContent>
    </Card>
  );
}