# Messaging E2E acceptance (task 11/11)

`scripts/messaging-e2e.sh` is the end-to-end proof for the messaging epic on a real plane. It
drives the real `MessagingService` over HTTP against the **dev** instance and never mocks Slack:
the self-test it runs is the product's own `RunSelfTest`, against a real Socket Mode connection
and a real Slack workspace.

## Operator preconditions (once, from Control → Messaging on the DEV plane `:8080`)

1. **Create the Slack app** from the manifest (Control → Messaging → Create the app), and save
   the bot token (`xoxb-`) and app-level token (`xapp-`) — `ValidateCredentials` must pass.
2. **Link your own Slack account** (pairing step — `/link <code>` in the bot DM).
3. **Create a second Slack user** (the "test user") in the same workspace, and save its user
   token (`xoxp-`) in **Advanced → Automated self-test**.
4. **Set a default model ref** on the connection or your link (the self-test's `/model list`
   step needs it; `modelPair` errors with "no default model ref on the link" without one). Use a
   free model, e.g. `opencode/opencode-go/<model>`.

If any is missing the harness prints `NOT VERIFIED` naming it and exits 2 — it never claims the
product passed or failed on a missing precondition.

## Running

```bash
DEV_PLANE_KEY attached to the work item   # delivered as an env var; never printed
scripts/messaging-e2e.sh --out /tmp/orchicon/messaging-e2e
```

Options: `--kind slack` (default; discord/telegram land with tasks 12–13), `--out DIR`,
`--url URL` (defaults to `http://localhost:8080`; the script refuses `:8091`).

Exit codes: `0` every criterion passed, `1` a criterion FAILED (product defect — map the failing
self-test step to its owning task), `2` NOT VERIFIED (missing precondition or harness cannot run).

## What each line means

| Criterion | Proven by |
|---|---|
| AC1 | `/versionz` is not the pre-messaging `v0.7.31` AND `ListConnectorKinds` responds |
| AC2 | `GetConnectionStatus` → `state: connected` for the Slack connection |
| AC3 | `RunSelfTest(include_user_steps=true)` → every step `ok=true`, none skipped |
| AC4 | `user.model_turn` detail names the model ref + conversation; `GetUsage(session_id=…)` shows a row on that model |
| AC5 | audit rows: `messaging.selftest.run`, `messaging.link.paired`, mode/model change with `source=messaging` |
| AC6 | the test user's link and the self-test conversation are gone after the run |

Every response is saved to `--out` with Slack tokens redacted, and the script then asserts no
`xox*`/`xapp-` material survived into the saved files.

## Failure → owning task

connect / auth.test / dm / button_card / user.image / user.file → task 8 (Slack connector) ·
user.link → task 2 (pairing) · user.text / user.model_turn → task 5 (bridge/turns) ·
user.project / user.mode / user.model → task 6 (commands) · user.permission → tasks 4/5 ·
user.alert → task 7 (notifier) · the AC1 version gate → the redeploy itself.

## Operator phone checklist (manual confirmation, after the harness passes)

Run these once, from your phone, in the bot DM on the dev workspace:

1. DM `hello` → you get a reply.
2. `/status` → it shows the connection, project, mode and model.
3. `/model list opencode/opencode-go` → tap **Use** on a model → your next message replies using it.
4. Send a screenshot → the bot acknowledges the image.
5. `/mode iteration`, then ask for a file edit → a permission card appears → tap **Allow once** → the edit proceeds.
6. `/fullsend on` → **Confirm** → `/status` shows the fullsend expiry time.
7. Record the result as an acceptance review on the work item.
