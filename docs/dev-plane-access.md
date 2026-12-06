# Reaching the dev Orchicon plane

Workers on **prod** often need to exercise the **dev** plane to do their testing. This page says how,
and what the limits are.

## The two planes

| | prod | dev |
|---|---|---|
| host port | `:8091` | `:8080` |
| who may touch it | **nobody**, except by reading this page | **you**, freely |

Dev is yours: create work items, workers, projects, runs, secrets; restart it when a task needs a
restart. **Prod is off limits** — do not read it, write it, migrate it, or restart it.

## Your credential

Dev requires an API key. The operator attaches it to the work item (`secret_ids`), and the platform hands
it to your worker as the environment variable **`DEV_PLANE_KEY`** — in a `local`-mode run through your
worker's own process environment, in a `runtime`-mode run through the container environment. This is the
same for every adapter. Only the secrets attached to *your* work item are delivered; nothing else is.

```bash
# DEV_PLANE_KEY is already in your environment when the work item attached it.
KEY="$DEV_PLANE_KEY"
```

Two consequences of it being an environment variable, which is every child process's environment:

- **Never print it** (`env`, `printenv`, `set -x`, `echo $DEV_PLANE_KEY`) into your output, a log, a commit,
  or a file in the repository.
- Do not pass it on a command line where `ps` would show it; use the `Authorization` header from the
  variable as below.

If `DEV_PLANE_KEY` is **not** set, the work item did not attach it — see *If the key is missing* below.
For one-off reads of a secret the item did not attach, `orchicon secret get <NAME>` still works when your
shell has a plane credential (`ORCHICON_URL`/`ORCHICON_TOKEN`, or a saved profile). It prints the value on
**stdout and nothing else**, so `KEY=$(orchicon secret get DEV_PLANE_KEY)` is the intended use.

Then call dev directly:

```bash
# Connect endpoints are POST with a JSON body — a bare GET returns 405 and looks like a broken plane.
curl -s -X POST \
  -H "Authorization: Bearer $KEY" \
  -H "Content-Type: application/json" \
  -d '{"page_size": 5}' \
  http://localhost:8080/orchicon.api.v1.WorkItemService/ListWorkItems
```

Dev is on `:8080` today. If a call fails to connect, check the port rather than assuming the instance
moved — and say so in your summary instead of guessing another one.

## If the key is missing

An attached secret the platform cannot supply (deleted, or the secrets store is unavailable) **fails the
dispatch** with a message naming the cause — your worker never starts without a credential it was
promised. So if you are running and `DEV_PLANE_KEY` is unset, the item simply did not attach it, or the
name was refused: names that would override a critical variable (`PATH`, `HOME`, `GIT_*`, `ORCHICON_*`,
`LD_*`, `XDG_*` and a few others) are never applied, and the plane logs the *name* of any it refused.

`orchicon secret get` is a plain get: it resolves the plane and your credential the same way `orch`
does (`ORCHICON_URL`/`ORCHICON_TOKEN`, or the saved profile) and reads any secret the tenant holds. Its
failures are about the *caller* and the *name*:

| Message | Meaning | What to do |
|---|---|---|
| `no plane URL — set ORCHICON_URL …` | this shell has no plane configured | say so in your summary; do not guess a URL |
| `no credential for <url> — set ORCHICON_TOKEN …` | no credential resolved for that plane | say so; the operator has to grant you access |
| `unauthenticated` | the credential it found is expired or for another plane (a saved *password* login lasts minutes) | say so; the operator has to attach the secret to the item instead |
| `no secret named "<NAME>" in this tenant` | the name is wrong, or the secret does not exist | check the spelling with the operator before retrying |

**Do not improvise around a failure.** Do not read a keyring, a dotfile, another worker's environment,
or a checked-in token. A missing secret or a missing credential is a grant the operator has to make;
the correct report is a NOT VERIFIED criterion naming what was missing.

## Every read is audited

Each secret handed to your environment writes a `secret.injected` audit row, and each `orchicon secret
get` writes a `secret.read` row. So:

- **never print the value** into your output, a log, a commit, or a file in the repository
- the audit trail is the record that you read it; it must not also become the leak

## Follow-ups and long-lived serves

A follow-up question to a finished local-mode worker carries the same attached secrets as the original
run. Opencode workers share a long-lived serve per distinct secret set (a serve's environment is fixed when
it starts); a serve unused for 12 hours (`ORCHICON_SECRET_SERVE_IDLE`) is stopped, so a credential does not
sit in an idle process indefinitely.

## Clean up after yourself

Anything you create on dev must be deleted when you are done — work items, runs, projects, workers,
secrets, throwaway databases. Leave dev as you found it, or the next worker inherits your mess and
mistakes it for real state.

## What the key cannot do

`DEV_PLANE_KEY` reaches dev over **HTTP**. It does not give you the `orchicon_plane_*` MCP tools — that
channel is minted per execution from your own instance's role binding, and it is a different door.
If a task needs the MCP channel, that is a role question for the operator, not a credential one.
