// Pure helpers for the Ask composer's send-lock and interject state (see the
// "stuck Send button" fix): the send-lock lifecycle and the interjectStreaming
// state transition are extracted here so they can be unit-tested without React.

/**
 * shouldSendLockGuard reports whether a submit in ChatInputField must be SWALLOWED by the
 * send-lock.
 *
 * The lock exists only to stop a double-click on a FRESH send — it must NEVER outlive the
 * pre-ack window. The old guard (`sending && !isStreaming` held for the entire stream
 * lifetime, because onSend awaited the whole turn) wedged the composer silently: a stop, a
 * conversation switch, or a stream ending before the `for await` unwound left `sending`
 * true with `isStreaming` false, and every Send and Enter was dropped until a page refresh.
 *
 * Rules:
 *  - While a turn is streaming, a submit is a deliberate INTERJECT (the box already cleared
 *    on submit) — never lock.
 *  - Once the turn has been acked (a pendingReplyId exists), the server owns the turn —
 *    never lock.
 *  - When the stream slot is no longer owned by an in-flight turn (neither streaming nor
 *    acked), the lock belongs to a stream that already ended — never lock. `sending` is
 *    component-global and `onSend` resolves only when the stream ends, so without this a
 *    switch to an idle conversation, or a stop, would leave the stale lock swallowing the
 *    next Send until a page refresh.
 *  - Otherwise a second submit while one is still awaiting its ack is a double-click — lock.
 */
export function shouldSendLockGuard(
  sending: boolean,
  isStreaming: boolean,
  pendingReplyId: string | null,
  slotOwned = true,
): boolean {
  if (isStreaming) return false;
  if (pendingReplyId) return false;
  if (!slotOwned) return false;
  return sending;
}

/**
 * interjectStreamState returns the new stream slot state for an INTERJECTION submitted while a
 * turn is already streaming.
 *
 * The old updater cleared `pendingReplyId` and `items` before the ack arrived, so a stream that
 * failed pre-ack hit `fail()`'s no-pendingReplyId branch and dropped `isStreaming: false`
 * without leaving the slot intact — the interjection vanished and the composer was stuck. The
 * interject must PRESERVE the running reply's identity and transcript until the ack lands:
 * the ack carries the RUNNING turn's assistantMessageId anyway, so the slot keeps pointing at
 * the same reply.
 */
export function interjectStreamState(prev: {
  pendingReplyId: string | null;
  items: unknown[];
}): { pendingReplyId: string | null; items: any[] } {
  return {
    pendingReplyId: prev.pendingReplyId,
    items: prev.items,
  };
}

/**
 * turnStartedStreamState merges the `turnStarted` ack into a stream slot.
 *
 * When the ack's assistantMessageId is the SAME reply the slot was already showing (the normal
 * interject case: the running turn's id), the transcript is KEPT — clearing it here would blank
 * the in-flight reply mid-turn. Any other id (a fresh send) starts a new reply, and the caller
 * has already reset the slot for that.
 */
export function turnStartedStreamState(
  prev: { pendingReplyId: string | null; items: unknown[] },
  assistantMessageId: string,
): { keepItems: boolean } {
  return { keepItems: prev.pendingReplyId === assistantMessageId };
}