-- Messaging epic, task 3: drop the bridge additions. Reverse of the up migration.
DROP INDEX IF EXISTS "messaging_deliveries_link_order_idx";
DROP INDEX IF EXISTS "messaging_deliveries_source_key";
ALTER TABLE "messaging_deliveries" DROP COLUMN IF EXISTS "seq";
ALTER TABLE "messaging_deliveries" DROP COLUMN IF EXISTS "source_message_id";
