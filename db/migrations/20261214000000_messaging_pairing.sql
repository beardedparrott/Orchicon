-- Messaging epic, task 2 (pairing & identity). Additive only.
--
-- Pairing codes gain a per-row salt (code_hash is now sha256(salt + ":" + code), never the
-- plaintext), an invalidated_at state (a user is capped at 5 active codes per connection; older
-- ones are invalidated rather than deleted), and a consumed_link_id back-pointer so the pairing
-- status RPC can report the linked user. Links gain a platform display name for the audit view
-- and the "Linked as @name" reply.

ALTER TABLE "messaging_pairing_codes" ADD COLUMN IF NOT EXISTS "code_salt" text NOT NULL DEFAULT '';
ALTER TABLE "messaging_pairing_codes" ADD COLUMN IF NOT EXISTS "invalidated_at" timestamptz NULL;
ALTER TABLE "messaging_pairing_codes" ADD COLUMN IF NOT EXISTS "consumed_link_id" text NULL;
CREATE INDEX IF NOT EXISTS "messaging_pairing_codes_active_idx"
  ON "messaging_pairing_codes" ("tenant_id", "connection_id")
  WHERE "consumed_at" IS NULL AND "invalidated_at" IS NULL;

ALTER TABLE "messaging_links" ADD COLUMN IF NOT EXISTS "platform_display_name" text NOT NULL DEFAULT '';
