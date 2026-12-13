-- Messaging epic, task 2: drop the pairing additions. Reverse of the up migration.
DROP INDEX IF EXISTS "messaging_pairing_codes_active_idx";
ALTER TABLE "messaging_pairing_codes" DROP COLUMN IF EXISTS "consumed_link_id";
ALTER TABLE "messaging_pairing_codes" DROP COLUMN IF EXISTS "invalidated_at";
ALTER TABLE "messaging_pairing_codes" DROP COLUMN IF EXISTS "code_salt";
ALTER TABLE "messaging_links" DROP COLUMN IF EXISTS "platform_display_name";
