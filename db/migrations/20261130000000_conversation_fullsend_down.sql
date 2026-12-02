-- Reverse of 20261130000000_conversation_fullsend.sql.
-- Down migrations are dev-rollback conveniences; production migrations are forward-only.
ALTER TABLE ask_orchicon_conversations
  DROP COLUMN IF EXISTS fullsend;
