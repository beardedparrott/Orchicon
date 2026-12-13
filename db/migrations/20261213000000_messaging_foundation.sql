-- Messaging epic, task 1 (foundation): connections, links, pairing codes, threads, inbound
-- dedupe, delivery queue, and durable fullsend grants.
--
-- Conventions followed: text ids (db.NewID), every table tenant-scoped, IF NOT EXISTS, and the
-- local_integrations RLS triple (ENABLE + FORCE + tenant_isolation policy) per table. No FKs to
-- non-messaging tables (repo tables do not FK across subsystems); intra-messaging FKs cascade on
-- connection/link delete. Credential VALUES live only in the tenant secrets store
-- (internal/secrets) — this schema stores secret ids, never values.
--
-- Fullsend integration: ask_orchicon_conversations.fullsend stays the single on/off source of
-- truth; messaging_fullsend_grants is ONLY the expiry record for a grant turned on from chat.

CREATE TABLE IF NOT EXISTS "messaging_connections" (
  "id" text NOT NULL PRIMARY KEY,
  "tenant_id" text NOT NULL,
  "kind" text NOT NULL CHECK ("kind" IN ('slack','discord','telegram')),
  "display_name" text NOT NULL DEFAULT '',
  "enabled" boolean NOT NULL DEFAULT false,
  -- credential key -> {"secret_id": "<tenant_secrets.id>", "owned": bool}. VALUES NEVER LIVE HERE.
  "credential_secrets" jsonb NOT NULL DEFAULT '{}'::jsonb,
  "status" text NOT NULL DEFAULT 'stopped',
  "last_error" text NOT NULL DEFAULT '',
  "last_event_at" timestamptz NULL,
  "status_changed_at" timestamptz NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS "messaging_connections_tenant_idx" ON "messaging_connections" ("tenant_id");

CREATE TABLE IF NOT EXISTS "messaging_links" (
  "id" text NOT NULL PRIMARY KEY,
  "tenant_id" text NOT NULL,
  "connection_id" text NOT NULL REFERENCES "messaging_connections"("id") ON DELETE CASCADE,
  "platform_user_id" text NOT NULL,
  "platform_dm_ref" text NOT NULL DEFAULT '',
  "orchicon_user_id" text NOT NULL,           -- identities.id
  "role_snapshot" jsonb NOT NULL DEFAULT '[]'::jsonb, -- entitlements at link time
  "default_project_id" text NOT NULL DEFAULT '',
  "default_mode" text NOT NULL DEFAULT '',
  "default_model_ref" text NULL,
  "favourite_model_refs" jsonb NOT NULL DEFAULT '[]'::jsonb
      CHECK (jsonb_typeof("favourite_model_refs") = 'array' AND jsonb_array_length("favourite_model_refs") <= 10),
  "alert_prefs" jsonb NOT NULL DEFAULT '{}'::jsonb,
  "quiet_hours_start" text NOT NULL DEFAULT '',  -- "HH:MM" or ''
  "quiet_hours_end" text NOT NULL DEFAULT '',
  "quiet_hours_tz" text NOT NULL DEFAULT '',     -- IANA name
  "fullsend_ttl_seconds" integer NOT NULL DEFAULT 7200 CHECK ("fullsend_ttl_seconds" > 0),
  "revoked_at" timestamptz NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  UNIQUE ("connection_id", "platform_user_id")
);
CREATE INDEX IF NOT EXISTS "messaging_links_tenant_user_idx" ON "messaging_links" ("tenant_id", "orchicon_user_id");

CREATE TABLE IF NOT EXISTS "messaging_pairing_codes" (
  "id" text NOT NULL PRIMARY KEY,
  "tenant_id" text NOT NULL,
  "connection_id" text NOT NULL REFERENCES "messaging_connections"("id") ON DELETE CASCADE,
  "code_hash" text NOT NULL UNIQUE,            -- sha256 hex; the code itself is never stored
  "orchicon_user_id" text NOT NULL,
  "expires_at" timestamptz NOT NULL,
  "consumed_at" timestamptz NULL,
  "created_at" timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS "messaging_pairing_codes_tenant_idx" ON "messaging_pairing_codes" ("tenant_id");

CREATE TABLE IF NOT EXISTS "messaging_threads" (
  "id" text NOT NULL PRIMARY KEY,
  "tenant_id" text NOT NULL,
  "link_id" text NOT NULL REFERENCES "messaging_links"("id") ON DELETE CASCADE,
  "platform_thread_ref" text NULL,             -- NULL = the DM root
  "conversation_id" text NOT NULL,             -- ask_orchicon_conversations.id
  "active" boolean NOT NULL DEFAULT true,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS "messaging_threads_conversation_idx" ON "messaging_threads" ("tenant_id", "conversation_id");
-- one ACTIVE thread per (link, thread ref); the NULL DM-root ref coalesces so it is unique too
CREATE UNIQUE INDEX IF NOT EXISTS "messaging_threads_active_key"
  ON "messaging_threads" ("link_id", COALESCE("platform_thread_ref", '')) WHERE "active";

CREATE TABLE IF NOT EXISTS "messaging_inbound_seen" (
  "tenant_id" text NOT NULL,
  "connection_id" text NOT NULL REFERENCES "messaging_connections"("id") ON DELETE CASCADE,
  "platform_message_id" text NOT NULL,
  "seen_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("connection_id", "platform_message_id")
);
CREATE INDEX IF NOT EXISTS "messaging_inbound_seen_prune_idx" ON "messaging_inbound_seen" ("seen_at");

CREATE TABLE IF NOT EXISTS "messaging_deliveries" (
  "id" text NOT NULL PRIMARY KEY,
  "tenant_id" text NOT NULL,
  "link_id" text NOT NULL REFERENCES "messaging_links"("id") ON DELETE CASCADE,
  "kind" text NOT NULL CHECK ("kind" IN ('reply','edit','alert','file')),
  "payload" jsonb NOT NULL DEFAULT '{}'::jsonb,
  "status" text NOT NULL DEFAULT 'pending' CHECK ("status" IN ('pending','delivered','retrying','dead_letter')),
  "attempts" integer NOT NULL DEFAULT 0,
  "next_attempt_at" timestamptz NULL,
  "last_error" text NOT NULL DEFAULT '',
  "platform_msg_ref" jsonb NULL,               -- channels.PlatformMsgRef once delivered
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now()
);
-- mirrors webhook_deliveries_retry_idx
CREATE INDEX IF NOT EXISTS "messaging_deliveries_retry_idx" ON "messaging_deliveries" ("status", "next_attempt_at");
CREATE INDEX IF NOT EXISTS "messaging_deliveries_link_idx" ON "messaging_deliveries" ("tenant_id", "link_id");

CREATE TABLE IF NOT EXISTS "messaging_fullsend_grants" (
  "id" text NOT NULL PRIMARY KEY,
  "tenant_id" text NOT NULL,
  "conversation_id" text NOT NULL,
  "link_id" text NOT NULL REFERENCES "messaging_links"("id") ON DELETE CASCADE,
  "expires_at" timestamptz NOT NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  UNIQUE ("tenant_id", "conversation_id")
);
CREATE INDEX IF NOT EXISTS "messaging_fullsend_grants_expiry_idx" ON "messaging_fullsend_grants" ("expires_at");

-- ---------------------------------------------------------------------------
-- Row-Level Security (docs/09 §8.5). Every tenant_id-bearing table gets the
-- uniform policy; FORCE applies it to the table owner too.
-- ---------------------------------------------------------------------------
ALTER TABLE "messaging_connections" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "messaging_connections" FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "messaging_connections"
  FOR ALL USING ("tenant_id" = current_setting('app.tenant_id', true));

ALTER TABLE "messaging_links" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "messaging_links" FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "messaging_links"
  FOR ALL USING ("tenant_id" = current_setting('app.tenant_id', true));

ALTER TABLE "messaging_pairing_codes" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "messaging_pairing_codes" FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "messaging_pairing_codes"
  FOR ALL USING ("tenant_id" = current_setting('app.tenant_id', true));

ALTER TABLE "messaging_threads" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "messaging_threads" FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "messaging_threads"
  FOR ALL USING ("tenant_id" = current_setting('app.tenant_id', true));

ALTER TABLE "messaging_inbound_seen" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "messaging_inbound_seen" FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "messaging_inbound_seen"
  FOR ALL USING ("tenant_id" = current_setting('app.tenant_id', true));

ALTER TABLE "messaging_deliveries" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "messaging_deliveries" FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "messaging_deliveries"
  FOR ALL USING ("tenant_id" = current_setting('app.tenant_id', true));

ALTER TABLE "messaging_fullsend_grants" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "messaging_fullsend_grants" FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "messaging_fullsend_grants"
  FOR ALL USING ("tenant_id" = current_setting('app.tenant_id', true));