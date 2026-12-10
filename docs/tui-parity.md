# TUI ↔ GUI Parity Inventory

**Work item:** TUI Shell Overhaul (mockup parity) — `tui-shell-overhaul-mockup-parity-ask-default-with-collapsible-rails-tab-chrome-command-palette-real-screens-working-mouse-m72hs3ep84bexkvd`

Every GUI screen below is enumerated from the **real frontend route tree**
(`frontend/src/routeTree.gen.ts`) + **nav config** (`frontend/src/lib/nav-config.ts`), not from
memory. Each row maps the GUI screen → its TUI state (`exists` / `partial` / `missing`), the
tab that hosts it, and the **mutations** the surface implies (write paths = the child items that
carry GUI parity forward). Read-only `exists` rows are landed; `partial`/`missing` rows become
child work items under the **Terminal UI & File Diff Views** epic.

Legend — TUI state:
- **exists**: the data renderable now (read-only). May still lack write.
- **partial**: data + some detail render, but a mutation (create/edit/delete) or a sub-surface is absent.
- **missing**: no TUI surface (no source pane, no detail, no command).
- **coming soon**: a placeholder BOTH clients render deliberately — the surface exists and says so in the same words, and the capability behind it is deferred by an explicit decision rather than merely unbuilt. Distinct from `missing`, which would make the nav entry disappear and hide the fact that the capability exists.

The TUI is a first-class Orchicon client: keyboard-first with mouse support, Lipgloss theming,
the mockup's design language. It is **not** a literal port of GUI pixels, and it does not punt
whole areas to "use the web GUI".

## Ask Orchicon

| GUI route | Screen | TUI state | TUI tab | Notes / mutations |
|---|---|---|---|---|
| `/ask-orchicon`, `/conversations` | Ask Orchicon (chat + conversations) | **exists** | Ask | New chat (`/new`, lazy create on first send), composer, live transcript via the kit2 `Stream` widget (append preserves scroll offset; tail followed only at the bottom), **block timestamps** — every transcript block (operator, model, reasoning, notice) is stamped local wall clock with its zone via `screenkit.FmtClock`, mirroring the GUI's stamp and using the one formatter every other TUI time uses; a block with no instant (`At == 0`) draws none rather than a fabricated `00:00:00`, rename (`/rename`), delete (`/delete`) with rail reconcile, mode (`/mode` → `SetConversationMode`; a bare `/mode` reports the current persona), attachments explicitly refused (`/attach`). **Compact** — the composer's `Compact` button runs `/compact` (the same single implementation the typed command calls, so the guards cannot drift); disabled, with the reason on the control, when there is no conversation or a turn is in flight. **Model:** `/models` opens the three-tier picker and sets the OPEN conversation's `model_ref` (`SetConversationModel` — see **Model picker** below); `/model <ref>` still sets the ref a NEW conversation is created with. **Stat strip:** the composer's bottom-right row reports the ask model, context occupancy, token total, cache-hit ratio and session cost (see **Session stat strip** below). **Workspace scope:** the GUI sidebar's project dropdown (`ProjectScopeSelect`) ↔ the TUI's **`/project`** — the selected project scopes the conversations rail, a new chat is created IN it, and the rail's title names it (a bare `/project` opens the picker; `/project <text>` filters it; `/project-move` moves the open chat). **THE NAMES ARE DELIBERATELY SINGULAR/PLURAL AND MUST NOT BE SWAPPED:** `/project` scopes the Ask tab, `/projects` opens the Work tab's Projects pane below. They collided once — a picker registered as `/projects` shadowed the generated navigation command, because the registry's `add` overwrites by name and explicit commands are registered AFTER generated ones. |

## Overview

| GUI route | Screen | TUI state | TUI tab | Notes / mutations |
|---|---|---|---|---|
| `/dashboard` | Dashboard | **exists** | Overview | Aggregate plane state: executions + work items by status, worker/runtime-image health, recent activity (`ListExecutions` / `ListWorkItems` / `ListWorkers` / `ListRuntimeImages`) with a list + detail. |
| `/ops-deck` | Ops Deck | **exists** (read-write) | Overview (Ops Deck) | Tenant-wide live operations view — the SAME `WorkflowService.GetOpsSnapshot` payload the web GUI's Ops Deck renders, so the two clients cannot disagree about what is live, who is on it, or where it belongs. One source on the Overview screen (dropdown row + `/ops-deck`, both generated from `Sources()`), second after Dashboard. Vitals header (`◉ N live  ⚙ N workers  ⏳ N queued  ⚠ N need you  $N/h` + a braille token sparkline from `vitals.tokens_per_bucket`), then three groups **NEEDS YOU → LIVE → INCOMING**: attention rows (⚠ approval / ⛔ blocked / ◌ stalled), lanes as two rows (project-colour bar `┃` + elided breadcrumb + elapsed time, then the bead chain `●━●━◉┄○` + `⚙ <worker> v<N>` + `› <last activity>`), and incoming rows (relative `+15m` time, kind glyph, breadcrumb, wait reason) soonest-first. Live refresh is the tenant-wide `WorkflowEvents` poke (burst-collapsed to one refetch) plus a 5s fallback while the source is focused — no per-row streams. The `› <last activity>` tail is also LIVE: one tenant-wide `ExecutionService.StreamOpsPulse` subscription (`ops-pulse`, the same coalesced feed the web GUI's Ops Deck opens — at most one pulse per execution per second, never one per lane) updates an in-memory `execution_id → OpsPulse` map and repaints the rows from the held snapshot, so the tail moves **without a `GetOpsSnapshot`**; only a `terminal` pulse refetches (once, burst-collapsed), and the snapshot's `last_activity` remains the fallback whenever the feed has nothing for a lane. **Mutations:** `enter` jump to Execution › Workflow Runs with the run selected · `a`/`x` approve / reject a step approval (`ApproveStep`, reject asks a reason) · `p` pause or resume the run (`PauseWorkflowRun`/`ResumeWorkflowRun`) · `m` message the active execution (`SendExecutionMessage`) · `R` release stuck executions for the project (`ReleaseStuckExecutions`) · `f` cycle project filter · `w` cycle look-ahead 6h/24h/7d · `r` reload. Empty state names the window; permission denied says `Ops Deck needs workflow:read`. |
| `/telemetry` | Telemetry | **exists** | Overview | Traces list + span detail (`TelemetryService.QueryTraces`) plus the live `StreamTelemetry` subscription (footer status, invalidate-on-event/reconnect). |
| `/cost-explorer` | Cost Explorer | **exists** | Overview | Usage/cost aggregation broken down by provider and by model with a grand total (`AIGatewayService.GetUsage` — the `orchicon_get_usage` usage-records shape). |

## Work

| GUI route | Screen | TUI state | TUI tab | Notes / mutations |
|---|---|---|---|---|
| `/projects` | Projects | **exists** (read-write) | Work | `Projects` source + detail. **Read-write:** `n` create (`CreateProject` with name/slug/goals/default runtime image/git strategy/execution mode, plus the owned-MCP-definition seed and the follow-up `UpdateProject` the proto forces for max concurrent runs / context files / skill files) · `e` edit the FULL field set — name, slug, goals, project_dir, default runtime image, git strategy, **execution mode**, max concurrent runs, context files, skill files (`UpdateProject`) · `d` set + validate the project directory (`UpdateProject` + the `ListProjectFiles` probe, which is a real existence check and materializes nothing). **Reached by `/projects` (the PLURAL).** `/project` (singular) is the Ask tab's workspace scope, not this pane. |
| `/projects/$id` | Project detail | **exists** | Work | Detail fields + goals + project dir + default image + git strategy + execution mode + max concurrent runs + context/skill files + the owned MCP servers. |
| `/projects/new` | Create project | **exists** | Work | The `n` chord on Projects: the validated create form → `CreateProject`. |
| `/work-items` | Work Items | **exists** (read-write) | Work | `Work Items` source rendered through three DISPLAY groupings — **Tree** (real Epic→Feature→Task→Subtask DAG from `parent_id`), **Board** (grouped by real status, empty columns kept), **Archive** (`include_archived` — archived items + the status they restore to). `v` cycles; `T`/`B`/`Z` select. Kind badges + state pills render from real fields. **Read-write:** `n` create (`CreateWorkItem` with title/kind/parent/description/acceptance/priority/budgets JSON/context window/workflow/runtime image/**execution mode**/context files/auto-start), `e` edit every mutable field (`UpdateWorkItem`) — including the per-item **execution-mode override**, which `e` can SET (`execution_mode`) or REMOVE (`clear_execution_mode`, the only spelling for "inherit from the project"), `s` status+priority, `t` schedule (`scheduled_start_at` + auto-start), `w`/`W` assign/unassign worker, `J`/`K` reorder children (`ReorderWorkItems` — the ONLY sequence mutation; display groupings never renumber), `a` archive / `R` restore / `ctrl+x` delete (`HardDeleteWorkItem`, PERMANENT — see below), each Confirm-gated. |
| `/work-items/$id` | Work Item detail | **exists** | Work | Detail fields (kind badge, state pill, parent, priority, budgets, context window, runtime image, **execution mode — the RESOLVED effective mode, with the item override named when there is one**, worker, workflow, schedule, sort order, archived-from) + the description / acceptance-criteria body; diff pane opens for the work item's execution. |
| `/work-items/new` | Create work item | **exists** | Work | The `n` chord on Work Items: the typed create form (JSON budgets/context-window validation inline) → `CreateWorkItem`. |
| `/runtime-images` | Runtime Images | **exists** (read-write) | Work | `Runtime Images` source + detail (tag, status, base, version/built version, apt packages, toolchains, env, Dockerfile override). |
| `/runtime-images/$id` | Runtime Image detail | **exists** (read-write) | Work | Detail fields incl. apt packages/toolchains/env/Dockerfile override + the last build log. |
| `/runtime-images/new` | Create runtime image | **exists** | Work | The `n` chord on Runtime Images: the spec form (apt packages / toolchains / env as JSON, Dockerfile override) → `CreateRuntimeImage`; `e` edits the spec (`UpdateRuntimeImage`, version-carried), `b` builds with live streamed logs (`BuildRuntimeImage` → the kit2 `Stream` widget), `ctrl+x` deletes (Confirm). |

## Execution

| GUI route | Screen | TUI state | TUI tab | Notes / mutations |
|---|---|---|---|---|
| `/workers` | Workers | **exists** (read-write) | Execution | `Workers` source + detail (`ListWorkers` / `GetWorker`). **Mutations:** `m` sets the selected worker's model through the three-tier picker (`BulkUpdateWorkerModel`) — see **Model picker** below. |
| `/workers/$id` | Worker detail | **exists** | Execution | Detail fields + version list (`ListWorkerVersions`), each version carrying its `model_ref`. **Mutations:** edit (`e`) opens ONE form — the header plus every version field — and saves with `UpdateWorkerVersion{republish:true}`, so the version is edited IN PLACE (number unchanged) and the worker ends PUBLISHED; the model is a field on that form (the standalone `m` chord is gone). **Children:** new version (`V`, `CreateWorkerVersion{publish:true}` — created and published in one call, nothing written until save), publish (`PublishWorkerVersion`, for a worker that already carries a draft), deprecate (`DeprecateWorker`), set active (`SetActiveWorkerVersion`). A cancel writes nothing at all: no form creates a draft on open, so a cancelled edit cannot strand a worker in draft. |
| `/workers/new` | Register worker | **exists** | Execution | `n` opens the create form in the details pane (no modal), carrying the same writable field set the GUI's create page carries — name, slug, purpose, description, plane role, model, role/skills/behavior/AGENTS.md, version note, context sources, permissions, gated tools, budget overrides, concurrency limit. It LOADS the tenant's roles first so the plane-role picker can offer them, and writes nothing until ctrl+s. |
| `/workflows` | Workflows | **exists** | Automation | List + detail. |
| `/workflows/$id` | Workflow detail | **exists** | Automation | Detail + version trail. **Mutations (child):** `CreateWorkflow`, edit steps (`UpdateWorkflowVersion`), `PublishWorkflow`, `DeprecateWorkflow`, `CreateWorkflowVersion`. |
| `/workflows/new` | Create workflow | **missing** | — | **Child:** workflow DSL/definition form (mutation). |
| `/workflows/$id/runs/$runId` | Workflow run detail | **exists** | Execution (runs) | Detail + step runs body (status per step) + failure diagnosis for a failed run (failed/blocked steps and the linked failed executions' error messages); live Execution detail pane. **Mutations:** `RetryFailedWorkflowRun` (Confirm) · `ForceProgressWorkflowRun` (Confirm) |
| `/executions` | Executions | **exists** | Execution | Live list + detail. **Mutations:** `CancelExecution` (Confirm, reason recorded) · `SendExecutionMessage` (interject form) — both reconcile the list. |
| `/executions/$id` | Execution detail | **exists** | Execution | Live session view (Stream widget, scroll preserved) + diff pane. **Mutations:** `CancelExecution` · `SendExecutionMessage`. |
| `/schedules` | Schedules | **exists** | Automation | upcoming / running / finished lenses (`v`). **Mutations:** `x` cancels an upcoming/running schedule; on a finished run it removes the schedule from the run's bound work item (confirm) and refuses by name when the run has none; `g` jumps to the run. Create/edit/pause remain GUI-only (Automation → Recurring Items). |

## Automation

| GUI route | Screen | TUI state | TUI tab | Notes / mutations |
|---|---|---|---|---|
| `/recurring-items` | Recurring Items | **exists** | Automation | `Recurring Items` source (`ListWorkItems` + `RecurringFilter_ONLY_RECURRING`); mutations: `n` create, `e` edit, `p` pause/resume, `x` delete (confirm) via `CreateWorkItem` / `UpdateWorkItem` (recurring_schedule + recurring_enabled) / `DeleteWorkItem`. |
| `/recurring-items/$id` | Recurring item detail | **exists** | Automation | Detail (cadence + next fire) + per-fire run history: fire status, bound workflow run, that run's executions/outputs (`GetWorkItemRunHistory`). |
| `/recurring-items/new` | Create recurring item | **exists** | Automation | Validated create form (project, kind, workflow binding, frequency/interval/days/start date+time, outputs mode) with the next fire computed server-side; `ctrl+s` saves, `esc` cancels. |
| `/idea-cloud` | Idea Cloud | **exists** | Automation | `Idea Cloud` source (`ListIdeas`, idea_state_scope ACTIVE) with provenance (`spawned_by` + `spawned_by_run_id` + spawned-by-title badge); `p` promote (`PromoteIdea`), `x`+`y` dismiss (`DismissIdea`, confirm). A separate `Rejected Ideas` pane renders idea_state_scope REJECTED — the durable rejection history the automation dedupe gate consults. |

## Enforcement

| GUI route | Screen | TUI state | TUI tab | Notes / mutations |
|---|---|---|---|---|
| `/approvals` | Pending Approvals | **exists** | Enforcement | List + detail — the detail shows the upstream summary, acceptance criteria, touched files, the rejection reason and the recorded policy decision (`require_approval`, which policy). **Read-write:** `a` approve · `x` reject (`ApproveStep`), form-gated by the reason prompt, disabled while in flight, list reconciles after the write. |
| `/policies` | Policies | **coming soon** | Enforcement | The ROUTE stays registered (an unregistered route would 404 instead of telling the operator anything), but both clients render a **"Coming soon..."** placeholder. The TUI pane lists NOTHING and binds NO chords, and deliberately FETCHES nothing — issuing a list call behind a placeholder pane would be a request nothing can act on. Keeping the source registered is what keeps the surface discoverable. The RPCs and proto remain (`ListPolicies`/`CreatePolicy`/`PublishPolicy`/…), so the surface returns when the editor design is settled: it was the untested UI shape that was removed, not the capability. |
| `/policies/$id` | Policy detail | **coming soon** | Enforcement | Not reachable — the list renders no rows, so there is nothing to select. |
| `/policies/new` | Create policy | **coming soon** | Enforcement | Not reachable while the placeholder is in place. The definition form (name / decision point / scope / effect / query / version note / Rego module) waits behind it. |
| `/recovery` | Recovery | **exists** | Enforcement | Recoveries source (`ListRecoveries`) + recovery-events stream. **Read-write:** `a` approve continuation plan · `x` reject plan (reason required) · `c` cancel recovery · `m` mark task succeeded — all Confirm-gated. |
| `/recovery/$id` | Recovery detail | **exists** | Enforcement | Recovery detail + the continuation plan, plus the **available action surface** the plane allows for that recovery/plan state. |

## Control

| GUI route | Screen | TUI state | TUI tab | Notes / mutations |
|---|---|---|---|---|
| `/webhooks` | Webhooks | **exists** (read-write) | Control | `Webhooks` source + detail (`ListSubscriptions`). Create/edit/delete subscription through the form + Confirm-gated actions (`CreateSubscription` / `UpdateSubscription` / `DeleteSubscription`), `TestSubscription`, and the deliveries log (`ListDeliveries`) rendered in the detail body. |
| `/adapters` | Adapters | **exists** (read + local toggle) | Control | `Adapters` source + detail (`ListAdapters` + the capability manifest). Enable/disable is a client-side dispatch filter: the public `RuntimeAdapterService` is read-only (adapters self-register over the sidecar gRPC contract), so there is no adapter write RPC to call. **The `antigravity` detail block** (GUI `AntigravityAdapterCard`, TUI `antigravityAdapterFields`) adds the four facts an `agy` operator needs and the generic card cannot answer: the resolved binary or the install sentence; the **auth method** with the caveat that method carries (`oauth-personal` = host keyring, local runs only; `gemini-api-key` = the tenant secret `GEMINI_API_KEY`); the **ToS notice**, server-supplied (`TenantSettings.antigravity_tos_notice` = `authmethod.ToSNotice`) and rendered on exactly `oauth-personal`; the telemetry flag; and the API-key secret as **presence only** (set / not set — never a value). The method is EDITABLE in one place per client (Settings → Defaults) and read-only here, so there is one write path.
| `/settings` | Settings | **exists** (read-write) | Control | `Settings` source + detail (every field: models, stall knobs — including the two Ask stall windows `stall_ask_no_tool_window_seconds` / `stall_ask_tool_wedge_seconds` — reaper, budgets, backup/log, session TTLs). `e` opens the typed form and saves through `UpdateSettings`; the two model fields open the three-tier picker (see **Model picker** below) and are validated against the pinned grammar before submit. |
| `/admin` | Admin | **exists** (admin-gated) | Control | `Admin` source: the admin surface inventory plus an EXPLICIT live permission state (probed via an admin-gated read) — a credential without the admin scope sees "permission required", never a silent empty pane. |
| `/manage-server` | Manage Server | **n/a (desktop-only)** | — | **Desktop shell only.** Plane control and connection state, reached through `internal/planecontrol` — the same mechanism the CLI and the TUI drive (no lifecycle RPC exists). The connection states are `connecting` / `connected` / `offline` / `plane-error`, the last kept distinct from `offline` because a plane that answers is not necessarily the plane we want. **ABSENT from the web nav by decision:** the browser gets no entry, no disabled entry and no notice — a direct hit redirects to `/dashboard`. This is the SECOND structural client divergence (see *Slash commands in the GUI (deliberate difference)*); for an operator the TUI surface for this is `orchicon plane …`, not a pane. |
| `/usage` | Usage | **exists** | Overview (Usage Records) | Raw usage-records table + per-record detail (`AIGatewayService.GetUsage`). |

## This run closed (real screens replacing GUI-mirror stubs)

The following notice-only “use the web GUI” commands were **removed** (QA finding 4) and
replaced by real TUI surfaces on the Control screen:

- **Providers** → `Providers` source + detail (`ProviderService.ListProviders`).
- **Webhooks** → `Webhooks` source + detail (`WebhookService.ListSubscriptions`).
- **Settings** → `Settings` source + detail (`SettingsService.GetSettings`).
- **Runtime Images / Secrets / MCP** — already real Control sources. (Workers live on the Execution tab, matching the GUI nav-config group placement.)

## Control write parity (this run)

The Control screen is now read-WRITE for every surface the GUI mutates:

- **Settings** — view all + edit/save (`UpdateSettings`); the two model refs are CHOSEN from the three-tier picker and validated against the pinned grammar.
- **Webhooks** — create/edit/delete subscription + test + deliveries view.
- **Adapters** — `RuntimeAdapterService` client wired, source + detail + enable/disable.
- **MCP servers** — create/edit/delete, enabled toggle, credential store/clear via the secret
  store, and install (where the runtime supports it).
- **Providers** — create custom/edit/delete, enable/disable, token store/clear.
- **Secrets** — names/metadata only + create/update/delete by name; no code path reads a value
  (`GetSecret` is never called).
- **Admin** — reachable with an explicit permission state.

Nine sources render ONE pane at a time (focused source + detail) — a nine-across grid truncates
beyond reading. Secrets/provider tokens/MCP credentials are `${SECRET_NAME}` references: values
are written once through the form (masked) and never fetched or rendered.

The `/providers`, `/webhooks`, `/settings` slash commands resolve to these real panes (no
notice-only list remains in the registry — asserted by `TestNoNoticeOnlyCommands`).

## Work write parity (this run)

The Work tab is now read-WRITE for every Work surface the GUI mutates:

- **Work Items** — create from a typed `Form` (`CreateWorkItem`), edit every mutable field
  (`UpdateWorkItem`), change status/priority, schedule, assign/unassign a worker, reorder children
  (`ReorderWorkItems`), archive/restore and delete (`HardDeleteWorkItem` — **permanent**, the same
  deletion the GUI performs; the reversible equivalent is a status change to `cancelled`, which the
  status editor performs and the server applies through the soft `DeleteWorkItem` path).
  Destructive actions are Confirm-gated and the list reconciles after the write. Search narrows
  **through collapsed nodes**: a query reveals matches under a collapsed parent
  (keeping their ancestors so the hierarchy survives) and clearing it restores the collapse.
- **Tree / Board / Archive** — display groupings over the real fields: the Tree walks the actual
  `parent_id` DAG (max 4 levels), the Board groups by status (a display sort never touches
  `sort_order` — only `ReorderWorkItems` does), the Archive reads `include_archived`.
- **Projects** — create (`CreateProject`), edit the full field set — name, slug, goals, project_dir,
  default runtime image, git strategy, execution mode, max concurrent runs, context files, skill
  files (`UpdateProject`) — and validate the project directory. `ProjectService` has no
  `CreateProjectDirectory` RPC (its 10 RPCs are Create/Get/List/Update/Archive/Delete/Pause/
  Activate/StreamProjectEvents/ListProjectFiles), so the directory is set through `UpdateProject`
  and then probed with `ListProjectFiles` — a bad path fails immediately instead of at worker
  dispatch. (The probe READS the directory: `internal/project/listDirectory` is stat + read-dir, so
  it creates nothing.)
- **Runtime Images** — create/edit the spec and **build** it: `BuildRuntimeImage` is a
  server-stream whose log chunks render live through the kit2 `Stream` widget (append preserves
  the operator's scroll offset), and the build status transition (draft → building → ready|failed)
  is reflected in the row pill and the detail pane. Delete is Confirm-gated.

Budgets / context-window / apt-packages / toolchains / env are JSON — the `Form`'s `json` field
type validates them before submit.

## Adapter kinds (both clients)

Four kinds are registered by the server and every surface below reads the SERVER's list — no client
hard-codes one. `sourcing_kinds` (the model-tier data source) and `ask_capable_kinds` (Ask eligibility)
ride the same `ListAdapterKinds` response, so both clients classify a kind identically.

| Kind | Providers | Model tier source | Ask-capable | Runtime |
|---|---|---|---|---|
| `orchicon` | merged Providers view | catalog sourcing (`orchicon` in `sourcing_kinds`) | yes | in-process, nothing installed |
| `opencode` | live CLI discovery | opencode-CLI discovery | yes | `opencode` CLI on the host |
| `claude` | `["anthropic"]` | catalog sourcing | no (`claude` implements no `ChatTurnClient`) | `claude` CLI on the host |
| `antigravity` | `["google"]` | catalog sourcing | yes (ACP `ChatTurnClient`) | Google's `agy` CLI on the host |

## Model picker (this run)

A `model_ref` is a reference no operator can be expected to type, so every model
field CHOOSES one from a three-tier control (adapter → provider → searchable
model) in its own modal. It is no longer a text field anywhere.

One shared widget (`kit2.ModelPicker`, a screen-owned modal that claims the
keyboard and the mouse while open) plus one shared data cascade
(`internal/tui/modelpick`) serve every screen, so all three surfaces behave
identically:

- **Adapter tier** — the Dispatcher's registered kinds (`AIGatewayService.ListAdapterKinds`).
  The native `orchicon` kind is listed FIRST and seeds a fresh selection (ADR-0005 D5).
- **Provider tier** — under the native kind, the merged Providers view
  (`ProviderService.ListProviders`: ENABLED only, tenant customs badged) — exactly what
  Settings → Adapters edits. Under every other kind, its adapter-scoped gateway set
  (`AIGatewayService.ListProviders`) — `claude` gets `["anthropic"]` and `antigravity` gets
  `["google"]`, both from the ProviderRegistry (ADR-0003 D3), NOT the tenant-wide merged
  view (that would leak every other provider into a single-provider scope). `google` is
  agy's ONLY provider because agy serves Gemini **and** the `claude-*` models under one
  Google login — a second pill would imply a scope that does not exist.
- **Model tier** — under a CATALOG-SOURCED kind (`orchicon`, `claude`, `antigravity` — the
  kinds the server publishes in `ListAdapterKinds.sourcing_kinds`, so both pickers read one
  answer), the providers SOURCING view (`ProviderService.ListProviderModels`: vendored
  catalog ⊕ probe ⊕ manual, plus an offline catalog seed when the live probe returns
  nothing, so a catalog-covered provider such as `anthropic` is never blank on a plane
  with no network or no CLI). Under every other kind, opencode-CLI discovery
  (`AIGatewayService.ListOpenCodeModels`). Hidden models are dropped; a model missing a
  context hint stays SELECTABLE and is ANNOTATED (ADR-0006 D8).

  Under `antigravity` the rows are **agy's own bare model ids** (`gemini-4-carbon-high`),
  with the effort suffix IN the id rather than a `variants` expansion, and `source`
  naming its provenance (`live`, or `antigravity-snapshot` for the vendored fallback).

  The classification is a MODEL-tier answer only: it never changes Ask capability
  (`AskCapableKinds` stays the Dispatcher's `ChatKinds` — `claude` implements no
  `ChatTurnClient` and is still excluded from Ask; `antigravity` DOES implement it and
  appears in Ask).

The picker's four states, both clients (`antigravity` is where all four are reachable, which is why
they are written down here rather than left to the component):

| State | GUI (`ModelPicker.tsx`) | TUI (`kit2.ModelPicker` + `internal/tui/modelpick`) |
|---|---|---|
| **loading** | the model tier renders its loading row | `loading…` in the status line |
| **empty / not installed** | the install sentence `adapter.AntigravityNotInstalledMessage` (`ANTIGRAVITY_NOT_INSTALLED_MESSAGE`, byte-mirrored and drift-tested) instead of "No models match your search" when the search box is empty | the same constant in the model list's empty row |
| **error (auth required)** | `translateAdapterError` returns `AntigravityAuthRequiredMessage` with the actionable next step | `FriendlyErr` → `SetLoadErr`, rendered in the error area with `r` to retry |
| **partial (snapshot fallback)** | the server's `degraded` bit renders "Model list from the vendored snapshot — it may be stale." under the list | `degraded` renders `snapshot — may be stale` in the summary line |
| **permission-denied (mode-gated)** | the mode refusal text lands as an error tool result in the transcript | the same refusal, via `emitRefusal` on the shared bus |

Switching adapter RESETS the provider and model tiers — a selection is never
carried across adapters (ADR-0004 stale-selection guard). The committed value is
the canonical 3-segment ref (`adapter/provider/model`, ADR-0003), written
verbatim with the model segment's internal slashes preserved, and the field then
DISPLAYS that ref. Keyboard (tab / arrows / enter / space / esc) and mouse (wheel
scroll + click on a chip or a model row) are both first-class.

Landed surfaces:

- **Tenant Settings** — `default_worker_model` and `default_ask_orchicon_model` (`e` on the
  Settings pane). These replaced plain-text fields, and their validator now delegates to the
  pinned grammar (`adapter.ParseModelRef`) instead of a hand-rolled `SplitN("/", 2)` splitter
  that accepted malformed 4-segment junk AND rejected a legal 1-segment bare model id.
- **Workers** — `m` on the Workers pane sets the selected worker's model via
  `BulkUpdateWorkerModel` (sets `model_ref` and republishes the affected version IN PLACE;
  the version number does not advance). The picker seeds from
  `WorkerListItem.active_model_ref`, so opening it costs no extra round trip, and a per-worker
  skip (deprecated / retired / no published version / not found) is reported as a FAILURE
  rather than swallowed.
- **Ask Orchicon** — `/models` sets the OPEN conversation's `model_ref` through the new
  `SetConversationModel` RPC (an empty ref CLEARS the per-conversation override, so the chat
  falls back to the tenant default). With no conversation open the choice is recorded for the
  NEXT one, so the command is never a dead end. The composer is the shell rather than a screen,
  so the App hosts this copy of the picker and owns its keys and mouse while it is open.
  The GUI matches: the model segment of the composer's stat strip is a CHIP
  (`components/AskModelChip.tsx`) that opens the same picker, anchored ABOVE the composer.
  It is PORTALED to `document.body` and positioned with `bottom: innerHeight - rect.top`,
  and both details are load-bearing: the composer's `glass-input`/`glass-panel` classes use
  `backdrop-filter`, which makes them a CONTAINING BLOCK for `position: fixed` descendants —
  so a non-portaled overlay is positioned relative to the composer box and clipped by its
  `overflow-hidden`, rendering inside the chat bar where it cannot be seen. This mirrors
  `components/ui/mode-toggle.tsx`, which solves the identical problem for the mode menu in
  the same toolbar. It works on the hero ("Ask Orchicon Anything...") too: with no
  conversation yet the choice is held in `pendingModel` and passed to `createConversation`,
  since there is no conversation row to write it to; it is cleared once the conversation is
  created, so a later new chat starts from the tenant default rather than inheriting a one-off.

## Antigravity (agy) transport parity (this run)

`antigravity` is the second catalog-sourced non-native adapter kind, and it is the first one that is
**Ask-capable** — so it exercises both the picker and the conversation surfaces. The differences that
matter, and where each is asserted:

| Surface | Contract | Pinned by |
|---|---|---|
| Adapter tier | `antigravity` appears because the SERVER lists it (`ListAdapterKinds`); nothing in either client is keyed on a kind name | `ModelPicker.antigravity.test.tsx` (`sourcingKinds ?? [ORCHICON_ADAPTER_KIND]`), `modelpick/antigravity_test.go` |
| Provider tier | exactly `[google]`, from the adapter-scoped gateway set | both suites above |
| Model tier | agy's bare ids, 1M context, `reasoning` flag; a 3-segment ref round-trips through `adapter.ParseModelRef` | both suites above |
| Adapter switch | RESETS provider + model (ADR-0004), writes no ref | `ModelPicker.antigravity.test.tsx`, `TestModelPickerAdapterChangeResetsLowerTiers` |
| Tool rows | agy's recorded argument spellings (`CommandLine`, `TargetFile`, `AbsolutePath`, `Url`, `query`) render their SUBJECT, not a JSON dump | `internal/toolclass/row_subject_test.go` + `frontend/src/lib/tool-row-subject.test.ts`, both reading `internal/toolclass/testdata/row_subject_fixture.json` |
| Consent card | `run_command` shows agy's OWN tool spelling and the command, claims the keys while pending, settles and hands them back | `internal/tui/antigravity_consent_test.go` |
| Settings → Adapters | auth method + caveat, ToS notice on `oauth-personal`, secret presence only | `control/antigravity_adapter_test.go`, `AntigravityAdapterCard.test.tsx` |
| Durable tool rows | a FINALIZED turn's recorded calls are rows, not only the live stream's | `internal/tui/chat/toolrows_test.go`, `frontend/src/lib/ask-tool-rows.test.ts` |
| Refusals | a mode-refused call draws its reason IN FULL, never behind a toggle | `internal/tui/chat/view_test.go` (`toolRowError`), `ToolCard` `data-testid="tool-refusal"` |
| Stale note | `snapshot — may be stale` gets its OWN row, so no width can split the phrase | `kit2` picker `statusNote()` |

**`run_command` is what agy cards.** Measured on agy 1.5.13: a file write is not presented for approval,
and the enforceable write boundary is the SESSION MODE, not a card — see
`docs/adapters/antigravity-acp.md` §11.4/§12.7. The mode gate therefore runs BEFORE any card: a
tool the turn's mode refuses never asks the operator anything, and the refusal reaches the transcript as
an error tool result and the model as a queued notice.

### The evidence for the five states, both clients

Ten captures, one per state per client, each ASSERTING the words it claims rather than only that a
file exists — a capture that cannot fail is not evidence:

| State | GUI (`scripts/e2e/antigravity-parity-gui.py`) | TUI (`internal/tui/antigravity_pty_capture_test.go`) |
|---|---|---|
| loading | `qa-evidence/antigravity-parity/gui/gui-loading.png` | `.../tui/01-loading.txt` |
| empty / not installed | `gui-not-installed.png` | `02-not-installed.txt` |
| error (auth required) | `gui-auth-error.png` | `03-auth-error.txt` |
| stale snapshot | `gui-stale.png` | `04-stale-snapshot.txt` |
| mode-refused | `gui-mode-refused.png` | `05-mode-refused.txt` |
| live (the contrast) | `gui-live.png` | `06-live-model-list.txt` |
| AC4 adapters | `gui-ac4-adapters.png` | `07-adapters-auth-tos.txt` |

Verdicts are recorded in `qa-evidence/antigravity-parity/gui/gui-captures.tsv` (a TSV, so a failing
state is a row an operator can read, not a silent pass).

**`AGY_PARITY_OUT` MUST BE ABSOLUTE.** `go test` runs with its CWD set to the package directory, so a
relative value writes the frames to `internal/tui/qa-evidence/...` and leaves the committed evidence at
whatever an earlier run produced — a fixed renderer then still reads as broken in the tree. Use
`AGY_PARITY_OUT=$PWD/qa-evidence/antigravity-parity/tui`, and note the captures also need
`ORCH_PTY_SMOKE=1` or the tests self-skip.

## Session stat strip (this run)

The Ask composer's bottom-right row reports the live session, in both clients:

    <ask model> · ctx 124K/200K · 1.2M tok · cache 78% (940K) · $1.2345   [brainstorm]

- **Ask model** — the open conversation's `model_ref`, else the tenant default/fallback.
- **Context** — occupancy against the model's window. Occupancy is the LATEST usage record's
  input side (prompt + cache reads + cache writes): the SUM across turns is not the context
  size. The window comes from the same per-adapter source the picker annotates, and is
  omitted (never fabricated) when unknown.
- **Tokens** — the session total.
- **Cache** — the hit RATIO with the cached token count. The ratio is
  `cache_read / (cache_read + uncached input)` — the two halves the recorder stores
  separately — and is omitted rather than shown as a meaningless 0% when there is no input.
- **Cost** — the session's recorded cost.
- **Mode** — the persona pill sits immediately to the right of the stats (the GUI's dropdown
  is in the same place, which is why the stats precede it).

Where the numbers come from: the Ask turn path ALREADY recorded per-session usage
(`chat.go` passes the conversation id as `SessionID`), but nothing could read it back.
`usage_records.session_id` was written and not selected, `UsageRecord` had no session field,
and `GetUsageRequest` had no session filter. This run closes that loop (see the usage commit),
and both clients read `GetUsage{session_id}` — no client recomputes pricing or token counts
from messages; the recorded row is the authority.

Live update: the TUI re-reads on conversation open/switch, on a model change, and on every
`StreamDoneMsg` (a finished turn is when new usage lands); the GUI refetches on the same
turn-completion edge and on conversation switch. A read for a conversation the operator has
left is dropped, and a FAILED read keeps the last good numbers rather than blanking the strip.

The mode pill is display + `/mode` rather than a clickable dropdown because only ONE persona
exists today (`brainstorm`); a single-option popup would be a control that cannot change
anything. Adding a second mode should add the popup with it.

Two things this deliberately does NOT do:

- It does not reintroduce a worker-level `runtime_ref`. That field is RETIRED (ADR-0005
  amendment 2026-09-04) precisely because two independently-settable sources of adapter truth
  caused live misroutes (a stale `runtime_ref` won over the picked ref) and black holes (a
  runtime IMAGE TAG stored where dispatch read an ADAPTER KIND). The ref's adapter segment is
  the single source of truth for the whole dispatch path.
- It never assigns a model to a WORK ITEM. `WorkItem` has no model field at all
  (`proto/orchicon/api/v1/work_item.proto`): a work item's model comes from the worker it is
  assigned to (`assigned_worker_ref`).

## Manage Server is desktop-only (deliberate difference)

The GUI's `Control` group carries a **Manage Server** entry that is **desktop-only and absent from the
web nav** entirely — not hidden, not disabled, not explained. It hosts local server operations only a
Wails app can perform (plane start/stop/restart through `internal/planecontrol`, plus the four
connection states), none of which a browser could execute. The nav item carries a `desktopOnly` flag
and a browser redirects `/manage-server` to `/dashboard`, so the divergence is structural rather than
a conditional inside a page. This is the second such divergence, alongside the slash palette below.

## Slash commands in the GUI (deliberate difference)

The GUI has **no slash palette**, and that is a decision rather than a gap. The TUI is
keyboard-first and carries ~15 commands, so a palette earns its keystrokes there. The GUI is
mouse-first and already has a NATIVE control for every per-conversation command:

| TUI command | GUI control |
|---|---|
| `/new` | the sidebar `+` "New Chat" |
| `/rename`, `/delete` | the sidebar row actions |
| `/mode` | the mode dropdown (`ModeToggle`) |
| `/project` | the composer's project pill (and the sidebar's workspace scope) |
| `/models`, `/model` | the composer's model chip |
| `/attach` | the paperclip |
| `/diff` | the diff-sidebar toggle |
| `/connect`, `/theme` | Settings |
| `/compact` | the composer's `Compact` button |
| `/help`, `/quit`, `/reconnect` | n/a — browser / UI semantics |

So a palette would mean re-implementing controls that already exist, for one command that did
not have one. `Compact` was that command, and it now has a button.

`/project` was the other one, and the reason it was missing is worth recording because it was a
GAP rather than a difference. The TUI infers the workspace from the directory it was launched in
and applies it as the rail's scope, so a conversation started there is created IN that project
without the operator doing anything. The GUI's project controls were both on the SIDEBAR — a header
scope dropdown, and a per-row "move to project" — so a chat meant for a workspace was normally born
unassigned and then filed as a second, separate action (and the scope dropdown influenced creation
only as a side effect of scoping the list, which is not the same as choosing where this chat goes).
The composer's
project pill closes that: it sits beside the mode because the two answer the same kind of question
at the same moment (which persona, which workspace), it is offered on the hero BEFORE a
conversation exists, and it falls back to the sidebar's scope so the two controls cannot disagree
about where a new chat will land. The GUI still does not INFER a workspace — it has no launch
directory to infer from — so this is explicit choice rather than parity of inference.

What IS built is the PARSER (`lib/composer-command.ts`), kept deliberately because it mirrors
`internal/tui/slash.go` `ParseSlash` — the two frontdoors must agree on what a command IS.
Typed `/compact` therefore still works, and shares ONE implementation with the button so the
guards cannot drift (the same discipline as the TUI's single command path). An unrecognized
`/word` falls through to CHAT rather than being swallowed: the server is the authority on what
a message is, and silently eating the operator's text would lose it.

One genuine parity gap remains, recorded rather than hidden: **`/context`** (viewing and
pinning the injected context preamble) has no GUI surface at all. That is a missing feature,
not a missing control.

## Plane lifecycle control (deliberate divergence, NOT a parity gap)

The TUI can **start, stop and restart the plane** it talks to, and shows the plane's state in the
footer (`plane up` / `plane down` / `plane drifted` / `plane remote`), and the error strip names
the remedy.

**The web app has NO lifecycle control, and that is by design — not an outstanding parity item.**
A browser cannot spawn a process, and the one RPC that ever existed for it had to answer BEFORE
killing the server answering it (`internal/planecontrol`'s package doc records the decision). The
web app is therefore out of scope for plane control, permanently.

That makes the TUI one of only **two** user-facing control surfaces, alongside the desktop app. This
matters for a terminal-first operator: for them the TUI is the ONLY place a plane they just stopped
can be started again, so these commands are load-bearing rather than a convenience.

| TUI command | Desktop app | Web app |
|---|---|---|
| `/plane` — show the state, name the remedy | plane status indicator | none (no lifecycle control) |
| `/plane-start` | "Start plane" | **none, by design** |
| `/plane-stop` | "Stop plane" | **none, by design** |
| `/plane-restart` (also the remedy for drift) | "Restart plane" | **none, by design** |

All four call `internal/planecontrol` DIRECTLY — the same Go package `orchicon plane <verb>` and the
desktop app call. There is no lifecycle RPC and the TUI adds none: the verbs never touch the plane's
API, which is why they work when the plane is down (the TUI is a separate binary that does not
depend on the plane serving it).

The verbs re-exec the **installed `orchicon`** — the plane binary — never `orch` itself: the TUI is a
thin remote client, so re-execing itself would launch a second TUI and never reach the plane. The
resolution lives in `internal/planecontrol` (`resolvePlaneBinary`), so the desktop app inherits it.

Which instance: `ORCHICON_INSTANCE` if set, otherwise the local instance whose recorded
`ORCHICON_CONTROL_PORT` is the port this shell is connected to. A plane that cannot be positively
identified is reported **not local** and the verbs refuse — they never fall back to a guessed
instance.

**Do not re-file the web app's absence as a parity gap.** It is the one row in this document where
the GUI will never catch up, and the reason is a browser's capabilities, not unbuilt work.

## Designer document surfaces are desktop-only (deliberate difference)

The Designer tab (`frontend/src/components/designer/`) EDITS documents — SVG/HTML source, pixel
documents, Markdown, and tabular files. It lives in the web SPA, and `cmd/orchicon-desktop` wraps
that same SPA, so both inherit it unchanged. **The TUI has no Designer and deliberately does not
get one**; what it keeps instead is a read-only preview.

| Asset | Desktop / web Designer | TUI |
|---|---|---|
| `.md`, `.mdx` | `MarkdownDesigner` — source + live rendered preview, saves back as UTF-8 | **read-only text/syntax preview** (the File view) |
| `.csv`, `.tsv` | `TableDesigner` — editable grid, saves csv/tsv text | **read-only text/syntax preview** |
| `.xlsx` | `TableDesigner` — workbook grid, saves workbook **bytes** | no preview — binary; the File pane says so |
| `.svg`, `.html` | source editor + live preview | read-only source preview |
| `.png`/`.gif`/`.webp`/`.aseprite` | pixel editor | not rendered |

So for these formats the parity note is: **the TUI keeps a text/syntax preview, read-only.** Nothing
is lost in the sense that matters for the files: a Designer edit is written back into `project_dir`
through `WriteProjectFile`, so the TUI shows the operator's saved file on its next read. What the
TUI cannot do is make the edit in the first place.

**WHY NOT.** A spreadsheet grid and a Markdown surface need cursor state, selection, undo history
and a live re-render loop. A terminal has a viewport and a keymap, not a grid. The honest answer for
a terminal is the preview it already has — a half-wired editor would be worse, which is the same
call recorded for Manage Server and slash commands above.

**The open rules differ by host, and the TUI stays read-only — that divergence is deliberate, not a
gap.** Three rules, and only the first two apply to the GUI:

1. **A GUI chat FileRail tree click is an explicit request.** Clicking any Designer-capable file —
   `.md`/`.mdx`, `.csv`/`.tsv`, `.xlsx`, `.svg`, `.html`, the pixel formats — opens the Designer
   (`FileRail.tsx` `selectFile`, gated on `isDesignerPath`). It does not matter that
   `AUTO_OPEN_KINDS` in `lib/designer/assetKind.ts` lists only `html`/`svg`/`pixel`: that constant
   governs **unprompted** opens, and a tree click is not one. `/files` and `/executions` pass no
   Designer handler, so there the same click keeps the File view.
2. **A `.md` a turn WROTE auto-opens** (`isWrittenAutoOpenPath`), whether it landed inside
   `project_dir` (a project asset) or outside it — a conversation **artifact**, served read-only by
   `GET /api/v1/ask/conversations/{id}/artifact` (`internal/askorchicon/artifact_http.go`, which is
   TUI-excluded by design and authorises through the conversation lookup). A `.md` merely *mentioned*
   in prose or read by `read_file` does not open anything, and tables never auto-open.
3. **The TUI has none of the above, and is not chasing them.** Its File view keeps the read-only
   text/syntax preview, it does not auto-route a click into a Designer that does not exist, and it
   never fetches a conversation artifact. So a terminal showing text for `README.md` is not showing a
   *lesser* view of a surface the desktop would have popped up: the desktop only pops up because a
   human asked, and the TUI's answer to that request is the honest "no Designer here".
4. **In-file search is the one place both surfaces converged**: `FindInFileBar`
   (`components/files/FindInFileBar.tsx`) gives the File view and every Designer surface the same
   match counter and next/previous cycling. The TUI keeps its own read-only search; it is not wired
   to this component.

## Recomputed child work items

Every `missing` row above is a child work item under the **Terminal UI & File Diff Views** epic.
Each child carries this grounding: the GUI route (from `routeTree.gen.ts`), the RPCs it consumes
(from the matching `apiv1connect` client), and the mutation it implies. High-priority children:

1. **Work-item create/edit + Tree/Board/Archive toggles** (`/work-items/new`, `/work-items/$id`) — mutates `WorkItemService`.
2. **Create/edit project** (`/projects/new`) — mutates `ProjectService`.
3. **Approve/reject step approval** (`/approvals`) — mutates `ApprovalService`. **Landed:** the Enforcement screen's `a`/`x` chords (`ApproveStep`) with the reason form, in-flight guard, and list reconciliation.
4. **Recovery actions** (`/recovery`, `/recovery/$id`) — mutates `RecoveryService`. **Landed:** `a`/`x`/`c`/`m` on the Recoveries source (`ApproveContinuationPlan`, `RejectContinuationPlan`, `CancelRecovery`, `MarkTaskSucceeded`), all Confirm-gated.
5. ~~**Policies create/edit/publish + version inspection** (`/policies`, `/policies/new`) — mutates `PolicyService`.~~ — **WITHDRAWN, not landed.** This row previously claimed `n`/`e`/`p`/`v` on the Policies source were landed. The code says otherwise: `internal/tui/screens/enforcement/screen.go` fetches nothing for the `policies` source and binds no chords, and `frontend/src/routes/policies.tsx` renders `PoliciesComingSoon` — both deliberately showing the same **"Coming soon..."** wording, so the two clients cannot disagree about the state of the feature. The operator's instruction was explicit that the policy form was the untested, weird part and that a half-wired surface is worse than an honest placeholder. The RPCs and the proto remain, so this becomes a real row again when the editor design is settled — it is the untested UI shape that was removed, not the capability. **Policy DECISIONS are still evaluated and recorded**, and both clients still surface them: the approvals detail's "policy context" section and the Admin → Audit **Decisions** trail.
6. ~~**Schedules + recurring-item create/edit** (`/schedules`, `/recurring-items/new`) — mutates `WorkItemService`~~ — **landed** (Automation: Recurring Items create/edit/pause/resume/delete + per-fire run history).
7. **Webhook subscription create/edit/delete + deliveries** (`/webhooks`) — mutates `WebhookService`.
8. **Settings edit/save** (`/settings`) — mutates `SettingsService`.
9. **Adapters list/enable** (`/adapters`) — wire `AdapterService` client + source.
10. **Dashboard** (`/dashboard`) — landed: the Overview tab's Dashboard source.
11. **Cost Explorer / Usage** (`/cost-explorer`, `/usage`) — landed: the Overview tab's Cost Explorer + Usage Records sources.
12. ~~**Idea Cloud** (`/idea-cloud`) — idea triage list~~ — **landed** (Automation: idea list with provenance, rejected section, promote/dismiss).
13. **Admin** (`/admin`) — admin-gated surfaces.
