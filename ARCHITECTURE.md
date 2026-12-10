# Orchicon — Architecture & Development

> **Orchicon** is an AI orchestration and operations platform. It coordinates autonomous AI work as reliable, observable, recoverable, and manageable systems by separating **orchestration** from **execution**. The control plane manages projects, workers, scheduling, policies, telemetry, recovery, and governance, while pluggable runtimes execute the actual work.

> **Using Orchicon, rather than building it?** See [`USERGUIDE.md`](./USERGUIDE.md) — installation, first run, and a screen-by-screen guide to both the web GUI and the terminal client. **This document** covers how Orchicon is built: architecture, the data model, the Ask Orchicon permission model, operator setup, development, deployment and troubleshooting.

---

## Table of Contents

1. [Project Overview](#project-overview)
2. [Technologies Used](#technologies-used)
3. [Overall Architecture](#overall-architecture)
4. [Project Structure](#project-structure)
5. [Ask Orchicon & Permissions](#ask-orchicon--permissions)
6. [Operator Setup (Adapters)](#operator-setup-adapters)
7. [Development Guide](#development-guide)
8. [Deployment](#deployment)
9. [Environment Variables Reference](#environment-variables-reference)
10. [Log Management (Rotating Serve Logs)](#log-management-rotating-serve-logs)
11. [Container Image Hygiene](#container-image-hygiene)
12. [Troubleshooting](#troubleshooting)
13. [Contributing](#contributing)
14. [License](#license)

---

## Project Overview

Orchicon is an open-core platform for orchestrating autonomous AI agents. It provides a **control plane** (single Go binary) that manages the full lifecycle of AI work: defining workers (agent personas with permissions and budgets), organizing work into projects and work-item DAGs, scheduling tasks to available runtime adapters, monitoring execution with OpenTelemetry, enforcing governance policies via OPA/Rego, and recovering from failures with a built-in workflow engine.

The frontend is a TypeScript/React SPA with a visual React Flow workflow editor, real-time execution streaming, and native telemetry panes that read Tempo + Loki + VictoriaMetrics through the plane's authenticated Connect client. (A Grafana UI embedding and its `/grafana` reverse proxy were REMOVED — see the auth-bypass note in the telemetry section.) The plane and its services — PostgreSQL, NATS JetStream, the OTel collector and the
telemetry backends — are **host processes** of your user, one set per instance; the plane itself is
`orchicon serve` (§One shape).

> **Orchicon orchestrates. Runtimes execute.**

---

## Technologies Used

### Backend (Control Plane)

| Technology | Version | Purpose |
|---|---|---|
| Go | 1.26.4 | Control plane language |
| connectrpc.com/connect | v1.20.0 | RPC framework (gRPC + REST + streaming from one Protobuf schema) |
| github.com/jackc/pgx/v5 | latest | PostgreSQL driver (pool, transactions, prepared statements) |
| github.com/nats-io/nats.go | latest | NATS JetStream client (event bus) |
| github.com/open-policy-agent/opa | latest | Open Policy Agent v1 (Rego policy engine) |
| go.opentelemetry.io/otel | latest | OpenTelemetry SDK (traces, metrics, logs) |
| go.opentelemetry.io/otel/exporters/otlp/... | latest | OTLP gRPC exporters |
| github.com/coreos/go-oidc/v3 | latest | OIDC relying-party verification (BYO IdP) |
| github.com/zitadel/oidc/v3 | v3.49.2 | Embedded OpenID Provider (`internal/auth/op`, Apache-2.0) |
| github.com/oklog/ulid/v2 | latest | ULID generation for IDs |
| github.com/aws/aws-sdk-go-v2 | latest | AWS SDK v2 (S3 blob store) |
| github.com/lestrrat-go/jwx/v3 | latest | JWT signing/verification |
| google.golang.org/protobuf | latest | Protobuf runtime |
| google.golang.org/grpc | latest | gRPC (used for OTel exporters) |

### Frontend (SPA)

| Technology | Version | Purpose |
|---|---|---|
| TypeScript | 5.7.3 | Frontend language |
| React | 18.3.1 | UI framework |
| Vite | 6.1.0 | Build tool / dev server |
| @connectrpc/connect-web | 1.4.0 | Connect-ES web transport (gRPC-Web) |
| @bufbuild/protobuf | 1.10.0 | Protobuf runtime (TypeScript) |
| @tanstack/react-query | 5.66.0 | Server state management |
| @tanstack/react-router | 1.114.0 | File-based type-safe routing |
| reactflow | 11.11.4 | DAG/node editor for workflow canvas |
| tailwindcss | 3.4.17 | Utility-first CSS framework |
| zustand | 5.0.3 | Lightweight UI-only state management |
| zod | 4.4.3 | Schema validation |
| react-markdown + remark-gfm | latest | Markdown rendering |
| lucide-react | 0.475.0 | Icon library |
| shadcn/ui (Radix primitives) | latest | UI component primitives |
| yaml | 2.9.0 | YAML serialization for workflows |

### Infrastructure & Services

| Service | Technology | Purpose |
|---|---|---|
| Database | PostgreSQL 16 (Alpine) | Primary data store |
| Message Broker | NATS 2.10 (JetStream) | Event bus, at-least-once delivery |
| Observability | Native telemetry panes (Tempo + Loki + VictoriaMetrics) | Traces, metrics, logs — read by the plane's own query client |
| Trace Backend | Grafana Tempo 2.7 | Local-disk trace storage (OTLP ingest) |
| Log Backend | Grafana Loki 3.4 | Log aggregation (OTLP ingest, filesystem storage) |
| Metric Backend | VictoriaMetrics | PromQL-compatible metrics (remote-write ingest) |
| OTel Collector | otel-contrib 0.119 | Pipeline fan-out: traces → Tempo, logs → Loki, metrics → VM |
| Object Storage | Local filesystem or S3 | Blob store abstraction |
| Policy Engine | OPA v1 (Rego) | Governance policy evaluation |
| Runtime Adapter | **Built-in native engine (default)**, plus external adapters (OpenCode, …) | Sessions run inside the control plane by default, so **no adapter CLI is required**. External adapters are pluggable over gRPC and mounted from the operator's host install when a run asks for one — never bundled |
| Deployment | Host processes (`orchicon install`) | One shape: the plane (`orchicon serve`) and its services (postgres, nats, tempo, loki, VictoriaMetrics, the OTel collector) are HOST processes the supervisor owns; a container exists only as a per-project **workflow runtime container** |

---

## Overall Architecture

### System Topology

```mermaid
graph TB
    subgraph "Control Plane (Go Binary)"
        HTTP[HTTP Server :8080]
        GRPC[gRPC Server :9090]
        Connect[Connect-ES Handlers]
        Auth[Auth Middleware<br/>OIDC / API Keys / RBAC]
        Tenant[Tenant Resolution]
        Reconcilers[Reconciler Manager<br/>Task / Workflow / Recovery / ScheduledRun / Sequence / RecurringFire]
        OutboxRelay[Outbox Relay]
        WebhookDispatch[Webhook Dispatcher]
        Policy[OPA Policy Engine]
        RecoveryEngine[Recovery Engine]
        AdapterBridge[Adapter Bridges<br/>native engine + external adapters]
        AIGateway[AI Gateway<br/>Model / MCP Discovery]
        Telemetry[OpenTelemetry Setup<br/>Tracer / Meter / Logger]
        BlobStore[BlobStore<br/>Local / S3]
    end

    subgraph "Data Layer"
        PG[(PostgreSQL 16<br/>+ RLS)]
        NATS[(NATS JetStream)]
        Tempo[(Tempo<br/>traces)]
        Loki[(Loki<br/>logs)]
        VM[(VictoriaMetrics<br/>metrics)]
    end

    subgraph "Observability Stack"
        OTel[OTel Collector]
        QueryTier[Plane telemetry query client]
    end

    subgraph "Runtime"
        RuntimeDaemon[orchicon runtime-daemon<br/>host · owns Docker socket]
        RuntimeContainer[orchicon-runtime-&lt;runID&gt;<br/>per active workflow run]
        NativeEngine[orchicon native engine<br/>in-process · default]
        OpenCode[OpenCode CLI<br/>optional · inside runtime container]
        FutureRuntime[Future Runtimes<br/>gRPC Sidecar]
    end

    subgraph "Frontend (Browser)"
        SPA[React SPA :5173<br/>Vite / TanStack Router]
        ReactFlow[React Flow<br/>Workflow Editor]
        TelemetryPage[Telemetry page]
    end

    HTTP --> Connect
    GRPC --> Connect
    Connect --> Auth
    Auth --> Tenant
    Tenant --> Reconcilers
    Reconcilers --> PG
    Reconcilers --> OutboxRelay
    Reconcilers --> AdapterBridge
    AdapterBridge --> NativeEngine
    AdapterBridge --> OpenCode
    OutboxRelay --> NATS
    NATS --> WebhookDispatch
    WebhookDispatch --> HTTP
    AdapterBridge --> RuntimeDaemon
    RuntimeDaemon --> RuntimeContainer
    RuntimeContainer --> OpenCode
    AdapterBridge -.-> FutureRuntime
    AIGateway -.-> OpenCode
    Connect --> Policy
    Connect --> RecoveryEngine
    Telemetry --> OTel
    OTel --> Tempo
    OTel --> Loki
    OTel --> VM
    QueryTier --> Tempo
    QueryTier --> Loki
    QueryTier --> VM
    QueryTier -.-> TelemetryPage
    SPA -.-> HTTP
    ReactFlow --> SPA
```

### Data Flow

```mermaid
sequenceDiagram
    participant U as User / UI
    participant API as Connect API
    participant DB as PostgreSQL
    participant O as Outbox
    participant N as NATS
    participant R as Reconciler
    participant A as Adapter Bridge
    participant RT as Runtime (OpenCode)

    U->>API: CreateWorkItem
    API->>DB: INSERT work_item (tx)
    API->>DB: INSERT outbox event (tx)
    DB-->>API: commit
    API-->>U: 200 OK

    O->>DB: Poll unpublished outbox rows
    DB-->>O: New event
    O->>N: Publish to JetStream
    N-->>O: Ack

    Note over R: TaskReconciler scan pass
    R->>DB: SELECT ready work_items
    DB-->>R: Ready tasks
    R->>R: Dependency resolution
    R->>R: Worker selection (health, LRU)
    R->>A: Dispatch execution
    A->>RT: Dispatch into workflow runtime container (orchicon runtime-daemon)
    RT->>RT: orchicon runtime-supervisor runs opencode CLI
    RT-->>A: JSON telemetry events (stdout)
    A->>DB: INSERT execution records
    A->>N: Publish execution events
    RT-->>A: Exit
    A->>R: Execution callbacks (complete/fail)
    R->>DB: UPDATE work_item status
    R->>DB: INSERT outbox event
```

### Key Architectural Patterns

1. **Kubernetes-style Reconcilers** — Six reconcilers (Task, Workflow, Recovery, ScheduledRun, Sequence, RecurringFire) run in a shared manager with per-kind PostgreSQL advisory locks for leader election. Each has a work queue with exponential backoff and a scan pass for discovering work. The work-queue `dequeue` is bounded to one rotation pass (a single not-ready key returns `ok=false` instead of busy-looping — a field incident pinned a core at ~150% CPU and froze the reconciler), and the workflow DAG-progression loop is capped (`maxDAGPasses`) so a pathological run can never wedge a reconcile goroutine — a capped pass now `break`s and commits its accumulated progress rather than erroring, so a step's staged recovery (`recovering` transition + pending `TriggerOnFailure`) isn't silently rolled back and lost. A step-dispatch failure that can't be resolved (e.g. a missing/corrupted worker-version lookup) fails that **step** rather than erroring the whole pass, so completed upstream steps are not rolled back with it.

2. **Transactional Outbox** — Every mutation writes an outbox row in the same database transaction as the state change. A background relay polls unpublished rows every 500ms and publishes to NATS JetStream for at-least-once delivery.

3. **Single Binary** — The Go binary embeds the supervised services' runtime configs (`deploy/configs/` — Tempo/Loki/OTel-collector, with `@DATA_DIR@` and `@…_PORT@` placeholders the supervisor substitutes), SQL migrations, and the built frontend SPA via `go:embed`. No external dependencies at runtime beyond the engine a workflow's runtime container needs. The plane and its services are host processes: `orchicon install` starts them, `orchicon serve` runs the plane.

4. **Non-blocking OTel** — The OpenTelemetry pipeline uses `grpc.NewClient` (non-blocking dial), so the control plane boots in <2 seconds even when the OTel collector is not yet healthy.

5. **Connect-ES** — Single Protobuf schema generates both Go server and TypeScript client code. Supports unary RPC, server-streaming, and client-streaming over the same interface.

6. **RLS-backed Tenant Isolation** — Every tenant-scoped table has a PostgreSQL Row-Level Security policy as a backstop. The data-access layer also injects `app.tenant_id` via session variables.

7. **Adapter Bridge Pattern** — Runtimes are pluggable gRPC sidecars. The built-in adapter drives the OpenCode CLI — locally as a subprocess (headless `orchicon serve`) or, for workflow-run executions, inside the per-workflow runtime container via `orchicon runtime-daemon` — parsing its JSON telemetry output. Future runtimes implement the `orchicon.adapter.v1` gRPC contract.

8. **Worker Sandboxing (defense-in-depth — NOT containment in local mode)** — Every worker execution is fenced by three layers, all applied to **every** worker automatically and enforced even under `--auto`. None of the three is a containment boundary — the OS-guard bullet below states what that means in each mode:
    - **opencode permission deny rules** (`permissionRules()` in `internal/opencode/config.go`) injected via `OPENCODE_CONFIG_CONTENT`. `external_directory` is `deny` by default with a **single precise carve-out**: `/tmp/orchicon/**` is `allow`, so workers can use `/tmp/orchicon` as a scratch directory (screenshots, logs, downloaded artifacts) but every other path outside the project's `--dir` is blocked — the carve-out deliberately does not match the supervisor socket, the execution-guard shims, or the `/tmp/opencode-data-*` dirs that hold the seeded model auth.json copies. An extensive `bash` deny list blocks `rm`/`sudo`/`dd`/`mkfs*`/`fdisk`/`parted`/`shred`/`wipefs`/LVM tools, root-wide `chmod -R`/`chown -R`, `/dev/sd*` redirection, shell-construct smuggling variants (`(rm -rf /) &`, `{ rm -rf /; }`, chained `;`/`&&`/`&`/`|`), and download-and-execute. No catch-all `*` allow rule is emitted. There are now **two permission profiles**, selected by `ConfigOptions.PermissionProfile` (the zero value `""` means **worker**): the **worker** profile above, carried byte-identically by every dispatched execution and by the shared worker serve, and an **interactive** profile carried by the Ask Orchicon serve (`NewAskHostServe` — its own `opencode serve`, because the permission config is per-process) — `external_directory` **allowed** (an interactive session reaches the operator's own filesystem; the tool-layer boundary and the consent layer decide scope and action), writes and commands raising opencode's own `ask` (which is what makes the `permission.asked` events we relay real asks rather than an artifact of deny-by-default; the ask's detail now rides `scheduler.SessionEvent.Detail` to the consent layer), and the never-allow class still hard-denied. The interactive profile deliberately does **not** inherit the composite-tools `read`/`grep` deny — that exists to force workers onto `batch_read`/`batch_grep` and is worker-only. The never-allow class itself is declared once in `internal/neverallow` and consumed by BOTH the config builder and the OS-level execution guard (`internal/guard`, which renders its shim set and its `case` arm from it), so the two layers cannot drift apart.
    - **OS-level execution guard** (`internal/guard/guard.go`) — shims dangerous binaries (`rm`, `sudo`, `dd`, `mkfs*`, `fdisk`, `parted`, `shred`, `wipefs`, LVM, `chmod`, `chown`, `mv`, `cp`, `ln`) ahead of the worker's PATH. Any process the worker spawns — including a python TUI, `os.system`, or `subprocess.run` issuing `rm -rf /` — resolves the command through the shim and is refused when it targets `/`, `~`, `$HOME`, `/home`, or any path outside the project directory. This closes the subprocess hole that opencode's rules cannot see (a destructive command issued inside a python TUI only ever looks like `python tui.py` to opencode). This is defense-in-depth, not containment: a worker that resolves the real binary by absolute path or writes its own tool still escapes. In **runtime** mode the containment layer for those cases is the workflow runtime container (§Workflow Runtime Containers) — every execution runs inside a short-lived, root-free container, so even a fully compromised worker cannot touch the host. In **local** mode there is no such layer: the worker *is* a host process with the user's own filesystem access, and the two layers above are all that stand between it and the host. If isolation matters, enable **runtime containers for the project** (project **Execution mode** → `runtime`); the UI states this consequence where the mode is chosen.
    - **Worker prompt context** — every canned worker's AGENTS.md carries a "Safety rules" block (see `internal/db/seed_workers.go`) forbidding destructive commands, destructive "security testing", and scope creep. Review/QA workers additionally run the **safety lint** — Semgrep (a cross-platform Python CLI, works on Linux/macOS/Windows) with Orchicon's destructive-command ruleset — by running `semgrep scan --config .orchicon/semgrep_orchicon.yml --error .` from the project root. The ruleset and a `.semgrepignore` are written into every project by the control plane (`internal/opencode/lint.go`).

### Domain Model

```mermaid
erDiagram
    Tenant ||--o{ Project : has
    Project ||--o{ WorkItem : contains
    Project ||--o{ Worker : defines
    Project ||--o{ Workflow : orchestrates
    WorkItem ||--o{ WorkItem : depends_on
    WorkItem ||--o{ WorkerExecution : triggers
    Worker ||--o{ WorkerExecution : assigned_to
    Workflow ||--o{ WorkflowVersion : versions
    WorkflowVersion ||--o{ WorkflowRun : runs
    WorkflowRun ||--o{ WorkflowStepRun : steps
    WorkerExecution ||--o{ WorkflowStepRun : produces
    WorkerExecution ||--o{ RecoveryExecution : triggers_on_failure
    Project ||--o{ Policy : governed_by
    Worker ||--o{ Policy : assessed_against

    Tenant {
        string id PK "ULID"
        string name
    }
    Project {
        string id PK "ULID"
        string tenant_id
        string name
        string slug
        string status
        json goals
    }
    WorkItem {
        string id PK "ULID"
        string tenant_id
        string project_id
        string kind "Epic|Feature|Task|Subtask"
        string status "pending|ready|assigned|running|checkpointing|succeeded|failed|cancelled|recovering|scheduled|recurring|blocked"
        string assigned_worker_ref
        json recurring_schedule "NULL or {frequency, interval, days[], start_date, start_time}"
        timestamp next_run_at "computed next occurrence of a recurring item"
    }
    Worker {
        string id PK "ULID"
        string tenant_id
        string project_id
        string status "draft|published|deprecated|retired"
        json model_ref
        json budget_overrides
    }
    WorkerExecution {
        string id PK "ULID"
        string tenant_id
        string work_item_id
        string worker_id
        string status "pending|dispatching|running|success|failure|cancelled"
        json prompt_context
    }
    Workflow {
        string id PK "ULID"
        string tenant_id
        string project_id
        string type "one_shot|template"
    }
    WorkflowRun {
        string id PK "ULID"
        string workflow_version_id
        string status "pending|running|completed|failed"
        string work_item_id
    }
    Policy {
        string id PK "ULID"
        string tenant_id
        string project_id
        string rego_module
    }
```

---

## Project Structure

```
Orchicon/
├── assets.go                    # go:embed: container configs, migrations, frontend
├── buf.gen.yaml                 # Buf codegen config (Go + TypeScript)
├── buf.yaml                     # Buf lint config
├── ARCHITECTURE.md              # ← This file: architecture, development, deployment, ops
├── USERGUIDE.md                 # Operator's guide: install + every screen in the GUI and TUI
├── LICENSE                      # Orchicon Community License (OCL-1.0), source-available
├── LICENSING.md                 # plain-language licensing guide
├── COMMERCIAL-LICENSE.md        # commercial agreement framework (draft)
├── Makefile                     # All targets: build, test, gen, instance-*, ci
├── opencode.jsonc               # Opencode tool configuration
├── README.md                    # Project introduction & quick start
├── wrangler.toml                # Cloudflare Pages project config
│
├── cmd/
│   └── orchicon/                # Go binary entry point
│       ├── main.go              # Subcommand dispatch (serve, host-services, runtime-*, db, version, etc.)
│       ├── host_services.go     # Host services supervisor (postgres, nats, telemetry backends)
│       ├── install_host.go      # `orchicon install`: the host plane + its host services
│       ├── serve.go             # `orchicon serve` headless control plane
│       ├── serve_state.go       # Detached serve state (PID file, logs)
│       ├── runtime.go           # `runtime-daemon` / `runtime-supervisor` / `runtime-client`
│       ├── procattr_unix.go     # Unix process attributes for background fork
│       └── procattr_windows.go  # Windows process attributes
│
├── deploy/
│   └── runtime/                 # Workflow runtime container image (toolchain base + :gui variant)
│       ├── Dockerfile           #   base image (baked toolchain, no-root model)
│       └── Dockerfile.gui       #   :gui variant (headless GUI libs) + custom-image template
│
├── internal/
│   ├── adapter/                 # RuntimeAdapterService (list adapters, capabilities)
│   ├── aigateway/               # AI Gateway: model/MCP discovery, usage recording
│   ├── api/                     # Connect handler mounting
│   ├── auth/                    # OIDC, API keys, JWT tokens, identity resolution
│   ├── blobstore/               # Blob abstraction: local filesystem + S3
│   ├── config/                  # Environment-driven configuration
│   ├── db/                      # Data-access layer (pgx + tenant scoping)
│   ├── domain/                  # Core domain types, constants, lifecycle states
│   ├── eventbus/                # NATS JetStream publisher + subscriber
│   ├── execution/               # ExecutionService handler
│   ├── middleware/              # Auth + tenant resolution middleware
│   ├── migrate/                 # In-binary SQL migration runner
│   ├── opencode/                # OpenCode CLI adapter bridge + stall detection
│   ├── guard/                   # OS-level execution guard shim (leaf package)
│   ├── runtime/                 # Workflow runtime containers: daemon client, in-container agent, lifecycle, image build
│   ├── runtimeimage/            # RuntimeImageService: image spec CRUD + build orchestration
│   ├── outbox/                  # Outbox event types + background relay
│   ├── policy/                  # OPA/Rego policy engine + PolicyService
│   ├── project/                 # ProjectService + validation
│   ├── rbac/                    # RBAC Connect interceptor
│   ├── reconciler/              # Reconciler framework (work queue, leader election)
│   ├── recovery/                # Recovery engine + RecoveryService
│   ├── scheduler/               # TaskReconciler, WorkflowReconciler, ScheduledRunReconciler, SequenceReconciler, RecurringFireReconciler
│   ├── server/                  # Composition root (wires all dependencies)
│   ├── telemetry/               # OTel setup, telemetry-backend query client, telemetry service
│   ├── tenant/                  # Tenant context plumbing
│   ├── version/                 # Build-time version metadata
│   ├── webhook/                 # Webhook dispatcher + WebhookService
│   ├── worker/                  # WorkerService + validation
│   ├── workflow/                # WorkflowService + validation
│   └── workitem/                # WorkItemService + validation
│
├── proto/
│   └── orchicon/
│       ├── adapter/v1/          # Adapter gRPC sidecar contract
│       │   └── adapter.proto
│       └── api/v1/              # Public API protobuf schema (12 services)
│           ├── project{,_service}.proto
│           ├── worker{,_service}.proto
│           ├── work_item{,_service}.proto
│           ├── workflow{,_service}.proto
│           ├── execution{,_service}.proto
│           ├── policy{,_service}.proto
│           ├── recovery{,_service}.proto
│           ├── telemetry{,_service}.proto
│           ├── auth{,_service}.proto
│           ├── ai_gateway{,_service}.proto
│           ├── adapter{,_service}.proto
│           └── webhook_service.proto
│
├── api/gen/go/                  # Generated Go code from protobuf
│
├── db/
│   ├── atlas.hcl                # Atlas migration config
│   ├── schema.hcl               # Declarative schema source of truth (21 tables)
│   └── migrations/              # 30 versioned SQL migration files (forward-only)
│       ├── 20260712192105_initial_schema.sql
│       └── ... (30 total)
│
├── deploy/
│   └── container/
│       ├── .dockerignore                 # Build-context excludes
│       └── configs/                      # Embedded runtime configs (@DATA_DIR@ placeholders):
│           ├── tempo.yaml                #   Tempo (OTLP ingest on 14317/14318)
│           ├── loki.yaml                 #   Loki (gRPC on 9096)
│           └── otel-collector.yaml       #   Collector fan-out to localhost backends
│                                          #   (grafana.ini + grafana-provisioning/ REMOVED with Grafana)
│
├── frontend/
│   ├── index.html                # Vite entry HTML
│   ├── package.json              # All npm dependencies
│   ├── vite.config.ts            # Vite config (proxy, plugins, aliases)
│   ├── tailwind.config.js        # Tailwind CSS config
│   ├── tsconfig.json             # TypeScript config
│   └── src/
│       ├── main.tsx              # React entry: providers + router
│       ├── router.tsx            # TanStack Router setup
│       ├── routeTree.gen.ts      # Auto-generated route tree
│       ├── index.css             # Global styles + 20 themes (Tailwind + CSS vars)
│       ├── auth/                 # AuthProvider, session management
│       ├── api/                  # Connect-ES clients, hooks, streaming
│       │   ├── clients.ts        # 12 generated service clients
│       │   ├── useStream.ts      # Generic server-stream hook
│       │   ├── projects.ts       # Project hooks (useListProjects, etc.)
│       │   └── ...               # One module per service
│       ├── components/           # Shared components
│       │   ├── app-shell.tsx     # Sidebar + topbar + content layout
│       │   ├── theme-provider.tsx # Theme application
│       │   ├── markdown.tsx      # Reusable Markdown renderer
│       │   ├── workflow-editor/  # React Flow editor components
│       │   │   ├── StepNode.tsx
│       │   │   ├── DeletableEdge.tsx
│       │   │   ├── Palette.tsx
│       │   │   ├── PropertiesPanel.tsx
│       │   │   ├── CodeView.tsx
│       │   │   ├── EditLockBanner.tsx
│       │   │   ├── stepKinds.ts
│       │   │   ├── canvas.ts
│       │   │   └── workflowYaml.ts
│       │   ├── executions/       # Execution detail components
│       │   └── ui/               # shadcn/ui primitives
│       └── routes/               # File-based TanStack Router pages
│           ├── __root.tsx        # Root layout
│           ├── index.tsx         # Dashboard (/)
│           ├── login.tsx         # Login page
│           ├── projects{,_.new,_.$id}.tsx
│           ├── work-items{,_.new,_.$id,_.graph}.tsx
│           ├── schedules.tsx     # Upcoming/History view of scheduled work items
│           ├── workers{,_.new,_.$id}.tsx
│           ├── workflows{,_.new,_.$id,_.$id_.runs.$runId}.tsx
│           ├── policies{,_.new,_.$id}.tsx
│           ├── runtime-images{,_.new,_.$id}.tsx
│           ├── recovery{,_.$id}.tsx
│           ├── executions{,_.$id}.tsx
│           ├── telemetry.tsx
│           ├── adapters.tsx
│           ├── webhooks.tsx
│           ├── settings.tsx
│           ├── settings.ts
│           └── admin.tsx
│
├── scripts/
│   ├── install.sh               # Linux/macOS one-liner installer
│   ├── install.ps1              # Windows PowerShell installer (provisions WSL2, runs the stack inside it)
│   ├── install-local.sh         # Build & install from local source to ~/.local/bin
│   ├── instance-ports.sh       # Per-instance ports + DSN for the inner loop (the shell port table)
│   ├── orchicon.sh              # Host-resident plane: start/stop/restart/status/logs/rebuild (dev|prod)
│   ├── build-site.sh            # Cloudflare Pages build step
│   ├── check-rls.sh             # RLS CI gate (tenant isolation verification)
│   └── hf-latest-models.sh      # Hugging Face model fetcher utility
│
├── site/                        # Landing page (orchicon.dev)
│   ├── index.html               # Static HTML landing page
│   ├── style.css                # Landing page styles
│   ├── install                  # Gitignored build artifact (copy of scripts/install.sh)
│   └── install.ps1              # Gitignored build artifact
│
└── .github/
    ├── CODEOWNERS               # @beardedparrott owns everything
    └── workflows/
        ├── release.sh           # Cut a release deliberately (tag + dispatch release.yml)
        └── release.yml          # Builds binaries for 5 platforms, creates GitHub Release
```

### Where to Find Key Things

| Need | Location |
|---|---|
| **Control plane entry point** | `cmd/orchicon/main.go` |
| **Composition root** (wires all deps) | `internal/server/server.go` |
| **Protobuf API schema** | `proto/orchicon/api/v1/` |
| **API service implementations** | `internal/{project,workflow,worker,workitem,policy,recovery,execution,auth,...}/service.go` |
| **Data-access layer** (SQL queries) | `internal/db/` |
| **Database migrations** | `db/migrations/` |
| **Declarative DB schema** (Atlas HCL) | `db/schema.hcl` |
| **Reconciler framework** | `internal/reconciler/` |
| **Task dispatch logic** | `internal/scheduler/reconciler.go` |
| **Workflow step DAG progression** | `internal/scheduler/workflow_reconciler.go` |
| **Recurring schedules fire loop** | `internal/scheduler/recurring_fire_reconciler.go` (due scan + fire + `next_run_at` advance) |
| **Recovery engine** | `internal/recovery/engine.go` |
| **Policy engine** (OPA/Rego) | `internal/policy/engine.go` |
| **Auth (OIDC, API keys, JWT)** | `internal/auth/` |
| **Adapter bridge** (OpenCode CLI) | `internal/opencode/` |
| **Runtime image service** (build specs) | `internal/runtimeimage/` |
| **Runtime containers** (daemon/client/agent) | `internal/runtime/` |
| **Event bus** (NATS) | `internal/eventbus/nats.go` |
| **Outbox relay** | `internal/outbox/relay.go` |
| **Telemetry setup** (OTel) | `internal/telemetry/telemetry.go` |
| **Config** (env vars) | `internal/config/config.go` |
| **Host services** (supervisor ownership) | `cmd/orchicon/host_services.go` + `cmd/orchicon/install_host.go` |
| **Frontend entry point** | `frontend/index.html` + `frontend/src/main.tsx` |
| **User guide** (install + every GUI/TUI screen) | `USERGUIDE.md` |
| **Frontend API clients** | `frontend/src/api/clients.ts` |
| **Frontend routes** | `frontend/src/routes/` |
| **Workflow canvas editor** | `frontend/src/components/workflow-editor/` |
| **Landing page** | `site/index.html` |
| **Install scripts** | `scripts/install.sh` (Linux/macOS), `scripts/install.ps1` (Windows → the NATIVE Windows plane: installs `orchicon.exe` and `orch.exe` as user processes, with WSL2 needed only as the substrate for workflow containers) |
| **Plane lifecycle controller** | `scripts/orchicon.sh` — host plane, host services and the dev loop (no instance container) |
| **Instance ports** (per-instance port table) | `scripts/lib/instances.sh` + `scripts/instance-ports.sh` |
| **CI/CD workflows** | `.github/workflows/` |
| **Operator's working notes** | `AGENTS.md`, `UPDATES.md`, `worker.md`, `developer.md`, `CLOUDFLARE_SETUP.md` — the maintainer's own files. **Gitignored and not in the repository**: they describe how this project is built rather than what it does, and nothing in the build, the tests or the runtime reads them from disk. (References to an "AGENTS.md" elsewhere in these docs are the per-worker *prompt field* — a database-backed section of the composed worker prompt — which is a different thing.) |

---

## Ask Orchicon & Permissions

Ask Orchicon is the conversational surface of the platform — a chat that can plan, investigate, and
act on the operator's own machine. It is the one surface where a model runs tools against *your*
filesystem, so its permission model is the most load-bearing part of it.

### The two clients

Both clients drive the **same** server, the same conversations, and the same consent decisions:

| | |
|---|---|
| **GUI** | the `/ask-orchicon` route; composer with the model chip, the stat strip, a **Fullsend** dropdown, and the mode dropdown |
| **TUI** | `bin/orch`, `F1 · Ask Orchicon`; composer with the mode pill and the `FULLSEND` badge, slash commands (`/fullsend`, `/mode`, `/grants`, `/permissions`, `/plane`, `/plane-start`, `/plane-stop`, `/plane-restart`) |

The TUI is also a **plane lifecycle control surface** (`/plane`, `/plane-start`, `/plane-stop`,
`/plane-restart` plus a footer state chip: up / down / drifted / not local). It calls
`internal/planecontrol` **directly** — no API, no lifecycle RPC — which is what lets it START a plane
that is not serving, since `orch` is a separate binary. The web app carries no lifecycle control by
design (a browser cannot spawn a process); see `docs/tui-parity.md`.

A conversation is per-project, carries its own model, and is reachable from either client. Consent
state is server-side, so a decision made in one client settles the card in the other — including a
second tab, another device, or the same page after a reload (see *Card lifecycle* below).

**The composer's hint line is the live key reference**: the TUI advertises the ACTIVE pane's chords on
the row above the input (it changes as you move between panes), so it is the surface to trust for what
a key does where you are. The chords below are the ones readers ask about, and the workflow lifecycle
is listed in full because its keys are otherwise only discoverable from that line:

| Where | Keys |
|---|---|
| **Anywhere** | `ctrl+g` focus the composer · `ctrl+d` diff rail · `enter` send · `alt+enter` newline · `/` command palette |
| **Workflows pane** | `e` edit the flow (steps) · **`V` create the next version** (a draft) · `n` new workflow · `E` rename · `p` publish · `u` deprecate · `C` categorize · `ctrl+x` delete · `space` mark for bulk · `enter` flow view · `r` refresh |
| **In the flow editor** | `↑`/`↓` move between steps · `enter` edit the selected step · `a` add a step · `x` remove a step · `E` rename the workflow · `esc` done |

A version is created as a **draft**, which is additive and reversible — so `V` does not confirm, and
neither does editing a step (editing one on a published version creates the draft for you, since
published versions are immutable). `V` exists because that implicit route was the *only* one, and a
mechanism nothing on the surface mentions is not a feature.

### The three modes

`brainstorm`, `iteration`, and `quick work` are **enforced by the platform**, not suggested in a
prompt: each is a different tool boundary (what the agent may do at all), and the boundary is applied
by the adapter so it holds for the native engine and for opencode alike. The mode is per
conversation and can be changed mid-conversation; the next message carries the new boundary. This is
why the round trip does not depend on the model honouring an instruction.

### What asks, and what never does

- **Reads never ask.** Reading a file or listing a directory cannot change anything, so it is never
  gated. A malformed permission policy does not block reads either — a broken policy must not lock
  the operator out of the file that explains the problem.
- **Writes and executions always ask**, *including inside the conversation's own project directory*.
  The project was pre-approved as a default scope and the operator removed that rung deliberately:
  *"any directory should ask before allowing on write/execute, project or otherwise."* So there is no
  silent project exemption to reason about — the only ways to stop being asked are a session grant or
  an accept entry.

### The precedence chain

Evaluated in this order, first match wins:

```
never-allow binaries  →  deny  →  session grant  →  accept  →  ask
```

- **never-allow binaries** — `sudo`, `dd`, `mkfs*`, `fdisk`, `parted`, `shred`, `wipefs`, LVM
  tooling, `mkswap`. Refused *before* the policy is consulted, so nothing can approve them: not a
  session grant, not an accept entry, not the operator, not Fullsend. They are declared once in
  `internal/neverallow` and consumed by both the opencode config builder and the OS-level execution
  guard, so the two layers cannot drift apart.
- **deny** — the operator's own exclusions. A deny is a **decision**, not a permission request: no
  card is ever raised for it, and a session grant cannot override it. The presets cover the
  credential stores an agent has no business reading (`~/.ssh`, `~/.gnupg`, `~/.aws`,
  `~/.config/gh`, `~/.git-credentials`, `~/.netrc`, `~/.docker/config.json`).
- **session grant** — "never ask again in this directory this session" (see below).
- **accept** — an entry in the policy file meaning "never prompts".
- **ask** — everything else.

The policy file is `~/.local/share/orchicon-<instance>/permission-policy.yaml` (override with
`ORCHICON_PERMISSION_POLICY`). It is read **on every gated decision**, so a hand-edit or a UI change
takes effect on the very next call — no restart, no reload.

### Session grants

Choosing *"Never ask again in &lt;directory&gt; this session"* on a card records a **grant** for that
directory:

- **It covers the subtree.** Granting `/p/proj` covers `/p/proj/internal/...` too. (It was an exact
  string match before, so granting a project root did not cover its packages and the operator got a
  card per directory — precisely the per-command friction that pushes people to approve without
  reading.)
- **Per conversation, in memory, gone on restart.** A grant is a session decision; it is never
  persisted, so a fresh plane asks again.
- **The card names the directory the grant would cover**, and that is the directory whose consent is
  actually missing — not necessarily the command's working directory. If a command's only uncovered
  path is `/tmp/x`, the card says `/tmp`, so the grant it offers is the grant that works.
- `/grants` (TUI) and the **Grants** disclosure (GUI) list the active grants and let you revoke them.

### Fullsend

**Fullsend** waives the permission *prompt* for one conversation. It exists because a gate that cannot
be opened deliberately gets bypassed accidentally: mid-task, approving card after card for the same
work, the operator stops reading them.

- **What it waives:** the ask. A write or an execution that would have raised a card proceeds.
- **What it does NOT waive:** a **deny** entry (that is a decision the policy already made — no card
  is raised for it, so there is nothing to waive) and the **never-allow class** (refused before any
  permission decision is reached). Fullsend does not open `~/.ssh`, and it does not run `sudo`.
- **Scope and lifetime:** one conversation, persisted per conversation in Postgres
  (`ask_orchicon_conversations.fullsend`) so it survives plane restarts while still obeying deny
  entries and never-allow rules (off by default on new conversations). Unlike session grants, which
  remain in memory and clear on restart, Fullsend stays armed until turned off.
- **Toggleable mid-turn**, which is its primary use: nobody arms it before starting; you reach for it
  when you are already being asked too often. It takes effect on the next ask with no restart.
- **Turning it on clears a permission card already on screen**, because that card exists only because
  fullsend was off when the call was raised. A pending *question* is not cleared — a question's answer
  is the operator's own words, which the mode cannot supply.
- **Changes are audited** (`conversation.fullsend_changed`): this is the one setting whose purpose is
  to make a decision not happen, so *who opened the gate, and when* has to be reconstructible.
- **No pending form.** Fullsend applies to an open conversation; it cannot be armed for a conversation
  you have not opened.

TUI: `/fullsend` (toggles for the open conversation, and the composer shows a `FULLSEND` badge while
it is on). GUI: the **Fullsend** dropdown, immediately left of the mode dropdown.

### Card lifecycle

A card is how the turn asks, and it behaves the same in both clients:

- **It appears at the bottom of the conversation**, sectioned off with a border, and the **turn
  blocks** until it is answered. `ask_user` is genuinely blocking: the question is a pause, not a
  notification, and the operator's answer is returned as the tool result so the model resumes holding
  what they actually said.
- **A permission card offers three choices** — *Allow once*, *Never ask again in &lt;directory&gt; this
  session*, *Deny* — and a card whose target the deny list already excludes disables the session row
  (naming the entry) rather than offering a grant the policy will refuse.
- **A question card offers the model's options** plus *Other* for the operator's own words.
- **A settled card becomes a one-line record**, not a card: an answered question reads
  `You answered "<question>" — <answer>`. A card means a decision still to be made; once made it is
  history, and a full tinted block per past grant buries the live turn under its own audit trail.
- **A decision settles the card in EVERY client.** The collector writes each decision into the turn's
  ledger as a record keyed by the ask id, and the ledger is persisted with the message — so the
  transcript *is* the server's answer to "what happened to this ask", readable by any client at any
  time. The live stream event is published too, for the clients watching at that moment; the durable
  record is what makes a second tab or a reload agree.
- **A timeout is a denial, and the model is told so** — labelled as expired rather than as a refusal,
  because the operator did not refuse and the same call will ask again if retried. A malformed policy
  is reported as a policy problem, never as an operator denial.

### What a shell command's consent covers

A bash ask judges **the paths the command names**, not only its working directory — so a session grant
on `/p/proj` covers commands *run* there, while a command that touches `/etc/x` still raises a card of
its own. The extraction is deliberately modest, and honest about it:

- literal absolute paths (`/etc/x`, `--flag=/etc/x`) and `~/` paths in the command text;
- **quoted spans must look like paths** (two segments or a home prefix, no trailing slash), because a
  quoted token is usually a program or a regex — an awk program's `/^func` is not a filesystem path,
  and reading it as one produced a grant key of `/` that no grant could ever cover;
- a token containing a regex/glob metacharacter or a `$` expansion is not treated as a path;
- **heredoc bodies are skipped** (they are file content that is about to be written, not arguments),
  while a heredoc's redirect target is still judged;
- device sinks (`/dev/null`, `/dev/stdout`, …) and read-only process introspection (`/proc/self/status`,
  `/proc/&lt;pid&gt;/exe`) are not consent targets. The lists are explicit, never prefix matches: `rm -rf
  /dev/sda`, `dd of=/dev/nvme0n1`, `> /proc/sys/kernel/panic` and `> /proc/&lt;pid&gt;/mem` are all still
  judged.

A path the command *computes* (`$(cat cfg)`, a variable, a script's own logic) is invisible to this,
and the OS-level guard is what stands behind it.

**A KNOWN GAP, stated rather than glossed: a `$HOME`-spelled path is not extracted.** Only a literal
absolute path and a `~/…` path are recognised, so a command that names the same location with the
`$HOME` (or `${HOME}`) spelling is **not judged at all** — measured rather than assumed:
`echo x > ~/.config/app/conf` yields the absolute path, while the same command written with `$HOME`
yields nothing. Expansions are skipped deliberately, because a `$` token is usually a shell variable
or `$1` and reading one as a path is how invented targets came out of awk programs; that rule is what
costs this spelling. The practical consequence is narrow but real: the shimmed binaries are still
caught, and the `~/` spelling a person actually writes (as in a redirect to a credential file) is
refused, but the same target spelled with `$HOME` in a redirect is judged by neither layer — a
redirect is a shell operation, and the binary on the left of it is not one the guard shims.

### Enforcement, not just prompting

The prompt is one layer; the same rules are enforced beneath it, so approving a card is not the only
thing standing between the model and the machine:

- **OS-level execution guard** (`internal/guard`) — replaces the dangerous binaries on `PATH` with a
  shim, for **both** profiles: the one a worker execution runs under (constructed by
  `internal/runtime/agent.go` and `internal/opencode`) and the interactive Ask one. It reads the same
  policy file in both, and honours the conversation's project, session grants, once-targets and
  fullsend in the interactive profile only.
  **The deny list therefore applies to WORKER executions too** — a worker's `rm`/`cp`/`mv`/`chmod`/
  `chown`/`ln` on a path the operator denied is refused, which is the point of an exclusion the
  operator wrote. The never-allow class (`sudo`/`dd`/`mkfs*`) has always applied to both.
  **Fail-closed is the interactive profile only**: a policy file it cannot read refuses the command
  rather than running it unguarded, while a worker keeps the historical "absent policy = no policy"
  rule — so a malformed policy can never break dispatches, only the interactive surface.
- **The deny list is checked first in both layers**, and its MATCHER is spelling-agnostic about home:
  once a path reaches it, `~/.ssh`, `$HOME/.ssh` and the absolute path are the same target. What is
  NOT spelling-agnostic is the extraction that feeds it — see the `$HOME` gap under *What a shell
  command's consent covers* above. That is why this sentence names the matcher rather than claiming
  the coverage: read together they are accurate, and read apart the second one overstates.
- The **never-allow class** is a separate case arm in the shim, so no environment value can reach it.
- **A path that would DESTROY the scope is refused, not asked about** — and no approval can override
  it. `rm -rf /home` from a project, `rm -rf ~`, `rm -rf /`, and a `rm -rf` of any directory that
  *contains* the project (or a granted directory) are refused at both layers, ABOVE fullsend and above
  every allow-set, in the same position as the never-allow class and for the same reason: it is a
  decision, not a permission request. Without this the shim ran all of them once fullsend was on,
  because fullsend waives the sanctioned set by design and an ancestor of the scope is in no set to
  begin with.
  The rule is one sentence — a target is refused when it EQUALS a protected root or CONTAINS one —
  with **two lists**, because the two need different rules. **Machine roots** (`/`, the home
  directory, the plane's own state under `~/.local/share/orchicon` and `~/.orchicon`) refuse equality
  as well: there is no legitimate reason to delete `/` or to re-permission a home directory from
  inside a session. The **work scope** (the project, and each session grant) refuses *containment
  only*, because acting ON the scope root is ordinary work — `chmod -R 755 <project>` and
  `rm -rf <project>/dist` both name it — while destroying the directory that HOLDS the scope takes it
  with it and no amount of consent makes that the intent.
  The declaration lives in `internal/protectedpath` and **both layers read it**, so a consent card and
  the shim cannot disagree about what is protected.
  **Why this is not a deny entry.** A deny list matches PATTERNS against the target, so protecting the
  scope's ancestors that way would mean writing them down by hand — `/home`, `/home/<user>`,
  `/home/<user>/projects`, … — and they differ per machine and change with every project opened. It
  cannot be a pattern even in principle: `rm -rf ~/projects` is catastrophic when the project is
  `~/projects/Orchicon` and perfectly reasonable when it is `~/projects/tmp`, so the danger is a
  property of the *relationship* between the path and the scope, not of the path. That is computable;
  a glob is not.

### What Orchicon never does to the operator's machine

Every destructive operation the platform and its tooling perform is anchored to something we own, and
this is a recorded rule rather than an aspiration — each bullet below is a defect that shipped and was
found by auditing for the shape:

**The shape is: a destructive operation whose TARGET is not anchored to what the program owns, and
whose safety check is answered by the very thing being destroyed.** All four had it:

- **The installer removes only its own state.** `--force-clean` used to `rm -rf data .dev bin` — BARE
  RELATIVE NAMES, and `install.sh` contains no `cd` at all, so they resolved against whatever directory
  the operator ran the install from. From a project root that deleted *that project's* `bin/` and
  `data/`. The Windows installer had the same list (reaching `~/bin`). Both are anchored to
  `${XDG_DATA_HOME:-$HOME/.local/share}/orchicon` now, and `bin` is gone from the list entirely — the
  binary is removed by absolute path instead.
- **The post-run restore preserves the working tree before it resets one.** Restoring a project's
  shared checkout ran `git reset --hard && git clean -fd`, and the only signal it had was "the
  checkout is dirty" — which is exactly what the operator's own uncommitted work looks like. A run
  that executes in place could therefore destroy their edits. It now `git stash push -u` FIRST, so
  everything is recoverable from `git stash list`, and **if the stash cannot be made the restore does
  not run** — tidying a checkout is never worth discarding work.
- **`make clean-docker` prunes only Orchicon's containers.** It ran host-wide
  `docker container prune` and `docker volume prune`, which on a machine with any other Docker work
  removed *theirs* — and Orchicon's own data is a bind mount, so it owned none of what it deleted.
  Containers are now filtered by our `orchicon-instance` label, and the volume prune is gone: there is
  no filter that makes an anonymous volume ours, so an operator who wants that runs it themselves.
- **Tests never name a real path or device as an operand.** A test that EXECUTES a real binary through
  the real shim does not "fail an assertion" when the shim allows it — it runs the binary. That makes
  such a test FAIL-OPEN whenever its safety depends on the verdict of the very mechanism it is
  checking: correct for exactly as long as the shim agrees with the assertion, and destructive the
  moment it does not, for any reason and in any environment. The suite therefore names only targets it
  owns — `t.TempDir()` for every absolute case, `cmd.Dir` for the relative ones (`..`, `../../escape`,
  which still exercise the traversal the shim must refuse), and the never-allow operands too, since the
  class arm refuses on the BINARY NAME regardless of what the arguments say. The rule for anything
  added here: a target a real binary could damage if the guard failed is a target that does not belong
  in a test.

**The build does not depend on the operator's shell profile either** — `atlas` and `buf` each resolve
through a prefer-own-copy-then-PATH rule, so a rebuild works in a bare shell. That was the same class
of fragility from the other direction: the tool was present at `.dev/tools/bin/atlas` and unreachable
because the profile that put it on PATH had been emptied.


### Turn durability

An Ask turn is a long, expensive, non-deterministic thing, so its partial work is preserved rather
than discarded:

- **A turn that dies mid-work keeps its work.** Text *and* reasoning stream as deltas; if the turn
  ends abnormally (a stall, a reply timeout, a provider error, a dropped serve) the deltas are
  folded into the durable record instead of being lost. This is why an interrupted turn leaves both
  the answer so far and the thinking so far, rather than an error bubble over an empty row.
- **A stalled turn says what stalled** and names the model, because a rate-limited or unavailable
  provider looks exactly like a "stuck" model to the operator.
- **Stop** persists the partial reply with the stop notice, rather than throwing the content away.

### Environment overrides

| Variable | Default | Purpose |
|---|---|---|
| `ORCHICON_PERMISSION_POLICY` | *(per-instance data dir)* | The permission policy file to read |
| `ORCHICON_ASK_CONSENT_WAIT` | *unset — no bound* | Optional **leash** on a permission card. Unset (the default), a card waits for the operator **indefinitely**: answering it, stopping the turn or sending a new message is what ends the wait, because an expiry is what took a card away from an operator who stepped away from their keyboard (their rule: "the cards should just wait for the user no matter what"). Set it to a duration to restore the old fail-closed expiry — a timeout is then a **denial**, and the model is told it expired rather than that the operator refused |
| `ORCHICON_GUARD_POLICY` / `_PROJECT` / `_GRANTS` / `_ONCE` / `_FULLSEND` | *(set by the plane)* | The interactive guard shim's per-invocation contract. Set by the Ask path; not operator-set |


---

## Ask turn accounting and stall handling

**Usage rows.** Every Ask turn ends with one usage row keyed by the conversation id, which is what both clients' composer strips read (tokens, cache ratio, cost, context). How the row is written depends on the adapter: opencode-shaped sessions emit `step_finish` parts that the shared collector records (`askorchicon.recordTurnUsage`); the antigravity and claude adapters record their own row from their terminal event through the bridge's usage recorder (`internal/antigravity/ask_mapper.go`, `internal/claude/ask_usage.go`). In both, the row carries the turn's *spend* (tokens, cost) and a separate `ContextTokens` figure for window occupancy. Spend is cumulative across every model request in a tool loop, so occupancy is taken from the **last request** (for claude, the last assistant message's input + cache read + cache write), never from the aggregate. A new adapter whose Ask path emits neither `step_finish` nor its own row shows no stats; the claude adapter was exactly that until v0.7.0.

**Stall handling.** The collector's stall monitor (`internal/askorchicon/stall.go`) trips on total silence (a no-tool window and a with-tool window), a repeated identical tool call, or a tool open past the wedge window. A trip no longer aborts the turn immediately: `sendStallNudge` (`chat_nudge.go`) first sends a **hidden**, non-persisted message into the live session (escalating wording, bounded by `stall_nudge_max` and `stall_nudge_reply_window_seconds`, Ask defaults 2 and 120s), and the turn aborts with the retryable stall error only when the budget is spent or the adapter has no prompt queue. The windows are tenant settings (`stall_no_progress_window_seconds`, `stall_ask_no_tool_window_seconds`, `stall_ask_tool_wedge_seconds`, plus the shared repetition and nudge settings); the `ORCHICON_ASK_*` environment variables still override them. A turn that goes idle straight after a tool call is re-prompted once (`chat_continuation.go`, `ORCHICON_ASK_ENDED_ON_TOOL_CONTINUATIONS`).

## Ops Deck and run control

The Ops Deck is a read model plus controls over workflow runs. `WorkflowService.GetOpsSnapshot` assembles the whole view in one call from batch readers (lanes, step beads, incoming items, attention rows, vitals), scoped to the caller's tenant and project filter, and gated on `workflow:read`; the handler is tested for N+1 queries. `ExecutionService.StreamOpsPulse` is the live half: one tenant-wide stream of coalesced "doing now" pulses (at most one per execution per second), fed by the single broker consumer that every execution stream now shares. The GUI (`/ops-deck`) and the TUI source on the Overview screen both consume the same two RPCs, so they cannot disagree.

Run control is `PauseWorkflowRun` / `ResumeWorkflowRun` plus restart and abort. Pause leaves the run non-terminal and keeps its worktree; the workflow and worktree reconcilers each have an explicit branch that leaves a `paused` run alone, because falling through to the failed/aborted arm would reclaim the branch. Abort marks the work item `failed`, not `cancelled`, because `cancelled` is terminal-non-replayable and triggers branch deletion.

## Operator Setup (Adapters)

The multi-adapter surface (ADR-0003..0010) is configured under **Settings → Adapters**. This is the operator-setup guide for the `orchicon`-kind native adapter and its providers.

### Providers (Settings → Adapters)

Orchicon ships built-in provider profiles and lets you add custom OpenAI-compatible entries:

| Provider | Id | Kind | Token (secret) |
|---|---|---|---|
| Anthropic | `anthropic` | native Messages | `ANTHROPIC_API_KEY` |
| OpenAI | `openai` | Chat Completions | `OPENAI_API_KEY` |
| OpenRouter | `openrouter` | Chat Completions | `OPENROUTER_API_KEY` |
| OpenCode Zen | `opencode` | Chat Completions | `OPENCODE_API_KEY` |
| OpenCode Go | `opencode-go` | Chat Completions | `OPENCODE_API_KEY` |
| CommandCode | `commandcode` | dual-transport | `COMMANDCODE_API_KEY` |
| Ollama | `ollama` | compat + native metadata | none (local server) |

- **The `anthropic` row above also backs the `claude` adapter kind.** For the native `orchicon` kind it is a bearer secret (`ANTHROPIC_API_KEY`). For the **`claude` adapter kind** the credential is instead the operator's own **host claude.ai login** — `~/.claude/.credentials.json`, written by the operator's `claude` sign-in on the host, bind-mounted into the runtime container read-write and **never stored by Orchicon**; an `ANTHROPIC_API_KEY` set on the host (or supplied as a run secret) is the env fallback.

- **Model ids are LIVE only** (probe-or-nothing, ADR-0010): the Settings eyeball lists only the ids the endpoint's `/models` (or `/v1/models`) probe returned, enriched with catalog metadata (context/output/tools/pricing). A failed probe shows the **degraded/amber** state with **zero** rows and a diagnosable log line (`sourcing: probe <url> → HTTP <code>` / `unreachable`) — never a synthesized list.
- **Custom OpenAI-compatible providers** (e.g. a llama-server gateway): the base URL **must include the version root** (`…/v1`); in container mode a loopback `localhost` base is rewritten to the host gateway (plane-aware; host **and** port preserved); auth-mode is `none` or `token`.
- **Tokens / secrets**: Settings → Adapters → a provider → add the token. It is stored in the tenant **secrets store** (AES-256-GCM at rest) under the provider's canonical env name (`ANTHROPIC_API_KEY`, `CUSTOM_<REF>_API_KEY`, …). Secret-first, env-fallback; a token rotation invalidates the probe cache (the cache key folds the bearer hash).
- **Built-in overrides apply to chat at dispatch time** (built-in ⊕ tenant settings): a built-in provider's runtime profile is resolved as the built-in default merged with the tenant's stored overrides (`EffectiveProfile` in the providers service — the SAME mapping the settings views render), so a base-URL override (e.g. ollama **cloud** instead of the local `http://localhost:11434` default) takes effect for worker sessions on the next dispatch, with the registry cache invalidated on every settings mutation. The `OLLAMA_HOST` process env remains a dev/test escape hatch of LOWER precedence than tenant settings. A disabled provider row does not fail the registry (dispatch gates own enabled-ness); a provider with no stored row resolves to the pure built-in default.

### MCP servers (Settings → Adapters → MCP)

The **MCP** tab manages OWNER-SCOPED MCP server definitions (stdio / streamable-http) — a definition belongs to exactly one project or Ask conversation; env/header values are `${SECRET_NAME}` references into the same secrets store, and the curated catalog is one-click add. Resolution is the project-owned ∪ scope-owned union (see [USERGUIDE.md §11.5](USERGUIDE.md#115-mcp-servers-and-skill-files-owner-scoped)); connections are established per session at `Start`, never at control-plane boot.

### Memory

Agent-memory session storage is configured per tenant; the memory tools (`orchicon_memory_*`) persist durable notes to `<projectDir>/.orchicon/memory.db` (scope + persistence toggles under Settings → Adapters). When a store is not configured the memory tools answer with an explicit unavailable error — never a silent no-op.

### Compaction controls

Set under **Settings → Defaults → Execution budget** (per-worker `budget_overrides`): the budget gates (`tokens`, `cost_usd`, `wall_clock_seconds`, `tool_call_count`) and the `compact_max_turns`/`compact_tiers` ladder drive the native engine's context management. **Every gate defaults to NO GATE** (an unset key is no limit; an explicit `0` also disables it) — a ceiling exists only because an operator set one (see [USERGUIDE.md §11.3](USERGUIDE.md#113-settings) for the exact semantics). Compaction only fires on a **LIVE context-hint source** (never guessed context): a model that reports real metadata (Ollama `/api/show` true metadata) or a probed/catalog context window; when no hint exists the picker shows a `WARN` and compaction never guesses the window.

## Development Guide

### Local Development Loop

The fastest local development cycle — stop the dev instance, rebuild the binary, start it again. The instance is a **host** process: no image is built and no container is created (only the workflow runtime images come from a container engine, and those are `make runtime-build`).

```bash
make instance-rebuild instance=dev      # stop dev instance → build bin/orchicon → start dev instance
make instance-rebuild instance=prod     # same for the prod instance
```

The old names still work — `make container-rebuild` prints what it became and delegates to `instance-rebuild`.

`instance-rebuild` **always forces a fresh frontend build** (`force-fe=1`), so a rebuilt instance is guaranteed to reflect the current source — the `fe-build` stamp check that normally skips an unchanged frontend is bypassed. This avoids the trap where a stale `frontend/dist` silently ships the previous UI after a rebuild (the repeated "my frontend fix went invisible" failure): the one-command rebuild is a trustworthy "rebuild dev / rebuild prod and test recent changes" flow.

Or run the individual steps:

```bash
make build                              # bin/orchicon (frontend + container configs embedded)
make instance-down dev           # stop the dev instance
make instance-up dev             # start it again with the new image
```

For a fast Go-only iteration (no frontend change), `make build` alone uses the stamp-checked `fe-build` and skips the frontend rebuild; pass `force-fe=1` (`make build force-fe=1`) to force it.

### Dual-Instance (dev + prod on one host)

Orchicon can run two isolated instances side by side: a **dev** instance (http://localhost:8080) for daily development and a **prod** instance (http://localhost:8091) for the production pipeline. Each is a host plane plus its own host services on its OWN ports, data dir and database — they share no ports, databases, or state, so a restart of one never affects the other. They differ only in the per-instance table (`scripts/lib/instances.sh`, `instanceOrder` in `cmd/orchicon/install_ports.go`); pick one with `instance=dev|prod|test`, and read its ports with `scripts/instance-ports.sh`.

### Infrastructure Binaries (Postgres + NATS)

There is no container image carrying the infrastructure binaries any more, so they
come from the host: **detected if present, otherwise downloaded on first run**
(`cmd/orchicon/binaries.go`, the one resolver for every one of them).

- **Detected** on `PATH` *and* the platform's conventional install locations — for
  PostgreSQL that includes `/usr/lib/postgresql/*/bin` (Debian/Ubuntu put the
  **server** there and only the client tools on `PATH`, so a `PATH`-only probe would
  miss a perfectly good server and download a second one). A **partial** install
  (e.g. `postgres` present, `initdb` missing — the client-only package shape) is
  **rejected with a message naming the missing binaries**, never silently downloaded
  over.
- **Downloaded** when genuinely absent: a pinned, checksum-verified build unpacked
  into `<DataDir>/bin`, **with no root or admin** — the build lands in the instance
  state dir the operator already owns. A **checksum mismatch is a hard failure**; the
  download is deleted and there is no fallback to an unverified binary. Progress is
  streamed and a failure reports *why* with a bounded tail (the same posture as
  `docker pull`).
- **Recorded once** at `<DataDir>/infra-binaries.json`: the resolved absolute paths
  plus the version each binary reports. **Every** service process execs the path in
  that record instead of a bare name, so a downloaded binary is visible to them and
  no component re-derives the answer independently.
- **Version checked** for a *detected* PostgreSQL: a server older than the minimum is
  reported and refused, not attempted. **Minimum supported PostgreSQL: 14.**
- The **telemetry backends** take the same path — Tempo, Loki, VictoriaMetrics and
  the OTel collector are each a **single static Go binary** with no initialisation
  step, so they are detected-else-downloaded exactly like Postgres and NATS. They
  are acquired **only when telemetry is embedded** (`ORCHICON_TELEMETRY=embedded`):
  a `none`/`remote` boot must not fetch ~300 MB of backends it will never start.
- **Flat archives.** The four telemetry publishers put the binary at the archive
  **root** (no top-level directory), unlike the PostgreSQL and NATS tarballs which
  wrap everything in one. The extractor distinguishes the two (`infraArtifact.Nested`)
  and installs each under its **canonical** name, so a member like Loki's
  `loki-linux-amd64` lands as `loki`. Loki's zips carry no exec bit on their members,
  so a download is chmod'ed 0755 on unix.
- Pinned versions: **PostgreSQL 16.4**, **NATS server 2.10.29**, **Tempo 2.7.1**,
  **Loki 3.4.2**, **VictoriaMetrics 1.111.0**, **otelcol-contrib 0.119.0** — the
  binaries the supervisor runs are the same ones a runtime image would carry,
  with one resolved version per instance. Overridable per §Environment Variables (`ORCHICON_INFRA_URL_<NAME>`
  / `ORCHICON_INFRA_SHA256_<NAME>`).
- The telemetry children's listen ports live in their **config files**, which are
  templated from the same resolved port table the readiness probes read
  (`servicePorts`), so a host install can move a port without breaking its gate.
  **Tempo's OTLP receivers stay offset** from the collector's own (14317/14318 vs
  4317/4318), pinned by `TestCollectorPointsAtTempoOffset`: the two shared one
  network namespace in the image, and the collector's config points at Tempo's ports.

The `:dev` runtime image's own sandbox plane uses the same detection rule for its
self-gate (all four server binaries from one directory, or the plane is skipped), so
a host that satisfies one satisfies the other.

#### Who can see what: the trust model

Orchicon separates **where it may look** (project roots — declared once) from **what a piece of work is about** (`project_dir` — per project). Permission is granted by creating a project, and bounded by the roots you declare. The two execution paths have **deliberately different reach**:

| | Ask Orchicon (Brainstorm / Iteration / Quick Work) | Workflow executions |
|---|---|---|
| **Where it runs** | **In the control-plane container** — the in-process `opencode serve` that hosts a session per conversation (`internal/opencode/servehost.go`) | **A per-run runtime container**, created by the host-side runtime daemon |
| **What it can see** | **Everything in the declared roots.** With the default root that is your whole `$HOME`, and its file/shell tools run there | **Only the project's `project_dir` plus declared `context_files`** (`internal/runtime/lifecycle.go`). No `$HOME`, no `~/.ssh`, no git credentials |
| **Sandbox** | The OS-level execution guard applied to the session's PATH, plus opencode's per-session directory scoping | A container with its own filesystem view, and a deny-by-default `orchicon-plane` credential unless the worker carries a `role_ref` |
| **Trust it when** | You are talking to it directly: it is your agent doing what you asked, so it is given your reach | Unattended work against a repo you may not have read. A prompt-injected worker cannot reach your SSH keys — they were never mounted into its container |

**Be aware of the difference before pointing either path at a repository you do not trust.** The practical consequence: with `$HOME` as a root, the Ask agent can read anything under your home, `~/.ssh` included, while a *workflow* execution of the same project cannot reach it. To shrink the surface, narrow `ORCHICON_PROJECT_ROOTS` — that narrows **both** paths, since roots gate what the plane can see at all. Workflow containers are still confined to the project dir regardless, so narrowing roots only ever reduces the Ask agent's reach.

When a `project_dir` sits outside every root the control plane cannot see it, and orch's launch prompt says so **at the moment you create the project**, with the command to fix it — rather than letting a worker fail later to find your files.
- Published image: `ghcr.io/beardedparrott/orchicon` (built + pushed by the release workflow on every version tag, tagged `vX.Y.Z` + `latest`).

**Environment variables** (all optional):

| Variable | Default | Purpose |
|---|---|---|
| `ORCHICON_TELEMETRY` | `embedded` | `none` skips the telemetry processes (≈96 MiB); `remote` skips them and exports OTLP to your own collector |
| `ORCHICON_DATA_DIR` | `/var/lib/orchicon` | Persistent state root (postgres, nats, telemetry data, configs) |
| `ORCHICON_GRAFANA_PUBLIC_URL` | ~~`http://localhost:8080/grafana`~~ | **REMOVED with the Grafana child process** — no consumer remains |
| `ORCHICON_*` | — | Any control-plane env var (DSNs, ports) overrides the container defaults |

#### One shape: the plane and its services on the host

**There is one residency.** The control plane and its infrastructure (Postgres, NATS, the telemetry
children) are **host processes of the invoking user**, always, one set per instance. `orchicon install`,
`orchicon start`, `make instance-up` and the `scripts/orchicon.sh` launcher all produce that shape; there
is no second one to select and no setting that could select it.

This used to be a per-instance *choice*. The container shape is deleted (`orchicon container`, the
`.sh` launcher that drove it, its image and its release job), and `ORCHICON_PLANE_RESIDENCY=container` is
**refused outright** rather than silently reinterpreted — a knob that can only have one value is a knob
that lies. `ORCHICON_CONTAINER_SERVICES_ONLY` and `ORCHICON_SERVICE_RESIDENCY` are gone with it.

What a container is still for is **exactly one thing**: a workflow's runtime container, opt-in per
project (§Workflow Runtime Containers). The plane is not in it and does not manage it.

| Setting | Where | Effect |
|---|---|---|
| `ORCHICON_SERVE_STATE_DIR` | host plane env | per-instance PID/log root for `serve --detach`/`--stop`, so two host planes never share one PID file |

**`orchicon install` resolves the ports, and the launcher agrees by construction.** The port table has
ONE home per side, `scripts/lib/instances.sh` (shell: `ORCHICON_INSTANCES` + `instance_info`) and
`instanceOrder`/`installerPorts()` in `cmd/orchicon/install_ports.go` (Go), and the cross-language gate
`TestInstallPortDefaultsMatchShellInstanceTable` asserts the two define the SAME SET of instances in both
directions — so an instance's ports do not depend on which entry point created it.

#### The inner loop with no container: `make services`

The host-residency work above makes the *plane* run on the host while the services stay in the container. This subsection is the other half: running **the services themselves** on the host, with **no container engine and no Postgres installed** — so `make run`, `make migrate` and `make rls-check` work from a plain source checkout.

| Command | What it does |
|---|---|
| `make services` | Start this instance's Postgres + NATS as processes of your user (telemetry off). Idempotent — starting what is already running is a no-op that says so. |
| `make services-status` | Report the state and the derived DSN. Exit 0 when up, 1 when down. |
| `make services-down` | Stop them and **verify the ports came free** — an orphaned Postgres still holding 5432 is named, not silently left behind. |
| `make run` | Starts the local services first (a `services` prerequisite), then the plane, with the instance's DSN + NATS URL exported into its environment. |
| `make migrate instance=prod` | Applies migrations to THAT instance's database. |
| `scripts/no-engine-e2e.sh` | The acceptance procedure for the WHOLE engine-free session (cold start → migrate/RLS → connect → change-and-rebuild → status → logs → two instances → cleanup → stop), asserting each step against independent evidence. Not part of `make ci`: it downloads Postgres+NATS and takes minutes. Runbook: `docs/no-engine-e2e-acceptance.md`. |

- **One implementation, not two.** `orchicon services up` reuses `startHostServices` (`cmd/orchicon/install_host.go`), which re-execs the binary as `orchicon host-services`. That supervisor already runs postgres/nats/telemetry as the invoking user and **downloads the pinned Postgres + NATS on first use** when the host has none (`cmd/orchicon/binaries.go`, detect-else-download, SHA256-verified), so a host with no Postgres installed still gets one.
- **`DB_URL` is DERIVED, never a literal.** `instance ?= dev` picks the instance and `DB_URL ?= $(shell scripts/instance-ports.sh db-url $(instance) …)` resolves it through the SAME per-instance port table the launcher and `orchicon install` use (dev 5432, prod 5433, test 5434; NATS 4222/4223/4224). An explicit `DB_URL` still wins, and `ORCHICON_*_PORT` overrides move the port and the DSN together.
- **`services` is a prerequisite of `run` ALONE.** `migrate`, `rls-check` and `test` keep consuming `$(DB_URL)` without starting anything — CI runs them after `container up` against the container DB, so a `services` prerequisite there would double-bind 5432. The `make test` isolation contract (the ambient config/plane unset list, `ORCHICON_CONFIG_DIR`, the `ORCHICON_TEST_DSN` opt-in) is unchanged.
- **The RLS gate reaches a de-containerized host.** `scripts/check-rls.sh` gained a rung between "psql on PATH" and "docker exec" that uses the instance's OWN downloaded psql (`scripts/instance-ports.sh pg-psql`, read from `<DataDir>/infra-binaries.json`).
- **Verified offline** by `make local-services-test` (`scripts/tests/local-services/run.sh`) plus the Go tests in `cmd/orchicon` (`services_test.go`, `help_test.go`).
- **The session is proven as a session, not as a pile of passing scripts.** Each piece above can pass its own test while the *combination* leaves the developer blind — a `make run` nothing can talk to, a rebuild that serves the previous UI, a `status` that cannot say what is up. `scripts/no-engine-e2e.sh` walks the ten steps a developer actually takes and pins every assertion to independent evidence (`/healthz`, the **served** bundle bytes, `/proc` process+port state, the plane log), so no script's own report is ever the proof; a frontend change is proven live from the bytes the browser would execute, including the adversarial stale-`dist` control. It refuses to run when a container engine is installed (a passing run would prove nothing) and it FILES each failure against the `file:line` that owns it rather than patching a sibling's code. Deliberately outside `make ci` — it binds real ports and downloads the pinned Postgres/NATS. The typed-by-hand form of the same procedure is `docs/no-engine-e2e-acceptance.md`.

**`orchicon restart` is the other half of the install question, and it exists because of a property of the
shape rather than a missing convenience.** A plane **inherits its environment when it STARTS** (`startHostPlane`
passes `os.Environ()` on, and `serve --detach` does the same), so `PATH` is fixed at start time and nothing
refreshes it. An adapter CLI installed *after* the plane booted is therefore invisible to it, while
`orchicon install` — correctly — declines to restart a plane that is already healthy on the installed binary.
The only remaining route was `serve --stop` followed by an install: a restart in disguise, under a verb about
serving. `orchicon restart` restarts the instance so its components re-read their environment, and is what the
guide and the model-picker remedy now point at.

**Three instance columns, and a resolved port PER INSTANCE.** `dev`, `prod` and a throwaway **`test`**
instance each have their own defaults, so a third can run beside the other two without a collision (the
old shape fell anything that was not literally `prod` into dev's column, which collided silently):

| Port (`Env` pins it) | What | dev | prod | test |
|---|---|---|---|---|
| `ORCHICON_CONTROL_PORT` | Control plane (web UI + API) | 8080 | 8091 | 8092 |
| ~~`ORCHICON_GRAFANA_PORT`~~ | ~~Grafana~~ | ~~3002~~ | ~~3003~~ | ~~3004~~ |
| `ORCHICON_POSTGRES_PORT` | PostgreSQL | 5432 | 5433 | 5434 |
| `ORCHICON_NATS_PORT` | NATS event bus | 4222 | 4223 | 4224 |
| `ORCHICON_NATS_MONITOR_PORT` | NATS monitoring | 8222 | 8223 | 8224 |
| `ORCHICON_OTLP_GRPC_PORT` | OTLP gRPC (telemetry) | 4317 | 4319 | 4321 |
| `ORCHICON_OTLP_HTTP_PORT` | OTLP HTTP (telemetry) | 4318 | 4320 | 4322 |
| `ORCHICON_TEMPO_PORT` | Tempo (traces) | 3200 | 3201 | 3202 |
| `ORCHICON_LOKI_PORT` | Loki (logs) | 3100 | 3101 | 3102 |
| `ORCHICON_VM_PORT` | VictoriaMetrics (metrics) | 8428 | 8429 | 8430 |

**3002 / 3003 / 3004 are RETIRED and RESERVED.** They were Grafana's dev/prod/test columns. No row claims
them: operator firewall rules and notes reference them as Grafana's, so handing one to a new service
silently would point a stale rule or bookmark at a different component. Claiming one requires a deliberate
edit to `cmd/orchicon/install_ports.go` plus these tables and `scripts/lib/instances.sh` in one change.

**Setting any of those variables PINS that port and skips its prompt** — the knobs are the non-interactive
path, which is what a scripted or headless install needs. Left unset, a port already in use raises a
**prompt on the controlling terminal** (`/dev/tty`, not stdin, so a piped install can still ask) offering
the next free port. `ORCHICON_STRICT_PORTS=1` makes a conflict **fatal instead**, for an install that must
not silently move a port. A container-resident install asks about fewer ports than a host-resident one,
because a host plane reaches the services over loopback rather than through publishes — the prompt lists
only what that shape actually binds.

**What is published in host mode** — every service bound to **`127.0.0.1` only** (a database and an internal event bus must never be on the LAN), on ports that are disjoint per instance:

| Service | dev | prod |
|---|---|---|
| Postgres | 5432 | 5433 |
| NATS / monitoring | 4222 / 8222 | 4223 / 8223 |
| OTLP gRPC / HTTP | 4317 / 4318 | 4319 / 4320 |
| Tempo | 3200 | 3201 |
| Loki | 3100 | 3101 |
| VictoriaMetrics | 8428 | 8429 |
| ~~Grafana~~ | ~~3002 → 3000~~ | ~~3003 → 3000~~ |
| Plane HTTP | 8080 | 8091 |

`postgres` listens on `localhost` only and the supervisor appends a `host all all 127.0.0.1/32 trust` rule to `<data-dir>/postgres/pg_hba.conf`, because the plane, the launcher and every adapter reach it over loopback as the invoking user. Nothing is published: the database and the internal event bus are never reachable from another machine, and there is no container bridge for a wildcard rule to hand superuser access to.

**The host plane's profile** is printable with `orchicon plane status <inst>`, and every value comes from the instance table (never a shell profile or a shared env file):

- `ORCHICON_HTTP_ADDR=:<PLANE_HTTP_PORT>` and `ORCHICON_HTTP_EXTRA_BIND=<docker-bridge-ip>:<PLANE_HTTP_PORT>` — the plane binds **both**: its loopback address (host clients: `orch`, the GUI) and the docker bridge at **this instance's** port, so the run containers on that bridge can dial it. The bridge address is resolved from the host (docker's own IPAM config, else `docker0`; pin it with `ORCHICON_DOCKER_BRIDGE_IP`), never hardcoded to `172.17.0.1` and never a wildcard — the plane must not be reachable from another machine. `bridge_bind_env <inst>` (`scripts/lib/instances.sh`) is the one place both values are computed, and `orchicon plane status <inst>` reports the result;
- `ORCHICON_PLANE_PUBLIC_URL=http://<docker-bridge-ip>:<PLANE_HTTP_PORT>` — DERIVED per instance from that bind (`bridge_bind_env` is the one place either value is computed) and it is what the plane hands each run container it creates (`ORCHICON_PLANE_URL`), so an instance can only ever hand out its own address: dev and prod listen on different ports, and a shared `8080` literal would make one instance's workers dial the other's plane. Setting `ORCHICON_PLANE_PUBLIC_URL` per instance overrides the derivation; **never** export it from a shared shell profile. Every runtime container is created with `--add-host=host.docker.internal:host-gateway`, so a manually started host plane (no bind at all) is still reachable by that name;
- `ORCHICON_POSTGRES_DSN` / `ORCHICON_NATS_URL` / `ORCHICON_OTEL_ENDPOINT` (+ Tempo/Loki/VictoriaMetrics URLs) point at the published loopback ports;
- `ORCHICON_DATA_DIR=$HOME/.local/share/orchicon-<inst>` and `ORCHICON_BLOB_DIR=<data-dir>/blobs` — the KEK (`<data-dir>/secrets/kek`) and ask-history move with it. The **first** switch-over copies the existing container volume (including `secrets/kek`) into the host dir, so existing tenant secrets keep decrypting; an existing host KEK is never overwritten;
- `ORCHICON_RUNTIME_SOCKET` points at the host runtime daemon's real socket;
- `ORCHICON_CONTAINER_MODE` is explicitly **unset** for the host plane — a stray export must not flip it into container semantics (custom providers stored as `http://localhost:…` must keep that URL on a host plane, §Providers).

`orchicon host-services` logs the service set it is about to run plainly at boot, because a supervisor that starts quietly is indistinguishable from one that started nothing.

**Steady-state commands:**

```bash
orchicon plane status dev        # what the launcher WOULD do (no side effects)
scripts/orchicon.sh verify dev       # what the instance ACTUALLY runs (ports, env, supervisor log)
orchicon plane stop dev          # stop the HOST plane; this instance's services keep running
orchicon plane start dev         # start it again — nothing restarts but the plane
```

**Instance lifecycle verbs** (the CLI's own surface; `scripts/orchicon.sh` delegates to these):

```bash
orchicon start   [instance]   # services, then the plane — after a reboot, this is the one
orchicon stop    [instance]   # plane, then services; idempotent
orchicon restart [instance]   # re-read the environment (PATH, a newly installed adapter CLI)
orchicon plane   status|start|stop|restart [instance]   # the plane only
orchicon services up|down|status [instance]             # postgres + NATS only
orchicon plane status <instance>   # instance, residency, PID, serving binary, drift, health
```

There is **no `serve --start`**: `serve` runs a plane in the foreground and manages the *detached* one
(`--detach` / `--stop` / `--status`); starting an instance is `orchicon start`. `serve --status` reports
exactly what `orchicon plane status` reports — the same `planecontrol.StatusOf` call, so the two cannot
disagree — and keeps its machine-read exit code (`0` only when the PID file names a live process), which
is what `scripts/orchicon.sh` relies on.

**Migration rule:** dev and prod migrate independently and coexist in different shapes; a rebuild of one instance must never alter the other's. `scripts/orchicon.sh verify <inst>` is the check.

**Teardown is an instance-scoped verb, and it is destructive-and-confirmed.** `scripts/orchicon.sh
uninstall <dev|prod|test> --yes` (or `ORCHICON_CONFIRM_DESTROY=1`) removes ONE instance — its host plane,
its container, its data volume, its host data dir and its labelled runtime containers — and nothing else:
a dev teardown never reaches prod's or test's row of the instance table. It prints exactly what it will
remove BEFORE asking, refuses without confirmation, clears the root-owned remainder through a helper
container (a bare `rm -rf` fails on it and, under `set -e`, aborted the teardown AFTER the container and
volume were gone — leaving the job half-done and the operator wrongly told it failed), and deliberately
does NOT remove dev/prod's `PG_VOLUME`: that is a legacy compose volume predating the host-services
layout and may hold data this instance never owned. The body lives in `scripts/lib/teardown.sh`, and it
drives whichever engine `scripts/lib/engine.sh` resolves (docker or podman). `make rebuild-test`'s
throwaway instance is torn down with exactly this command.

**Measured footprint** (host processes, this stack): full telemetry ≈ **384 MiB** resident; `ORCHICON_TELEMETRY=none` ≈ **96 MiB** — vs ~2.7 GB for the ClickHouse-era compose stack.

Dual-instance (dev + prod) is two containers with offset published ports (`-p 8080:8080 -p 3002:3000` and `-p 8091:8080 -p 3003:3000`), separate data volumes. An instance may instead be **host-resident** (its container runs the services only, its plane runs on the host) — see §Host residency above; the two instances may be in different shapes at the same time.

### Workflow Runtime Containers

Worker executions run inside **one short-lived container per active workflow run** (Azure Pipelines self-hosted agent model). It is created when a run leaves `pending`, every execution for that workflow is dispatched into it, and it is killed when the run reaches a terminal state (`completed` / `failed` / `aborted`). Everything inside is ephemeral — installed tools, caches, and sessions are wiped on teardown, so each workflow starts from a pristine, fully-armed environment.

> **Platform note (Windows):** the entire runtime layer — the daemon, its POSIX unix socket, and the container mounts — is Linux/POSIX-only and is **not ported to native Windows**. On Windows the stack runs inside **WSL2** (see [USERGUIDE.md §1 — Installation](USERGUIDE.md#1-installation)): the WSL2 kernel is real Linux, so the runtime containers, the daemon and the host plane work exactly as on Linux. The Windows installer (`scripts/install.ps1`) only provisions WSL2 and installs the Linux binary into the distro.
>
> **Orchicon MCP availability:** the built-in Orchicon MCP server is registered by default for **in-process** executions and Ask Orchicon chat. Inside runtime containers the **sandbox-scoped** Orchicon MCP is **NOT** registered on base/`:gui` images — the sandbox has no route to the plane's Postgres and is deliberately kept DB-credential-free (§MCP & the Orchicon MCP Server). On **`:orchicon-dev`** images the container's serve registers it against the **in-sandbox plane's** Postgres instead (§Sandbox plane below) — workers get `orchicon_*` tools against their own disposable DB, never the host plane's. Separately, the **plane-channel** Orchicon MCP (`orchicon-plane`, the `orchicon_plane_*` tools) is registered on **every** runtime image — base, `:gui`, web-research, `:orchicon-dev` — whenever the run's worker role grants it: plane access is role-gated, never image-gated (§MCP & the Orchicon MCP Server). Idea spawning on the plane channel is **explicit and dedicated**: `orchicon_plane_list_idea_items` reads the Idea Cloud (state="active" for pending triage — the dedupe gate's primary read — and state="rejected" for previously dismissed spawns, the rejection memory that must be checked first so a human's rejection is never re-proposed) and `orchicon_plane_create_idea_item` forces an IDEA landing server-side from the run's trusted context (loud refusal on a missing/non-idea provenance block, and the create envelope self-verifies with `landed_status`/`idea_state`), so a spawn can never silently land as a plain pending item.

**Components:**

- **`orchicon runtime-daemon`** (host process): the only process with access to the Docker socket. Serves a narrow HTTP API over a unix socket (default `/tmp/orchicon-runtime/runtime.sock`, bind-mounted as a **directory** into the supervisor container at `/var/run/orchicon-runtime`): lease/release warm runtime containers (`POST`/`DELETE /v1/runtimes`), build/remove runtime images (`/v1/images`). Every request is validated — image allowlist (the base + `ORCHICON_RUNTIME_IMAGES` stock images + any locally-present image carrying the inherited `org.orchicon.runtime-base` label), mount sources restricted to the projects root — so the control plane can never create an arbitrary container. The daemon owns the **warm pool** (§below): leases are daemon-resident, the pool is reset wholesale at daemon start (which also reaps plane-down leaks), and clean containers are idle-reaped. Started by `make instance-up`; manage with `make runtime-daemon` / `make runtime-stop` (or `scripts/runtime.sh daemon-start|daemon-stop|daemon-status`). **Freshness-gated**: `scripts/runtime.sh daemon-start` (and therefore every `make runtime-daemon` / `make rebuild-dev` / `rebuild-prod`) byte-compares the daemon's stable binary copy (the file bind-mounted into every runtime container) against `bin/orchicon` and restarts a stale daemon — a rebuild thus picks up new runtime-side code (MCP toolset, supervisor) without a manual daemon restart; the restart also reaps every pooled container from the pre-rebuild binary.
- **`orchicon runtime-supervisor`** (PID 1 inside each runtime container): listens on a unix socket (`/tmp/orchicon-agent.sock`) and answers the daemon's two requests — a `ping` (container readiness) and the `serve` handshake. Hosts the container's **opencode serve** (detached child, `Cmd:"serve"`, 0.0.0.0:4096, guard + **stable** XDG data dir `/tmp/orchicon-serve-data` so sessions survive restarts), answers idempotent serve handshakes (owning the serve password, liveness-gated — a wedged serve is restarted, not reported as up), and runs a **serve watchdog** that polls `/global/health` and restarts the serve in place (same port + password) when it stops answering. On images that bake the pieces (currently `:orchicon-dev`) it also boots the **sandbox plane** (§Sandbox plane below) in the background. Builds the execution-guard shim in-container so workers run under the same `rm`/`sudo`/`dd`/`mkfs` path-scoped safety guard as the in-process path. (The one-shot exec/stream/reconnect machinery was removed with the transport it served.)
- **`orchicon runtime-client`** (in-container): forwards a request from the daemon (via `docker exec`) to the supervisor socket and relays the answer back, so the daemon never needs shell-level access to the container.

**The orchicon binary is mounted, never baked:** the runtime images contain **no `orchicon` binary** — the daemon bind-mounts **its own executable** read-only at `/usr/local/bin/orchicon` in every runtime container it creates, so the container can exec `orchicon runtime-supervisor` / `runtime-client` without the binary being baked into the image (the same "mount, never bake" pattern as the adapter CLIs). The daemon CLI **self-copies its binary to a stable path next to the socket at startup** (`cmd/orchicon/runtime.go` `copySelf`), so dev hygiene that deletes the original (`make clean` removes `bin/orchicon`) can never orphan the mount — the copy is what gets mounted, refreshed only when the daemon is rebuilt and restarted. The mount is a **hard dependency**: the entrypoint is `orchicon runtime-supervisor`, so if the executable is unavailable the daemon **fails the container create with a clear error** rather than creating a container that would exec a missing binary and die (never a silent skip).

**Lifecycle (warm pool + serve gate):** the `WorkflowReconciler` **leases** a warm runtime container when a run leaves `pending` (mounting the project's `project_dir` plus any project/work-item `context_files` paths that lie outside it) and **releases** it when the run reaches terminal — the release resets the container in the background (§Warm Pool below). **The run-start serve gate** (`runtime_ready`, §Persistent Worker Sessions) guarantees no execution is dispatched until the container's opencode serve is **proven usable** (L1: `/global/health` + a real session-create round-trip) — and is **adapter-aware**: a run whose worker steps all resolve (via their model_refs, ADR-0003 single source of truth) to serve-less kinds (native `orchicon`) arms with `runtime_ready=true` and the `no-serve` sentinel image, creating **no** container at all (the in-process native engine needs no serve); mixed runs (≥1 opencode step) keep the full gate. A 30s adopt pass at boot ensures a lease exists for every active run (the daemon's pool reset at start covers orphaned containers from a plane-down/daemon-restart). **Instance-scoped**: every runtime container is labeled with its owning instance (`orchicon.instance=dev\|prod`), so dev and prod sharing one daemon never reap each other's runtimes. The same boot pass runs an **execution-liveness reaper**: executions still `running` whose session runner is gone (plane restart, lost runtime container) are failed with `execution lost: control plane restarted or runtime container gone` and their work item transitions to failed, so the workflow's recovery step re-dispatches in a fresh runtime instead of the run getting stuck. The adapter **self-heals** on dispatch too: it re-leases the run's container before every execution (the daemon's checkout is idempotent per run), so a recovery re-dispatch can't race ahead of the adopt pass. Headless `orchicon serve` (no daemon socket) disables runtime containers, stays in-process, and still reaps in-process executions orphaned by a restart.

**Warm pool** (`internal/runtime/pool.go`): runtime containers are keyed by **environment** (image + project mounts + a fingerprint of the read-once **host inputs** baked into every container at create time — opencode config/auth, the adapter install, and the resolved GH token) and reused across runs of the same project instead of cold-started per run — the container creation + serve bring-up that used to happen on the dispatch hot path now happens once, at lease time, off the hot path. The host-input fingerprint makes ANY change to a read-once host input force a fresh container on the next checkout (a warm container silently caching the stale value is never reused), while unchanged inputs keep the warm-reuse path — no perf regression. Leases are **exclusive per run** (a container is handed to exactly one run at a time). On release, the container is **reset in the background** — `docker rm -f` + recreate with the identical spec + warm the serve — so the pool only ever hands out **pristine** environments: nothing from the previous run's state (installed packages, `/tmp`, opencode sessions/data) crosses the boundary, preserving the security property that motivated the sandbox. Dispatch never blocks on a reset — a checkout that finds the pool empty just creates fresh (the cold path, which the run-start gate absorbs). Clean containers are idle-reaped (`ORCHICON_RUNTIME_POOL_IDLE`, default 10m) and capped per environment (`ORCHICON_RUNTIME_POOL_CAP`, default 1). Two concurrent runs on the same environment each get their own container (on-demand create) — never shared. Leases are **self-healing**: every idempotent re-checkout of an active run (the run-start gate, the adapter's dispatch self-heal, and the plane's 30s adopt sweep) renews the lease; `reapStaleLeases` removes a leased container whose lease has stayed idle past `ORCHICON_RUNTIME_LEASE_MAX` (default 30m — 60× the renewal cadence, so a wedged host can never lose a live run, while an abandoned lease — the aborted-run class whose terminal release was lost — dies within half an hour) and clears dangling lease mappings. Separately, `hostInputsFingerprint` folds the daemon's own binary into the pool key, so a rebuilt binary invalidates every warm container.

**Stuck-run detection (no leaked containers):** a container is only reaped when its run reaches a terminal state, so any run that can never progress would hold one forever (the adopt sweep treats every running run as active and keeps the container alive). The reconciler therefore fails a run **at start** — reaping the container and, for a sequence child, halting the parent's chain — when the published version has an **empty step DAG** (`steps=[]`), when its workflow **version row is gone** (workflow deleted / raw-seeded run), or when the runtime image can't be resolved (this failure is now committed, not rolled back by the deferred rollback). It also un-wedges **orphaned step references**: `pollTaskStep` fails a running task step terminal when its work item was hard-deleted mid-run, and falls through to the recovery block (after the dispatch-link grace) when its execution row is gone — instead of waiting forever, which previously left the run `running` and its container up indefinitely.

**Runtime adapter CLIs are mounted, never baked:** the images contain **no adapter binary**. When a run's boot profile demands OpenCode — decided **per run** from the model refs that run will dispatch — the daemon mounts the operator's host `~/.opencode` install (read-only) into that runtime container and puts its `bin/` on PATH, so the supervisor can exec `opencode`. A run on the built-in engine mounts nothing at all, and `scripts/orchicon.sh`/`orchicon install` add the same mount to the main container, conditionally, for in-process dispatch. The supervisor's `argv[0]` allowlist (`runtimeBinAllowlist` in `internal/runtime/agent.go`) lists the adapter binaries Orchicon may exec — `opencode` today; the `claude` adapter's bridge adds its entry when it execs the CLI through the supervisor, and `codex` gets one when that adapter lands. This is the licensing-safe pattern for all future adapters: **the product mounts the operator's own install; it never ships, downloads, or redistributes the CLI.**

**Claude adapter — host-account auth provisioning:** the Claude adapter (adapter kind `claude`, provider `anthropic`) authenticates with the **operator's own host account**. The default is *bring your own authenticated host*: the operator signs in on the host with the `claude` CLI (first-run browser login, `/login`, or `claude auth login`), or sets `ANTHROPIC_API_KEY` in the host environment. Orchicon **never** presents a claude.ai login, never stores, bakes, or redistributes an Anthropic credential, and never caps or resells Anthropic rate limits — **no Orchicon UI or API is an Anthropic auth surface**. When a run's boot profile demands `claude`, the daemon bind-mounts the operator's host `~/.claude` and `~/.claude.json` **read-write** — the `claude` config home is the **only read-write adapter install**: a session writes its transcript tree under `~/.claude/projects/` and the CLI rewrites `~/.claude.json`, while every other adapter install stays read-only. Alongside them it mounts, read-only, the CLI launcher `~/.local/bin/claude` and its install root `~/.local/share/claude`. The launcher is a **symlink** into the install root (the native-installer layout — the structural analogue of opencode's `~/.local/share/opencode`); the daemon mounts at identical absolute host paths, so **both** must be declared or the link dangles inside the container. `~/.local/bin` is prepended to the container PATH *and* to the supervisor's child-process PATH. Sessions launch **non-bare** so the persisted `~/.claude/.credentials.json` login (mode 0600) is honored — bare mode reads no OAuth/keychain, so it is deliberately never used for this adapter. The adapter CLI install roots also feed the warm-pool host-input fingerprint, so a CLI upgrade or reinstall invalidates a warm pooled container instead of serving a stale CLI. If the host has **no** Claude credential at all, a `claude`-demanding container create fails fast with *"Claude is not authenticated on the host — run `claude` and sign in on the host, or set ANTHROPIC_API_KEY on the host, then re-run"* — never a silent hang and never a misleading generic error (`adapter.ClaudeAuthFailure` classifies an execution-time auth failure to this same canonical text; `adapter.ClaudeAuthRequiredMessage` is its single source). The adapter is named **Claude** (provider `anthropic`), not "Claude Code", per Anthropic's branding guidance for products embedding it.

**Antigravity adapter — registered kind, placeholder bridge:** the Antigravity adapter (adapter kind `antigravity`, provider **`google`**) drives Google's Antigravity CLI, whose executable is `agy` — **not** `antigravity`. The kind/provider split is therefore not derivable from the kind name: binary discovery goes through a single `binStem` mapping (`agy`), and the provider segment is always `google` **including for `claude-*` model ids**, because agy serves both Gemini and Claude models under one Google login — the ACCOUNT is Google, so `anthropic` would name an account Orchicon does not have for this kind. Model refs are `antigravity/google/<agy-model-id>` (e.g. `antigravity/google/gemini-3.8-flash-medium`); `adapter.ParseModelRef` needed no grammar change, only the kind to be known.

Its bridge ships as an explicit **placeholder**: `Start` refuses with *"antigravity bridge not yet implemented"*. It is registered anyway, and that is the point — a kind that is registered nowhere fails every dispatch with `no ready adapters of kind "antigravity"`, an opaque failure this platform has already shipped three times (opencode, orchicon, claude). A registered stub turns it into a named, actionable error while session behaviour is built behind a boundary that already exists. The kind lands with all four enumerations the add-a-kind sweep requires — the builtin provider catalog (and `CatalogSourcedAdapterKinds`, so its model tier sources from the adapter), binary discovery (`ORCHICON_AGY_BIN` plus `~/.local/bin/agy`, `/usr/local/bin`, `/usr/bin`, Homebrew and the Windows installer location), the daemon boot profile / host-input fingerprint, and the server's dispatcher registration **plus** a READY `runtime_adapters` row (`adp_antigravity_dev`). Registration and the row are separate requirements: the first routes an execution already chosen, the second is what decides a task may be chosen at all.

Auth is **selector-driven and host-side, never Orchicon-side**: the tenant setting `antigravity_auth_method` (one of `oauth-personal` — the default —, `oauth-business`, `gemini-api-key`, `agent-platform`) is the value sent in the ACP `authenticate {methodId}` call and the input to `antigravity.BuildSpawnSpec`, which is the only sanctioned constructor of the `agy acp` argv/env. That builder passes the tenant secret `GEMINI_API_KEY` **only** as the child's environment variable (never on argv, never logged; the spec's `String`/`LogValue` print env NAMES only) and strips any inherited key for the OAuth methods, and it adds `--disable-telemetry` unless the tenant opts in via `antigravity_share_telemetry`. The ToS text shown wherever `oauth-personal` is selected is one exported constant (`authmethod.ToSNotice`), also surfaced read-only on the settings API. **No token handling**: the adapter never reads `~/.gemini/**` or a keyring, enforced by an AST test plus a semgrep mirror in `internal/antigravity`.

Auth is **host-side and never Orchicon-side**, as for claude — with one extra restriction: agy's personal OAuth credential lives in the **host OS keyring**, which is a live IPC channel and cannot be bind-mounted into a runtime container. A container therefore requires `GEMINI_API_KEY` supplied to the plane (or to the run's secrets), and signing in on the host alone is **not** enough; the daemon refuses before container create rather than hanging. `adapter.AntigravityAuthFailure` classifies an execution-time auth-shaped failure (including JSON-RPC `-32000` from child 1's fixture) to the single canonical text in `adapter.AntigravityAuthRequiredMessage`. Capability values in `internal/antigravity/capabilities.go` are deliberately empty: only launch and clean refusal are proven for this kind, and advertising a capability the adapter lacks makes `selectAdapter` route work that then fails at runtime.

**Adding an adapter kind is a sweep, and it is now asserted.** A table test in each of `internal/adapter`, `internal/runtime` and `internal/server` iterates `adapter.BuiltinAdapterKinds()` — the live catalog — and fails when a kind is missing from binary discovery, the boot-profile classification, the dispatcher registration or the READY seed row. A kind added to one list and not the others is a red test, not a silent runtime black hole.


**Security model — no root process in the runtime container:**

- The runtime container runs as the **host user's uid** (`ORCHICON_HOST_UID`, default 1000) with the image rootfs **chowned to that uid**, so workers have full write control over the ephemeral filesystem (they can install tools) while any bind-mounted project directory is written as the host user — never as root. A worker cannot `chown` a project file to root or escalate to the host.
- `dpkg` refuses to run as non-root, so system packages (python, node, build-essential, gh, …) are **baked at build time** (`deploy/runtime/Dockerfile`); runtime installs use user-space package managers (`pip` with `PIP_BREAK_SYSTEM_PACKAGES`, `npm`, `mise`, `uv`, `curl`) into the chowned rootfs / ephemeral `$HOME`.
- The daemon mounts `~/.config/opencode` and `~/.local/share/opencode` **read-only**; the supervisor redirects each worker's opencode state to an ephemeral `XDG_DATA_HOME` under `/tmp` (seeded with `auth.json`), so sessions/keys never touch the host's real opencode data. Git identity + credential store are mounted read-only (PR/merge workers need them). The `claude` adapter's config home (`~/.claude` + `~/.claude.json`) is the **one read-write** adapter mount — a claude session must write its transcript tree — while that adapter's CLI launcher and install root stay read-only.
- Per-runtime resource limits: 4 CPU / **no memory limit** / 2 GB tmpfs `/tmp` / **1 GB tmpfs of its own for the opencode session store** (`/tmp/orchicon-serve-data`), configurable via `ORCHICON_RUNTIME_CPUS` / `_MEMORY` / `_TMPFS` / `_STORE_TMPFS` on the daemon. `ORCHICON_RUNTIME_MEMORY` defaults to `0`, meaning NO limit: the container uses host memory as it needs it, and the engine flag is omitted rather than passed as 0. A fixed cap (the old default was 4 GB, with a 2 GB tmpfs inside it) made a run on a large host hit its own limit thousands of times and then fail; set a value (e.g. `16g`) to impose a ceiling. The store has its own mount because a worker's scratch (Go test binaries, build output) shares `/tmp`: when `/tmp` fills, a store inside it cannot write and opencode reports `Failed to execute statement` for every turn after. Measured: with `/tmp` full, a SQLite write in the store directory fails (`database or disk is full`) when it is part of `/tmp` and succeeds when it is its own tmpfs. When the repair path recycles a container it first logs the container's memory, `/tmp` usage and biggest entries (`internal/opencode/container_resources.go`), because the recycle discards the evidence.
- **Sandbox scratch is per session and has a lifecycle** (`internal/worktree/scratch.go`). Sandboxed bash redirects `XDG_DATA_HOME` into `/tmp/orchicon/sessions/<id>/xdg` so a worker's tests cannot reach the plane's live stores; podman derives its image store from that variable, so a `podman build` through those tools creates a whole image store there (one host held 34.7 GB of it, in RAM, because `/tmp` was a tmpfs). A native execution removes its session's scratch when it ends (podman removes its own store: `rm --all`, `rmi --all`, `volume rm --all`, then the directory — a plain recursive delete leaves sub-uid-owned files behind); an Ask conversation keeps one scratch per conversation; and the server sweeps sessions idle for 6 hours (and the old shared `/tmp/orchicon/xdg|data` layout) at boot and every 10 minutes.
- **The operator's checkout is protected from poisoned git config in three layers** (`internal/gitenv` documents the incident, which has happened three times: a process acting for a run wrote `core.worktree = <a run's worktree>` into the project's OWN `.git/config`, after which git in the operator's checkout read the worker's files against the operator's index — a clean tree showed 20 dirty files, `git checkout develop` refused, and the worktree reconciler logged `cannot prune; main repo unresolvable` five times a second). (1) **Containers get the project's `.git/config` read-only** (`repoConfigGuardMount`, `internal/runtime/repoconfig_mount.go`): the write fails loudly at the offending command. Measured: commit, push, `push -u` (still pushes and exits 0, printing a config-write error because it cannot record upstream tracking), fetch, `checkout -b` and `worktree list` all work; the poisoning `git init` fails and the file is byte-identical. `git remote add` and `git config` writes are refused, which is the point; set `ORCHICON_RUNTIME_GIT_CONFIG_RW=1` to opt out. The file is bind-mounted, so a long-lived container sees the config as of its creation. (2) **The repo guard** (`internal/repoguard`, every 5 s from the server) is the backstop for every writer the mount does not cover (the native in-process engine runs on the host): it reads each active project's config FILE directly (`git config --file`, immune to ambient `GIT_DIR`), and when `core.worktree` points inside `<project>/.orchicon-worktrees/` or the commit identity is the fixture's (`worktree-test@orchicon.dev`) it unsets them, logs `REPO GUARD` naming the run the value pointed at (the only evidence of who wrote it that survives the repair), and writes a `repo.config_healed` audit event. It never touches a setting it cannot attribute to the platform. (3) The plane's own git calls and in-process worker bash scrub the pointer variables (`internal/gitenv`). **The injected `GIT_DIR`/`GIT_WORK_TREE` are deliberately kept** even where the worktree's `.git` pointer resolves natively: they also REDIRECT a worker's `git -C <the operator's checkout> commit` into the worker's own repository. Measured: with the pointers, that commit stays off the operator's `develop`; without them it lands on it. Dropping them would trade the config-poisoning vector (now closed by the mount and the guard) for a worse one.

**Runtime images (self-service builds):** the image a workflow run's container uses is chosen **per work item** (`work_items.runtime_image`, backend-stamped to the base image when empty). The **Runtime Images** page (sidebar) lets you define and **build** custom images on the host runtime daemon: a structured form (apt packages, toolchain lines, env) with a **live Dockerfile preview** that doubles as an advanced raw-Dockerfile editor, plus a **Deploy** button that streams the `podman build` log (Docker is still supported — the daemon resolves the engine once, `ORCHICON_CONTAINER_BIN` → podman → docker). A stock image that is **not downloaded** shows as *not downloaded*, with a separate **Fetch** action that streams `podman pull`: **Deploy builds** a spec from a Dockerfile, **Fetch downloads** a published image, and both are idempotent and stream their progress. Editing a ready image reverts it to draft so it must be rebuilt; delete removes the spec row (custom images also remove the local Docker image — gated on no active run using it; canned rows and the daemon's base image are never `docker rmi`'d). Every build is guaranteed to derive from the base image — the daemon rewrites the Dockerfile's `FROM` line to the base and injects the `org.orchicon.runtime-base=true` label (plus `org.orchicon.runtime.spec-version=<n>`, the spec version the image was built from), which is also the container-create gate (a locally-present image carrying that inherited label is accepted without a separate registration). **Deploy is idempotent**: the image's `version` is the "spec changed" signal (spec edits bump it; build-flow status transitions do not), and the row records `built_version` — the version the current `ready` image was actually built from. Re-deploying an unchanged ready spec short-circuits (`built_version == version` → instant "up to date", no `docker build`, no prune); editing the spec bumps `version`, so the next Deploy rebuilds. The workflow-run start resolves the image (template → bound work item; one-shot → the WORK_ITEM markers' items, all must agree or the run fails at start) and stores it on the run, so a self-healed container is recreated with the identical image.

**Canned (stock) runtime images:** the shipped images — the **base**, **`:gui`** (`deploy/runtime/Dockerfile.gui`, headless Qt/tkinter/X11 libs) and **`:dev`** (`deploy/runtime/Dockerfile.dev`, the dev image — Go/Node/buf/atlas plus a baked PostgreSQL 15 for in-sandbox DB testing) — are **seeded as normal, editable `runtime_images` rows (`source='stock'`) on every boot**, exactly like canned workers. They appear in the main Runtime Images list (with a **stock** badge + spec version/built_version), are editable in the advanced Dockerfile editor, deployable, and deletable (a deleted canned row is re-seeded next boot). The seeder writes the shipped Dockerfile template plus a versioned seed marker (`# orchicon.seed=<sha12>`); a row that is still an intact seed is reconciled in place, a stale seed (template changed) is rolled forward — `version` bumps, `built_version` lags, and the row is **auto-built** asynchronously, which prunes the previous version of the tag — while any row whose body no longer matches its marker is a user edit and is **never touched**. When the local image is already current the seeder records `built_version = version` instead of rebuilding. **A row whose image is not downloaded at all is left ALONE** — it is marked `absent` (a third state beside draft/ready/failed) and **no build is started**: building base/gui/dev/web-research locally is far slower and heavier than fetching them, so the image is fetched at opt-in time and the row is reconciled the next time an image is present. The daemon's `GET /v1/images` now reports each image's `org.orchicon.runtime.version` / `spec-version` labels so the seeder can reconcile. Instances are independent: dev and prod each seed their own canned rows in their own DB.

**Building & testing Orchicon itself (the `:dev` image):** to have a worker build and test the Orchicon repo itself, set the project's `project_dir` to your Orchicon checkout on the host and give its work items the `:dev` runtime image. The per-workflow runtime container mounts `project_dir` automatically at container-create time (`Lifecycle.EnsureForRun` reads it from the projects table — no `sync-mounts` needed — the mounts are applied at container-create time). The checkout must be under the daemon's `AllowedRoots` (default `$HOME/projects`). Inside the sandbox the supervisor has **already booted the full Orchicon control plane** (§Sandbox plane below) — Postgres, NATS and `orchicon serve` — so a worker can `curl http://localhost:8080/healthz`, run `go build`/`go vet`/`make gen`/`make fe-build`, the full `make ci` DB path against `localhost:5432`, and use the `orchicon_*` MCP tools against the sandbox DB, with no ad-hoc booting. The whole plane dies with the container and never touches the plane's Postgres, preserving the no-DB-route sandbox invariant.

**Sandbox plane (full Orchicon environment in-container):** the `:orchicon-dev` runtime image bakes PostgreSQL 15 + `nats-server` (v2.10), and the runtime supervisor boots a **disposable, self-contained Orchicon control plane** at container start — `initdb` (once, into the stable data dir `/var/lib/orchicon-sandbox/postgres`) → `pg_ctl -w start` (trust auth, `listen_addresses=localhost`, socket dir under the sandbox data dir) → `createdb orchicon` → `nats-server -js` → `orchicon serve` with sandbox env (`ORCHICON_POSTGRES_DSN=postgres://orchicon:orchicon@localhost:5432/orchicon?sslmode=disable`, `ORCHICON_NATS_URL=nats://localhost:4222`, `ORCHICON_HTTP_ADDR=:8080`, `ORCHICON_GRPC_ADDR=:9090`, `ORCHICON_TELEMETRY=none` — no telemetry stack, `ORCHICON_OPCODE_SESSION_TRANSPORT=0` — the plane is an API/DB/MCP surface, never a second execution plane, `ORCHICON_SANDBOX_PLANE=1` — suppress the serve's kill-orphans pgrep so the supervisor's live serve is never SIGTERMed, `ORCHICON_INSTANCE=sandbox`, `ORCHICON_BLOB_DIR` + `ORCHICON_INDEX_CHECK_INTERVAL=0` under the sandbox data dir). The plane runs migrations + tenant/worker seeding on boot against the sandbox DB.

  **Self-gating:** the supervisor probes for a Postgres server bin dir (`/usr/lib/postgresql/<ver>/bin` containing `initdb`/`pg_ctl`/`pg_isready`/`postgres` — ALL four, a partial dir is rejected) plus `nats-server` on PATH, cached once per container lifetime. Base/`:gui` images skip the plane entirely — behavior identical to today. A **watchdog** (`watchSandboxPlane`, 15s interval) re-boots the stack via the idempotent `bootSandboxPlane` when `/healthz` stops answering; Postgres is restarted in place (pg_ctl reuses the stable cluster — no re-initdb), and a best-effort `pg_ctl stop` runs on supervisor exit (container teardown is the real guarantee). The **serve handshake** reports `plane_enabled`, the daemon publishes `CreateResponse.PlaneURL = http://<container-ip>:8080` on dev images (empty otherwise), and the **run-start gate** probes the plane's `/healthz` on the bridge IP alongside the serve L1 check — a half-initialized plane can't pass.

  **MCP against the sandbox:** on dev images the container serve's config registers the built-in Orchicon MCP (`orchicon mcp`) pointed at the sandbox Postgres — the entry's environment carries `ORCHICON_MCP_TENANT_ID` + `ORCHICON_POSTGRES_DSN` (the sandbox DSN), and the command is forced to `/usr/local/bin/orchicon` (the daemon's read-only bind-mount, guaranteed present; the plane's own executable path is not). Workers get the `orchicon_*` tools natively against their own disposable DB — never the host plane's. Create-to-ready is ~6-8s on first dispatch per run (initdb ~0.4s + serve boot + migrations), overlapping the existing ~4s opencode-serve warm; warm-pool checkouts that find the plane mid-boot simply wait in the run-start gate.

  **No-DB-route invariant preserved:** the sandbox plane's DSN is container-local trust auth — it never learns the host plane's DSN, and the MCP sidecar is pointed at the sandbox DSN. The plane dies with the container (pool reset recreates pristine).

**Build:** `make runtime-build` (scripts/runtime.sh, `${ORCHICON_ENGINE:-podman}`) builds `orchicon-runtime:local` (plus `orchicon-runtime:local-gui` and `orchicon-runtime:orchicon-dev`) — **version-gated, not unconditional**. Each stock runtime image is tagged with an `org.orchicon.runtime.version` label derived from the app version + the SHA-256 of its Dockerfile (`<version>-<sha12>`; the `:gui`/`:dev` versions embed the base's version so a base change cascades to them). On every `runtime-build` the script inspects the existing image's label and **skips the build when it matches** — the base image no longer bakes the orchicon binary (the daemon mounts its own at container-create time), so its content is a pure function of the Dockerfiles and a normal dev rebuild (binary changed, Dockerfiles unchanged) skips all three. The script also skips any image carrying `org.orchicon.runtime.spec-version` (a daemon-built image from an edited+redeployed canned row) — runtime.sh never clobbers a tenant-owned build. Touch a Dockerfile (or bump the app version) and the affected variants rebuild. Escape hatch: `FORCE_RUNTIME=1 make runtime-build` (or `ORCHICON_FORCE_RUNTIME_REBUILD=1 scripts/runtime.sh build`) rebuilds regardless. The release workflow ships the runtime image to GHCR (`ghcr.io/beardedparrott/orchicon-runtime:<version>` + `:latest`, plus the `:gui` and `:dev` variants) — the one-command install does **not** pull it (runtime images are fetched on demand: the install offers a multi-select of the variants, default **none**, and declining all leaves a fully working plane in `local` mode), and the runtime daemon defaults to that image (`ORCHICON_RUNTIME_IMAGE` overrides; local dev pins the locally-built tag). `ORCHICON_RUNTIME_IMAGES` adds extra allowlisted stock images (base always included). **Model note:** executions dispatch with the worker's pinned `model_ref`; verification workers should pin a free model (e.g. `opencode/deepseek-v4-flash-free`).


### Native (orchicon-kind) session engine

The native adapter runs worker executions in-process against the tenant's configured providers (built-in profiles ⊕ overrides, §Providers above — no opencode serve). Its turn loop (`internal/orchicon/loop.go`) settles a session ONLY on an honest terminal, with opencode-adapter parity for the completion contract:

- **Decision-signal gate** (`internal/orchicon/completion.go`): a turn that ends `stop` is settled as success ONLY when the session output carries a REAL `ORCHICON WORKER SUMMARY:` sign-off — the same marker contract, placeholder detection (`realDecisionMarkerIn`/`placeholderMarkerBody`, kept in sync with `internal/opencode/session_run.go` and the scheduler's reconciler), and completion probe (`runCompletionProbe`, budget 2) as the opencode session transport. A markerless settle-point first interjects the probe turn (asking the worker to deliver its sign-off without restarting work); a reply carrying a real marker settles normally; a session that still cannot deliver after the budget fails honestly with `stalled:missing_decision_signal:completion_probe_no_response` — the workflow's loop-decision/re-ask/fail path owns the missing signal, never a phantom `succeeded`.
- **No synthesized stop**: every provider client (`openaicompat`, `ollama` native, `anthropic`, `legacycc`) maps a stream that ends WITHOUT the provider's end-of-response signal (`finish_reason` absent, `done_reason` "", `message_stop` with no `message_delta` stop_reason, no finish event) to `StopOther` — never to a synthesized `stop`. `StopLength` and `StopOther` are FAILURES in the loop (`model terminated with stop reason …`): a length-capped turn (the hardcoded `MaxTokens: 4096`) cut the model mid-generation — the exact shape of the reported hollow successes — and a stream with no stop signal never actually ended the turn. Only a real `stop`/`end_turn`/`done_reason:stop` settles, and only through the marker gate.

### Persistent Worker Sessions (session transport)

Worker executions run through a **persistent opencode session** — the ONLY execution transport (the legacy one-shot `opencode run` subprocess path was removed: a run that cannot get a session fails fast, `failed_to_start` → workflow recovery, instead of silently degrading to a second, inferior transport). One `opencode serve` instance owns each execution's session and its agent loop; the goal is the first user message, and liveness nudges + mid-run human messages join the session's per-session prompt queue (serialized by the server, so an injected message lands at the next turn boundary).

**Serve topology** (two populations, one `SessionClient` — `internal/opencode/session.go`):
- **The API shape is chosen per serve** (`internal/opencode/apisurface.go`), because opencode 2.x is a
  **different wire protocol** from 1.x rather than a set of options on one. The adapter speaks **both**, and
  the version comes from the serve's own reported value — so an existing 1.x install keeps working and a
  fresh 2.x install is not held back. Four surfaces differ: the **prompt body** (`{text, files}` vs
  `{text}`), **session creation and its response envelope**, the **models listing** (`--standalone` is a 2.x
  flag), and the **event vocabulary**. The vocabulary is the one that fails silently, and it is why this is
  called out here rather than left to the adapter: a client reading 1.x part names against a 2.x serve sees a
  stream whose events it does not recognise — including the one that ends a turn — so **the end of a turn is
  indistinguishable from the middle of one** and a run never completes. Unknown event shapes are therefore
  **passed through rather than dropped**, so the next protocol change degrades into visible unrecognised
  events instead of a hang. 2.x also brings **Code Mode**: MCP tools are reachable **only** inside `execute`
  as `tools["<server>"].<tool>`, which the worker prompt teaches, and the composite-tools `read`/`grep` deny
  is gated on the version that needs it.
- **Always-on host serve** (`internal/opencode/servehost.go`) for the in-process population — standalone dispatches, follow-ups, Ask Orchicon later, and any execution not bound to a workflow run. Spawned by the control plane at boot, supervised by a health watchdog with restart + backoff, against a **dedicated** persistent data dir (`~/.local/share/orchicon/opencode`, seeded with the operator's model auth — never shares an `opencode.db` with the operator's own opencode). Sessions survive serve restarts. The operator's MCP servers are merged in, plus the built-in Orchicon MCP (tenant-scoped).
- **Per-workflow-run container serve** for workflow executions. The supervisor starts `opencode serve` as a detached child (0.0.0.0, fixed port 4096, same guard + **stable** XDG data dir `/tmp/orchicon-serve-data`), owns the serve password (idempotent handshake), and the daemon returns the plane-reachable base URL (`http://<container-ip>:4096`) in `CreateResponse.ServeURL`. The serve is **warmed at container-create time** (the run-start gate passes `ServeConfig` to the daemon's checkout), so dispatch never cold-starts it. The plane reaches the serve **directly on the docker bridge** — no published port, no docker-proxy (a containerized plane cannot reach the host loopback, and published-port forwarding to a serve that starts lazily races). The serve config omits the operator's MCP servers (`SkipUserMCP`): a serve eagerly connects to every configured MCP server at startup, and the `orchicon`/`orchicon-dev` entries (which `docker exec` into containers) would hang it.
 - **Serve watchdog** (`internal/runtime/agent.go` `watchServe`): the supervisor polls the container serve every 10s and restarts it (in place, same port + password + stable XDG data dir, so sessions survive and the SSE client re-attaches by id) when it stops answering `/global/health` — covering a serve that WEDGES (alive but hung), which `watchExec` (process-exit only) never sees. The `runServe` idempotent handshake is liveness-gated: a registered-but-unhealthy serve is reported as DOWN (and restarted) rather than "up", so a dispatch never burns its 30s readiness probe against a dead serve.
 - **Run-start serve gate** (`runtime_ready`, `internal/runtime/lifecycle.go` `EnsureServing`): a workflow run does NOT dispatch **any** execution until its runtime container's opencode serve is **proven usable** (L1: `/global/health` AND a real session-create round-trip). The pending→running transition persists `runtime_ready=false`; an async ensure-serving pass (one goroutine per run, idempotent, re-triggered after a plane restart) leases the container, warms + probes the serve within `ORCHICON_RUNTIME_SERVE_READY_TIMEOUT` (default 120s), and flips the flag; the `WorkflowReconciler` holds step-DAG progression (and the `TaskReconciler` belt-and-suspenders-skips dispatch) while it is false. On `:orchicon-dev` images the gate ALSO requires the **sandbox plane's** `/healthz` to answer on the container bridge IP (inside the same window) — a half-initialized plane can't pass, so no execution dispatches against a run whose sandbox environment isn't ready. This converts the old dispatch-time race — a cold-starting serve failing the first execution's 30s window, then recovery looping — into a deterministic check at run start. A serve that cannot come up **fails the run at start** with a clear error (+ container release) instead of a step-level recovery loop. Headless serve sets the flag true immediately. **Adapter-aware (ADR-0003):** the gate only applies to runs with actual serve demand — `runNeedsServe` resolves each worker/approval step's model_ref (step-pinned version → latest published, unresolvable ⇒ conservative opencode demand) and a run with no serve-dependent kind (`opencode` today; native `orchicon` never needs it) arms `runtime_ready=true` with the `runtime.NoServeImage` sentinel, never calls `EnsureServing`, and creates no container (all container paths — `EnsureForRun`, `EnsureServing`, boot `Adopt` — no-op on the sentinel). The previously-observed failure mode (a native-only run failing at start with "runtime opencode serve failed to become usable" and sitting "waiting for dispatch…" until the serve deadline expired) is structurally impossible.
 - **Model-layer wedge recycling** (adapter, `internal/opencode/session_run.go`): the serve health watchdog cannot see a serve whose `/global/health` answers but whose **model turns fail instantly** (provider/API-level `session.error`). When `ORCHICON_SESSION_ERROR_RECYCLE_THRESHOLD` (default `3`) consecutive session errors accumulate across executions, the adapter **recycles the affected workflow's runtime container** (`Kill` → the lease is released + the container reset in the background; the next dispatch's checkout builds a fresh serve) — exactly the manual fix that un-wedged a field incident where every auto-retry re-hammered a poisoned serve in ~80ms. Any non-error progress (step/tool/message) resets the counter, so a single transient failure never recycles; the env override is documented in Settings → Defaults.
 - **Session-backend infra repair at dispatch** (adapter, `internal/opencode/adapter.go`): the session-setup loop distinguishes **infrastructure** failures from worker failures. When session creation fails because the backend itself is broken — the serve **died** (dial `connection refused`) or is **alive but poisoned** (`POST /session` → HTTP 5xx, e.g. a session store that errored with `Failed to execute statement`) — the dispatcher does NOT simply burn the step's retry budget into the same hole: it **recycles the run's runtime container** (bounded by `ORCHICON_SESSION_REPAIR_ATTEMPTS`, default `3`) and re-dispatches against the freshly-built serve. Recycle (not in-place restart) is deliberate: a poisoned session store lives on disk in the container's stable XDG data dir, so restarting the serve process in place (the watchdog) reuses the poison — killing the container discards it, and the step's on-disk worktree state survives, so the work **continues** rather than restarting cold. The repair is **not first-resort**: a single infra failure is retried on the same container (a fresh session create), so a healthy parallel step on the same run container is never torn down by one blip — only a **persistent** infra failure (consecutive count ≥ `ORCHICON_SESSION_INFRA_THRESHOLD`, default 2) triggers the recycle. Each repair re-runs the container-create serve handshake as its health gate before the next dispatch; the cycle is bounded by `ORCHICON_SESSION_REPAIR_ATTEMPTS` (default 3). Only after the repair budget is spent does the dispatch fail (`failed_to_start` → the step-level retry/recovery loop, which is bounded separately). This is the change that turns "session died → workflow failed" into "session died → container rebuilt → workflow continues", and it is what the 2026-08-22/23 SDLC incidents (run `01M0NSHWJYWSDHGP12676YAN8X` — refused; run `01M0P08V7D8AY7KT8AEJ924DKR` — `POST /session` 500s after a `Failed to execute statement`) exercise.
 - **Recovering-step never-limbo** (reconciler, `internal/scheduler/workflow_reconciler.go`): a recovering step whose dispatch gate can never resolve (its recovery row never materializes, or its terminal `resumed` recovery's seed never becomes resolvable — neither an active recovery nor a pending/running state, so nothing will move it) previously held the run "running" indefinitely (observed 45+ minutes). `recoveringStallTimeout` (`ORCHICON_RECOVERING_STALL_TIMEOUT`, default 15m) now **fails the step terminal** once the run has been running past the cap while the step stays un-resumable for one of those two dead-end reasons — letting the run engine set the run FAILED so the **Retry failed run** action surfaces (the step's attempt budget and in-flight recovery holds are untouched; a value `< 1s` disables the cap).
 - **Fail-fast dispatch**: `sessionClientFor` returning nil (no host serve, or the daemon's checkout failing to bring the container serve up) is a hard error → `failed_to_start` → workflow recovery. The daemon propagates serve-start instead of silently degrading; with the run-start gate, a container with a dead serve is recycled by the session-backend repair above rather than failing the whole run on first contact.
 - **Context efficiency** (lever that the ~99M-token/6-run incident exercises): (1) `external_directory` additionally allows the Orchicon-own `.orchicon/**` subtree so step workers in isolated worktrees can read the run's `.orchicon/<run>/` summary/facts/issues without a deny-per-read (each denied read = a wasted tool call + retry); (2) the execution guard allows scoped binaries (`rm`/`mv`/`cp`/`chmod`/`chown`/`ln`) inside the scratch dir `/tmp/orchicon`, so scratch cleanup doesn't trip the boundary; (3) `permission.task` is denied — Orchicon splices the work itself, so opencode's subagent tool (which would re-prepend a system prompt + re-carry parent history ≈ 2× context) is disabled, and the shared efficiency prompt tells workers not to delegate; (4) tool outputs are capped (`ORCHICON_MAX_TOOL_OUTPUT_BYTES`, default 128 KiB); (5) `contextfiles` caps: `MaxInlineFileBytes` 256→64 KiB + cumulative `MaxInlineContextBytes` 384 KiB. **Context-by-reference wave (delta handoff)**: (6) project/work-item context renders via `RenderManifest` — small core files (<= `ManifestInlineMaxBytes`, 4 KiB) inline (never-blind floor), larger files/dirs are a path+size manifest to read on demand (agnostic for any project shape); (7) a worker's Execution history is **delta** — full detail only for its DIRECT upstream steps (`DependsOn`), a compact `✓✗ step [iteration] — summary` index for every other prior step; (8) each step's full detail is persisted to `.orchicon/<run>/steps/<stepId>.md` (never overwritten) and `orchicon run-context <runID>` prints/greps that archive on demand. The stable prompt prefix stays byte-identical across a run's steps so KV/prompt caching still renders; AC/instructions are NEVER shrunk — only history re-embedding (the D guardrail).

**Transport:** `SessionClient` (create / `prompt_async` / abort / permission auto-reply) + the server's `/event` SSE bus, mapped to the same `{type, part}` legacy events `opencode run --format json` emits (`legacyEventFromBus` mirrors `run.ts`) and fed into the unchanged `parseEvent` pipeline — stall monitor, usage recorder, artifacts, summary accumulation, streaming callbacks all work identically across both transports. Completion is driven by `session.idle` (the server emits it only when every queued prompt is answered — a single user message spans many steps/tool loops, so step-finish alone is not a turn boundary). Worker system prompts ride the per-message `system` field (opencode applies it per turn), so a shared serve hosts different workers; the `ORCHICON WORKER SUMMARY: success|failure` decision-signal contract is preserved.

**Guardrails:** fatal stalls (`no_progress`/`text_loop`/`repetition`) and the wall-clock backstop abort the session (`POST /session/:id/abort`) instead of killing a process (the serve is shared). The advisory `no_file_progress` stall now sends a **liveness probe** — a `prompt_async` message asking the worker to report status and continue; any post-probe activity or a completed turn is evidence of liveness and **revives** the execution (`recovered:liveness_probe`, clearing the `stalled` notice), while no activity in the reply window fails it (`liveness_probe_no_response`). A **completion probe** closes the mirror-image hole at the END of a run: when `session.idle` fires but the accumulated output carries no `ORCHICON WORKER SUMMARY:` marker — the signature of a final model turn truncated mid-stream (a `step_finish` with reason `unknown`/0 tokens, so the worker never delivered its decision signal) — the still-live session is re-prompted to finish the summary instead of being recorded as a hollow success; a reply carrying the marker settles normally, and a session that still cannot produce it after the probe budget fails with `stalled:missing_decision_signal:completion_probe_no_response` so the workflow's loop-decision/re-ask/fail path (not a phantom `succeeded`) owns the missing signal. The stream-structure check was likewise hardened: a `step_finish` with reason `unknown` and zero tokens now counts as an unfinished final turn (`stats.unfinished()`), so the `stepStarts > stepFinishes` balance check no longer lets a 38/38-but-truncated stream slip through as a clean success (the downgrade is skipped if the output still carries the decision marker — the probe may have salvaged it). Caps: `ORCHICON_STALL_NUDGE_MAX` (default 2), one per advisory window, `ORCHICON_STALL_NUDGE_REPLY_WINDOW` (default 300s), `ORCHICON_STALL_NUDGE_COOLDOWN`. This resolves the false-positive class (an analyst producing output but not touching files no longer trips an unresolvable notice). The global kill-switch `ORCHICON_OPCODE_SESSION_TRANSPORT=0` and any serve-unavailable condition now make the execution FAIL FAST (no legacy one-shot fallback — that path was removed).

**Durable transcript + mid-run chat:** every session event (goal, nudges, human messages, assistant text, tool calls, reasoning, steps, errors) is recorded into `execution_session_parts` (tenant-scoped RLS, `ON DELETE CASCADE` from the execution) — the durable record that survives the serve/container lifecycle and is kept forever. The execution detail page renders it as an Ask-Orchicon-grade chat (the **SessionChatPane**): user messages right / assistant left, collapsible tool cards, auto-stick-to-bottom scrolling, and a composer that injects a mid-run message via `SendExecutionMessage` (no new execution/work item/workflow state — the reply streams back through the normal event stream). On a **completed** execution the same composer runs a one-shot **follow-up in the session** (`ContinueExecutionSession`): it re-attaches to the original session when its serve is still reachable, else seeds a fresh host-serve session with the durable transcript as context, and records the question + reply inline in the transcript — the conversation continues naturally, with **no new execution or work item**. The follow-up is **fire-and-forget**: the RPC records the user's question synchronously (the chat shows the bubble immediately) and returns at once, while the reply is collected asynchronously on a request-independent context (`context.WithoutCancel`) and appended when it lands — a long model turn can never block the browser connection (which previously surfaced as `NetworkError when attempting to fetch resource` on browsers with a response timeout, e.g. Firefox's ~115s default) nor discard the reply when the client disconnects mid-turn. The SessionChatPane polls the transcript while a follow-up reply is pending so the assistant's answer appears without a manual refresh; the reply window is `ORCHICON_FOLLOWUP_REPLY_WINDOW` (default 30m). `GetExecutionSession` returns the transcript for history.

`WorkerExecution.worker_name` (proto field 25) carries the worker's display name, LEFT JOINed from `workers` (tenant-scoped) by every execution reader — `GetExecution`, `ListExecutions`, `ListDispatchingExecutions`, `ListRunningExecutions`, `GetLatestExecutionForTask`. The executions list, execution detail, and run-detail pages render `worker_name` and fall back to the raw `worker_id` only when the worker row is gone (deleted); the UI derives no display name from an ID convention.

### Manual Development Setup

```bash
# Terminal 1: this instance — its services, then its host plane
make instance-up dev           # Postgres, NATS, OTel, Tempo, Loki, VM + the host plane

# Terminal 2: Migrations
make migrate                          # Apply database migrations

# Terminal 3: Frontend (optional, for hot-reload against the container's :8080)
make fe-install && make fe-dev        # Vite dev server on :5173
```

For source-level iteration on the control plane itself, rebuild the image and restart the instance (see the Local Development Loop above).

### Makefile Targets

| Target | Description |
|---|---|
| **Tooling** | |
| `tools` | Install `buf` and `atlas` CLI tools |
| **Codegen** | |
| `gen` | Generate Go + TypeScript from Protobuf (`buf generate`) |
| `lint` | Lint Protobuf schema (`buf lint`) |
| `proto` | Lint + generate combined |
| **Go Control Plane** | |
| `build` | Build binary to `bin/` |
| `run` | Run from source |
| `test` | Run Go tests |
| `vet` | Run `go vet` |
| `tidy` | Run `go mod tidy` |
| **Database** | |
| `migrate` | Apply pending Atlas migrations |
| `migrate-diff` | Generate new migration from `db/schema.hcl` |
| `migrate-hash` | Recompute Atlas migration directory hash |
| `rls-check` | Verify every `tenant_id` table has RLS policy |
| **Instance** (host-resident; no image, no instance container) | |
| `instance-build` | Build `bin/orchicon` + `bin/orch` (binaries only — there is no image) |
| `instance-up` | Start this instance on the host (services + plane; `instance=dev` default) |
| `instance-down` | Stop this instance (plane and the services it started) |
| `instance-restart` | Restart this instance without rebuilding anything |
| `instance-status` | Show whether this instance's plane and services are up and healthy |
| `instance-logs` | Tail this instance's plane log |
| `instance-ps` | List the ORCHICON instances on this host and their state |
| `instance-rebuild` | Stop this instance, rebuild the binaries (frontend always forced), start it (usage: `make instance-rebuild instance=dev\|prod\|test`) |
| **Runtime** (podman; `scripts/runtime.sh`) | |
| `runtime-build` | Build the stock workflow runtime images, version-gated (skipped when unchanged) |
| `runtime-daemon` | Start the host-side workflow runtime daemon (restarted when its binary is stale) |
| `runtime-stop` | Stop the runtime daemon |
| `runtime-status` | Show whether the runtime daemon answers, and on which socket |
| **Frontend** | |
| `fe-install` | Install frontend dependencies |
| `fe-dev` | Start Vite dev server |
| `fe-build` | Build for production (`force-fe=1` always rebuilds) |
| `fe-lint` | Lint frontend |
| **Install** | |
| `install-dry-run` | Dry-run the install script (no changes made) |
| `install-uninstall` | Uninstall Orchicon via the install script |
| **Hygiene** | |
| `clean` | Clear the Go build cache (`go clean -cache -testcache -modcache`) + `bin/`. The HAMMER — empties the whole cache, so the next build recompiles everything. Use `cache-trim` for routine hygiene |
| `cache-trim` | Bound the Go build cache by **size**, evicting coldest-first, keeping the entries the next build wants. A no-op under the cap (`CACHE_CAP_MB`, default 20 GiB). Preview with `cache-trim cache_dry=1`. Runs automatically at the end of `full-rebuild`. See *The Go build cache* below |
| `cache-check` | Report the Go build cache size **against the cap**, and whether a trim is due |
| `cache-trim-test` | CI gate: assert the cache trim's eviction semantics (order, grace window, stop-at-cap, `--dry-run`) and that it refuses to run against a non-cache directory |
| `host-residency-test` | CI gate: the instance **launch shape** — that a plain `up` produces the default residency, that every per-instance value (ports, plane URL, data dir) is its OWN rather than shared with another instance, and that the host plane's two listeners are concrete addresses that cannot collide. Docker-free: it resolves shapes through `scripts/orchicon.sh`'s own functions |
| `clean-docker` | Prune Orchicon's dangling images + its own stopped containers (`--filter label=orchicon-instance`). **Never volumes**: it used to run `docker volume prune -f` host-wide, which removes other projects' data on any machine with more than Orchicon on it |
| **CI** | |
| `cross-compile` | Compile both shipped binaries for every release platform (linux/darwin/windows × amd64/arm64, `CGO_ENABLED=0`). Catches platform-specific breaks — see *Continuous integration* below. Builds into a **throwaway `GOCACHE`**: its six-platform output is worthless to a dev host and would otherwise be unreclaimable, so it must never land in the shared cache (see *The Go build cache*) |
| `ci-go` | The Go control-plane gate: lint → gen-check → vet → test → synth-data → rls-check → adapter-bake-guard → **install-ps1-test** → **install-path-test** → **host-residency-test** → **cache-trim-test** → **cross-compile**. This is exactly what the `go-ci` workflow job runs. The `*-test` harnesses in the middle are the SHELL gates — they guard the installers, the launch shape and the Go cache trim, none of which Go tests can reach |
| `ci` | `ci-go` + `fe-lint` + `fe-test` — the full gate |

The deprecated `container-*` names are real targets that still work: each prints what it became and delegates (`container-up` → `instance-up`, `container-build` → `instance-build`, `container-rebuild` → `instance-rebuild`, …). They carry no `##` comment on purpose, so `make help` lists only the canonical names.

### Code Generation

Protobuf schema (`proto/`) is the single source of truth:

```bash
make gen    # buf generate → api/gen/go + frontend/src/api/gen
```

This generates Go handlers and TypeScript Connect-ES clients. Generated code is committed to the repo.

### The Go build cache

The dev build cache (`.dev/tools/gocache`, exported as `GOCACHE` by the Makefile) is what makes
incremental builds fast, and it is also the largest single thing on a development disk. It reached
**71.6 GB** once. Two facts explain that, and both had to be fixed:

**Go's own trim cannot bound this cache.** The toolchain's policy
(`src/cmd/go/internal/cache/cache.go`) is age-based with a hard five-day floor:

```go
trimInterval = 24 * time.Hour
trimLimit    = 5 * 24 * time.Hour
cutoff := now.Add(-trimLimit - mtimeInterval)
```

At its worst the cache held 99,869 entries and **not one was older than that cutoff**, so a trim
that had completed 50 minutes earlier reclaimed nothing. An age rule with a five-day floor cannot
bound a cache that grows ~30 GB in a day. `go clean -cache` is not the answer either — it is
all-or-nothing, and throws away the hot entries with the cold.

**A cross-platform compile gate was feeding it.** `make cross-compile` (run by `ci-go`, and therefore
by every `full-rebuild`) builds both shipped binaries for every release platform. The per-platform
package archives are ~130 MB each, and all of them landed in the shared cache: measured while the
matrix still carried SIX platforms, **31.6 GB, 44% of it, was non-native** — artifacts nothing on an
amd64 dev host ever links. (The gate is six platforms and the SHIP list is five — `windows/amd64` ships
as `orchicon_<version>_windows_amd64.zip`, `windows/arm64` is compile-only; see `cross-compile` below.
The mechanism and the fix below are unchanged.) It is now built into a **throwaway
`GOCACHE`**, removed by an `EXIT` trap. Measured: the shared cache is
**byte-identical** across a full `make cross-compile`, at a cost of ~2m16s of CPU per gate run
(one platform cold-compiles in ~21s / ~1.1 GB from a clean cache).

**What is left is bounded by size.** `make cache-trim` (`scripts/gocache-trim.sh`) evicts
coldest-mtime-first until the cache fits `CACHE_CAP_MB` (default 20 GiB), never touching anything
used inside a grace window (default 1h — Go's own `mtimeInterval`, so a build running concurrently
with the trim cannot have a just-written artifact deleted). It is a no-op under the cap, and it
runs at the end of `full-rebuild`, so the run that lays down a day of artifacts also bounds them.
Only `<xx>/<hex>-{a,d}` files are ever candidates — the same set the toolchain's `trimSubdir`
walks, so `trim.txt`, `README` and any stray file are never touched. It refuses outright to run
against `/`, `$HOME`, a git repo root, or a non-empty directory that does not look like a cache.

```bash
make cache-check              # size against the cap, and whether a trim is due
make cache-trim cache_dry=1   # preview the eviction
make cache-trim               # enforce the cap
make cache-trim CACHE_CAP_MB=8192
make clean                    # the hammer: empty the cache entirely
```

### Snapshots, and the space files no longer occupy

Cleaning the build cache reclaimed **65.6 GB and freed 7.0 GB**. Nothing had leaked, nothing was
held open, and `df` agreed with `du` — because on btrfs those two answer different questions, and
the gap between them is invisible. Copy-on-write keeps an extent alive until the **last**
reference to it goes, and a snapshot is a reference. Deleting a file frees nothing while a
snapshot still points at it.

Measured here by subtracting `du` of every live file from the filesystem's data in use:

| | |
|---|---|
| btrfs data in use | 422.4 GiB |
| live files (Σ `du -sx` over all 7 mounts) | 175.1 GiB |
| **held by snapshots, in no live file** | **≥ 247.9 GiB — 59%** |

**And the decisive experiment, which beats any estimate.** One snapshot was deleted —
`sudo snapper -c home delete 1`, the Jul 31 one. Free space went **38 GiB → 127 GiB**, and btrfs
data went **514.5 → 425.6 GiB**: **+89 GiB freed, −88.9 GiB of data extents**. Those agree to the
byte. That 89 GiB was in no live file — one snapshot was pinning it, and removing the pin
released it immediately. Anything described on this page as a *theory* about pinned space should
be read against that measurement.

**Where it comes from.** `/home` is a subvolume of its own (`@home`), and snapper is configured
for it *and* for `/`. The `home` config takes **hourly** timeline snapshots: `#1` is Jul 31, the
latest was `#1591` — ≈1,590 in 70 days — while cleanup keeps only ~17. A snapshot pins the
pre-change version of every file modified or deleted since it was taken, and a home directory
that churns build caches, container layers and `node_modules` makes seventeen snapshots worth
hundreds of gigabytes. The `root` config is *not* a factor: it sets `TIMELINE_CREATE="no"` and
only fires on package operations. **One config, one subvolume, 343 GiB.**

**Seeing it.** The figures above came from subtracting `du` of every live file from the filesystem's
data in use, which was a one-off host measurement and is no longer a command in this repo. What
remains is the machine-readable half: the per-snapshot exclusive-bytes figure and `df` deltas at the
bottom of this section. **Treat every estimate as a bound and the `df` DELTA as the measurement** —
delete one snapshot and watch `df`.

**Compression is the subtlety that bites.** `/home` mounts `compress=zstd:3`, and btrfs reports
`st_blocks` as a file's **apparent** size — so `du`, `ls -ls` **and** `btrfs filesystem du` all
overstate anything that compresses. Measured, 1 GiB of zeros against that mount:

| tool | reports | truth |
|---|---|---|
| `du -s --block-size=1` | 1 GiB | |
| `ls -ls` (`st_blocks`) | 1 GiB | |
| `btrfs filesystem du` | 1 GiB | |
| `df` delta | | **18.7 MiB** |

That is a 57× overstatement, and it means the subtraction's second term is too large, so `pinned`
comes out LOW — it is a **lower bound**, and the report labels it as one. There is no
unprivileged way to measure live physical bytes (`compsize` is the exact tool and needs root), so
**the number to act on is a DELTA**: delete one snapshot and watch `df`. Every per-snapshot
"exclusive bytes" figure you can get without root is an upper bound for the same reason.

```bash
# The operator's own numbers above came from a one-off subtraction; these need root and are the
# reproducible half.
sudo snapper -c home list                       # the snapshots
sudo snapper -c home delete <N>                 # then re-check df — the delta is the truth
```

**Two levers, and the second is the structural one.**

1. **Bound the retention.** Snapper's timeline limits are the direct control, and the oldest
   retained snapshot is the one that pins the most — it holds the oldest copy of everything
   deleted since. Needs root. `~/ai-tools/snapper-prune.sh` does this in one step: it keeps the
   newest N and deletes the rest oldest-first, dry-run by default, reporting the `df` delta per
   snapshot so the reclaim is measured rather than predicted. It never touches `#0`, and it
   refuses `--keep 0`.
2. **Move regenerable churn off the snapshotted subvolume.** A btrfs snapshot **cannot exclude a
   path** — it is per-subvolume, which is exactly why `/var/cache`, `/var/tmp` and `/var/log` are
   separate subvolumes on this machine. So churn that is *regenerable* (build caches, worktrees,
   container layers) belongs on a subvolume that is not snapshotted, or on another device.

`GOCACHE` and `GOTMPDIR` are already overridable (`?=` at the top of the Makefile), so lever 2
needs no code change — only a path. Verified end-to-end:

```bash
GOCACHE=/mnt/storage/orchicon-gocache make test
```

a real build under that override wrote **430 entries / 34 MB** to the new location and left the
project cache at **43,403 entries — unchanged**. The override flows through `make`, `cache-check`
and `cache-trim` alike.

```bash
# Operator actions — all need root, none are automatable from here.
sudo snapper list-configs                                     # which configs exist
sudo snapper -c home list                                     # the snapshots

# Bytes EXCLUSIVE to each snapshot = what deleting that snapshot actually frees.
sudo sh -c 'btrfs filesystem du -s --raw /home/.snapshots/*/snapshot' \
  | tail -n +2 | sort -k2 -n

sudo snapper -c home delete <N>                               # then re-check df

# One shot: keep the newest 3, delete the rest, measuring as it goes.
~/ai-tools/snapper-prune.sh --keep 3            # dry run (default)
~/ai-tools/snapper-prune.sh --keep 3 --yes      # do it
```

**The glob has to expand as root**, and that is easy to get wrong: `/home/.snapshots` is
`drwxr-x--- root:root`, so an unprivileged shell cannot list it and passes the pattern through
literally, and `btrfs` then reports `No such file or directory` for a path that plainly exists.
`sudo` does not fix it on its own — `sudo btrfs ... .snapshots/*/snapshot` expands the glob in
**your** shell before `sudo` runs. Wrapping the whole command in `sh -c` puts the expansion
inside the root shell. For a glob-free equivalent:

```bash
sudo find /home/.snapshots -mindepth 2 -maxdepth 2 -name snapshot \
  -exec btrfs filesystem du -s --raw {} + | tail -n +2 | sort -k2 -n
```

Note that freeing extents does not necessarily return chunks to `Device unallocated`; free space
rises regardless, and a `btrfs balance` (IO-heavy, optional) is only needed to reclaim the chunks.

### Database Migrations

Migrations are managed by Atlas (declarative):

```bash
make migrate        # Apply pending migrations
make migrate-diff   # Generate new migration from schema changes
make migrate-hash   # Recompute migration directory hash
```

Key rules:
- Migrations are forward-only (no down migrations)
- Every `ALTER TABLE ADD COLUMN` must use `IF NOT EXISTS`
- Every `REFERENCES` column must carry `ON DELETE SET NULL` or `ON DELETE CASCADE`
- Every `tenant_id` column must have an RLS policy

### Testing

```bash
# Go tests
make test

# Full CI gate
make ci

# RLS policy check (must pass before merge)
make rls-check
```

### Continuous integration

The workflows live in `.github/workflows/`. `ci.yml` runs three jobs — `go-ci` (which is
`make ci-go`), `fe-lint` and `docs-check` — and the two things worth knowing are **when it runs** and
**what the Go job actually compiles**.

**It runs for pull requests into `develop` AND `main`.** The `main` entry is not decorative: a release
is cut by merging `develop` → `main`, so that is the PR whose merge produces the shipped artefacts, and
for a while it was the one PR CI never tested. The consequence was concrete — v0.4.0 was tagged and then
produced **no release at all**, because `release.yml` failed on both Windows targets with
`undefined: syscall.Kill` (a Unix-only symbol called from a file with no build constraint). Every gate
was green; the artefact could not be built. `auto-release.yml` had already created the tag by then, so
the failure arrived *after* the version existed.

**`go-ci` COMPILES EVERY PLATFORM THE RELEASE SHIPS TO, which is what catches that class of bug.**
`go build`, `go vet` and `go test` all pass on linux/amd64 for code that cannot build for Windows, so no
amount of running them on one platform would have found it. `make cross-compile` compiles the exact
release matrix — linux/darwin/windows on amd64 and arm64, `CGO_ENABLED=0`, both binaries — and it is
part of `make ci-go`, so the gate and the release cannot disagree about which platforms must build.
(the release ships five of those six — see *GitHub Releases*)

**`release.yml` guards itself: only tags reachable from `main` are released.** Any tag not on `main` is
skipped with a warning, so a stray tag can never publish a release by accident. (Develop mints no
version tags of its own: the only `v*` tags are releases, and dev builds report `git describe`.) The release matrix additionally verifies what it is about to publish — if any leg
fails, **no GitHub Release is created**, which is the correct failure but silent at the time: the tag
exists and nothing is downloadable. If a version has a tag and no release, check `release.yml`'s run for
that tag before anything else.

### Verification Checklist

Before marking any change complete:

1. **`make ci` passes** — buf lint, codegen, go vet/test, RLS gate
2. **Instance starts healthy** — `make instance-build && make instance-up instance=dev`, then `make instance-status` shows the dev instance running and healthy; `curl http://localhost:8080/healthz` returns `{"status":"ok"}`
3. **Migrations apply cleanly** — on a fresh container data volume (`ORCHICON_PG_VOLUME=fresh`); `make rls-check` passes
4. **Control plane boots** — `make build && make run`, then `curl http://localhost:8080/healthz` returns `{"status":"ok"}` in <2s
5. **Frontend renders** — `make fe-dev`, then `curl http://localhost:5173/` returns HTTP 200

### Key Architecture Invariants

1. No business logic in the frontend — the UI reflects server state
2. No hand-written API URLs — use the generated Connect-ES client
3. No mutations outside the transactional outbox pattern
4. No raw SQL outside the data-access layer (`internal/db/`)
5. Every `tenant_id` table must have an RLS policy
6. Adapters never touch Postgres or NATS directly — gRPC stream only
7. No automatic model failover — the human defines the exact model
8. Recovery is opt-out, not opt-in
9. Migrations are forward-only
10. **A permission ask blocks its turn** — the adapter holds the tool call on the decision, so a model can never act on an action the operator has not answered
11. **A deny is a decision, not a permission request** — no card is raised for it, and no session grant, accept entry or Fullsend can override it
12. **Silence is a denial, and the model is told which** — a timeout fails closed, but is reported as *expired* rather than as an operator refusal (the operator did not refuse, and the call will ask again)
13. **The transcript is the server's truth for what happened to an ask** — a decision is written into the turn's ledger keyed by ask id and persisted with the message, so any client (a second tab, another device, a reload) settles the same way the answering client did
14. **A mode is enforced by the adapter, not requested in a prompt** — the tool boundary for brainstorm/iteration/quick-work is applied below the model, so it holds for every adapter
15. **Session directory grants live in memory and die with the plane; Fullsend persists per conversation** — directory grants clear on restart, while `fullsend` is persisted in Postgres (`ask_orchicon_conversations.fullsend`) and still obeys deny entries and never-allow rules

### Styling & Conventions

- **Go**: Standard library style, `internal/` packages, pgx parameterized queries
- **TypeScript**: TanStack Query for server state, Zustand for UI state, shadcn/ui components
- **CSS**: Tailwind utility classes with **20** CSS-variable themes (10 light + 10 dark — `LIGHT_THEMES` + `DARK_THEMES` in `frontend/src/lib/themes.ts`; the default dark theme is **Teal Depths**)
- **Protobuf**: `proto/orchicon/api/v1/` for public API, `proto/orchicon/adapter/v1/` for runtime contract

---

## Deployment

### Cloudflare Pages (Landing Page)

The static landing page at `orchicon.dev` is deployed via Cloudflare Pages:

1. Push to `main` triggers auto-deploy
2. `scripts/build-site.sh` copies `scripts/install.sh` → `site/install` and `scripts/install.ps1` → `site/install.ps1`
3. Cloudflare Pages builds with: `bash scripts/build-site.sh` from repo root, output dir = `site/`

**Build settings** (configured in Cloudflare Dashboard):
- Build command: `bash scripts/build-site.sh`
- Build output directory: `site`
- Root directory: (blank = repo root)

The Cloudflare Pages project (`orchicon-site`), its `wrangler.toml` and the one-time
setup notes are deployment configuration rather than part of this repository, and are
therefore kept out of it.


### GitHub Releases (Binary Distribution)

1. Tag push matching `v*.*.*` triggers `release.yml`
2. Builds binaries for 5 platforms: linux/amd64, linux/arm64, darwin/amd64, darwin/arm64,
   windows/amd64 (packaged as `orchicon_<version>_windows_amd64.zip` holding `orchicon.exe` and
   `orch.exe`)
   (Windows ships because the plane and the host services are HOST processes there, so `install` and
   `serve` run a native `orchicon.exe`; WSL2 is left with only the runtime containers. `windows/arm64`
   is compile-gated by `make cross-compile` but not published: Windows on ARM runs the amd64 zip under
   emulation.)
3. Creates a GitHub Release with platform-specific archives
4. The install scripts download from the latest release

### Desktop App Packaging (macOS .app, Windows WebView2, Linux WebKitGTK)

The desktop app is a **Wails shell** (`cmd/orchicon-desktop/`) around the same frontend the browser
gets, and it is a *client*: it talks to a plane over loopback and starts one if none is
running. Packaging it is a separate concern from building it, and it lives in three places:

- **`internal/desktoppreflight/`** — the webview check, run before `wails.Run` so a missing
  runtime produces a sentence instead of a blank window. It is a plain Go package with every
  OS capability injected through `Probe`, so `Evaluate(goos, probe)` is unit-tested on any
  runner. Linux is the exception that proves the rule: WebKitGTK is a **dynamic-link**
  dependency, so the loader fails before `main()` — the real Linux check is a POSIX-sh
  launcher (`deploy/desktop/linux/orchicon-desktop`, installed at `/usr/bin/orchicon-desktop`,
  exec'ing the binary from `/usr/lib/orchicon/`) and the AppImage's `AppRun`.
- **`deploy/desktop/`** — the packaging descriptors: `nfpm.yaml` (the `.deb`, whose
  `depends:` is where the WebKitGTK requirement is *declared*), `appimage/` (bundles webkit
  for distros that dropped 4.0), `macos/` (`entitlements.plist` plus
  `sign-and-notarize.sh`: codesign → `notarytool submit --wait` → `stapler staple` →
  `spctl -a` **assertion**, so an unsigned or unstapled `.app` fails the job), and
  `windows/README-WINDOWS.txt` for the portable zip.
- **`.github/workflows/release.yml`** — three single-OS desktop jobs (`desktop-linux` on
  `ubuntu-22.04`, `desktop-macos` on `macos-14`, `desktop-windows` on `windows-latest`).
  They are single-OS rather than a matrix on purpose: each platform needs a different runner
  (notarisation cannot happen on Linux), and the release matrix scanner in
  `cmd/orchicon/ci_release_workflows_test.go` reads every `- os:` line as a CLI platform.
  None of them is in `release:`'s `needs:` — desktop artifacts join the release through an
  optional `pattern: 'orchicon-desktop-*'` download with `continue-on-error: true`, so a
  webkit or notarisation failure can never stop the CLI binaries from publishing.

Runner strategy and the local `make desktop-*` targets are documented in
`deploy/desktop/README.md`; the user-facing side is in USERGUIDE §3.

### Release Workflow

1. Create a PR with the `release` label
2. Merge to `main`, then run `scripts/release.sh` — it creates the version tag and
   dispatches the release workflow
3. `release.yml` builds and publishes binaries

---

## Environment Variables Reference

| Variable | Default | Purpose |
|---|---|---|
| `ORCHICON_HTTP_ADDR` | `:8080` | HTTP listen address (frontend + API) |
| `ORCHICON_HTTP_EXTRA_BIND` | *(empty)* | Second HTTP bind: a concrete docker-bridge `host:port` (e.g. `172.17.0.1:8091`), so runtime containers reach a host-resident plane across the bridge. Loopback-only when empty. Never a wildcard — the plane must not be reachable from another machine. Set per instance by `bridge_bind_env <dev\|prod>` (`scripts/lib/instances.sh`) and reported by `orchicon plane status`. |
| `ORCHICON_GRPC_ADDR` | `:9090` | gRPC listen address |
| `ORCHICON_POSTGRES_DSN` | `postgres://orchicon:orchicon@localhost:5432/orchicon?sslmode=disable` | PostgreSQL connection string |
| `ORCHICON_NATS_URL` | `nats://localhost:4222` | NATS server URL |
| `ORCHICON_OTEL_ENDPOINT` | `localhost:4317` | OTel collector gRPC endpoint |
| ~~`ORCHICON_GRAFANA_URL`~~ | ~~`http://localhost:3002`~~ | **REMOVED** — the config knob, its default and the `/grafana` proxy are gone |
| `ORCHICON_TEMPO_URL` | `http://localhost:3200` | Tempo query API URL |
| `ORCHICON_LOKI_URL` | `http://localhost:3100` | Loki query API URL |
| `ORCHICON_VM_URL` | `http://localhost:8428` | VictoriaMetrics query API URL |
| `ORCHICON_MODE` | `local` | Operating mode: `local` or `production` |
| `ORCHICON_DEPLOYMENT_TENANT_ID` | `tnt_dev` | The single tenant this deployment owns: the OIDC callback, embedded-OP local login, and the local-admin bootstrap all resolve logins into it; boot provisions it via the tenant seed. Must be lowercase alphanumerics plus `-`/`_` (≤63 chars); a misconfigured value fails boot. IdP identity claims are never consulted for tenant selection |
| `ORCHICON_BLOB_STORE` | `local` | Blob store backend: `local` or `s3` |
| `ORCHICON_OIDC_ISSUER` | `local` | OIDC issuer URL (or `local` for dev IdP) |
| `ORCHICON_OIDC_CLIENT_ID` | (none) | OIDC client ID |
| `ORCHICON_OIDC_CLIENT_SECRET` | (none) | OIDC client secret |
| `ORCHICON_SIGNING_KEY` | (auto-generated) | JWT signing key (required in production) |
| `ORCHICON_SIMULATE_ADAPTER` | `false` | Enable adapter simulation mode (no-op dispatch) |
| `ORCHICON_STALL_NO_PROGRESS_WINDOW` | `300s` | Time without step_finish/token progress before stall (overrides DB setting) |
| `ORCHICON_STALL_NO_FILE_DIFF_WINDOW` | `15m` | Time without file modifications before stall — **advisory only**; the execution is NOT failed. A reviewer/QA worker may legitimately produce output without touching files (overrides DB setting) |
| `ORCHICON_STALL_TEXT_LOOP_WINDOW` | `10m` | Time of text-only output with no meaningful action before stall (overrides DB setting) |
| `ORCHICON_STALL_REPETITION_COUNT` | `5` | Repeated tool calls before stall within window (overrides DB setting) |
| `ORCHICON_STALL_REPETITION_WINDOW` | `300s` | Window for repetition count detection (overrides DB setting) |
| `ORCHICON_STALL_WALL_CLOCK_SECONDS` | `3600` | Hard per-execution timeout in seconds. 0 = disabled. Default 3600 (1 hour). (overrides DB setting) |
| `ORCHICON_OPCODE_SESSION_TRANSPORT` | `1` | Session transport master switch. `0` = session transport disabled → every execution FAILS fast (the one-shot `opencode run` fallback was removed) |
| `ORCHICON_STALL_NUDGE_MAX` | `2` | Max liveness probes per execution (advisory no_file_progress stalls) |
| `ORCHICON_STALL_NUDGE_REPLY_WINDOW` | `300s` | Probe reply window; no activity within it fails the execution |
| `ORCHICON_STALL_NUDGE_COOLDOWN` | `60s` | Minimum gap between probes |
| `ORCHICON_COMPACT_CACHE_DISCOUNT` | `0.1` | **Deprecated / no longer used.** Cache-read weighting in the compaction gate was removed: cost is priced (cache-aware) by the provider, and the `tokens` gate counts FRESH tokens only (prompt+completion+reasoning), with cache reads excluded. Cache reads still govern spend via the cost gate, which prices them at the provider's discounted rate. |
| `ORCHICON_COMPACT_MIN_TURNS` | `2` | Minimum completed turns before the compact-on-budget-breach gate is armed (prevents compact-at-start and the compact loop) |
| `ORCHICON_COMPACT_MAX` | `1` | Max compactions per execution. The spend accumulator is cumulative, so once a budget is tripped it stays tripped — capping at 1 prevents re-collapsing the fresh post-compact summary every turn. 0 disables compaction entirely |
| `ORCHICON_FOLLOWUP_REPLY_WINDOW` | `30m` | Async follow-up reply window; the collected reply is written when it lands within this bound |
| `ORCHICON_ASK_REPLY_WINDOW` | `30m` | Ask Orchicon detached reply window; a turn that goes quiet for this bound is persisted as a timeout error message. A turn **parked on a permission/question card is exempt** — the operator is what it is waiting on, so the window re-arms and the registry's TTL sweep spares it (see §Ask Orchicon consent), and the turn ends on a decision or a stop rather than on a timer |
| `ORCHICON_ASK_ENDED_ON_TOOL_CONTINUATIONS` | `1` | Ask Orchicon: how many times a turn that an adapter closes straight after a tool call (no text after it) is re-prompted on the same session to continue. `0` disables the guard. Skipped after `ask_user`, with a card open, or after a cancel (`internal/askorchicon/chat_continuation.go`) |
| `ORCHICON_ASK_TIMEOUT` | `60s` | Ask Orchicon send-accept bound: how long a turn's attempt waits for the serve to accept the sent message once subscribed. A wedged serve fails fast instead of silently queuing |
| `ORCHICON_ASK_SERVE_DOWN_GRACE` | `15s` | Ask Orchicon serve-down fast-fail: how long a turn whose serve has NEVER accepted a connection keeps retrying before the reply is persisted as a serve-unavailable error (a serve that was live earlier keeps the full reply window for restart recovery) |
| `ORCHICON_ASK_REATTACH_BACKOFF` | `2s` | Ask Orchicon pause between re-attach attempts after serve loss mid-reply (the collector retries inside the reply window) |
| `ORCHICON_ASK_STALL_NO_PROGRESS_WINDOW` | `120s` | Ask Orchicon stall monitor: no text/reasoning/step_finish/tool_use for our session within the window trips `no_progress`, aborts the serve session and fails the turn with a clear, retryable error |
| `ORCHICON_ASK_STALL_NO_TOOL_NO_PROGRESS_WINDOW` | `300s` | Ask Orchicon: silence window while NO tool is open. Overrides Settings → `stall_ask_no_tool_window_seconds`. A trip first sends a hidden nudge (`stall_nudge_max` / `stall_nudge_reply_window_seconds`; Ask defaults 2 / 120s; `chat_nudge.go`) and aborts only when the budget is spent or the adapter has no prompt queue |
| `ORCHICON_ASK_STALL_REPETITION_COUNT` | `5` | Ask Orchicon stall monitor: same tool-call signature repeated more than this many times within the repetition window trips `repetition` |
| `ORCHICON_ASK_STALL_REPETITION_WINDOW` | `300s` | Ask Orchicon stall monitor: the window over which identical tool-call signatures are counted for the repetition signal |
| `ORCHICON_ASK_TURN_MAX_AGE` | `31m` | Ask Orchicon turn-registry TTL: a turn older than this is evicted by the background sweeper (collector cancelled, serve session aborted) so no conversation can be blocked forever by a wedged collector |
| `ORCHICON_ASK_SWEEP_INTERVAL` | `1m` | Ask Orchicon turn-registry sweeper tick interval (dev/test knob) |
| `ORCHICON_PERMISSION_POLICY` | *(per-instance data dir)* | The Ask permission policy file (`deny`/`accept` lists). Read on **every** gated decision, so an edit takes effect on the next call — no restart |
| `ORCHICON_ASK_CONSENT_WAIT` | *unset — no bound* | Optional leash on a permission card; unset means a card waits for the operator indefinitely (a human deciding is not a stall, and no timer ends the wait). When set, a timeout is a **denial** (fail closed) and the model is told it *expired* rather than that the operator refused. `ORCHICON_CLAUDE_CONSENT_WAIT` is the same knob for the claude transport, and the two defaults are kept identical on purpose |
| `ORCHICON_ASK_MCP_TOOL_WEDGE_WINDOW` | `120s` | A tool call issued but never resolved within this window is treated as a wedged MCP call and the session is recycled (any activity resets it) |
| `ORCHICON_ASK_MCP_RECONNECT_ATTEMPTS` | `3` | How many times a wedged session is recycled within one turn before the turn is failed with a clear, retryable error |
| `ORCHICON_MCP_TENANT_ID` | `tnt_dev` | Tenant for the built-in Orchicon MCP registered on the host serve |
| `ORCHICON_REAP_GRACE_SECONDS` | `60` | Liveness reaper: min execution age before reaping is considered (overrides DB setting) |
| `ORCHICON_REAP_CONSECUTIVE_FAILURES` | `3` | Liveness reaper: consecutive not-alive probes before an execution is reaped (overrides DB setting) |
| `ORCHICON_SESSION_ERROR_RECYCLE_THRESHOLD` | `3` | Session-transport watchdog: consecutive model-layer `session.error` failures before the adapter recycles the workflow's runtime container (a serve whose health answers but whose model turns fail — invisible to the health watchdog). `<1` disables recycling |
| `ORCHICON_RECONNECT_ATTEMPTS` | `3` | Transport resilience: client retries of a broken exec stream (overrides DB setting) |
| `ORCHICON_RECONNECT_GRACE_SECONDS` | `60` | Transport resilience: supervisor keep-alive for an orphaned child before killing it (overrides DB setting) |
| `ORCHICON_LOG_DIR` | `.dev/logs` | Directory for the rotating serve log file (detached `serve --detach`) |
| `ORCHICON_LOG_MAX_SIZE_MB` | `100` | Rotate the active log file once it exceeds this size (MB) |
| `ORCHICON_LOG_ROLL_INTERVAL_HOURS` | `24` | Rotate by time at least this often (hours; 24 = daily, 1 = hourly) |
| `ORCHICON_LOG_RETENTION_DAYS` | `7` | Prune rotated log files older than this many days |
| `ORCHICON_LOG_MAX_FILES` | `7` | Keep at most this many rotated log files (newest kept) |
| `ORCHICON_RUNTIME_MAX_AGE` | `24h` | **Obsolete** — the warm pool owns container cleanup (reset at daemon start + idle-reap). Kept for config compatibility; no longer read. |
| `ORCHICON_RUNTIME_SWEEP_INTERVAL` | `5m` | **Obsolete** — superseded by the pool's idle-reap. Kept for config compatibility; no longer read. |
| `ORCHICON_RUNTIME_SERVE_READY_TIMEOUT` | `120s` | Run-start serve gate: how long the async ensure-serving pass probes the runtime container's opencode serve (L1: health + session-create) before failing the run at start. |
| `ORCHICON_SESSION_REPAIR_ATTEMPTS` | `3` | Dispatch self-heal: how many runtime-container repairs (recycle + fresh serve/store) one dispatch attempts when session creation has failed for infra reasons persistently. `<1` disables. |
| `ORCHICON_SESSION_INFRA_THRESHOLD` | `2` | Dispatch self-heal: consecutive infra failures (within one dispatch) before the container is recycled — a single infra blip is retried on the same container so a healthy parallel step isn't torn down. `<2` disables container repair on the consecutive counter. |
| `ORCHICON_RECOVERING_STALL_TIMEOUT` | `15m` | Reconciler never-limbo: fail a recovering step terminal (finalizing the run, surface Retry) when it has been past this window in the recovery-dispatch gate dead-ends (no recovery row ever, or seed never resolvable). `<1s` disables. |
| `ORCHICON_MAX_TOOL_OUTPUT_BYTES` | `131072` | Context efficiency: cap a single tool's output before it is persisted/re-shown (`internal/opencode/adapter.go` `capToolOutput`). A build/test log or large listing otherwise re-enters every later turn's model context. `<1` disables the cap. |
| – (`ManifestInlineMaxBytes`) | `4096` | Context-by-reference (`contextfiles.RenderManifest`): files at or under this size are inlined into the prompt (never-blind floor); larger files/dirs become path+size manifest entries read on demand. |
| `ORCHICON_RUNTIME_POOL_CAP` | `1` | Warm pool: max clean (idle) containers kept per environment (image + project mounts). |
| `ORCHICON_RUNTIME_POOL_IDLE` | `10m` | Warm pool: how long a clean container may sit unused before it is idle-reaped. |
| `ORCHICON_RUNTIME_LEASE_MAX` | `30m` | Warm pool: how long a LEASED container's lease may stay unrenewed before it is reaped with its container (the aborted-run leak class — a live run renews every ≤30s via the adopt sweep). |
| `ORCHICON_INDEX_CHECK_INTERVAL` | `6h` | Control plane: how often the amcheck index-integrity sweep runs (0 = boot check only). A corrupted btree index silently hides rows from `=` lookups; the sweep validates every user btree index and rebuilds corrupt ones with `REINDEX INDEX CONCURRENTLY` |
| `ORCHICON_SKIP_DOWNLOAD` | *(unset)* | `1` forbids the infrastructure-binary download: a missing `postgres`/`nats-server` then fails the install with a message naming it, instead of reaching the network. For a host that blocks outbound access at install time |
| `ORCHICON_INFRA_URL_<NAME>` | *(pinned)* | Override the download URL for one infrastructure artifact — `POSTGRES` or `NATS_SERVER` (the artifact name upper-cased, `-`→`_`). For a mirror or an internal artifact store |
| `ORCHICON_INFRA_SHA256_<NAME>` | *(pinned)* | The SHA256 the download is verified against, for the same artifact set. A mirror serving the pinned artifact needs only the URL override; this exists so a mirror serving a *rebuild* can still be verified. **A download with no pinned or overridden checksum is refused outright** |

---

## Log Management (Rotating Serve Logs)

`orchicon serve --detach` writes its structured log to a single rotating
file (default `.dev/logs/orchicon.log`). The serve child owns the file
and rotates it **by size** (when it exceeds the size ceiling) **or by
time** (whichever comes first), then **prunes** old rotated files by
retention age and a maximum file count. A run-away component can no
longer grow an unbounded single log file — the file is always capped at
`max_size` and only `retention_days`/`max_files` of history are kept.

The rotated files are siblings named `orchicon.log.<timestamp>` in the
same directory. The serve child also dup2's the current log file onto
fds 1/2, so panics and stray prints (which bypass slog) land in the
current log, and re-points those fds after each rotation.

Configuration precedence (per field):

1. **Settings → Defaults → Log management** (tenant DB) — live-applied to
   a running detached serve every ~5s, no restart needed.
2. **`ORCHICON_LOG_*` env vars** — dev overrides.
3. **Built-in defaults** — 100 MB max size, 24h roll, 7 days retention,
   7 files.

When the plane runs under `make instance-up`/`orchicon start`, its stdout goes to
Docker's `json-file` log driver, which is bounded by the
`--log-opt max-size=100m` / `max-file=7` flags set on the instance
containers (`scripts/orchicon.sh` and `orchicon install`).

## Container Image Hygiene

Repeated local builds of the three tagged runtime images
(`orchicon-runtime:local`, `:local-gui`, `:orchicon-dev`) and custom
runtime-image builds orphan the previous image as a dangling layer.
`scripts/runtime.sh build` and the runtime daemon's image-build path
prune dangling images after each build. To reclaim space from
pre-existing orphans or the Go build cache:

```bash
make clean-docker                                   # prune dangling images + stopped containers + unused volumes
make clean                                          # clear the Go build cache (go clean -cache -testcache -modcache)
make cache-check                                    # report the current Go build cache size
```

`make clean` only touches the Go build cache and `bin/`; it never
touches the database, container images, or runtime data.
`make clean-docker` prunes dangling images, stopped containers, and
volumes referenced by no container — the live instances' volumes and the
Postgres volumes that preserve instance data are always kept.

### Telemetry data retention

The embedded telemetry backends prune their data so the instance data
volume cannot grow unbounded:

| Backend | Retention | Config |
|---|---|---|
| Loki (logs) | 14 days | `retention_period: 336h` + compactor (`retention_enabled`, `delete_request_store: filesystem`) in `deploy/configs/loki.yaml` |
| Tempo (traces) | 14 days | `compactor.compaction.block_retention: 336h` in `deploy/configs/tempo.yaml` |
| VictoriaMetrics (metrics) | 30 days | `-retentionPeriod=720h` flag in `cmd/orchicon/host_services.go` |

The three values are **asserted** by `TestRetentionPreserved` (`cmd/orchicon/host_services_test.go`), not merely documented: a silently lost retention setting is invisible until the disk fills, which is the opposite of what it is for.

### Application data retention (execution history + outbox)

The telemetry values above bound the OBSERVABILITY volume. The control plane's own performance tables
are bounded separately, and by a different mechanism, because deleting rows is not the same as
returning disk.

**Deleting rows reclaims nothing by itself.** A Postgres `DELETE` marks space reusable *inside* the
relation and hands nothing back to the OS, and autovacuum cannot close that gap either — it reuses, it
does not shrink. Measured on a long-lived instance whose history had been pruned for weeks:

| Table | Size | Rows | Dead space (`pgstattuple free_percent`) |
|---|---|---|---|
| `execution_session_parts` | 3154 MB (1482 MB heap + **1672 MB index**) | 30 474 | **98.3 %** |
| `outbox` | 2102 MB (175 MB heap + **1927 MB index**) | **1** | **99.59 %** |

Two things the row counts hide: the space was already dead, and **the bloat was in the INDEXES** — the
outbox carried two 912 MB indexes around a single 336-byte event. A retention metric that counts rows,
or heap bytes, reports that table as empty and healthy. `VACUUM FULL` reclaimed 5.2 GB in 0.7 s, and
stays a MANUAL action: it takes `ACCESS EXCLUSIVE`, so it must never run on a ticker.

`internal/retention` runs the scheduled half. At boot and every
`ORCHICON_EXECUTION_RETENTION_INTERVAL` (default 24 h) it prunes terminal executions through
`db.PruneExecutionHistory`, then runs a **plain `VACUUM (ANALYZE)`** — never `VACUUM FULL` — over the
relations it shrank.

It is **inert unless a tenant enables it** (`execution_retention_enabled`, default false): a background
job that deletes history must not be how an operator discovers a feature exists. The policy lives in
`tenant_settings` and is editable in both the GUI and the TUI Settings screens:

| Setting | Meaning |
|---|---|
| `execution_retention_enabled` | whether the scheduled pass prunes at all (default false) |
| `execution_retention_keep` | newest N executions to keep; NULL = built-in default 150, `0` = keep none |
| `execution_retention_vacuum` | run VACUUM after a pass that removed rows (default true) |
| `execution_retention_timeout_seconds` | wall-clock budget for one pass |
| `outbox_retention_days` | published-outbox retention; 0 = inherit `ORCHICON_OUTBOX_RETENTION_DAYS` |

`keep` is nullable on purpose: `0` ("discard all finished history") is a real setting and must stay
distinct from unset. Usage records are **de-linked, not deleted** — they are the tenant's spend ledger.

---

## Troubleshooting

### Container / Stack Won't Start

| Symptom | Likely Cause | Fix |
|---|---|---|
| Instance stays `unhealthy` | Corrupt/stale state | `make instance-down dev && make instance-up dev`, or start fresh with `ORCHICON_PG_VOLUME=fresh` |
| ~~Grafana datasources missing~~ | — | **Removed with Grafana.** There are no provisioned datasources to be stale; the Telemetry panes query Tempo/Loki/VictoriaMetrics directly through the plane |
| Control plane won't connect to DB | Postgres not healthy yet | Wait for the host services supervisor to bring postgres up; check `scripts/orchicon.sh logs dev` and `ORCHICON_POSTGRES_DSN` |
| Postgres data-corruption guard blocks start | Compose-era postgres still owns the volume | Stop the old compose-era postgres container first, or use `ORCHICON_PG_VOLUME=fresh` |

### Control Plane Issues

| Symptom | Likely Cause | Fix |
|---|---|---|
| Boot takes >2s | OTel blocking dial | Should use `grpc.NewClient` (non-blocking) — check `internal/telemetry/telemetry.go` |
| `"/healthz"` returns non-200 | Missing handler | Check `internal/api/api.go` mounts healthz before Connect handlers |
| Migrations fail | Non-idempotent migration | Every `ADD COLUMN` must use `IF NOT EXISTS` |
| RLS check fails | New table lacks RLS | Add `CREATE POLICY tenant_isolation` to the migration |

### Admin Access & Lockout Recovery

A fresh plane is bootstrapped by the operator creating their own admin
account: on first load, click **Sign up** and the first account becomes the
tenant admin (via the embedded IdP). The local-mode bootstrap is **opt-in**
(requires both `ORCHICON_LOCAL_ADMIN_USERNAME` and
`ORCHICON_LOCAL_ADMIN_PASSWORD` pinned); there is no built-in default
`admin`/`admin` credential.

| Task | How |
|---|---|
| First-boot admin | On first load, click **Sign up** and create the first account — it becomes the tenant admin (is_admin true, admin role bound atomically with account creation). A second sign-up is a plain `user` with no admin grant. |
| Change the admin password (you are logged in) | **Admin → Identities → Edit**: pick the identity, set the Username + New password fields in the row-edit modal and Save. This calls the admin-only `SetLocalCredential` RPC (`auth:write`); the password is argon2id-hashed at the boundary and the hash is never returned. Equivalent API call: `POST /orchicon.api.v1.AuthService/SetLocalCredential` with `{identity_id, username, password}`. |
| Lost the admin password (locked out) | Stop the plane, set `ORCHICON_LOCAL_ADMIN_RESET=1` **and** pin the new credential with both `ORCHICON_LOCAL_ADMIN_USERNAME` and `ORCHICON_LOCAL_ADMIN_PASSWORD`, start it again, sign in with the new credential, then unset the env so the next boot is normal. The reset overwrites only the credential — the admin identity and role binding are preserved. It is local mode + embedded OP only and requires the pin (no default credential fallback), so a locked-out operator always has a path back in. |
| No admin exists yet | A fresh plane has zero admins until the first sign-up (or the opt-in bootstrap) creates one. If no admin exists, the plane is in production mode (external IdP owns auth), the embedded OP is disabled, or no one has signed up yet — those planes never auto-provision a default credential. In local mode with the embedded OP enabled, sign up (first account becomes admin) or pin both `ORCHICON_LOCAL_ADMIN_*` envs. |

### Frontend Issues

| Symptom | Likely Cause | Fix |
|---|---|---|
| Blank page / no API responses | Vite proxy not configured | `vite.config.ts` must proxy `/orchicon.api.v1*` to `:8080` |
| ~~Grafana iframe blank~~ | — | **Removed with Grafana.** For the record: the `/grafana` reverse proxy was mounted OUTSIDE `ResolveAuth` because a browser iframe cannot attach an Authorization header, so under `ResolveAuth` every pane 401'd. That was a real constraint met with the wrong remedy — an unauthenticated route. The replacement UI fetches through the authenticated Connect client and renders the data, and no UI surface may be mounted outside `ResolveAuth` (pinned by `TestGrafanaRouteFallsThroughToAuth` and `TestAPIHasNoOuterMux`) |
| React Error #310 (hook mismatch) | Conditional hook call | Ensure hooks are called unconditionally — check for early returns before hooks |
| Workflow canvas not loading | Missing `reactflow/dist/style.css` | Import React Flow CSS in the route component |

### Runtime Issues

| Symptom | Likely Cause | Fix |
|---|---|---|
| Worker execution never starts | `opencode` not installed, or installed where the runtime containers cannot see it | Install it **as your own user**: `curl -fsSL https://opencode.ai/install \| bash` (writes `~/.opencode/bin/opencode`, the one location the plane and its containers share). **Not with `sudo`** — `sudo npm i -g` writes to `/usr/local/bin` and no container mounts it. **On Windows, install it inside WSL**, not on the Windows side. See [USERGUIDE.md §1](USERGUIDE.md#installing-an-adapter-cli). |
| The plane logs that opencode resolves outside what the containers can see, and workflow runs fail to find it | A system-wide install — normally `sudo npm i -g opencode` writing to `/usr/local/bin`, or a Windows install reached through WSL interop | The plane runs on the host and resolves `PATH`, but a runtime container sees only the adapter paths the daemon bind-mounts under `$HOME` (`internal/runtime` `classifyAdapter`). Re-install as your user, or set `ORCHICON_OPENCODE_BIN` to a path under `$HOME`. The startup warning names the resolved path. |
| System prompt not sent to worker | Wrong env var | Must use `OPENCODE_CONFIG_CONTENT` with custom agent, not `OPENCODE_SYSTEM_PROMPT` |
| Execution page shows the wrong system prompt (e.g. every worker looks like the first step's role) | Page read the shared work item's `prompt_context` | The work item is a shared input reference whose `prompt_context` carries the FIRST step's composite and never changes. Since v0.1.187 the execution page shows `WorkerExecution.system_prompt`, resolved from the linked workflow step run's `_prompt` (the actual per-step composite the model received). |
| Loop decision stuck | Superseded step run conflict | Workflow reconciler must skip `SupersededBy != ""` runs |
| Workflow run stuck "running" though the execution succeeded | A reconcile pass errored on a LATER step and rolled back the whole transaction | The run's step shows `running` but its `worker_executions` row is `succeeded`. Since v0.1.186 a step-dispatch failure fails that step instead of rolling back the pass; for runs wedged before that (or any other stuck state) use the **Force next step** button on the run view (`ForceProgressWorkflowRun` RPC). Force-progress marks only the STUCK step run(s) succeeded — in-flight steps and pending steps whose DAG deps are already satisfied — and leaves steps still waiting on an unresolved upstream PENDING, so the reconciler's next pass dispatches them normally (the loop DAG keeps progressing; it never skips real downstream work like a PR-merge step). A run can also wedge when a SUPERSEDED loop-decision iteration shadows the active one in the reconciler's `runByID` map (same-transaction iterations share a `created_at`): `ListWorkflowStepRuns` now orders by `created_at, id` and the map prefers non-superseded rows, and the upstream-failed branch no longer spawns duplicate iterations while one is already pending. Also check the indexes: a corrupted btree index hides rows from `=` lookups (see `ORCHICON_INDEX_CHECK_INTERVAL`); the control plane now sweeps + auto-rebuilds them. |
| Workflow run failed and you want to resume it | A step hit its terminal failure | Use the **Retry failed step** button on the failed run's view (`RetryFailedWorkflowRun` RPC). It resets the run to `pending` (clearing its ended timestamp), re-arms every active failed/skipped/blocked step run as `pending` (clearing result, worker execution ref, attempt, and ended timestamp so the reconciler re-dispatches it), flips the bound work item back to `running`, and the reconciler re-creates the runtime container and resumes the DAG from where it left off. Steps that already succeeded are kept. |
| Control plane CPU pegged (~150%) with no DB activity | Work-queue `dequeue` busy-loop | Fixed in v0.1.186 — dequeue is bounded to one rotation pass. Restart the control plane to clear a wedged reconcile goroutine (its advisory lock never renews while stuck). |
| Stale decisions leaking across runs | Previous `_decision` file | Clear `.orchicon/<run_id>/` files between steps |
| Worker cannot delete or run destructive commands | Layer behavior | Workers run behind layered defenses (see Architectural Pattern 8). These are defense-in-depth, **not** containment. Direct bash is blocked by opencode permission deny rules; subprocess/TUI-issued commands (e.g. `rm -rf /` inside a python TUI) are blocked by the OS-level execution guard (`internal/guard/guard.go`, applied in both modes); and all canned workers' prompts carry the "Safety rules" block. Review/QA workers run `semgrep scan --config .orchicon/semgrep_orchicon.yml --error .` (Semgrep + Orchicon ruleset) to catch dangerous patterns before merge. |
| Worker wiped files outside the project | Execution guard bypassed via absolute path or a self-written binary | The guard is defense-in-depth, **not** containment — a worker that invokes `/bin/rm` by absolute path, or writes its own binary and runs it, gets past it. The real boundary is the **workflow runtime container**: enable **runtime containers for the project** (project **Execution mode** → `runtime`), and each execution then runs in a short-lived, root-free container with no host filesystem access (§Workflow Runtime Containers). In `local` mode there is no mitigation — the worker has your own filesystem access, which is why the UI states that where the mode is chosen. |

---

## Contributing

### Branch Workflow

`develop` is the integration branch; `main` is release-only. All workers
branch off `develop`, PR into `develop`, and merge into `develop` — never
`main`. The human tests the accumulated `develop` state and approves a
`develop` → `main` merge to cut a release (per-PR releases do not happen).

1. Never commit to `main` or `develop` — the pre-commit hook enforces this
2. Branch off `develop`: `git switch -c <type>/<short-description> develop`
3. Develop mints no version tags; a dev build reports `git describe` (`v0.7.5-148-gabc1234`).
   `git fetch --tags` before rebuilding to pick up the latest release
4. Commit early and often with clear present-tense messages
5. Before PR: make sure the docs that describe what you changed match it — `ARCHITECTURE.md` for how the system is built, `USERGUIDE.md` for how it is used. (This step used to say "update `UPDATES.md`"; that file is the maintainer's own working inventory and is now **gitignored**, so it is not part of a contribution. Leave README.md's "Last Release Changes" section alone — it only changes when the human cuts a release.)
6. Ask for approval before creating a PR
7. PRs target `develop` and must NOT carry the `release` label (that label
   belongs only on the human's `develop` → `main` release PR; merging into
   `develop` never creates a release)

### Local Pre-commit Hook

```bash
#!/bin/sh
# .git/hooks/pre-commit
branch="$(git symbolic-ref --short HEAD)"
if [ "$branch" = "main" ] || [ "$branch" = "master" ] || [ "$branch" = "develop" ]; then
  echo "ERROR: Direct commits to $branch are blocked!"
  exit 1
fi
```

### Code Standards

- No business logic in frontend — UI reflects server state
- No hand-written API URLs — use generated Connect-ES clients
- No mutations outside the transactional outbox
- No raw SQL outside `internal/db/`
- Parameterized queries only (pgx `$1`, `$2`, ...)
- Validate input at the API boundary — trim, bound-check, regex-validate
- Every `tenant_id` table needs RLS
- No secrets in code, commits, or logs

---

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

### Third-party notices

The binary embeds the Apache-2.0 license + notice for the vendored
`github.com/zitadel/oidc/v3` library (`third_party/oidc/`), so the license
obligation ships in the distribution. Print them with:

```bash
orchicon notices
```
