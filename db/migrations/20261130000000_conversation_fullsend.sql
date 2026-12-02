-- Persist per-conversation FULLSEND mode across plane restarts.
ALTER TABLE ask_orchicon_conversations
  ADD COLUMN IF NOT EXISTS fullsend boolean NOT NULL DEFAULT false;
