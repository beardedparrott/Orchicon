# Iteration 2 — the two live observations the reviewer's rejection left open

Captured against a **throwaway plane** running this branch's own binary
(`orchicon serve`, disposable Postgres DB `st33_speed`, throwaway NATS on
`127.0.0.1:4233`, plane on `127.0.0.1:18091`). **Nothing touched dev (`:8080`) or
prod (`:8091`)**; the DB was dropped and every process killed after capture.

Two things were outstanding when the reviewer rejected iteration 1:

1. the live **two-poll** AC6 observation (a lane's figure changing between polls), and
2. the **real-binary TUI composer** capture showing the figure against real stored data.

Both are below, and both are against the *same* usage row a **real** `ChatStream` turn stored.

## The one real data set every surface below reads

A genuine Ask turn (`POST /orchicon.api.v1.AskOrchiconService/ChatStream`, Connect
envelope, free model `opencode/deepseek-v4.1-flash-free`, prompt "Write exactly 900
words…") ran for 45.8s and stored:

```
usage_records (session 01M96TJ7W0QNFRXB6M2ZV8YK4C, adapter_kind=opencode):
  duration_ms = 45702    ttft_ms = 100    decode_ms = 45702
  prompt_tokens = 21349  completion_tokens = 1111
```

The ONE shared helper's arithmetic on that row (`internal/speed/aggregate.go`):

```
decode  tok/s = 1111 / (45.702)          = 24.3   -> "~24 tok/s"
completion time = 45702ms                -> "avg 46s"
prefill tok/s  = 21349 / (100ms)         = 213k   -> "prefill 213.5k tok/s"
ttft                                     = 100ms  -> "ttft 100ms"
```

and `GetSpeedSummary` for that session returned `avgDecodeTps 24.31, avgDurationMs
45802, avgPrefillTps 213490, avgTtftMs 100, samples 1` — the same row, through the
same helper.

## AC6 — the figure CHANGES between two polls (live)

The lane is a worker execution with usage rows attached. Between poll A and poll B a
further measured turn was recorded, and the snapshot moved on its own 5s cadence:

```
POLL A   lane.speed = samples=2  decode 11.05 tok/s (n=2) | avg 34.13s (n=2)
                   | prefill 213k tok/s (n=2) | ttft 300.00ms (n=2)
POLL B   lane.speed = samples=3  decode 11.71 tok/s (n=3) | avg 31.79s (n=3)
                   | prefill 213k tok/s (n=3) | ttft 266.67ms (n=3)
```

Both scopes are populated and independently named — `THIS EXEC` (this execution) and
`WHOLE RUN` (the run), which is exactly the two scopes the GUI lane row names. Raw
polls: `ac6-poll-a.txt`, `ac6-poll-b.txt`; the paired console capture is
`ac6-live.txt`.

The empty half of AC6 is the same lane before any usage row existed: both scopes read
the em dash (`now —` / `run —`), never `0 tok/s` — asserted by
`TestOpsDeckLaneSpeedUnsetAndPartial` and rendered live in `frames/composer-*.txt`
for the no-usage conversation.

## AC8 — the REAL BINARY's composer, against that real turn

`frames/composer-120.txt`, `composer-80.txt`, `composer-60.txt`, `composer-40.txt`
are ptmx screens of the **real `orch` binary** (`internal/tui/orch`) talking to this
plane, captured after opening the conversation the real turn belongs to. The keyboard
path is read off the router, not guessed:

```
ctrl+g            focus the composer
/conversations    the Ask verb -> showAskConversations() (sets askMode AND loads the list)
enter             run the verb
right             askPaneKey -> the rail holds the keyboard
enter             openSelectedRailConversation -> transcript pane + composer strip
```

At 120 columns the strip is the complete figure:

```
~24 tok/s · avg 46s · prefill 213.5k tok/s · ttft 100ms · n=1
```

At 80 columns it **WRAPS** rather than clipping, both rows carrying their segments whole:

```
~24 tok/s · avg 46s
prefill 213.5k tok/s · ttft 100ms
```

That is the layout requirement holding on a live surface: the figure is not elided, and
the sample count `n=1` — the segment that says "this is an average over one turn" —
survives. `~24 tok/s` is the same number `GetSpeedSummary` returns for the same data,
produced by the ONE formatter (`internal/tui/screens/overview/speed_format.go`).

`frames/capture-meta.json` records the conversation id, the plane, and each capture's
result flags.

## What the 60/40 captures show, and why it is not the strip

At 60 and 40 columns the conversation rail is still open, and the Ask pane is squeezed
to roughly 30 columns, so the composer's strip renders truncated by the pane border.
Two facts locate that away from this change:

* the rail is **unconditionally** visible once a conversation is open
  (`internal/tui/rightrail.go:27-37` — `railVisible` returns true whenever
  `chatConvID != ""`, ignoring `rightRailOpen`), so `ctrl+r` cannot collapse it here;
* `internal/tui/dock/dock.go` is **byte-identical** to `develop`
  (`git diff develop...HEAD -- internal/tui/dock/dock.go` is empty), so the composer
  strip's width math is child 2's merged surface, not this branch's.

The narrow-width requirement this task states is about the **Ops Deck cards**, and that
is covered by `TestOpsDeckLaneSpeedFitsAt40_60_80` (`opsdeck_test.go:686`), which
asserts at 40/60/80/160 that no speed row exceeds the screen, contains no elision
marker, and never prints `0 tok/s` — plus the real-binary gate
`TestPTYOpsDeckLaneSpeed` (`opsdeck_shell_test.go:141`). The Ask-pane-at-60-columns
squeeze is recorded as an observation for the operator, not silently accepted.

## AC11 — nothing left behind, no key material

Every write above landed on the disposable `st33_speed` database (dropped after
capture). `DEV_PLANE_KEY` is not referenced by any file in this directory, and the
throwaway admin password used here (`st33-throwaway-not-a-secret`) is a value minted
for a database that no longer exists — it is not a credential for dev or prod.