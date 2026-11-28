// useStream — server-stream subscription hook (docs/10 §4 Realtime Model).
//
// Wraps Connect-ES server-stream clients with:
//   - automatic reconnect with exponential backoff,
//   - resume from last sequence number (server supports this per
//     docs/07_API_Specification.md §4),
//   - deduplication by event_id so reconnects never double-apply,
//   - graceful degradation: a closed stream shows "disconnected,
//     retrying" without losing prior state (docs/10 invariant #4).
//
// Subscriptions are scoped to the active view: navigating away
// unsubscribes. There is no global firehose.
//
// Usage:
//   const { events, status, lastSequence } = useStream({
//     name: "project-events",
//     stream: (req, opts) => projectClient.streamProjectEvents(req, opts),
//     request: { projectId: id },
//     getEventId: (r) => r.event?.eventId ?? "",
//     getSequence: (r) => r.sequence,
//     filter: (r) => r.event?.projectId === id,
//   });

import { useCallback, useEffect, useRef, useState } from "react";

import type { Message, PartialMessage } from "@bufbuild/protobuf";

export type StreamStatus =
  | "idle"
  | "connecting"
  | "open"
  | "reconnecting"
  | "closed"
  | "error";

export interface UseStreamOptions<
  Req extends Message<Req>,
  Resp extends Message<Resp>,
> {
  // Human-readable name for logging/debugging.
  name: string;
  // The Connect-ES server-stream method (from a generated client).
  stream: (
    request: PartialMessage<Req>,
    options?: { signal?: AbortSignal },
  ) => AsyncIterable<Resp>;
  // The request message (without from_sequence — managed internally).
  request: PartialMessage<Req>;
  // Extract the event_id from a response for deduplication.
  getEventId: (resp: Resp) => string;
  // Extract the sequence number from a response for resume.
  getSequence: (resp: Resp) => bigint | number;
  // Optional filter: only responses that return true are kept.
  filter?: (resp: Resp) => boolean;
  // Optional callback for each new event (for cache invalidation).
  onEvent?: (resp: Resp) => void;
  // Disable the stream (e.g. until a resource ID is available).
  enabled?: boolean;
  // Max backoff between reconnects (default: 30s).
  maxBackoffMs?: number;
  // Max events to keep in memory (default: 200, drop-oldest).
  maxEvents?: number;
}

export interface UseStreamResult<Resp> {
  events: Resp[];
  status: StreamStatus;
  lastSequence: bigint;
  error: Error | null;
  // Manually reconnect (resets backoff).
  reconnect: () => void;
}

export function useStream<
  Req extends Message<Req>,
  Resp extends Message<Resp>,
>(opts: UseStreamOptions<Req, Resp>): UseStreamResult<Resp> {
  const {
    name,
    stream,
    request,
    getEventId,
    getSequence,
    filter,
    onEvent,
    enabled = true,
    maxBackoffMs = 30_000,
    maxEvents = 200,
  } = opts;

  const [events, setEvents] = useState<Resp[]>([]);
  const [status, setStatus] = useState<StreamStatus>("idle");
  const [error, setError] = useState<Error | null>(null);
  const [lastSequence, setLastSequence] = useState<bigint>(0n);

  // Refs for stable iteration across renders.
  const seenIds = useRef<Set<string>>(new Set());
  const lastSeqRef = useRef<bigint>(0n);
  const reconnectAttempt = useRef(0);
  const cancelledRef = useRef(false);
  const reconnectTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  // abortRef is what actually CLOSES the HTTP connection (see the cleanup note below). Held in a ref so
  // both the effect cleanup and reconnect() can reach the CURRENT subscription's controller.
  const abortRef = useRef<AbortController | null>(null);
  // hiddenRef gates the subscription on TAB VISIBILITY. A background tab must not keep holding an
  // HTTP/1.1 socket: the plane serves cleartext (no h2c in internal/server), and a browser allows only
  // ~6 connections per origin, so N tabs each holding one stream starve the 7th — which is why opening
  // another tab gave a white screen that only cleared when the execution page was closed. Only the
  // visible tab(s) subscribe now; a hidden tab releases its socket and reattaches on show, resuming
  // from lastSequence (the protocol already supports it, so nothing is missed).
  const hiddenRef = useRef<boolean>(
    typeof document !== "undefined" ? document.visibilityState === "hidden" : false,
  );

  const pushEvent = useCallback(
    (resp: Resp) => {
      const id = getEventId(resp);
      if (id && seenIds.current.has(id)) {
        return; // dedup
      }
      if (id) {
        seenIds.current.add(id);
      }
      if (filter && !filter(resp)) {
        return;
      }
      const seq = getSequence(resp);
      if (typeof seq === "bigint") {
        lastSeqRef.current = seq;
        setLastSequence(seq);
      } else {
        lastSeqRef.current = BigInt(seq);
        setLastSequence(BigInt(seq));
      }
      setEvents((prev) => {
        const next = [...prev, resp];
        if (next.length > maxEvents) {
          return next.slice(next.length - maxEvents);
        }
        return next;
      });
      onEvent?.(resp);
    },
    [getEventId, getSequence, filter, onEvent, maxEvents],
  );

  const connect = useCallback(async () => {
    if (cancelledRef.current) return;
    // A hidden tab does not subscribe: it would spend one of the origin's ~6 sockets on a stream
    // nobody is reading, and starve the tabs the operator is looking at.
    if (hiddenRef.current) {
      setStatus("idle");
      return;
    }

    // ONE subscription at a time. A reconnect must close the previous connection, or a flapping stream
    // leaks one held connection per attempt until the browser's per-origin cap is gone.
    abortRef.current?.abort();
    const ac = new AbortController();
    abortRef.current = ac;

    setStatus(reconnectAttempt.current > 0 ? "reconnecting" : "connecting");

    try {
      const req = {
        ...request,
        fromSequence:
          lastSeqRef.current > 0n
            ? lastSeqRef.current
            : undefined,
      };

      const iter = stream(req, { signal: ac.signal });

      setStatus("open");
      setError(null);
      reconnectAttempt.current = 0;

      for await (const resp of iter) {
        if (cancelledRef.current) break;
        pushEvent(resp);
      }

      // Stream ended normally (server closed).
      if (!cancelledRef.current && !ac.signal.aborted) {
        setStatus("closed");
        scheduleReconnectRef.current();
      }
    } catch (err) {
      if (cancelledRef.current || ac.signal.aborted) return;
      const e = err instanceof Error ? err : new Error(String(err));
      setError(e);
      setStatus("error");
      scheduleReconnectRef.current();
    }
  }, [request, stream, pushEvent]);

  // scheduleReconnect is stored in a ref to break the circular
  // dependency between connect and scheduleReconnect.
  const scheduleReconnectRef = useRef<() => void>(() => {});

  scheduleReconnectRef.current = useCallback(() => {
    if (cancelledRef.current) return;
    if (hiddenRef.current) {
      // Park instead of backing off: the visibility handler reconnects on show.
      setStatus("idle");
      return;
    }
    reconnectAttempt.current += 1;
    const attempt = reconnectAttempt.current;
    const delay = Math.min(
      1000 * Math.pow(2, attempt - 1) + Math.random() * 500,
      maxBackoffMs,
    );
    if (reconnectTimer.current) clearTimeout(reconnectTimer.current);
    reconnectTimer.current = setTimeout(() => {
      connect();
    }, delay);
  }, [connect, maxBackoffMs]);

  const reconnect = useCallback(() => {
    reconnectAttempt.current = 0;
    if (reconnectTimer.current) clearTimeout(reconnectTimer.current);
    // connect() aborts the in-flight subscription itself, so this reuses one code path rather than
    // opening a second connection beside the first.
    connect();
  }, [connect]);

  useEffect(() => {
    if (!enabled) {
      setStatus("idle");
      return;
    }
    cancelledRef.current = false;
    seenIds.current = new Set();
    lastSeqRef.current = 0n;
    setLastSequence(0n);
    setEvents([]);
    connect();

    return () => {
      // THE FLAG ALONE DOES NOT CLOSE THE CONNECTION, and that was the bug. `for await` only sees
      // cancelledRef when the server sends ANOTHER event; a quiet stream parks in the iterator holding
      // its HTTP/1.1 connection open indefinitely. Each route is a separate tab that holds one, the
      // plane serves no HTTP/2 (no h2c in internal/server), so a browser's ~6 connections per origin
      // are exhausted after a handful of tabs and every later navigation hangs on a white screen —
      // which "recovered" only once the execution was closed, because that finally released its socket.
      // Aborting the request is the only thing that actually frees it.
      cancelledRef.current = true;
      if (reconnectTimer.current) clearTimeout(reconnectTimer.current);
      abortRef.current?.abort();
      abortRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, name]);

  // TAB VISIBILITY: subscribe only while this tab is visible, and reattach (from lastSequence) when it
  // becomes visible again. This is what bounds the number of held sockets to the number of tabs the
  // operator is actually LOOKING AT rather than the number of tabs open — a browser's ~6 connections
  // per origin against a cleartext, HTTP/1.1-only plane is what gave a white screen to every tab past
  // the sixth, and it cleared only when the streaming page was closed.
  useEffect(() => {
    if (typeof document === "undefined") return;
    const onVisibility = () => {
      const hidden = document.visibilityState === "hidden";
      if (hidden === hiddenRef.current) return;
      hiddenRef.current = hidden;
      if (cancelledRef.current) return;
      if (hidden) {
        // RELEASE THE SOCKET, not just a flag: `for await` parks until the server sends another event,
        // so only aborting the request closes the connection.
        if (reconnectTimer.current) clearTimeout(reconnectTimer.current);
        abortRef.current?.abort();
        abortRef.current = null;
        setStatus("idle");
        return;
      }
      if (enabled) {
        reconnectAttempt.current = 0;
        connect();
      }
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => document.removeEventListener("visibilitychange", onVisibility);
  }, [connect, enabled]);

  return { events, status, lastSequence, error, reconnect };
}
