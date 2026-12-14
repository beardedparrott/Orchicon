// TokensStep — wizard step 2: paste the Slack tokens (epic 9/11, AC2).
//
// The fields are WRITE-ONLY: type="password", autoComplete="off", never a defaultValue. Inline
// prefix validation runs as the user types (before submit). "Save & check" calls
// ValidateCredentials, shows ✓/✗ per check, and on success stores the tokens as tenant secrets
// (CreateConnection/UpdateConnection.credentialValues) and CLEARS the field state before
// rendering "•••• saved" — the plaintext token is never in the DOM after that point (D8).
import { useState } from "react";

import {
  useSaveSlackConnection,
  useValidateCredentials,
} from "@/api/messaging";
import type { ValidateCredentialsResponse } from "@/api/gen/orchicon/api/v1/messaging_service_pb";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { validateTokenPrefix } from "./setupState";


export function TokensStep({
  connectionId,
  alreadySaved,
  onSaved,
  onNext,
  onValidationError,
  readOnly = false,
}: {
  connectionId?: string;
  /** The connection already stores both tokens ⇒ show "•••• saved" (rotate starts from Replace). */
  alreadySaved: boolean;
  onSaved: (result: ValidateCredentialsResponse) => void;
  /** Present in the saved view: advances the wizard to the pairing step. */
  onNext?: () => void;
  /** Surfaces validation failures upward. */
  onValidationError?: (message: string) => void;
  readOnly?: boolean;
}) {
  const [appToken, setAppToken] = useState("");
  const [botToken, setBotToken] = useState("");
  const [saved, setSaved] = useState(alreadySaved);
  const [rotateMode, setRotateMode] = useState(alreadySaved);
  const [result, setResult] = useState<ValidateCredentialsResponse | undefined>();
  const validate = useValidateCredentials();
  const save = useSaveSlackConnection();

  const appError = validateTokenPrefix("app", appToken);
  const botError = validateTokenPrefix("bot", botToken);
  const canSubmit =
    appToken !== "" && botToken !== "" && !appError && !botError && !validate.isPending && !readOnly;

  const submit = async () => {
    if (!canSubmit) return;
    const res = await validate.mutateAsync({
      kind: "slack",
      appToken,
      botToken,
      connectionId,
    });
    setResult(res);
    if (res.ok) {
      const conn = await save.mutateAsync({
        connectionId,
        appToken,
        botToken,
        teamName: res.teamName,
      });
      // CLEAR the plaintext BEFORE anything renders it away (D8): the inputs keep their values
      // until unmount, so emptying them here is what keeps the token out of the DOM.
      setAppToken("");
      setBotToken("");
      setSaved(true);
      setRotateMode(false);
      onSaved(res);
      void conn;
    } else {
      onValidationError?.("Slack rejected one or more checks — see the details below.");
    }
  };

  if (saved && !rotateMode) {
    return (
      <Card>
        <CardHeader>
          <CardTitle>Paste tokens</CardTitle>
          <CardDescription>Tokens are stored as tenant secrets and never shown again.</CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          {result ? (
            <ul className="space-y-1" aria-label="Validation checks" data-testid="validation-checks">
              {result.checks.map((c) => (
                <li key={c.name} className="flex items-start gap-2 text-sm">
                  <span aria-hidden className={c.ok ? "text-emerald-600" : "text-destructive"}>
                    {c.ok ? "✓" : "✗"}
                  </span>
                  <span className="font-medium">{c.name}</span>
                </li>
              ))}
            </ul>
          ) : null}
          <TokenSavedRow label="App-Level Token" testId="app-token-saved" />
          <TokenSavedRow label="Bot User OAuth Token" testId="bot-token-saved" />
          <div className="flex items-center justify-between">
            {!readOnly ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setRotateMode(true);
                  setSaved(false);
                  setResult(undefined);
                }}
              >
                Rotate tokens
              </Button>
            ) : (
              <span />
            )}
            {onNext && !readOnly ? (
              <Button onClick={onNext} data-testid="tokens-next">
                Next
              </Button>
            ) : null}
          </div>
        </CardContent>
      </Card>
    );
  }

  const busy = validate.isPending || save.isPending;

  return (
    <Card>
      <CardHeader>
        <CardTitle>Paste tokens</CardTitle>
        <CardDescription>
          {rotateMode
            ? "Enter both tokens to replace the stored ones."
            : "Both tokens are write-only: they are stored as tenant secrets and never displayed again."}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="space-y-1.5">
          <Label htmlFor="msg-app-token">App-Level Token</Label>
          <Input
            id="msg-app-token"
            type="password"
            autoComplete="off"
            spellCheck={false}
            placeholder="xapp-…"
            value={appToken}
            disabled={readOnly}
            aria-invalid={appError ? true : undefined}
            aria-describedby={appError ? "msg-app-token-error" : undefined}
            onChange={(e) => setAppToken(e.target.value)}
          />
          <p className="text-xs text-muted-foreground">
            Where do I find this? Slack app → Basic Information → App-Level Tokens (scope connections:write).
          </p>
          {appError ? (
            <p id="msg-app-token-error" role="alert" className="text-xs text-destructive">
              {appError}
            </p>
          ) : null}
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="msg-bot-token">Bot User OAuth Token</Label>
          <Input
            id="msg-bot-token"
            type="password"
            autoComplete="off"
            spellCheck={false}
            placeholder="xoxb-…"
            value={botToken}
            disabled={readOnly}
            aria-invalid={botError ? true : undefined}
            aria-describedby={botError ? "msg-bot-token-error" : undefined}
            onChange={(e) => setBotToken(e.target.value)}
          />
          <p className="text-xs text-muted-foreground">
            Where do I find this? Slack app → OAuth &amp; Permissions → Bot User OAuth Token.
          </p>
          {botError ? (
            <p id="msg-bot-token-error" role="alert" className="text-xs text-destructive">
              {botError}
            </p>
          ) : null}
        </div>

        {result ? (
          <ul className="space-y-1" aria-label="Validation checks" data-testid="validation-checks">
            {result.checks.map((c) => (
              <li key={c.name} className="flex items-start gap-2 text-sm">
                <span aria-hidden className={c.ok ? "text-emerald-600" : "text-destructive"}>
                  {c.ok ? "✓" : "✗"}
                </span>
                <span>
                  <span className="font-medium">{c.name}</span>
                  {!c.ok && c.detail ? (
                    <span className="block text-xs text-destructive">{c.detail}</span>
                  ) : null}
                </span>
              </li>
            ))}
          </ul>
        ) : null}

        {validate.isError ? (
          <p role="alert" className="text-sm text-destructive">
            {validate.error.message}
          </p>
        ) : null}

        <div className="flex justify-end">
          <Button onClick={submit} disabled={!canSubmit} data-testid="save-and-check">
            {busy ? "Checking…" : rotateMode ? "Save & check" : "Save & check"}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}

function TokenSavedRow({ label, testId }: { label: string; testId: string }) {
  return (
    <div className="space-y-1" data-testid={testId}>
      <p className="text-sm font-medium">{label}</p>
      <p className="text-sm text-muted-foreground" aria-label={`${label} saved`}>
        •••• saved
      </p>
    </div>
  );
}