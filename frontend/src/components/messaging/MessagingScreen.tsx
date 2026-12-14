// MessagingScreen — the /messaging page (epic 9/11): empty state with platform cards, the
// resumable Slack wizard, and the status page once linked.
//
// States (AC7): loading skeleton, error-with-retry, empty, partial (tokens saved but not linked
// ⇒ resumes at step 3), permission-denied (no messaging:write ⇒ read-only view + explanation).
import { useState } from "react";

import {
  useConnections,
  useConnectorKinds,
  useLinks,
  useMessagingAccess,
} from "@/api/messaging";
import { useSession } from "@/auth/auth";
import { DefaultsForm } from "./DefaultsForm";
import { ErrorPanel } from "./ErrorPanel";
import { MessagingSkeleton } from "./MessagingSkeleton";
import { PlatformCards } from "./PlatformCards";
import { SlackSetup } from "./SlackSetup";
import { StatusPage } from "./StatusPage";
import { hasCred, setupStepFor, type SetupStep } from "./setupState";

export function MessagingScreen() {
  const kinds = useConnectorKinds();
  const access = useMessagingAccess();
  const connections = useConnections();
  const session = useSession();
  const identityId = session.identity_id ?? "";

  // The wizard's forced resume ("rotate" re-enters step 2); null derives it from server state.
  const [forceStep, setForceStep] = useState<SetupStep | undefined>();
  // Which kind the user picked in the empty state (Slack today).
  const [picked, setPicked] = useState<string | undefined>();
  // Status-page "Edit defaults" opens the step-4 defaults form in place of the status page.
  const [editingDefaults, setEditingDefaults] = useState(false);

  // Hooks must run unconditionally (rules of hooks) — derive everything below AFTER them.
  const slackConn = (connections.data ?? []).find((c) => c.kind === "slack");
  const links = useLinks(slackConn?.id, false);
  const myLink = (links.data ?? []).find(
    (l) => l.orchiconUserId === identityId && !l.revokedAt,
  );

  const loading = kinds.isPending || access.isPending || connections.isPending;
  const error = kinds.error ?? access.error ?? connections.error;

  if (loading) return <MessagingSkeleton />;
  if (error) {
    return (
      <ErrorPanel
        message={error.message}
        onRetry={() => {
          void kinds.refetch();
          void access.refetch();
          void connections.refetch();
        }}
      />
    );
  }

  const readOnly = access.data ? !access.data.canWrite : true;

  // Empty state: no Slack connection yet.
  if (!slackConn && !picked) {
    return (
      <div className="space-y-6" data-testid="messaging-empty">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Messaging</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            Talk to Orchicon from Slack, Discord or Telegram DMs.
          </p>
        </div>
        <PlatformCards kinds={kinds.data ?? []} onPick={(k) => setPicked(k)} />
      </div>
    );
  }

  if (readOnly) {
    return (
      <div className="space-y-4" data-testid="messaging-readonly">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Messaging</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            You can view the messaging setup, but changing it needs the{" "}
            <code className="font-mono text-xs">messaging:write</code> entitlement. Ask an
            administrator for it.
          </p>
        </div>
        {slackConn ? (
          <StatusPage
            connectionId={slackConn.id}
            displayName={slackConn.displayName}
            enabled={slackConn.enabled}
            readOnly
            onRotate={() => {}}
          />
        ) : (
          <PlatformCards kinds={kinds.data ?? []} onPick={(k) => setPicked(k)} />
        )}
      </div>
    );
  }

  // The wizard and the status page share ONE render path. That matters: when the first-time
  // setup creates the connection ("Save & check" on a connectionId-less wizard), this screen
  // re-renders with slackConn now set — keeping <SlackSetup> in the same tree position means it
  // is UPDATED, not remounted, so the "•••• saved" view survives and the team/bot ids captured
  // by validation (the Slack DM deep link) are not lost.
  const tokensSaved = slackConn
    ? hasCred(slackConn, "bot_token") && hasCred(slackConn, "app_token")
    : false;
  const derived = slackConn ? setupStepFor(slackConn, links.data ?? [], identityId) : 1;
  const step = forceStep ?? (derived === "done" ? undefined : derived);
  const showStatus =
    !!slackConn && !!myLink && step === undefined && forceStep === undefined;

  const body =
    editingDefaults && myLink && slackConn ? (
      <div className="space-y-4" data-testid="edit-defaults">
        <DefaultsForm
          link={myLink}
          onSaved={() => setEditingDefaults(false)}
          readOnly={readOnly}
        />
        <div>
          <button
            type="button"
            className="text-sm text-muted-foreground underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            onClick={() => setEditingDefaults(false)}
          >
            ← Back to status
          </button>
        </div>
      </div>
    ) : showStatus && slackConn ? (
      <StatusPage
        connectionId={slackConn.id}
        displayName={slackConn.displayName}
        enabled={slackConn.enabled}
        onRotate={() => {
          setForceStep(2);
          setEditingDefaults(false);
        }}
        onEditDefaults={() => setEditingDefaults(true)}
      />
    ) : slackConn ? (
      <SlackSetup
        connectionId={slackConn.id}
        myLink={myLink}
        tokensAlreadySaved={tokensSaved}
        initialStep={step ?? undefined}
        canPair={access.data?.canPair ?? false}
        readOnly={readOnly}
      />
    ) : (
      <SlackSetup
        connectionId=""
        tokensAlreadySaved={false}
        initialStep={1}
        readOnly={readOnly}
      />
    );

  return (
    <div
      className="space-y-4"
      data-testid={slackConn ? "messaging-screen" : "messaging-setup"}
    >
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">
            {slackConn ? "Messaging" : `Set up ${picked}`}
          </h1>
          {slackConn ? (
            <p className="mt-1 text-sm text-muted-foreground">
              Talk to Orchicon from Slack, Discord or Telegram DMs.
            </p>
          ) : null}
        </div>
      </div>
      {body}
    </div>
  );
}
