-- Messaging epic, task 5 (interactive cards): one chat card per ask per DM.
--
-- A permission ask or clarifying question rendered into the chat DM as a card with signed
-- buttons is keyed by (link_id, ask_id): the unique index is the idempotency key that makes the
-- three card sources (turn stream, pending-ask sweep, persisted row) safe to race. The row also
-- carries what settling (the edit targets the delivery) and free-text routing (option labels,
-- overflow) need, and its state machine (open → answering → settled|expired) is the claim that
-- makes a double-click a no-op without a second engine call.

CREATE TABLE IF NOT EXISTS "messaging_cards" (
  "id" text NOT NULL PRIMARY KEY,
  "tenant_id" text NOT NULL,
  "link_id" text NOT NULL REFERENCES "messaging_links"("id") ON DELETE CASCADE,
  "conversation_id" text NOT NULL,
  "ask_id" text NOT NULL,
  "kind" text NOT NULL CHECK ("kind" IN ('permission','question')),
  "body" text NOT NULL DEFAULT '',
  "options" jsonb NOT NULL DEFAULT '[]'::jsonb,
  "allow_other" boolean NOT NULL DEFAULT false,
  "overflow" boolean NOT NULL DEFAULT false,
  "delivery_id" text NOT NULL,
  "state" text NOT NULL DEFAULT 'open' CHECK ("state" IN ('open','answering','settled','expired')),
  "outcome" text NOT NULL DEFAULT '',
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "settled_at" timestamptz NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS "messaging_cards_link_ask_key" ON "messaging_cards" ("link_id","ask_id");
CREATE INDEX IF NOT EXISTS "messaging_cards_open_idx" ON "messaging_cards" ("tenant_id","link_id","conversation_id","state");
ALTER TABLE "messaging_cards" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "messaging_cards" FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "messaging_cards"
  FOR ALL USING ("tenant_id" = current_setting('app.tenant_id', true));
