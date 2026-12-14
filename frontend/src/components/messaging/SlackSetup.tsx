// SlackSetup — the wizard host: stepper + step bodies, resumable from server state (epic 9/11).
//
// Steps: 1 Create app → 2 Paste tokens → 3 Link your account → 4 Defaults → 5 Test. The
// stepper shows 1-3 (the pairing steps); 4 and 5 are reachable once linked. When the connection
// arrives DISABLED (a half-finished setup) the wizard enables it when the test step succeeds.
import { useState } from "react";

import { useUpdateConnection } from "@/api/messaging";
import type {
  GetPairingStatusResponse,
  ValidateCredentialsResponse,
} from "@/api/gen/orchicon/api/v1/messaging_service_pb";
import type { MessagingLink } from "@/api/gen/orchicon/api/v1/messaging_pb";
import { CreateAppStep } from "./CreateAppStep";
import { DefaultsForm } from "./DefaultsForm";
import { PairingStep } from "./PairingStep";
import { SelfTestStep } from "./SelfTestStep";
import { TokensStep } from "./TokensStep";
import { type SetupStep } from "./setupState";
import { Stepper } from "./Stepper";

type WizardStep = 1 | 2 | 3 | 4 | 5;

export function SlackSetup({
  connectionId,
  myLink,
  tokensAlreadySaved,
  teamId: initialTeamId,
  botUserId: initialBotUserId,
  canPair = true,
  readOnly = false,
  initialStep,
}: {
  connectionId: string;
  /** The caller's active link, when linked (steps 4-5 edit it). */
  myLink?: MessagingLink;
  /** Server state already carries both token refs ⇒ step 2 opens in rotate mode. */
  tokensAlreadySaved: boolean;
  /** Deep-link ids from a previous validation (empty ⇒ the Open DM button is hidden). */
  teamId?: string;
  botUserId?: string;
  canPair?: boolean;
  readOnly?: boolean;
  initialStep?: SetupStep;
}) {
  const updateConn = useUpdateConnection();
  // Resume point: caller-supplied (e.g. "rotate" forces 2), else derived (tokens saved ⇒ at
  // least 3; linked ⇒ defaults at 4).
  const resume = ((): WizardStep => {
    if (initialStep === 1) return 1;
    if (initialStep === 2) return 2;
    if (initialStep === 3) return 3;
    if (tokensAlreadySaved) return myLink ? 4 : 3;
    return 1;
  })();
  const [step, setStep] = useState<WizardStep>(resume);
  const [teamId, setTeamId] = useState(initialTeamId ?? "");
  const [botUserId, setBotUserId] = useState(initialBotUserId ?? "");

  const maxStep: number = myLink ? 5 : tokensAlreadySaved ? 3 : step >= 2 ? 2 : 1;

  const onTokensSaved = (res: ValidateCredentialsResponse) => {
    if (res.teamId) setTeamId(res.teamId);
    if (res.botUserId) setBotUserId(res.botUserId);
    // The saved view (✓ checks + "•••• saved") stays on screen; the operator advances with
    // its Next button rather than being jumped forward.
  };

  const onLinked = (_status: GetPairingStatusResponse) => {
    setStep(4);
  };

  return (
    <div className="space-y-4">
      <Stepper current={step === 1 ? 1 : step === 2 ? 2 : step === 3 ? 3 : "done"} maxStep={maxStep} onSelect={(s) => setStep(s)} />

      {step === 1 ? (
        <CreateAppStep onNext={() => setStep(2)} readOnly={readOnly} />
      ) : step === 2 ? (
        <TokensStep
          connectionId={connectionId}
          alreadySaved={tokensAlreadySaved}
          onSaved={onTokensSaved}
          onNext={() => setStep(3)}
          readOnly={readOnly}
        />
      ) : step === 3 ? (
        <PairingStep
          connectionId={connectionId}
          teamId={teamId}
          botUserId={botUserId}
          onLinked={onLinked}
          canPair={canPair}
          readOnly={readOnly}
        />
      ) : step === 4 && myLink ? (
        <div className="space-y-4">
          <DefaultsForm link={myLink} onSaved={() => setStep(5)} readOnly={readOnly} />
          <div className="flex justify-end">
            <button
              type="button"
              className="text-sm text-muted-foreground underline-offset-4 hover:underline"
              onClick={() => setStep(5)}
            >
              Skip to test →
            </button>
          </div>
        </div>
      ) : (
        <SelfTestStep
          connectionId={connectionId}
          readOnly={readOnly}
          onFinished={() => {
            // A half-finished setup persists as a DISABLED connection (D7); a successful test
            // is the moment to switch it on.
            if (!readOnly) void updateConn.mutateAsync({ id: connectionId, enabled: true });
          }}
        />
      )}

      {step === 4 && !myLink ? (
        <p className="text-sm text-muted-foreground">
          Link your account first — the defaults form needs your link.
        </p>
      ) : null}
    </div>
  );
}

