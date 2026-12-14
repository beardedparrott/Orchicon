// DefaultsForm — wizard step 4 (and "Edit defaults" on the status page): the per-link defaults
// (epic 9/11, AC4). Everything saves through ONE UpdateLink call: project, mode, default model,
// favourites (≤10), alert prefs JSON, quiet hours (IANA tz) and fullsend TTL.
//
// Default model and favourites BOTH use the shared ModelPicker (plan D9/§3.4).
import { useMemo, useState } from "react";

import { useUpdateLink } from "@/api/messaging";
import { useListProjects } from "@/api/projects";
import type { MessagingLink } from "@/api/gen/orchicon/api/v1/messaging_pb";
import { ModelPicker } from "@/components/ModelPicker";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  ALERT_CLASSES,
  ALERT_PRESETS,
  DEFAULT_FULLSEND_TTL_SECONDS,
  DEFAULT_MODE,
  MAX_FAVOURITES,
  MODE_OPTIONS,
  TTL_OPTIONS,
  browserTimeZone,
  parseAlertPrefs,
  type AlertPreset,
} from "./setupState";
import { cn } from "@/lib/utils";

interface FormState {
  projectId: string;
  mode: string;
  modelRef: string;
  favourites: string[];
  preset: AlertPreset;
  classes: Record<string, boolean>;
  replyFooter: boolean;
  quietStart: string;
  quietEnd: string;
  quietTz: string;
  ttlSeconds: number;
}

function initialForm(link: MessagingLink): FormState {
  const prefs = parseAlertPrefs(link.alertPrefsJson);
  const ttl = link.fullsendTtlSeconds;
  return {
    projectId: link.defaultProjectId ?? "",
    mode: link.defaultMode || DEFAULT_MODE,
    modelRef: link.defaultModelRef ?? "",
    favourites: [...(link.favouriteModelRefs ?? [])],
    preset: prefs.preset,
    classes: prefs.classes,
    replyFooter: prefs.reply_footer === true,
    quietStart: link.quietHours?.start ?? "",
    quietEnd: link.quietHours?.end ?? "",
    quietTz: link.quietHours?.tz || browserTimeZone(),
    ttlSeconds: TTL_OPTIONS.some((t) => t.value === ttl) ? ttl : DEFAULT_FULLSEND_TTL_SECONDS,
  };
}

export function DefaultsForm({
  link,
  onSaved,
  readOnly = false,
}: {
  link: MessagingLink;
  onSaved?: () => void;
  readOnly?: boolean;
}) {
  const [form, setForm] = useState<FormState>(() => initialForm(link));
  const update = useUpdateLink();
  const projects = useListProjects();

  const set = <K extends keyof FormState>(key: K, value: FormState[K]) =>
    setForm((f) => ({ ...f, [key]: value }));

  const save = () => {
    const alertPrefsJson = JSON.stringify({
      preset: form.preset,
      classes: form.classes,
      // reply_footer is display-only until the notifier honours it (plan D note).
      reply_footer: form.replyFooter,
    });
    update.mutate(
      {
        id: link.id,
        defaultProjectId: form.projectId,
        defaultMode: form.mode,
        defaultModelRef: form.modelRef,
        favouriteModelRefs: form.favourites,
        alertPrefsJson,
        quietHours: { start: form.quietStart, end: form.quietEnd, tz: form.quietTz },
        fullsendTtlSeconds: form.ttlSeconds,
      },
      { onSuccess: () => onSaved?.() },
    );
  };

  const projectList = useMemo(() => projects.data ?? [], [projects.data]);

  return (
    <Card>
      <CardHeader>
        <CardTitle>Defaults</CardTitle>
        <CardDescription>What happens when you message Orchicon without saying otherwise.</CardDescription>
      </CardHeader>
      <CardContent className="space-y-5">
        <div className="grid gap-4 md:grid-cols-2">
          <div className="space-y-1.5">
            <Label htmlFor="msg-default-project">Default project</Label>
            <select
              id="msg-default-project"
              className="flex h-11 sm:h-9 w-full rounded-xl glass-input px-3 py-1 text-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:opacity-50"
              value={form.projectId}
              disabled={readOnly}
              onChange={(e) => set("projectId", e.target.value)}
            >
              <option value="">No project</option>
              {projectList.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          </div>
          <div className="space-y-1.5">
            <span className="text-sm font-medium" id="msg-mode-label">Default mode</span>
            <div role="radiogroup" aria-labelledby="msg-mode-label" className="flex flex-wrap gap-2">
              {MODE_OPTIONS.map((m) => (
                <button
                  key={m.value}
                  type="button"
                  role="radio"
                  aria-checked={form.mode === m.value}
                  title={m.blurb}
                  disabled={readOnly}
                  onClick={() => set("mode", m.value)}
                  className={cn(
                    "rounded-full border px-3 py-1 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50",
                    form.mode === m.value
                      ? "border-primary bg-primary/10 font-medium"
                      : "border-border text-muted-foreground hover:bg-accent",
                  )}
                >
                  {m.label}
                </button>
              ))}
            </div>
          </div>
        </div>

        <div className="space-y-1.5">
          <Label>Default model</Label>
          <ModelPicker value={form.modelRef} onChange={(v) => set("modelRef", v)} />
        </div>

        <div className="space-y-1.5">
          <Label>Favourites (up to {MAX_FAVOURITES})</Label>
          <div className="flex flex-wrap gap-2" data-testid="favourite-chips">
            {form.favourites.map((ref) => (
              <span
                key={ref}
                className="inline-flex items-center gap-1 rounded-full border border-border bg-muted px-2.5 py-0.5 text-xs"
              >
                {ref}
                {!readOnly ? (
                  <button
                    type="button"
                    aria-label={`Remove ${ref}`}
                    className="text-muted-foreground hover:text-destructive focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
                    onClick={() => set("favourites", form.favourites.filter((r) => r !== ref))}
                  >
                    ×
                  </button>
                ) : null}
              </span>
            ))}
          </div>
          <div className="flex flex-wrap items-end gap-2">
            <div className="min-w-0 flex-1 space-y-1">
              <ModelPicker
                value=""
                aria-label="Add favourite"
                onChange={(v) => {
                  if (!v || form.favourites.includes(v) || form.favourites.length >= MAX_FAVOURITES) return;
                  set("favourites", [...form.favourites, v]);
                }}
              />
              <p className="text-xs text-muted-foreground">Add favourite</p>
            </div>
          </div>
        </div>

        <div className="space-y-1.5">
          <span className="text-sm font-medium" id="msg-alerts-label">Alerts</span>
          <div role="radiogroup" aria-labelledby="msg-alerts-label" className="flex flex-wrap gap-2">
            {ALERT_PRESETS.map((p) => (
              <button
                key={p.value}
                type="button"
                role="radio"
                aria-checked={form.preset === p.value}
                disabled={readOnly}
                onClick={() => set("preset", p.value)}
                className={cn(
                  "rounded-full border px-3 py-1 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50",
                  form.preset === p.value
                    ? "border-primary bg-primary/10 font-medium"
                    : "border-border text-muted-foreground hover:bg-accent",
                )}
              >
                {p.label}
              </button>
            ))}
          </div>
          <details className="rounded-xl border border-border">
            <summary className="cursor-pointer px-3 py-2 text-sm font-medium">Per-alert settings</summary>
            <div className="space-y-2 px-3 pb-3">
              {ALERT_CLASSES.map((c) => (
                <label key={c.key} className="flex items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    className="h-4 w-4 rounded border-border"
                    checked={form.classes[c.key] !== false}
                    disabled={readOnly}
                    onChange={(e) => set("classes", { ...form.classes, [c.key]: e.target.checked })}
                  />
                  {c.label}
                </label>
              ))}
            </div>
          </details>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              className="h-4 w-4 rounded border-border"
              checked={form.replyFooter}
              disabled={readOnly}
              onChange={(e) => set("replyFooter", e.target.checked)}
            />
            Show a reply footer on messages (display-only preference for now)
          </label>
        </div>

        <div className="grid gap-4 md:grid-cols-3">
          <div className="space-y-1.5">
            <Label htmlFor="msg-quiet-start">Quiet hours start</Label>
            <Input
              id="msg-quiet-start"
              type="time"
              value={form.quietStart}
              disabled={readOnly}
              onChange={(e) => set("quietStart", e.target.value)}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="msg-quiet-end">Quiet hours end</Label>
            <Input
              id="msg-quiet-end"
              type="time"
              value={form.quietEnd}
              disabled={readOnly}
              onChange={(e) => set("quietEnd", e.target.value)}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="msg-quiet-tz">Timezone (IANA)</Label>
            <Input
              id="msg-quiet-tz"
              value={form.quietTz}
              disabled={readOnly}
              placeholder="e.g. Europe/Berlin"
              onChange={(e) => set("quietTz", e.target.value)}
            />
          </div>
        </div>

        <div className="space-y-1.5">
          <Label htmlFor="msg-fullsend-ttl">Fullsend time limit</Label>
          <select
            id="msg-fullsend-ttl"
            className="flex h-11 sm:h-9 w-full rounded-xl glass-input px-3 py-1 text-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:opacity-50"
            value={form.ttlSeconds}
            disabled={readOnly}
            onChange={(e) => set("ttlSeconds", Number(e.target.value))}
          >
            {TTL_OPTIONS.map((t) => (
              <option key={t.value} value={t.value}>
                {t.label}
              </option>
            ))}
          </select>
        </div>

        {update.isError ? (
          <p role="alert" className="text-sm text-destructive">
            {update.error.message}
          </p>
        ) : null}

        <div className="flex justify-end">
          <Button onClick={save} disabled={readOnly || update.isPending} data-testid="save-defaults">
            {update.isPending ? "Saving…" : "Save defaults"}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}