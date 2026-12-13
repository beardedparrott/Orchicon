-- Messaging epic, task 3 (bridge): exactly-once final delivery + ordered chunks.
--
-- Every outbound (placeholder, live edits, notices, final reply chunks) is a messaging_deliveries
-- row. The durable final reply is keyed by (link, source assistant message, chunk seq) so the live
-- watcher and the restart poller can race to deliver the same final exactly once: the second
-- INSERT is a no-op against the unique partial index. Rows with source_message_id='' (placeholders,
-- notices, coalesced live edits) are exempt from the uniqueness.

ALTER TABLE "messaging_deliveries" ADD COLUMN IF NOT EXISTS "source_message_id" text NOT NULL DEFAULT '';
ALTER TABLE "messaging_deliveries" ADD COLUMN IF NOT EXISTS "seq" integer NOT NULL DEFAULT 0;

CREATE UNIQUE INDEX IF NOT EXISTS "messaging_deliveries_source_key"
  ON "messaging_deliveries" ("link_id", "source_message_id", "seq") WHERE "source_message_id" <> '';

-- Per-link ordered scan for the delivery worker (head-of-line ordering per link).
CREATE INDEX IF NOT EXISTS "messaging_deliveries_link_order_idx"
  ON "messaging_deliveries" ("link_id", "created_at", "seq");
