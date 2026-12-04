# Orchicon — session router

This file is a thin reference so a large document is not auto-loaded into every session. Read only the file that applies to you, and nothing else.

- **You are an Ask Orchicon session** (the platform's conversational agent, whichever mode you are in): your mode's system prompt governs first. Read `developer.md` for the development workflow, git rules, security standards and verification requirements.
- **You are an agent working directly with the human developer** (or any non-worker session): read `developer.md`.
- **You are an Orchicon worker** (executing a work item inside Orchicon): your role, task and contract are already in your system prompt — stop here. Do NOT load `developer.md`; it is not written for worker runs.

If none of the above applies, no further reading is required.

> **`AGENTS.md` is two different things — do not confuse them.** In *this
> repository* it is the file you are reading: the human-maintained session
> router. In *the product*, it is the per-worker **prompt field**
> (`worker.AgentsMd`, rendered into a worker's system prompt under a
> `## AGENTS.md` heading — see `proto/orchicon/api/v1/worker.proto:62` and
> `internal/db/prompt.go`). Documentation that mentions "AGENTS.md" while
> describing worker prompt composition means the field, not this file.

## License

Orchicon is **source-available** under the [Orchicon Community License (OCL-1.0)](./LICENSE). It is not
OSI-approved open-source software.

- **Free for individuals**: personal projects, independent professional and freelance work, and building
  and selling your own applications and businesses with Orchicon as a tool, including on an
  employer-provided computer, as long as the work is your own and not done on your employer's behalf.
- **Commercial license required for organizations**: company engineering, automation, internal
  operations and products, regardless of how many people or installations are involved.
- **Separate written agreement** to redistribute, embed, host or white-label Orchicon itself.

Orchicon stays self-hosted and provider-independent: no required account, license server, telemetry or
token billing. See [LICENSING.md](./LICENSING.md) for a plain-language guide with examples and
[COMMERCIAL-LICENSE.md](./COMMERCIAL-LICENSE.md) for the commercial agreement framework. Commercial
inquiries: support@orchicon.dev.

## Documentation map

`docs/adr/` and the numbered `docs/NN_*.md` specs are gone. Do not cite them;
citations that survive in source comments are dead pointers, and `developer.md`
explains how to handle one you touch. What remains and is current:

| File | What it is |
|---|---|
| `README.md` | Public entry point. Its "Last Release Changes" section is generated — never hand-edit it. |
| `USERGUIDE.md` | Operator-facing guide to the product. |
| `ARCHITECTURE.md` | Subsystems, data flow, invariants, deployment. |
| `developer.md` | Working on the code: git workflow, invariants, security, verification. |
| `RELEASE_HIGHLIGHTS.md` | The curated narrative that becomes the GitHub release body. |
| `LICENSE` | Licensing terms. |
| `docs/permission-policy.md` | Precedence chain and reload semantics for the persistent permission policy. |
| `docs/tui-pty-verification-gate.md` | Why interactive TUI behaviour needs a real-PTY test, and what the gate covers. |
| `docs/tui-parity.md` | What the TUI mirrors from the web app, and what it deliberately does not. |
| `docs/desktop-app.md` | Desktop app design and packaging. |
| `docs/troubleshooting-missing-pr-links.md` | Why a work item can read `succeeded` with no branch or PR link. |
| `docs/*-e2e-acceptance.md` | Acceptance procedures for the engine-free, plane-control, runtime and desktop paths, each paired with a `scripts/*-e2e.sh`. |

## Three clients — desktop, TUI and web — on every change

Orchicon ships **three first-class clients over the same API**: the **web app**
(`frontend/src/**` — React + Connect-ES, also what the desktop app wraps), the
**TUI** (`internal/tui/**`, `cmd/orch`), and the **desktop app**
(`cmd/orchicon-desktop` — a Wails shell around that same SPA). Any work in
Orchicon must consider all three on changes that need made.

Touching a field, entity, action, setting, RPC, or capability means checking
each client's exposure of it and then either implementing it everywhere it
belongs or excluding one DELIBERATELY, with the reason in a code comment and in
your report. A capability that lands in one client and not the others is
incomplete work, not a follow-up. The expanded rule is in `developer.md` (for
human-facing sessions) and `worker.md` (for worker runs).

The persistent **permission policy** (the durable deny/accept list the agent's
file and shell tools consult) is one of those multi-client capabilities: the web
app manages it under Settings → Permissions and the TUI under Control →
Permissions, both over the same three plane RPCs and the same YAML file. See
`docs/permission-policy.md` for the precedence chain and the reload semantics.

Two related rules bite hardest:

- **Platform-owned contracts are not configuration.** The task verdict
  (`ORCHICON WORKER SUMMARY: success` / `failure`) is generated by the platform
  and normalized by it — never add a knob that repoints a gate at a different
  word, because nothing validates the two sides against each other and it fails
  silently at run time.
- **Never ship a knob nothing honours.** A config key, form field, or DB column
  with no reader is a lie in the UI. Verify a field has a consumer by finding
  the code that ACTS on it, not the code that parses it.

## TUI QA policy — the standing real-pty verification gate

Any work item that touches the TUI (`internal/tui/**`, `cmd/orch`, plus the TUI
screens reachable from them) MUST be verified with the REAL-PTY gate, not with
rendered-string assertions alone. The QA step must smoke-launch `bin/orch` in a
real pty at two sizes (80×24, 120×40) and exercise: launch → composer focused,
tab switch + submenu open, `/` palette with the composer input still visible,
`/connect` in place with the auth toggle, a real mouse click on a tab AND on a
rail, wheel scrolling, and a theme switch. Run it with `make tui-pty-gate`.

Rationale and the harness facts live in `docs/tui-pty-verification-gate.md`: the
Phase-2 Shell Overhaul (PR #515) verified via strings and missed nine operator
findings, including a footer promising "Mouse Enabled" while real clicks did
nothing, and a conversations rail that rendered as an empty floating box.
Interactive behaviour (mouse, focus, overlays) must add or extend a `TestPTY*`
test in `internal/tui` that injects real events into the RUNNING program; a
unit-level handler test is supporting evidence only.

## Release train

`develop` is the integration branch; `main` is release-only. Merging
`develop` → `main` puts the code there; **publishing is a separate act** — run
`scripts/release.sh patch|minor|major`, which tags and dispatches the release
workflow and computes the version from published releases, not from every tag
of any kind. The GitHub release body comes from `RELEASE_HIGHLIGHTS.md` via
`scripts/gen-release-notes.sh`; `README.md`'s "Last Release Changes" gets the
compact digest of the same story via `--sync-readme`, so it is never hand-edited.
`site/` and the install scripts stage on `develop` and only reach orchicon.dev
when the release PR merges to `main` (CloudFlare Pages is pinned to `main`).

### Run these in order, and expect the `[NoDevBump]` trap

1. **Merge your work to `develop` through a PR.** Direct pushes to `develop` are
   refused; branch protection also blocks a plain `gh pr merge` — use `--admin`
   once checks are green.
2. **Write the highlights heading BEFORE the release PR.** Add a `## vX.Y.Z`
   section to `RELEASE_HIGHLIGHTS.md` (newest-first, above the previous one).
   `scripts/release.sh` refuses a version with no section, so doing this last
   means a second round trip through `develop` and `main`.
3. **Merge `develop` → `main`** via a PR.
4. **Run `scripts/release.sh patch`** (or an explicit `vX.Y.Z`) from `main`, on a
   clean tree. A bump now SKIPS every tag already in use — see below.

**THE TRAP, WHICH COSTS A ROUND TRIP EVERY TIME.** `develop-bump.yml` mints a
`vX.Y.Z` tag on **every** merge to `develop` — including docs-only PRs. So the
act of opening a PR to name the release *burns the number you just named*, and
`release.sh` then reports the heading is missing for a version that is now a
bump tag. Put **`[NoDevBump]` at the FRONT of the PR title** for any merge that
must not mint a tag — every highlights/docs PR, and the `develop` → `main`
release PR itself. The marker makes the merge share the current tag instead of
advancing it. Without it, naming a release consumes its version.

**A bump skips taken numbers now.** `patch` from published `v0.6.17` with bump
tags `v0.6.18`–`v0.6.20` already on origin lands on `v0.6.21`, printing what it
skipped. An EXPLICIT `vX.Y.Z` is still refused when taken — you named it, so it
will not be silently renumbered. If you are unsure which number is free:

```bash
git fetch --tags --force origin
git tag --list 'v[0-9]*.*' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -3
```

**Verify after publishing**: `gh release view vX.Y.Z` should show **13 assets**,
and the binary names must carry the real version — a `dev` version stamp means
the ldflags did not apply. The release workflow's guard rejects any tag not
reachable from `main`, so a develop bump tag can never publish by accident.
