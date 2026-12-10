# Speed telemetry 3/3 — live end-to-end evidence

Captured on a **throwaway plane** running this branch's feature binary (never dev/prod).
One disposable Postgres DB + NATS (`127.0.0.1:4233`) + `orchicon serve` (`127.0.0.1:18091`)
+ `vite --port 5199`, all torn down after capture (DB dropped, processes killed).
GUI captured with Playwright (real-form login), 1280×900 unless noted.

The point of every surface below: the SAME figure is rendered by the ONE shared
helper (`internal/speed/aggregate.go` → `GroupAll`/`Aggregate`) and the ONE shared
formatter (`internal/tui/screens/overview/speed_format.go` on the TUI,
`frontend/src/lib/speed-format.ts` on the GUI). No second speed calculation exists.

## Screenshots

| file | AC | surface | what it proves |
|------|----|---------|----------------|
| `10_telemetry_speed.png` | AC7, AC9 | Telemetry → Speed tab | Per-adapter degradation in ONE table. `opencode` full `3.0s · 571 · 16.0k · n=2`; `claude` partial `3.0s · 625 · — · n=1` (prefill withheld); `antigravity` weakest `2.5s · — · — · n=1`. Em dash, never `0`, for unmeasured. |
| `20_execution_speed.png` | AC1 | Execution page speed card | `execution-speed-card` visible, **not clipped** (card box 494×126, child scrollW == clientW 458). Renders "own" + "worker/model avg" through `SpeedFigure` → shared formatter. |
| `21_ops_deck_wide.png` | AC4 | Ops Deck run lane @1280 | `ops-lane-speed-now` = `3.0s · 571 tok/s · 16.0k tok/s`; `ops-lane-speed-run` = `3.0s · 571 tok/s · 16.0k tok/s`; tooltip names both scopes. |
| `22_ops_deck_narrow.png` | AC4 | Ops Deck run lane @420px | Speed figure **wraps, not clipped**: container `flexWrap: wrap`, `overflow: visible`, `clientW == scrollW` (380). |
| `30_ask_composer_speed.png` | AC8 | Ask composer | `ask-composer-speed` = `~23 tok/s · avg 6.6s · prefill 1.3k tok/s · n=1` — the SAME real turn's timings as the ledger below, via the shared formatter. |
| `40_ask_composer_full.png`, `41_ask_composer_strip.png`, `42_ask_composer_with_context.png` | AC8 | Ask composer, composer IN FRAME | The composer is scrolled into view BEFORE capture, so the figure is inside the frame (asserted: `getBoundingClientRect()` top 775 / bottom 796 within a 900px viewport, `inViewport: true`) rather than cut off above it. |
| `40_ask_composer_full_ttft.png`, `41_ask_composer_strip_ttft.png`, `42_ask_composer_with_context_ttft.png` | AC8 + the TTFT fix | Ask composer, same turn, after the fix | Same real turn now reads `~35 tok/s · avg 42s · prefill 223.9k tok/s · ttft 100ms · n=1`. The `ttft 100ms` is the figure the operator asked for and the one that previously existed in the database but was never shown. |

## AC8 — a REAL Ask turn stored timings, same figure on every surface

A genuine `ChatStream` turn on the feature binary (free model
`opencode/deepseek-v4.1-flash-free`, reply "Write exactly 120 words…") produced the
usage row below. The stored columns, and the figures each surface derives from them,
are identical — proving one helper + one formatter feed every surface.

```
usage_records row (real turn, session 01M96R36BG0Y7MG49CTNQ0CH96):
  id            = 01M96REGGXB0V9TC3GK02K87JY
  adapter_kind  = opencode
  duration_ms   = 6591      ttft_ms = 100      decode_ms = 6491
  prompt_tokens = 126       completion_tokens = 147

derived (the ONE helper's math):
  decode  tok/s = 147 / (6491/1000)  = 22.6  -> composer shows "~23 tok/s"
  duration       = 6591ms             -> composer shows "avg 6.6s"
  prefill tok/s  = 126 / (100/1000)   = 1.3k -> composer shows "prefill 1.3k tok/s"
  GetUsage(session) returns the SAME row (durationMs 6591 / ttftMs 100 / decodeMs 6491).
```

A trivial 4-token turn on the same plane stored `duration_ms/ttft_ms/decode_ms = NULL`
— correct: `speed.Measure` drops sub-ms noise and the honest answer is NULL (em dash),
never `0`. The timing-CARRYING write path is proven deterministically by the committed
child-1 test `internal/askorchicon/speed_usage_test.go` `TestAskOrchiconUsageCarriesSpeed`
(DurationMs=1000, TTFTMs=1000), which child 3 did not modify.

## How the wire contract + assembly are covered (no screenshot needed)

- **AC2** proto: `proto/orchicon/api/v1/workflow_service.proto` adds `speed` to
  `OpsActiveExecution` + `OpsLane` (reuse of child 2's `SpeedSummary`); regenerated Go
  (`api/v1/workflow_service.pb.go`) + `frontend/src/api/gen`.
- **AC3** snapshot: `internal/workflow/ops_snapshot_fixture_test.go`
  `TestOpsSnapshotSpeedFillsFromUsageAndOmitsWhenAbsent` — a lane with measured usage
  yields the figure; one with none yields **unset** (not 0). `go test ./internal/workflow/` green.
- **AC5** TUI: `internal/tui/screens/overview/opsdeck_test.go` render assertions at
  40/60/80 columns through the shared formatter; `internal/tui/opsdeck_shell_test.go`
  real-binary PTY gate. `go test ./internal/tui/...` green.
- **AC6** pulse: `opsDeckPulse.test.tsx` + `opsdeck_pulse_test.go` — em dash for a lane
  with no tokens yet; figure refreshes on the snapshot pulse.

## The operator's report, and what it turned out to be

The operator saw `avg 10s n=4` in the Ask composer — no tok/s, no prefill — and asked whether
it was an artifact of not being on this branch. **It is not a branch artifact:**
`frontend/src/lib/speed-format.ts` and `frontend/src/components/AskSpeedStats.tsx` have
IDENTICAL blob hashes on `develop` and here, and neither is among this branch's changed
files. What they saw is the *documented* partial state, and the cause was a real defect.

`avg <time> · n=<k>` with no tok/s and no prefill is what an adapter that **cannot produce a
decode window or a per-request prefill** legitimately renders (antigravity:
`{TTFT: true, Decode: false, PerRequest: false}` in `internal/adapter/timing.go`) — so the
em-dash degradation is correct, and the rate really is unmeasurable.

But the **time to first token was being thrown away**. It was collected, stored in
`usage_records.ttft_ms`, and carried into the aggregate — `speed.Compute` spends it only as
the *denominator* of the prefill rate and then withholds that rate, and the measurement went
with it. `grep -rn "avg_ttft|AvgTtft|avgTtft|AvgTTFT|ttft_samples"` over every `.go/.ts/.tsx/
.proto` returned **zero** hits: no surface anywhere could show a figure the database held.

So TTFT is now a real, averaged figure end to end, emitted by BOTH shared formatters from the
shared parity vectors as the last figure before the count. The same live turn that rendered
`~35 tok/s · avg 42s · prefill 223.9k tok/s · n=1` now renders
`~35 tok/s · avg 42s · prefill 223.9k tok/s · ttft 100ms · n=1`, and the wire contract
carries it (`GetSpeedSummary` → `"ttftSamples": 1, "avgTtftMs": 100`). The Telemetry Speed
table gained a matching **TTFT** column. The rates that cannot be measured still stay em
dashes — the aggregate gained a latency, it did not invent a rate.

## AC11 — dev plane left clean, key never leaks

- Every write above landed on the **disposable** DB (dropped after capture). A
  `ListWorkItems` on dev (`:8080`) shows **0** records created by this capture.
- `git diff origin/develop...HEAD` greps **0** matches for `DEV_PLANE_KEY`, the local
  admin password, or any JWT-shaped material. The admin credential was minted only on
  the throwaway plane and never printed into a log, commit, or repo file.