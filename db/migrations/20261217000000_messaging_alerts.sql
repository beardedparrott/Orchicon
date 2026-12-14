-- Messaging epic, task 7 (proactive alerts): one row per (link, event) alert decision.
--
-- The primary key IS the redelivery dedupe: the notifier claims (link_id, event_id) with
-- INSERT ... ON CONFLICT DO NOTHING before it sends, so a NATS redelivery never double-sends.
-- The same row is the quiet-hours / burst / idea-coalesce hold buffer (state='held', flushed by
-- the notifier's periodic flush), survives restarts, and carries the rendered alert so a held
-- row can be rendered as a single alert or a digest line at flush time.

CREATE TABLE IF NOT EXISTS "messaging_alert_events" (
  "tenant_id"    text NOT NULL,
  "link_id"      text NOT NULL REFERENCES "messaging_links"("id") ON DELETE CASCADE,
  "event_id"     text NOT NULL,
  "class"        text NOT NULL,
  "project_id"   text NOT NULL DEFAULT '',
  "state"        text NOT NULL DEFAULT 'held' CHECK ("state" IN ('sent','held','flushed')),
  "hold_reason"  text NOT NULL DEFAULT '' CHECK ("hold_reason" IN ('','quiet','burst','ideas')),
  "flush_at"     timestamptz NULL,
  "alert"        jsonb NOT NULL DEFAULT '{}'::jsonb,
  "created_at"   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("link_id","event_id")
);
CREATE INDEX IF NOT EXISTS "messaging_alert_events_due_idx"  ON "messaging_alert_events" ("tenant_id","state","flush_at");
CREATE INDEX IF NOT EXISTS "messaging_alert_events_link_idx" ON "messaging_alert_events" ("link_id","created_at");
ALTER TABLE "messaging_alert_events" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "messaging_alert_events" FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "messaging_alert_events"
  FOR ALL USING ("tenant_id" = current_setting('app.tenant_id', true));