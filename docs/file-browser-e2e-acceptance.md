# The File Browser — end-to-end acceptance runbook

This is the procedure that proves one claim end to end:

> The File Browser works through the **real outer surfaces** — a real browser against a real
> backend, and a real `bin/orch` binary in a real PTY — with no mocked RPCs anywhere, and every
> seam *between* its components intact: the two-rail pixel clamp on Ask, `ReadProjectFile`
> containment surfaced readably to the operator, syntax highlighting inside a terminal, and
> TUI resize / scroll / wheel parity driven by real keystrokes and SGR mouse events.

Tasks 1–6 of this feature each proved a component in isolation, and the frontend unit suite runs
in Node with no layout engine — so none of them can see the failures that only exist *between*
components. A rail that clamps correctly in a unit test but steals the chat column in a real
layout, a containment error that is refused at the RPC but rendered as a blank pane, a highlight
routine whose tokens die inside a PTY: every one of those passes the isolated suite. This runbook
is therefore a **session procedure with two live clients**, not a unit test.

Artifacts: [`qa-evidence/file-browser-e2e/`](../qa-evidence/file-browser-e2e/) — 18 GUI
screenshots, 29 TUI terminal captures, and verbatim gate logs under `logs/`.
Same shape as [`no-engine-e2e-acceptance.md`](no-engine-e2e-acceptance.md) and
[`runtime-e2e-acceptance.md`](runtime-e2e-acceptance.md). (Repo-root `qa-report-*.md` files were
retired during docs cleanup; this is the `docs/*-e2e-acceptance.md` form.)

## The three clients

| client | surface | what proves it here |
|---|---|---|
| **Web** | Chromium via Playwright | `frontend/tests/file-browser-e2e.spec.ts` — 6 tests, real fixture plane, no route mocks |
| **Desktop** | the same SPA, `desktop = true` | nav parity asserted in `frontend/src/lib/nav-config.test.ts` (`/files` resolves in both shells) |
| **TUI** | real `bin/orch` in a real PTY | `internal/tui/file_e2e_pty_test.go` + `file_e2e_scroll_test.go` (5 tests), plus `make tui-pty-gate` |

## Nothing is mocked

The GUI leg stands up **two real servers** and never intercepts a Connect call:

1. the **fixture plane** — `internal/testfixtures/filebrowsere2e`, a real Go binary built from this
   tree that serves the *production* containment functions (`ReadFileInDir` / `ListFilesInDir`) over
   Connect on `127.0.0.1:18081`;
2. the **SPA** — real Vite dev server on `127.0.0.1:5175`, proxying `/orchicon.api.v1` to that plane.

Deliberately **not** `:5173` / `:8080`: `:8080` is this host's dev instance, and reusing a dev
server someone else left on `:5173` would make the run pass or fail against code that is not this
branch. The one place a route is replaced is AC7's **RPC error** state, where the *point* is to
render a backend failure — and the spec proves that by failing a real request, not by stubbing a
success path.

The TUI leg runs the real binary in a real PTY against the same fixture plane, so resize, SGR
mouse and keystroke handling are exercised by the bytes a terminal actually sends.

---

## Running it

```bash
# 1. GUI (Web) — real plane + real SPA, 6 scenarios
cd frontend && npx playwright test --config playwright.file-browser-e2e.config.ts

# 2. TUI — real bin/orch in a PTY, 5 scenarios (writes captures)
ORCH_FILE_E2E=1 ORCH_PTY_SMOKE=1 \
ORCH_FILE_E2E_OUT=$PWD/qa-evidence/file-browser-e2e/tui \
  go test -v ./internal/tui/ -run FileRailE2E -count=1

# 3. The standing real-PTY gate at both sizes
make tui-pty-gate

# 4. Declared backend/TUI gate
go build ./... && go vet ./... && go test -json ./internal/... ./cmd/...

# 5. Frontend verification
cd frontend && npm run typecheck && npm test && npm run lint \
  && npx vitest run src/routes/-diff-rail-width-wiring.test.ts
```

`ORCH_FILE_E2E_OUT` is what makes the TUI test write its captures to a chosen directory; give it an
**absolute** path. A relative one resolves against the package directory and files the evidence
under `internal/tui/qa-evidence/` instead of the repo root.

---

## AC1 — GUI end-to-end: the Ask page file rail (real backend)

Opening the rail by **button** and by **keyboard chord**, browsing the project tree, opening a `.go`
file (syntax-highlighted) and a `.md` file (rendered preview **and** source toggle), resizing the
rail, and closing it.

```bash
cd frontend && npx playwright test --config playwright.file-browser-e2e.config.ts
# ✓ 1 [chromium-desktop] › tests/file-browser-e2e.spec.ts:136:3 › AC1 — Ask page file rail, real backend
#      opens by button and by chord, browses, renders .go + .md, resizes, closes (8.6s)
# 6 passed (47.5s)   EXIT=0
```

Highlighting is not assumed from the DOM alone: the spec polls for real `hljs-*` tokens inside
`[data-state="text"]` and requires a **non-zero** count, so a pre-highlight frame cannot pass it.

Evidence: `ac1-ask-go-highlighted.png`, `ac1-ask-md-preview.png`, `ac1-ask-md-source.png`,
`ac1-ask-opened-by-chord.png`, `ac1-ask-rail-resized.png`; log `logs/gui-playwright.txt`.

## AC2 — GUI end-to-end: `/files`, one component on two hosts

Reached from the **Work** nav entry, `Work / Files` breadcrumb, same project, same `.go` and `.md`,
three-pane **tree | code | preview** layout at desktop width (`1600×900`, and the tier requires
`>= 1280px`).

```
# ✓ 3 [chromium-desktop] › file-browser-e2e.spec.ts:270:3 › AC2 — /files page via Work nav
#      Work nav -> /files, breadcrumb, three-pane desktop layout, same .go and .md (4.4s)
```

Desktop parity: `frontend/src/lib/nav-config.test.ts` asserts the `Files` entry resolves for both
`desktop = false` and `desktop = true` and that `desktopOnly` is **unset** (not `false`), so the SPA
Desktop build shows it exactly like the Web build.

Evidence: `ac2-files-breadcrumb.png`, `ac2-files-go-three-pane.png`, `ac2-files-md-three-pane.png`.

## AC3 — THE TWO-RAIL PROOF (live pixel measurement)

Both rails open at once, the chat column measured **as rendered**, and neither rail draggable past
the combined clamp:

```
AC3 measured chat column width = 360px (MIN_CHAT_WIDTH=360px)
AC3 after over-dragging the file rail: chat = 361px
AC3 after over-dragging the diff rail: chat = 361px
# ✓ 2 [chromium-desktop] › file-browser-e2e.spec.ts:216:3 › AC3 — two rails open, chat column >= MIN_CHAT_WIDTH
```

This is the measurement the whole task exists for. Each rail is clamped *individually* (a unit
test's view); what can go wrong is the **sum**, and only real layout can show it. Both separators
are yanked hard toward the centre and the chat column **still** measures `>= 360px`. Typing into the
composer is verified with both rails open (`toHaveValue("two-rail probe")`).

Evidence: `ac3-two-rail-chat-width.png`, `ac3-two-rail-after-clamp.png`,
`ac3-two-rail-composer.png`; the printed numbers are in `logs/gui-playwright.txt`.

## AC4 — TUI end-to-end through a real PTY

Real `bin/orch` in a PTY, following the `diff_e2e_pty_test.go` idiom (single-reader session +
screen-grid replay):

```
ORCH_FILE_E2E=1 ORCH_PTY_SMOKE=1 ORCH_FILE_E2E_OUT=$PWD/qa-evidence/file-browser-e2e/tui \
  go test -v ./internal/tui/ -run FileRailE2E -count=1
--- PASS: TestFileRailE2EOpenClose      # f opens rail, tree nav, .go, .md, shift+f closes,
                                       # /files toggles, literal "f" in composer, ctrl+d dual rail
--- PASS: TestFileRailE2EContainment    # ../ and symlink refused readably, zero leaked bytes
--- PASS: TestFileRailE2EDegraded       # empty, binary, oversize each distinct
--- PASS: TestFileRailE2EResizeScroll   # drag resize, keyboard step, reset, wheel in/out
--- PASS: TestFileRailE2EWheelAndDragParity
ok  	…/internal/tui
```

AC4's `.go` case additionally guards against **band holes** — the failure mode where a highlighted
file renders with uncoloured gaps. It walks the emulated screen's cells and requires every non-blank
row inside the code view to carry a real foreground or background colour, tolerating at most 3 header
rows (`internal/tui/file_e2e_pty_test.go:102`). That is the difference between "the file opened" and
"it is actually highlighted in a terminal".

Evidence: 29 captures under `qa-evidence/file-browser-e2e/tui/`
(`TestFileRailE2EOpenClose-*`, `…Containment-*`, `…Degraded-*`, `…ResizeScroll-*`,
`…WheelAndDragParity-*`); log `logs/tui-filerail-e2e.txt`.

## AC5 — TUI resize & scroll parity in a real terminal

Drag the divider (rail width changes **and** the composed content area shifts), keyboard resize
steps, reset to auto, wheel **inside** the rail (rail scrolls, transcript stays put) vs. **outside**
(transcript scrolls), scrollbar thumb grab with no jump on press, thumb drag, and a resize grip that
is visibly distinct from the scrollbar glyph.

Two widths are captured and are genuinely different — the grip lands on a different column:

```
TestFileRailE2EResizeScroll-narrow.ansi.txt   grip at col 83
TestFileRailE2EResizeScroll-wide.ansi.txt     grip at col 79
```

> **Geometry note (this is the defect this task found and fixed).** The wheel/drag test originally
> ran at `120×40`. With the conversations rail open (`ConversationsRailWidth = 38`) that leaves
> `avail = 82`, and the rail is clamped to `[FileRailMinWidth = 48, avail/2 = 41]` — a cap *below*
> its own floor. The rail is therefore pinned at 48 columns and **cannot be widened by any
> gesture**, so the "drag left to widen" assertion was unsatisfiable and could never have passed.
> The test now runs at `180×40` (`avail = 142`, cap 71, auto width 63), where widening to 71 and
> narrowing back to the 48-col floor are both driven for real. The clamp itself was correct; the
> *test's terminal* was too narrow to express the property.

Evidence: `TestFileRailE2EResizeScroll-{rail-open,narrow,wide,reset,rail-wheel,transcript-wheel}.ansi.txt`,
`TestFileRailE2EWheelAndDragParity-{open,scrollbar-press,scrollbar-drag,divider-dragged-wide,divider-dragged-narrow,rail-wheel,transcript-wheel}.ansi.txt`.

## AC6 — Hard containment from both clients

`../` traversal **and** an inside symlink pointing outside `project_dir`, in both clients, refused
readably with **zero** outside bytes leaked:

```
# GUI
AC6 traversal RPC -> 400 {"code":"invalid_argument","message":"path is outside the project directory"}
# ✓ 4 › AC6 — containment refusal in the GUI
#      ../ traversal and an outside-pointing symlink are refused with zero leaked bytes (8.8s)

# TUI
TestFileRailE2EContainment-symlink-refusal.ansi.txt -> "outside the project directory"
```

Both assert on the *rendered* refusal, not just the RPC status — an error that is refused at the
transport but painted as a blank pane would still be a leak of confidence, and the screenshots show
the message.

Evidence: `ac6-gui-traversal-refused.png`, `ac6-gui-symlink-refused.png`,
`TestFileRailE2EContainment-pre-enter.ansi.txt`, `…-rail-open.ansi.txt`, `…-symlink-refusal.ansi.txt`.

## AC7 — Every degraded state visibly distinct, in real clients

| state | GUI artifact | TUI artifact |
|---|---|---|
| empty directory | `ac7-empty-directory.png` | `TestFileRailE2EDegraded-rail-open.ansi.txt` |
| RPC error (`role="alert"` / retry row) | `ac7-rpc-error.png` | — (GUI-specific surface) |
| binary file | `ac7-binary-file.png` | `TestFileRailE2EDegraded-binary.ansi.txt` |
| oversize / truncated | `ac7-truncated-file.png` | `TestFileRailE2EDegraded-oversize.ansi.txt` |
| no `project_dir` (`CodeFailedPrecondition`) | `ac7-no-project-dir.png` | — (fixture-plane B) |

"Visibly distinct" is checked, not asserted by eye: all 18 PNGs were hashed and **no two share an
image**, and the failed-precondition state is produced by a real second fixture plane whose project
has no `project_dir`:

```
AC7 no-project_dir RPC -> 400 {"code":"failed_precondition","message":"project_dir is not set on this project"}
```

Evidence: the five `ac7-*.png` files + the three `TestFileRailE2EDegraded-*` captures.

## AC8 — Standing TUI real-PTY gate

```bash
make tui-pty-gate
# ... 26 "--- PASS" lines, 0 failures ...
# EXIT=0    (both 80×24 and 120×40 exercised)
```

Verbatim output: `qa-evidence/file-browser-e2e/logs/tui-pty-gate.txt`.

## AC9 — Declared backend/TUI gate

```bash
go build ./... && go vet ./... && go test -json ./internal/... ./cmd/...
# build: exit 0, no output — vet: exit 0, no output
# 7931 passing test events, 0 "fail" events, EXIT=0
```

Verbatim summary: `qa-evidence/file-browser-e2e/logs/go-gate.txt`.

## AC10 — Frontend verification

```bash
cd frontend
npm run typecheck                                  # tsc -b        exit 0
npm test                                           # vitest run    exit 0
npm run lint                                       # eslint .      exit 0
npx vitest run src/routes/-diff-rail-width-wiring.test.ts   # exit 0
```

Verbatim: `logs/frontend-gate-all.txt`, plus the per-command logs
`frontend-typecheck.txt` / `frontend-vitest.txt` / `frontend-lint.txt` /
`frontend-diff-rail-width.txt`.

## AC11 — This report

Committed at `docs/file-browser-e2e-acceptance.md`, referencing every artifact above.

---

## Defects found and fixed here

1. **Listing containment leak (found by the architecture step, fixed in Task 1's scope, verified
   here).** `internal/project` followed outside-pointing symlinks while listing, sniffed them, and
   leaked the outside path as a `CodeInternal` message. Now routed through exported
   `ReadFileInDir` / `ListFilesInDir`; both clients show a readable refusal (AC6).
2. **Unsatisfiable AC5 assertion (found and fixed in this task).** The wheel/drag PTY test ran at
   `120×40`, where the rail's `[min, avail/2]` clamp caps it *below* its minimum, so "drag left to
   widen" could never pass. Moved to `180×40`; the clamp itself was correct. See AC5's geometry note.
3. **Evidence filed outside `qa-evidence/`** — `ORCH_FILE_E2E_OUT` given a relative path put
   captures under `internal/tui/qa-evidence/`, where no reviewer would find them. Removed; the
   absolute-path invocation is documented above.

No known-broken edge is deferred as a follow-up.
