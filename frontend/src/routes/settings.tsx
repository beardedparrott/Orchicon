import * as React from "react";
import { createRoute } from "@tanstack/react-router";
import { useState, useEffect, useCallback } from "react";
import { Sun, Moon, Check, Save, Palette, SlidersHorizontal, Database, Download, RotateCcw, Folder, ArrowUp, Loader2, Trash2, Clock, Plug, ShieldCheck } from "lucide-react";
import { ProvidersTab } from "@/components/ProvidersTab";
import { PermissionsTab } from "@/components/PermissionsTab";

import { Card, CardContent, CardHeader, CardTitle, CardDescription } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { Route as rootRoute } from "@/routes/__root";
import { LIGHT_THEMES, DARK_THEMES } from "@/lib/themes";
import { useThemeStore } from "@/lib/theme-store";
import { emptyWarnings, parseBudgetDefaults, buildBudgetDefaults, defaultCompactTiers, type BudgetWarnings, type CompactTiers } from "@/lib/budget-defaults";
import { useGetSettings, useUpdateSettings, useGetBackups, useCreateBackup, useRestoreBackup, useDeleteBackup } from "@/api/settings";
import type { TenantSecret } from "@/api/gen/orchicon/api/v1/secret_pb";
import { useListDirPath } from "@/api/projectFiles";
import { ModelPicker } from "@/components/ModelPicker";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

export const Route = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings",
  component: SettingsPage,
});

type SettingsTab = "appearance" | "defaults" | "session" | "backups" | "secrets" | "permissions" | "providers";

function SettingsPage() {
  const [tab, setTab] = useState<SettingsTab>("appearance");

  return (
    <div className="mx-auto max-w-4xl space-y-8">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Settings</h1>
        <p className="mt-1 text-sm text-muted-foreground">
          Configure tenant-level defaults and preferences.
        </p>
      </div>

      <div className="flex flex-wrap gap-2 border-b border-white/10 pb-px">
        {([
          ["appearance", "Appearance", Palette],
          ["defaults", "Defaults", SlidersHorizontal],
          ["session", "Session", Clock],
          ["backups", "Backups", Database],
          ["secrets", "Secrets", Database],
          ["permissions", "Permissions", ShieldCheck],
          ["providers", "Providers", Plug],
        ] as const).map(([id, label, Icon]) => (
          <button
            key={id}
            onClick={() => setTab(id as SettingsTab)}
            className={cn(
              "flex items-center gap-2 rounded-t-md px-3 py-2 text-sm font-medium transition-colors",
              tab === id
                ? "border-b-2 border-primary text-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            <Icon className="h-4 w-4" />
            {label}
          </button>
        ))}
      </div>

      {tab === "appearance" && <AppearanceTab />}
      {tab === "defaults" && <DefaultsTab />}
      {tab === "session" && <SessionTab />}
      {tab === "backups" && <BackupsTab />}
      {tab === "secrets" && <SecretsTab />}
      {tab === "permissions" && <PermissionsTab />}
      {tab === "providers" && <ProvidersTab />}
    </div>
  );
}

const presetCrons = new Set(["", "0 * * * *", "0 */6 * * *", "0 3 * * *", "0 3 * * 0"]);

function describeCron(cron: string): string {
  const map: Record<string, string> = {
    "0 * * * *": "every hour",
    "0 */6 * * *": "every 6 hours",
    "0 3 * * *": "daily at 3:00 AM",
    "0 3 * * 0": "weekly on Sunday at 3:00 AM",
  };
  return map[cron] || cron;
}

function BackupsTab() {
  const { data: settings, isLoading: loadingSettings } = useGetSettings();
  const updateSettings = useUpdateSettings();
  const { data: backups, isLoading: loadingBackups, refetch: refetchBackups } = useGetBackups();
  const createBackup = useCreateBackup();
  const restoreBackup = useRestoreBackup();
  const deleteBackup = useDeleteBackup();

  const [draftSchedule, setDraftSchedule] = useState("");
  const [draftRetention, setDraftRetention] = useState("");
  const [draftDirectory, setDraftDirectory] = useState("");
  const [showBackupDirPicker, setShowBackupDirPicker] = useState(false);
  const [backupBrowsePath, setBackupBrowsePath] = useState("");
  const [saving, setSaving] = useState(false);
  const [restoring, setRestoring] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<string | null>(null);
  const [message, setMessage] = useState<string | null>(null);

  useEffect(() => {
    if (settings) {
      setDraftSchedule(settings.backupSchedule ?? "");
      setDraftRetention(String(settings.backupRetentionDays ?? ""));
      setDraftDirectory(settings.backupDirectory ?? "");
    }
  }, [settings]);

  const handleSave = useCallback(async () => {
    setSaving(true);
    setMessage(null);
    try {
      await updateSettings.mutateAsync({
        backupSchedule: draftSchedule,
        backupRetentionDays: parseInt(draftRetention) || 0,
        backupDirectory: draftDirectory,
      });
      setMessage("Backup settings saved.");
    } catch (e) {
      setMessage(`Error: ${e instanceof Error ? e.message : String(e)}`);
    } finally {
      setSaving(false);
    }
  }, [draftSchedule, draftRetention, draftDirectory, updateSettings]);

  const handleCreateBackup = useCallback(async () => {
    setMessage(null);
    try {
      const info = await createBackup.mutateAsync();
      const sizeMB = Number(info.sizeBytes) / 1024 / 1024;
      setMessage(`Backup created: ${info.name} (${sizeMB.toFixed(1)} MB)`);
      refetchBackups();
    } catch (e) {
      setMessage(`Error: ${e instanceof Error ? e.message : String(e)}`);
    }
  }, [createBackup, refetchBackups]);

  const handleRestore = useCallback(async (name: string) => {
    if (!window.confirm(`Restore from "${name}"? This will replace the current database.`)) return;
    setRestoring(name);
    setMessage(null);
    try {
      await restoreBackup.mutateAsync({ name });
      setMessage(`Restored from "${name}". Refreshing...`);
      setTimeout(() => window.location.reload(), 2000);
    } catch (e) {
      setMessage(`Error: ${e instanceof Error ? e.message : String(e)}`);
      setRestoring(null);
    }
  }, [restoreBackup]);

  const handleDelete = useCallback(async (name: string) => {
    if (!window.confirm(`Delete backup "${name}"? This cannot be undone.`)) return;
    setDeleting(name);
    setMessage(null);
    try {
      await deleteBackup.mutateAsync({ name });
      setMessage(`Deleted "${name}".`);
    } catch (e) {
      setMessage(`Error: ${e instanceof Error ? e.message : String(e)}`);
    } finally {
      setDeleting(null);
    }
  }, [deleteBackup]);

  return (
    <div className="space-y-8">
      {loadingSettings && <p className="text-sm text-muted-foreground">Loading settings…</p>}

      {!loadingSettings && (
        <Card>
          <CardHeader>
            <CardTitle>Backup configuration</CardTitle>
            <CardDescription>
              Schedule automatic database snapshots and set retention. All backups
              within the retention period are kept — restoring an older backup does
              not delete newer snapshots.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="grid gap-4 sm:grid-cols-2">
              <div>
                <label className="mb-1 block text-sm font-medium">
                  Backup schedule
                </label>
                <div className="flex gap-1.5 mb-2 whitespace-nowrap">
                  {[
                    { label: "Off", cron: "" },
                    { label: "Hourly", cron: "0 * * * *" },
                    { label: "Every 6h", cron: "0 */6 * * *" },
                    { label: "Daily 3am", cron: "0 3 * * *" },
                    { label: "Weekly Sun", cron: "0 3 * * 0" },
                    { label: "Custom", cron: "__custom__" },
                  ].map((p) => (
                    <button
                      key={p.label}
                      type="button"
                      onClick={() => {
                        if (p.cron === "__custom__") {
                          setDraftSchedule(draftSchedule || "0 3 * * *");
                        } else {
                          setDraftSchedule(p.cron);
                        }
                      }}
                      className={`rounded-md border px-2.5 py-1 text-xs font-medium transition-colors shrink-0 ${
                        p.cron === "__custom__"
                          ? !presetCrons.has(draftSchedule)
                            ? "border-primary bg-primary/10 text-primary"
                            : "border-border text-muted-foreground hover:border-muted-foreground/50"
                          : draftSchedule === p.cron
                            ? "border-primary bg-primary/10 text-primary"
                            : "border-border text-muted-foreground hover:border-muted-foreground/50"
                      }`}
                    >
                      {p.label}
                    </button>
                  ))}
                </div>
                {draftSchedule !== "" && (
                  <Input
                    value={draftSchedule}
                    onChange={(e) => setDraftSchedule(e.target.value)}
                    placeholder="0 3 * * *"
                  />
                )}
                <p className="mt-0.5 text-xs text-muted-foreground">
                  {draftSchedule ? `Next run: ${describeCron(draftSchedule)}` : "Automatic backups disabled."}
                </p>
              </div>
              <div>
                <label className="mb-1 block text-sm font-medium">
                  Retention (days)
                </label>
                <Input
                  type="number"
                  value={draftRetention}
                  onChange={(e) => setDraftRetention(e.target.value)}
                  placeholder="30"
                />
                <p className="mt-0.5 text-xs text-muted-foreground">
                  0 = keep backups forever.
                </p>
              </div>
            </div>
            <div>
              <label className="mb-1 block text-sm font-medium">
                Backup directory
              </label>
              <div className="flex gap-2">
                <Input
                  id="backup-dir-input"
                  value={draftDirectory}
                  onChange={(e) => setDraftDirectory(e.target.value)}
                  placeholder="~/.local/share/orchicon/backups/"
                  className="flex-1"
                />
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => {
                    setShowBackupDirPicker(!showBackupDirPicker);
                    setBackupBrowsePath(draftDirectory || "~");
                  }}
                >
                  {showBackupDirPicker ? "Cancel" : "Browse"}
                </Button>
              </div>
              <p className="mt-0.5 text-xs text-muted-foreground">
                Where snapshots are stored. Empty = default location.
              </p>
            </div>

            {showBackupDirPicker && (
              <BackupDirBrowser
                path={backupBrowsePath}
                onSelect={(p) => {
                  setDraftDirectory(p);
                  setShowBackupDirPicker(false);
                }}
                onNavigate={setBackupBrowsePath}
              />
            )}
          </CardContent>
        </Card>
      )}

      <Card>
        <CardHeader>
          <CardTitle>Snapshots</CardTitle>
          <CardDescription>
            Create an instant backup or restore from a previous snapshot.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="flex items-center gap-3">
            <Button onClick={handleCreateBackup} disabled={createBackup.isPending}>
              <Download aria-hidden="true" className="mr-2 h-4 w-4" />
              {createBackup.isPending ? "Creating…" : "Create backup now"}
            </Button>
          </div>

          {loadingBackups && <p className="text-sm text-muted-foreground">Loading backups…</p>}

          {!loadingBackups && backups && backups.length > 0 && (
            <div className="overflow-x-auto">
              <table className="w-full text-sm">
                <thead>
                  <tr className="border-b text-left text-muted-foreground">
                    <th className="pb-2 pr-4 font-medium">Name</th>
                    <th className="pb-2 pr-4 font-medium">Size</th>
                    <th className="pb-2 pr-4 font-medium">Created</th>
                    <th className="pb-2 font-medium">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {backups.map((b) => {
                    const sizeMB = (Number(b.sizeBytes) / 1024 / 1024).toFixed(1);
                    const date = new Date(b.createdAt).toLocaleString();
                    return (
                      <tr key={b.name} className="border-b last:border-0 hover:bg-muted/50">
                        <td className="py-2 pr-4 font-mono text-xs">{b.name}</td>
                        <td className="py-2 pr-4">{sizeMB} MB</td>
                        <td className="py-2 pr-4">{date}</td>
                        <td className="py-2">
                          <div className="flex items-center gap-2">
                            <Button
                              variant="outline"
                              size="sm"
                              onClick={() => handleRestore(b.name)}
                              disabled={restoring === b.name || deleting === b.name}
                            >
                              <RotateCcw aria-hidden="true" className="mr-1 h-3 w-3" />
                              {restoring === b.name ? "Restoring…" : "Restore"}
                            </Button>
                            <Button
                              variant="outline"
                              size="sm"
                              onClick={() => handleDelete(b.name)}
                              disabled={deleting === b.name || restoring === b.name}
                              className="text-destructive hover:text-destructive"
                            >
                              <Trash2 aria-hidden="true" className="mr-1 h-3 w-3" />
                              {deleting === b.name ? "Deleting…" : "Delete"}
                            </Button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {!loadingBackups && (!backups || backups.length === 0) && (
            <p className="text-sm text-muted-foreground">No backups yet.</p>
          )}
        </CardContent>
      </Card>

      {message && (
        <div className="rounded-2xl glass-panel px-4 py-2 text-sm border border-white/10">{message}</div>
      )}

      {!loadingSettings && (
        <div className="flex justify-end">
          <Button onClick={handleSave} disabled={saving || loadingSettings}>
            <Save aria-hidden="true" className="mr-2 h-4 w-4" />
            {saving ? "Saving…" : "Save backup settings"}
          </Button>
        </div>
      )}
    </div>
  );
}

function AppearanceTab() {
  const currentTheme = useThemeStore((s) => s.theme);
  const currentMode = useThemeStore((s) => s.mode);
  const setTheme = useThemeStore((s) => s.setTheme);
  const setMode = useThemeStore((s) => s.setMode);

  return (
    <div className="space-y-8">
      <section>
        <h2 className="mb-3 text-sm font-medium text-muted-foreground">APPEARANCE</h2>
        <Card>
          <CardContent className="p-4">
            <div className="flex items-center gap-4">
              <button
                onClick={() => setMode("light")}
                className={cn(
                  "flex flex-1 items-center justify-center gap-2 rounded-lg border-2 px-4 py-3 text-sm font-medium transition-all",
                  currentMode === "light"
                    ? "border-primary bg-primary/5 text-foreground"
                    : "border-border text-muted-foreground hover:border-muted-foreground/50",
                )}
              >
                <Sun aria-hidden="true" className="h-4 w-4" />
                Light
              </button>
              <button
                onClick={() => setMode("dark")}
                className={cn(
                  "flex flex-1 items-center justify-center gap-2 rounded-lg border-2 px-4 py-3 text-sm font-medium transition-all",
                  currentMode === "dark"
                    ? "border-primary bg-primary/5 text-foreground"
                    : "border-border text-muted-foreground hover:border-muted-foreground/50",
                )}
              >
                <Moon aria-hidden="true" className="h-4 w-4" />
                Dark
              </button>
            </div>
          </CardContent>
        </Card>
      </section>

      <section>
        <h2 className="mb-3 flex items-center gap-2 text-sm font-medium text-muted-foreground">
          <Sun aria-hidden="true" className="h-4 w-4" />
          LIGHT THEMES
        </h2>
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
          {LIGHT_THEMES.map((theme) => (
            <ThemeCard
              key={theme.id}
              theme={theme}
              active={currentTheme === theme.id && currentMode === "light"}
              onClick={() => {
                setTheme(theme.id);
                setMode("light");
              }}
            />
          ))}
        </div>
      </section>

      <section>
        <h2 className="mb-3 flex items-center gap-2 text-sm font-medium text-muted-foreground">
          <Moon aria-hidden="true" className="h-4 w-4" />
          DARK THEMES
        </h2>
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
          {DARK_THEMES.map((theme) => (
            <ThemeCard
              key={theme.id}
              theme={theme}
              active={currentTheme === theme.id && currentMode === "dark"}
              onClick={() => {
                setTheme(theme.id);
                setMode("dark");
              }}
            />
          ))}
        </div>
      </section>
    </div>
  );
}

function DefaultsTab() {
  const { data: settings, isLoading } = useGetSettings();
  const updateSettings = useUpdateSettings();

  const [draftWorkerModel, setDraftWorkerModel] = useState("");
  const [draftAskOrchiconModel, setDraftAskOrchiconModel] = useState("");
  const [draftNoProgress, setDraftNoProgress] = useState("");
  const [draftNoFileDiff, setDraftNoFileDiff] = useState("");
  const [draftTextLoop, setDraftTextLoop] = useState("");
  const [draftRepetitionCount, setDraftRepetitionCount] = useState("");
  const [draftRepetitionWindow, setDraftRepetitionWindow] = useState("");
  const [draftNudgeMax, setDraftNudgeMax] = useState("");
  const [draftNudgeReplyWindow, setDraftNudgeReplyWindow] = useState("");
  const [draftNudgeCooldown, setDraftNudgeCooldown] = useState("");
  const [draftToolHang, setDraftToolHang] = useState("");
  const [draftAskNoTool, setDraftAskNoTool] = useState("");
  const [draftAskToolWedge, setDraftAskToolWedge] = useState("");
  const [draftBudgetTokens, setDraftBudgetTokens] = useState("");
  const [draftBudgetCost, setDraftBudgetCost] = useState("");
  const [draftBudgetWallClock, setDraftBudgetWallClock] = useState("");
  const [draftBudgetToolCalls, setDraftBudgetToolCalls] = useState("");
  const [draftCompactMaxTurns, setDraftCompactMaxTurns] = useState("");
  // Context hygiene: typed tenant settings (not budget-JSON keys), same as every other field here.
  // Context editing drops BYTES (free, deterministic) where compaction rewrites MEANING (a model call).
  const [draftKeepToolCalls, setDraftKeepToolCalls] = useState("");
  const [draftTriggerTokens, setDraftTriggerTokens] = useState("");
  const [draftClearAtLeastTokens, setDraftClearAtLeastTokens] = useState("");
  const [draftExcludeTools, setDraftExcludeTools] = useState("");
  const [draftMaxToolOutputBytes, setDraftMaxToolOutputBytes] = useState("");
  const [draftCompactTiers, setDraftCompactTiers] = useState<CompactTiers>(defaultCompactTiers);
  const [draftWarn, setDraftWarn] = useState<BudgetWarnings>(emptyWarnings);
  const [draftReapGrace, setDraftReapGrace] = useState("");
  const [draftReapFailures, setDraftReapFailures] = useState("");
  const [draftLogDirectory, setDraftLogDirectory] = useState("");
  const [draftLogMaxSize, setDraftLogMaxSize] = useState("");
  const [draftLogRollInterval, setDraftLogRollInterval] = useState("");
  const [draftLogRetention, setDraftLogRetention] = useState("");
  const [draftLogMaxFiles, setDraftLogMaxFiles] = useState("");
  const [draftMaxConcurrentRuns, setDraftMaxConcurrentRuns] = useState("");
  const [draftRetentionEnabled, setDraftRetentionEnabled] = useState(false);
  const [draftRetentionKeep, setDraftRetentionKeep] = useState("");
  const [draftRetentionVacuum, setDraftRetentionVacuum] = useState(true);
  const [draftRetentionTimeout, setDraftRetentionTimeout] = useState("");
  const [draftOutboxRetentionDays, setDraftOutboxRetentionDays] = useState("");
  // Antigravity (agy): which Google credential agy authenticates with, and whether it may send
  // usage telemetry. Both are sent on EVERY save — the telemetry column is written
  // unconditionally server-side, so a client that omitted it would silently turn it off.
  const [draftAntigravityAuthMethod, setDraftAntigravityAuthMethod] = useState("oauth-personal");
  const [draftAntigravityShareTelemetry, setDraftAntigravityShareTelemetry] = useState(false);
  const [saving, setSaving] = useState(false);
  // Save errors MUST surface (QA round 3: try/finally with no catch
  // swallowed them — a rejected save looked identical to a successful one,
  // and the old flagged ref reloaded on the next visit: "it's not saving").
  const [saveError, setSaveError] = useState<string | null>(null);

  useEffect(() => {
    if (settings) {
      setDraftWorkerModel(settings.defaultWorkerModel ?? "");
      setDraftAskOrchiconModel(settings.defaultAskOrchiconModel ?? "");
      setDraftNoProgress(String(settings.stallNoProgressWindowSeconds ?? ""));
      setDraftNoFileDiff(String(settings.stallNoFileDiffWindowSeconds ?? ""));
      setDraftTextLoop(String(settings.stallTextLoopWindowSeconds ?? ""));
      setDraftRepetitionCount(String(settings.stallRepetitionCount ?? ""));
      setDraftRepetitionWindow(String(settings.stallRepetitionWindowSeconds ?? ""));
      setDraftNudgeMax(String(settings.stallNudgeMax ?? ""));
      setDraftNudgeReplyWindow(String(settings.stallNudgeReplyWindowSeconds ?? ""));
      setDraftNudgeCooldown(String(settings.stallNudgeCooldownSeconds ?? ""));
      setDraftToolHang(String(settings.stallToolHangSeconds ?? ""));
      setDraftAskNoTool(String(settings.stallAskNoToolWindowSeconds ?? ""));
      setDraftAskToolWedge(String(settings.stallAskToolWedgeSeconds ?? ""));
      const budget = parseBudgetDefaults(settings.defaultBudgetOverrides);
      setDraftBudgetTokens(budget.tokens);
      setDraftBudgetCost(budget.costUsd);
      setDraftBudgetWallClock(budget.wallClockSeconds);
      setDraftBudgetToolCalls(budget.toolCallCount);
      setDraftCompactMaxTurns(budget.compactMaxTurns);
      setDraftKeepToolCalls(String(settings.contextEditingKeepToolCalls ?? ""));
      setDraftTriggerTokens(String(settings.contextEditingTriggerTokens ?? ""));
      setDraftClearAtLeastTokens(String(settings.contextEditingClearAtLeastTokens ?? ""));
      setDraftExcludeTools(
        settings.contextEditingExcludeTools
          ? settings.contextEditingExcludeTools.names.length === 0
            ? "[]"
            : settings.contextEditingExcludeTools.names.join(", ")
          : "",
      );
      setDraftMaxToolOutputBytes(String(settings.maxToolOutputBytes ?? ""));
      setDraftCompactTiers(budget.compactTiers);
      setDraftWarn(budget.warnings);
      setDraftReapGrace(String(settings.executionReapGraceSeconds ?? ""));
      setDraftReapFailures(String(settings.executionReapConsecutiveFailures ?? ""));
      setDraftLogDirectory(settings.logDirectory ?? "");
      setDraftLogMaxSize(settings.logMaxSizeMb ? String(settings.logMaxSizeMb) : "");
      setDraftLogRollInterval(settings.logRollIntervalHours ? String(settings.logRollIntervalHours) : "");
      setDraftLogRetention(settings.logRetentionDays ? String(settings.logRetentionDays) : "");
      setDraftLogMaxFiles(settings.logMaxFiles ? String(settings.logMaxFiles) : "");
      setDraftMaxConcurrentRuns(String(settings.maxConcurrentRuns ?? ""));
      setDraftRetentionEnabled(settings.executionRetentionEnabled ?? false);
      setDraftRetentionKeep(
        settings.executionRetentionKeep != null ? String(settings.executionRetentionKeep) : "",
      );
      setDraftRetentionVacuum(settings.executionRetentionVacuum ?? true);
      setDraftRetentionTimeout(
        settings.executionRetentionTimeoutSeconds
          ? String(settings.executionRetentionTimeoutSeconds)
          : "",
      );
      setDraftOutboxRetentionDays(
        settings.outboxRetentionDays ? String(settings.outboxRetentionDays) : "",
      );
      setDraftAntigravityAuthMethod(settings.antigravityAuthMethod || "oauth-personal");
      setDraftAntigravityShareTelemetry(settings.antigravityShareTelemetry ?? false);
    }
  }, [settings]);

  async function handleSave() {
    setSaving(true);
    setSaveError(null);
    // Nullable optional fields have THREE distinct states:
    //   blank -> undefined + named in clearFields (server stores NULL -> built-in default)
    //   "0"   -> explicit 0 (disables the stall check / "keep nothing" for retention)
    //   ">0"  -> explicit override
    // Never coerce blank with `parseInt(v) || 0`: that silently turned every untouched stall field
    // into explicit 0 (DISABLED) on every Save.
    const optBigInt = (raw: string): bigint | undefined => {
      const s = raw.trim();
      if (s === "") return undefined;
      const n = Number.parseInt(s, 10);
      return Number.isNaN(n) ? undefined : BigInt(n);
    };
    const optInt = (raw: string): number | undefined => {
      const s = raw.trim();
      if (s === "") return undefined;
      const n = Number.parseInt(s, 10);
      return Number.isNaN(n) ? undefined : n;
    };
    const clearFields: string[] = [];
    const markClear = (name: string, raw: string) => {
      if (raw.trim() === "") clearFields.push(name);
    };
    markClear("stall_no_progress_window_seconds", draftNoProgress);
    markClear("stall_no_file_diff_window_seconds", draftNoFileDiff);
    markClear("stall_text_loop_window_seconds", draftTextLoop);
    markClear("stall_repetition_count", draftRepetitionCount);
    markClear("stall_repetition_window_seconds", draftRepetitionWindow);
    markClear("stall_nudge_max", draftNudgeMax);
    markClear("stall_nudge_reply_window_seconds", draftNudgeReplyWindow);
    markClear("stall_nudge_cooldown_seconds", draftNudgeCooldown);
    markClear("stall_tool_hang_seconds", draftToolHang);
    markClear("stall_ask_no_tool_window_seconds", draftAskNoTool);
    markClear("stall_ask_tool_wedge_seconds", draftAskToolWedge);
    markClear("max_tool_output_bytes", draftMaxToolOutputBytes);
    markClear("context_editing_keep_tool_calls", draftKeepToolCalls);
    markClear("context_editing_trigger_tokens", draftTriggerTokens);
    markClear("context_editing_clear_at_least_tokens", draftClearAtLeastTokens);
    markClear("context_editing_exclude_tools", draftExcludeTools);
    markClear("execution_retention_keep", draftRetentionKeep);

    try {
      await updateSettings.mutateAsync({
        settings: {
          defaultWorkerModel: draftWorkerModel,
          defaultAskOrchiconModel: draftAskOrchiconModel,
          stallNoProgressWindowSeconds: optBigInt(draftNoProgress),
          stallNoFileDiffWindowSeconds: optBigInt(draftNoFileDiff),
          stallTextLoopWindowSeconds: optBigInt(draftTextLoop),
          stallRepetitionCount: optInt(draftRepetitionCount),
          stallRepetitionWindowSeconds: optBigInt(draftRepetitionWindow),
          stallNudgeMax: optInt(draftNudgeMax),
          stallNudgeReplyWindowSeconds: optBigInt(draftNudgeReplyWindow),
          stallNudgeCooldownSeconds: optBigInt(draftNudgeCooldown),
          stallToolHangSeconds: optBigInt(draftToolHang),
          stallAskNoToolWindowSeconds: optBigInt(draftAskNoTool),
          stallAskToolWedgeSeconds: optBigInt(draftAskToolWedge),
          defaultBudgetOverrides: buildBudgetDefaults(
            draftBudgetTokens,
            draftBudgetCost,
            draftBudgetWallClock,
            draftBudgetToolCalls,
            draftCompactMaxTurns,
            "", // maxToolOutputBytes is a typed tenant setting now, not a budget-document key
            draftCompactTiers,
            draftWarn,
            // The document this form was seeded from, so blocks it does not render survive a Save instead
            // of being silently deleted by the rebuild. `settings` is optional at this point in the render
            // (the form only exists once it has loaded), so this is guarded rather than non-null asserted:
            // an unseeded form has nothing to preserve and must not crash the save.
            settings?.defaultBudgetOverrides,
          ),
          executionReapGraceSeconds: BigInt(parseInt(draftReapGrace) || 0),
          executionReapConsecutiveFailures: parseInt(draftReapFailures) || 0,
          logDirectory: draftLogDirectory,
          logMaxSizeMb: BigInt(parseInt(draftLogMaxSize) || 0),
          logRollIntervalHours: BigInt(parseInt(draftLogRollInterval) || 0),
          logRetentionDays: parseInt(draftLogRetention) || 0,
          logMaxFiles: parseInt(draftLogMaxFiles) || 0,
          maxConcurrentRuns: parseInt(draftMaxConcurrentRuns) || 0,
          executionRetentionEnabled: draftRetentionEnabled,
          // An EMPTY field must reach the wire as undefined (+ clearFields) so the DB stores NULL
          // and the built-in default (150) applies. Sending 0 would mean "keep nothing".
          executionRetentionKeep:
            draftRetentionKeep.trim() === "" ? undefined : BigInt(parseInt(draftRetentionKeep) || 0),
          executionRetentionVacuum: draftRetentionVacuum,
          // Typed tenant settings, carried like executionRetentionKeep: blank = undefined +
          // clearFields (NULL means the env/built-in default); a typed number, 0 included, is the value.
          maxToolOutputBytes:
            draftMaxToolOutputBytes.trim() === ""
              ? undefined
              : BigInt(parseInt(draftMaxToolOutputBytes) || 0),
          contextEditingKeepToolCalls:
            draftKeepToolCalls.trim() === "" ? undefined : parseInt(draftKeepToolCalls) || 0,
          contextEditingTriggerTokens:
            draftTriggerTokens.trim() === ""
              ? undefined
              : BigInt(parseInt(draftTriggerTokens) || 0),
          contextEditingClearAtLeastTokens:
            draftClearAtLeastTokens.trim() === ""
              ? undefined
              : BigInt(parseInt(draftClearAtLeastTokens) || 0),
          contextEditingExcludeTools:
            draftExcludeTools.trim() === ""
              ? undefined
              : {
                  names:
                    draftExcludeTools.trim() === "[]"
                      ? []
                      : draftExcludeTools
                          .split(",")
                          .map((s) => s.trim())
                          .filter(Boolean),
                },
          executionRetentionTimeoutSeconds: parseInt(draftRetentionTimeout) || 0,
          outboxRetentionDays: parseInt(draftOutboxRetentionDays) || 0,
          antigravityAuthMethod: draftAntigravityAuthMethod,
          antigravityShareTelemetry: draftAntigravityShareTelemetry,
        },
        clearFields,
      });
    } catch (e) {
      // Surface the rejection (validation errors included) — never swallow.
      setSaveError(String(e));
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="space-y-8">
      {isLoading && <p className="text-sm text-muted-foreground">Loading settings…</p>}

      {!isLoading && (
        <Card className="relative z-20">
          <CardHeader>
            <CardTitle>Default models</CardTitle>
            <CardDescription>
              When a worker does not specify a model, or when a feature has no model
              configured, these defaults are used. If both are empty, dispatch will fail.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div>
              <label className="mb-1 block text-sm font-medium">
                Default worker model
              </label>
              <ModelPicker
                value={draftWorkerModel}
                onChange={setDraftWorkerModel}
              />
            </div>
            <div>
              <label className="mb-1 block text-sm font-medium">
                Default Ask Orchicon model
              </label>
              <ModelPicker
                value={draftAskOrchiconModel}
                onChange={setDraftAskOrchiconModel}
                askMode
              />
            </div>
          </CardContent>
        </Card>
      )}

      {saveError && (
        <p role="alert" className="text-sm text-destructive">
          Save failed: {saveError}
        </p>
      )}

      {!isLoading && (
        <Card>
          <CardHeader>
            <CardTitle>Recovery stall parameters</CardTitle>
            <CardDescription>
              Stall detection thresholds for executions and Ask conversations. A stalled Ask
              turn is nudged first (hidden from the chat) and only aborted once the nudges are
              spent. Leave a field blank to use
              its env-var override or built-in default; set 0 to disable that check.
              Negative values are rejected.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="grid gap-4 sm:grid-cols-2">
              <StallField
                label="No progress window (seconds)"
                description="No step_finish or new tokens within this window. Blank = default (600); 0 = disabled."
                value={draftNoProgress}
                onChange={setDraftNoProgress}
                placeholder="600"
              />
              <StallField
                label="No file diff window (seconds)"
                description="No file modifications within this window (advisory). Blank = default (1500); 0 = disabled."
                value={draftNoFileDiff}
                onChange={setDraftNoFileDiff}
                placeholder="1500"
              />
              <StallField
                label="Text loop window (seconds)"
                description="No meaningful action within this window. Blank = default (600); 0 = disabled."
                value={draftTextLoop}
                onChange={setDraftTextLoop}
                placeholder="600"
              />
              <StallField
                label="Repetition count"
                description="Same tool-call signature repeated this many times. Blank = default (15); 0 = disabled."
                value={draftRepetitionCount}
                onChange={setDraftRepetitionCount}
                placeholder="15"
              />
              <StallField
                label="Repetition window (seconds)"
                description="Window for repetition detection. Blank = default (300); 0 = disabled."
                value={draftRepetitionWindow}
                onChange={setDraftRepetitionWindow}
                placeholder="300"
              />
              <StallField
                label="Nudge max"
                description="Max nudges to a live session before an advisory stall escalates to a kill + recovery. Blank = default (4; Ask conversations 2); 0 = disabled."
                value={draftNudgeMax}
                onChange={setDraftNudgeMax}
                placeholder="4"
              />
              <StallField
                label="Nudge reply window (seconds)"
                description="How long a nudge waits for the worker to break the pattern before the next trip escalates. Blank = default (300; Ask conversations 120); 0 = disabled."
                value={draftNudgeReplyWindow}
                onChange={setDraftNudgeReplyWindow}
                placeholder="300"
              />
              <StallField
                label="Nudge cooldown (seconds)"
                description="Minimum gap between nudges. Blank = default (60); 0 = disabled."
                value={draftNudgeCooldown}
                onChange={setDraftNudgeCooldown}
                placeholder="60"
              />
              <StallField
                label="Tool hang (seconds)"
                description="A tool call with no events for longer than this triggers tool-hang handling. Blank = default (900); 0 = disabled."
                value={draftToolHang}
                onChange={setDraftToolHang}
                placeholder="900"
              />
              <StallField
                label="Ask: silence with no tool open (seconds)"
                description="How long an Ask turn may produce nothing while no tool is running before it is nudged, then aborted. Blank = default (300); 0 = disabled."
                value={draftAskNoTool}
                onChange={setDraftAskNoTool}
                placeholder="300"
              />
              <StallField
                label="Ask: tool wedge (seconds)"
                description="How long an Ask tool call may stay open with no events before the session is recycled. Blank = default (120); 0 = disabled."
                value={draftAskToolWedge}
                onChange={setDraftAskToolWedge}
                placeholder="120"
              />
            </div>
          </CardContent>
        </Card>
      )}

      {!isLoading && (
        <Card>
          <CardHeader>
            <CardTitle>Execution budget (defaults)</CardTitle>
            <CardDescription>
              Per-execution budget ceilings applied when a worker does not set its
              own value for a field. A worker&apos;s <code>budget_overrides</code> overrides
              these per-field. <strong>An empty field means no limit</strong> — nothing is
              inferred from silence, so a ceiling only exists once you set one.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="grid gap-4 sm:grid-cols-2">
              <StallField
                label="Token limit"
                description="Max fresh tokens per execution (prompt+completion+reasoning; cache reads excluded). Empty = no limit."
                value={draftBudgetTokens}
                onChange={setDraftBudgetTokens}
                placeholder="unlimited"
              />
              <StallField
                label="Cost limit (USD)"
                description="Max spend per execution, at the provider's priced (cache-aware) rate. Empty = no limit."
                value={draftBudgetCost}
                onChange={setDraftBudgetCost}
                placeholder="unlimited"
              />
              <StallField
                label="Wall clock timeout (seconds)"
                description="Hard per-execution deadline. Empty = no deadline — the stall monitor (activity-based) catches a wedged session instead of a clock."
                value={draftBudgetWallClock}
                onChange={setDraftBudgetWallClock}
                placeholder="unlimited"
              />
              <StallField
                label="Tool call limit"
                description="Max tool calls per execution — a hard stop (unlike the token/cost gates, a tool call already made can't be undone by compacting). Empty = no limit."
                value={draftBudgetToolCalls}
                onChange={setDraftBudgetToolCalls}
                placeholder="unlimited"
              />
              <StallField
                label="Compact interval (turns)"
                description="Force a context compact at least every N turns, regardless of cost. Empty = never collapse on turn count: a compaction is lossy and mid-flight, so it only happens if you ask for it (or when the model's own context window is nearly full)."
                value={draftCompactMaxTurns}
                onChange={setDraftCompactMaxTurns}
                placeholder="never"
              />
              <StallField
                label="Tool output cap (bytes)"
                description="How much of a single tool's output stays in context. Every byte kept here is re-sent on every later turn, so this is the biggest lever on per-turn cost. Oversized output is truncated head+tail and the full payload is written to .orchicon/outputs/<execution>/ so the worker can read the rest instead of re-running. Empty = 131072 (128 KiB)."
                value={draftMaxToolOutputBytes}
                onChange={setDraftMaxToolOutputBytes}
                placeholder="131072"
              />
            </div>

            <StallField
              label="Keep last N tool results"
              description="Context editing: only the newest N tool results stay verbatim; older ones are replaced by a stub naming the tool and its arguments, so the agent still knows the call happened without paying for its output every turn. This is a tool-call count rather than a share of the window on purpose — cost is driven by the absolute number of tokens re-sent per turn, so a percentage-of-window trigger never fires on a large-window model. Errors are never stubbed. New tenants default to 20; 0 or empty = off."
              value={draftKeepToolCalls}
              onChange={setDraftKeepToolCalls}
              placeholder="20 (0 or empty = off)"
            />

            <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
              <StallField
                label="Batch trigger (tokens)"
                description="Prompt size (input + cache-read) that triggers clearing a batch of older tool results. Keeps the prompt prefix stable between clears. 0 or empty = per-round clearing."
                value={draftTriggerTokens}
                onChange={setDraftTriggerTokens}
                placeholder="0 or empty = per-round"
              />
              <StallField
                label="Clear at least (tokens)"
                description="Minimum tokens a batch clear must free before any stub is written. Prevents thrashing the prefix for tiny savings. 0 or empty = no floor."
                value={draftClearAtLeastTokens}
                onChange={setDraftClearAtLeastTokens}
                placeholder="0 or empty = no floor"
              />
              <StallField
                label="Exclude tools"
                description="Comma-separated tool names whose results are never stubbed. Empty = built-in memory tools; [] = exclude nothing."
                value={draftExcludeTools}
                onChange={setDraftExcludeTools}
                placeholder="empty = memory tools; [] = none"
              />
            </div>

            <BudgetWarningsEditor
              value={draftWarn}
              onChange={setDraftWarn}
            />

            <CompactTiersEditor
              value={draftCompactTiers}
              onChange={setDraftCompactTiers}
            />
          </CardContent>
        </Card>
      )}

      {!isLoading && (
        <Card>
          <CardHeader>
            <CardTitle>Execution liveness reaper</CardTitle>
            <CardDescription>
              Fails executions whose runtime process is gone (plane restart, lost
              runtime container). The liveness probe can false-negative on a transient
              docker/socket hiccup, so the reaper only acts once an execution is old
              enough AND has been reported not-alive several times in a row. Zero means
              "use the env var or built-in default".
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="grid gap-4 sm:grid-cols-2">
              <StallField
                label="Grace window (seconds)"
                description="Min age before an execution is eligible for reaping"
                value={draftReapGrace}
                onChange={setDraftReapGrace}
                placeholder="60"
              />
              <StallField
                label="Consecutive not-alive probes"
                description="Not-alive checks in a row before the execution is reaped"
                value={draftReapFailures}
                onChange={setDraftReapFailures}
                placeholder="3"
              />
            </div>
          </CardContent>
        </Card>
      )}

      {!isLoading && (
        <Card>
          <CardHeader>
            <CardTitle>Dispatch concurrency</CardTitle>
            <CardDescription>
              Tenant-wide cap on how many worker executions may run
              concurrently. Enforced at dispatch time: projects at their cap
              hold ready items until a running execution frees a slot. A
              project can override this per-project (Project &rarr;
              Concurrency guard); the effective limit for a project is{" "}
              <code>min(tenant, project)</code>, where 0 on either side means
              no additional restriction.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <StallField
              label="Max concurrent runs (tenant)"
              description="0 = no tenant-wide cap. Non-repo projects (in-place execution) serialize by default unless they explicitly opt in."
              value={draftMaxConcurrentRuns}
              onChange={setDraftMaxConcurrentRuns}
              placeholder="0"
            />
          </CardContent>
        </Card>
      )}

      {!isLoading && (
        <Card>
          <CardHeader>
            <CardTitle>Antigravity (Google agy)</CardTitle>
            <CardDescription>
              How Orchicon's Antigravity adapter signs in to Google's own <code>agy</code> binary, and
              whether agy may send usage telemetry. Orchicon runs agy; it never reads or stores your
              Google credentials.
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4">
            <label className="grid gap-2">
              <span className="font-medium">Auth method</span>
              <select
                className="h-9 w-full rounded-md border border-input bg-transparent px-3 py-1 text-sm"
                value={draftAntigravityAuthMethod}
                onChange={(e) => setDraftAntigravityAuthMethod(e.target.value)}
              >
                <option value="oauth-personal">Personal Google sign-in (oauth-personal)</option>
                <option value="oauth-business">Google Workspace (oauth-business)</option>
                <option value="gemini-api-key">Gemini API key (gemini-api-key)</option>
                <option value="agent-platform">Agent platform (agent-platform)</option>
              </select>
              <span className="text-xs text-muted-foreground">
                Personal sign-in reuses the CLI&apos;s cached login. It cannot be used inside a
                runtime container — a container run needs the Gemini API key, read from the tenant
                secret <code>GEMINI_API_KEY</code>.
              </span>
            </label>

            {draftAntigravityAuthMethod === "oauth-personal" && settings?.antigravityTosNotice ? (
              <p className="rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-900 dark:text-amber-200">
                {settings.antigravityTosNotice}
              </p>
            ) : null}

            <label className="flex items-start gap-3">
              <input
                type="checkbox"
                className="mt-1"
                checked={draftAntigravityShareTelemetry}
                onChange={(e) => setDraftAntigravityShareTelemetry(e.target.checked)}
              />
              <span>
                <span className="font-medium">Share agy usage telemetry with Google</span>
                <span className="block text-xs text-muted-foreground">
                  Off by default: agy is launched with <code>--disable-telemetry</code> unless you opt in.
                </span>
              </span>
            </label>
          </CardContent>
        </Card>
      )}

      {!isLoading && (
        <Card>
          <CardHeader>
            <CardTitle>Data retention</CardTitle>
              <CardDescription>
                Prune old execution history on a schedule and VACUUM the tables it shrank. Deleting rows
                alone does not return disk to the OS — PostgreSQL only marks the space reusable inside the
                table — so a deployment that prunes without a vacuum keeps growing.
              </CardDescription>
            </CardHeader>
            <CardContent className="grid gap-4">
              <label className="flex items-start gap-3">
                <input
                  type="checkbox"
                  className="mt-1"
                  checked={draftRetentionEnabled}
                  onChange={(e) => setDraftRetentionEnabled(e.target.checked)}
                />
                <span>
                  <span className="font-medium">Prune old execution history automatically</span>
                  <span className="block text-xs text-muted-foreground">
                    On by default for new tenants (keeps newest 150 executions). Turn off to retain history indefinitely.
                  </span>
                </span>
              </label>

              <div className="grid gap-4 sm:grid-cols-2">
                <StallField
                  label="Executions to keep"
                  description="Keep the newest N executions; older finished ones are removed with their session transcripts. Empty = default (150). 0 = discard all finished history."
                  value={draftRetentionKeep}
                  onChange={setDraftRetentionKeep}
                  placeholder="150"
                />
                <StallField
                  label="Pass timeout (seconds)"
                  description="Wall-clock budget for one prune pass. Empty = default (300)."
                  value={draftRetentionTimeout}
                  onChange={setDraftRetentionTimeout}
                  placeholder="300"
                />
                <StallField
                  label="Outbox retention (days)"
                  description="How long published outbox events are kept after delivery. Empty = default (7)."
                  value={draftOutboxRetentionDays}
                  onChange={setDraftOutboxRetentionDays}
                  placeholder="7"
                />
              </div>

              <label className="flex items-start gap-3">
                <input
                  type="checkbox"
                  className="mt-1"
                  checked={draftRetentionVacuum}
                  onChange={(e) => setDraftRetentionVacuum(e.target.checked)}
                />
                <span>
                  <span className="font-medium">VACUUM after pruning</span>
                  <span className="block text-xs text-muted-foreground">
                    Recommended. Runs a plain VACUUM (never VACUUM FULL, which would lock readers) so the
                    freed space is reusable and autovacuum can hand it back.
                  </span>
                </span>
              </label>
            </CardContent>
        </Card>
      )}

      {!isLoading && (
        <Card>
          <CardHeader>
            <CardTitle>Log management</CardTitle>
            <CardDescription>
              Rotating on-disk serve logs. The serve process rotates the active
              log file when it exceeds the size ceiling or the roll interval
              elapses, and prunes old rotated files past the retention window.
              Values are applied live to a running detached serve (no restart
              needed). Empty fields keep the current env/config default. Zero
              means &quot;use the built-in default&quot;.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div>
              <label className="mb-1 block text-sm font-medium">
                Log directory
              </label>
              <Input
                value={draftLogDirectory}
                onChange={(e) => setDraftLogDirectory(e.target.value)}
                placeholder=".dev/logs"
              />
              <p className="mt-0.5 text-xs text-muted-foreground">
                Where serve log files are stored. Empty = default (env
                ORCHICON_LOG_DIR, else .dev/logs).
              </p>
            </div>
            <div className="grid gap-4 sm:grid-cols-2">
              <StallField
                label="Max log size (MB)"
                description="Rotate a file once it exceeds this size. Empty = default (100)."
                value={draftLogMaxSize}
                onChange={setDraftLogMaxSize}
                placeholder="100"
              />
              <StallField
                label="Roll interval (hours)"
                description="Rotate by time even when under the size ceiling. 24 = daily, 1 = hourly. Empty = default (24)."
                value={draftLogRollInterval}
                onChange={setDraftLogRollInterval}
                placeholder="24"
              />
              <StallField
                label="Retention (days)"
                description="Delete rotated log files older than this. Empty = default (7)."
                value={draftLogRetention}
                onChange={setDraftLogRetention}
                placeholder="7"
              />
              <StallField
                label="Max rotated files"
                description="Keep at most this many rotated files (newest kept). Empty = default (7)."
                value={draftLogMaxFiles}
                onChange={setDraftLogMaxFiles}
                placeholder="7"
              />
            </div>
          </CardContent>
        </Card>
      )}

      {!isLoading && (
        <div className="flex justify-end">
          <Button onClick={handleSave} disabled={saving}>
            <Save aria-hidden="true" className="mr-2 h-4 w-4" />
            {saving ? "Saving…" : "Save settings"}
          </Button>
        </div>
      )}
    </div>
  );
}

function SessionTab() {
  const { data: settings, isLoading } = useGetSettings();
  const updateSettings = useUpdateSettings();

  const [draftAccessTtl, setDraftAccessTtl] = useState("");
  const [draftRefreshTtl, setDraftRefreshTtl] = useState("");
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (settings) {
      setDraftAccessTtl(settings.sessionAccessTokenTtlSeconds ? String(settings.sessionAccessTokenTtlSeconds) : "900");
      setDraftRefreshTtl(settings.sessionRefreshTokenTtlSeconds ? String(settings.sessionRefreshTokenTtlSeconds) : "86400");
    }
  }, [settings]);

  async function handleSave() {
    setSaving(true);
    try {
      await updateSettings.mutateAsync({
        sessionAccessTokenTtlSeconds: BigInt(parseInt(draftAccessTtl) || 0),
        sessionRefreshTokenTtlSeconds: BigInt(parseInt(draftRefreshTtl) || 0),
      });
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="space-y-8">
      {isLoading && <p className="text-sm text-muted-foreground">Loading settings…</p>}

      {!isLoading && (
        <Card>
          <CardHeader>
            <CardTitle>Session timeout</CardTitle>
            <CardDescription>
              Controls how long authentication tokens remain valid. A shorter access-TTL
              means more frequent transparent refreshes; a longer refresh-TTL keeps the
              HttpOnly refresh cookie alive longer. Zero fields keep the current value.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="grid gap-4 sm:grid-cols-2">
              <StallField
                label="Access token TTL (seconds)"
                description="How long an access token is valid. Range: 30–86400. Default: 900 (15 min)."
                value={draftAccessTtl}
                onChange={setDraftAccessTtl}
                placeholder="900"
              />
              <StallField
                label="Refresh token TTL (seconds)"
                description="How long a refresh token (HttpOnly cookie) is valid. Range: 300–31536000. Default: 86400 (24 hours). Must exceed access token TTL."
                value={draftRefreshTtl}
                onChange={setDraftRefreshTtl}
                placeholder="86400"
              />
            </div>
          </CardContent>
        </Card>
      )}

      {!isLoading && (
        <div className="flex justify-end">
          <Button onClick={handleSave} disabled={saving}>
            <Save aria-hidden="true" className="mr-2 h-4 w-4" />
            {saving ? "Saving…" : "Save session settings"}
          </Button>
        </div>
      )}
    </div>
  );
}

function StallField({
  label,
  description,
  value,
  onChange,
  placeholder,
}: {
  label: string;
  description: string;
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
}) {
  return (
    <div>
      <label className="mb-1 block text-sm font-medium">{label}</label>
      <Input
        type="number"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
      />
      <p className="mt-0.5 text-xs text-muted-foreground">{description}</p>
    </div>
  );
}

function ThemeCard({
  theme,
  active,
  onClick,
}: {
  theme: { id: string; name: string; swatches: string[] };
  active: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={cn(
        "group relative overflow-hidden rounded-xl border-2 p-3 text-left transition-all hover:shadow-md",
        active
          ? "border-primary ring-1 ring-primary"
          : "border-border hover:border-muted-foreground/40",
      )}
    >
      <div className="mb-2 flex gap-1">
        {theme.swatches.map((color, i) => (
          <div
            key={i}
            className="h-6 flex-1 rounded-md"
            style={{ backgroundColor: color }}
          />
        ))}
      </div>
      <div className="flex items-center justify-between">
        <span className="text-sm font-medium">{theme.name}</span>
        {active && (
          <span className="flex h-5 w-5 items-center justify-center rounded-full bg-primary text-primary-foreground">
            <Check aria-hidden="true" className="h-3 w-3" />
          </span>
        )}
      </div>
    </button>
  );
}

// ─── Budget warnings (warn → escalate → final ladder) ─────────────────────
//
// Each dimension (tokens/cost/tool-calls/time) has three thresholds, as
// fractions of its limit, and three escalating message templates. The
// thresholds are applied uniformly; messages may be left blank to fall back
// to Orchicon's built-in demanding copy.

function BudgetWarningsEditor({
  value,
  onChange,
}: {
  value: BudgetWarnings;
  onChange: (v: BudgetWarnings) => void;
}) {
  const setFrac = (dim: keyof BudgetWarnings, idx: number, v: string) => {
    const next: BudgetWarnings = { ...value, [dim]: { ...value[dim], fracs: [...value[dim].fracs] } };
    next[dim].fracs[idx] = v;
    onChange(next);
  };
  const setMsg = (dim: keyof BudgetWarnings, idx: number, v: string) => {
    const next: BudgetWarnings = { ...value, [dim]: { ...value[dim], msgs: [...value[dim].msgs] } };
    next[dim].msgs[idx] = v;
    onChange(next);
  };
  return (
    <div className="mt-4 border-t pt-4">
      <h4 className="text-sm font-medium">Budget warnings (warn → escalate → final)</h4>
      <p className="mt-1 text-xs text-muted-foreground">
        Each dimension warns before its limit, escalating to a hard abort at 100%. Set the
        three thresholds as fractions of the limit (e.g. 0.5 = 50%). Messages are injected
        into the session at each stage; blank = built-in demanding copy.
      </p>
      {([
        ["tokens", "Token warnings"],
        ["costUsd", "Cost warnings"],
        ["toolCallCount", "Tool-call warnings"],
        ["wallClockSeconds", "Time warnings"],
      ] as const).map(([dim, label]) => (
        <div key={dim} className="mt-2 space-y-2">
          <label className="mb-0.5 block text-xs font-medium text-muted-foreground">{label}</label>
          <div className="grid gap-3 sm:grid-cols-3">
            {(["warn", "escalate", "final"] as const).map((tier, idx) => (
              <div key={tier}>
                <label className="mb-0.5 block text-xs text-muted-foreground capitalize">{tier} threshold</label>
                <Input
                  type="number"
                  step="0.01"
                  min="0"
                  max="1"
                  value={value[dim].fracs[idx]}
                  onChange={(e) => setFrac(dim, idx, e.target.value)}
                  placeholder={["0.5", "0.75", "0.9"][idx]}
                />
              </div>
            ))}
          </div>
          {(["warn", "escalate", "final"] as const).map((tier, idx) => (
            <div key={tier}>
              <label className="mb-0.5 block text-xs text-muted-foreground capitalize">{tier} message</label>
              <Input
                type="text"
                value={value[dim].msgs[idx]}
                onChange={(e) => setMsg(dim, idx, e.target.value)}
                placeholder={`Message sent at the ${tier} stage`}
              />
            </div>
          ))}
        </div>
      ))}
    </div>
  );
}

// ─── Compaction policy (per budget-ladder tier) ────────────────────────────
//
// Each budget-ladder tier (warn / escalate / final) can ALSO trigger a context
// compact, or only inject its warning message. Compaction is lossy — it
// collapses the working detail and forces the worker to re-read/re-derive,
// which is itself more tool calls and more re-sent context. So it is an
// explicit operator choice per tier, not a hidden side effect of crossing a
// spend threshold. Reads/writes the budget JSON `compact_tiers` array.

function CompactTiersEditor({
  value,
  onChange,
}: {
  value: CompactTiers;
  onChange: (v: CompactTiers) => void;
}) {
  const setTier = (idx: number, v: boolean) => {
    const next: CompactTiers = [...value];
    next[idx] = v;
    onChange(next);
  };
  const tiers: [string, string, string][] = [
    [
      "warn",
      "Warn",
      "Compact the session when the worker first crosses a warning tier (~50% of a limit). Off by default — the earliest stage is the most disruptive to interrupt, and the worker can still correct course without a destructive collapse.",
    ],
    [
      "escalate",
      "Escalate",
      "Compact when the worker reaches the escalate tier (~75% of a limit). Off by default — warns the worker to tighten up without interrupting in-flight work.",
    ],
    [
      "final",
      "Final",
      "Compact at the final warning (~90% of a limit), just before the hard abort. On by default so re-sent context is as small as possible right before the stop.",
    ],
  ];
  return (
    <div className="mt-4 border-t pt-4">
      <h4 className="text-sm font-medium">Compaction policy (per warning tier)</h4>
      <p className="mt-1 text-xs text-muted-foreground">
        Choose which warning tiers also collapse the session. Compaction is lossy
        and interrupts the worker mid-flight, so it is off at the earliest tier by
        default and on only once the worker is genuinely deep in budget. Turning
        all three off leaves the turn-count hygiene gate + the hard abort as the
        only context-management mechanisms.
      </p>
      <div className="mt-3 space-y-2">
        {tiers.map(([key, label, desc], idx) => (
          <label key={key} className="flex items-start gap-3">
            <input
              type="checkbox"
              checked={value[idx]}
              onChange={(e) => setTier(idx, e.target.checked)}
              className="mt-1 h-4 w-4 shrink-0 rounded border-input accent-primary"
            />
            <span>
              <span className="text-sm font-medium">{label}</span>
              <span className="block text-xs text-muted-foreground">{desc}</span>
            </span>
          </label>
        ))}
      </div>
    </div>
  );
}

// ─── Backup directory browser (server-side filesystem tree) ───────


function SecretsTab() {
  const [secrets, setSecrets] = React.useState<TenantSecret[]>([]);
  const [name, setName] = React.useState("");
  const [value, setValue] = React.useState("");
  const [desc, setDesc] = React.useState("");
  const [msg, setMsg] = React.useState<string | null>(null);
  const [loading, setLoading] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const { secretsClient } = await import("@/api/clients");
      const res = await secretsClient.listSecrets({});
      setSecrets(res.secrets || []);
    } catch (e) { setMsg(e instanceof Error ? e.message : String(e)) } finally { setLoading(false) }
  }, []);
  React.useEffect(() => { load() }, [load]);

  const create = async () => {
    setMsg(null);
    try {
      const { secretsClient } = await import("@/api/clients");
      await secretsClient.createSecret({ name, value, description: desc });
      setName(""); setValue(""); setDesc(""); load(); setMsg("Secret created.");
    } catch (e) { setMsg(e instanceof Error ? e.message : String(e)) }
  };
  const del = async (id: string) => {
    if (!confirm("Delete secret?")) return;
    const { secretsClient } = await import("@/api/clients");
    await secretsClient.deleteSecret({ id });
    load();
  };
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader><CardTitle>Secrets</CardTitle><CardDescription>Tenant-scoped encrypted secrets (e.g. TAVILY_API_KEY). Values are encrypted at rest (AES-256-GCM) and injected as container env at dispatch. Never stored in plaintext.</CardDescription></CardHeader>
        <CardContent className="space-y-4">
          <div className="grid gap-2 sm:grid-cols-3">
            <Input placeholder="NAME (e.g. TAVILY_API_KEY)" value={name} onChange={(e)=>setName(e.target.value.toUpperCase())} />
            <Input placeholder="value" type="password" value={value} onChange={(e)=>setValue(e.target.value)} />
            <Input placeholder="description" value={desc} onChange={(e)=>setDesc(e.target.value)} />
          </div>
          <Button onClick={create} disabled={!name||!value}>Create secret</Button>
          {msg && <p className="text-sm text-muted-foreground">{msg}</p>}
          {loading ? <p className="text-sm">Loading…</p> : (
            <table className="w-full text-sm"><thead><tr className="text-muted-foreground text-left"><th>Name</th><th>Description</th><th></th></tr></thead><tbody>{secrets.map((s)=>(<tr key={s.id} className="border-t"><td className="font-mono py-2">{s.name}</td><td>{s.description}</td><td><Button variant="outline" size="sm" onClick={()=>del(s.id)}>Delete</Button></td></tr>))}</tbody></table>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

interface BackupDirBrowserProps {
  path: string;
  onSelect: (path: string) => void;
  onNavigate: (path: string) => void;
}

function BackupDirBrowser({ path, onSelect, onNavigate }: BackupDirBrowserProps) {
  const { data, isLoading, error } = useListDirPath(path);

  const dirs = (data?.entries ?? []).filter((e) => e.isDir);
  const files = (data?.entries ?? []).filter((e) => !e.isDir);

  const parentOf = (p: string) => {
    const parts = p.split("/").filter(Boolean);
    if (parts.length === 0) return "~";
    if (p.startsWith("~")) {
      const rel = parts.slice(1, -1).join("/");
      return rel ? `~/${rel}` : "~";
    }
    if (p.startsWith("/")) {
      const parent = "/" + parts.slice(0, -1).join("/");
      return parent === "" ? "/" : parent;
    }
    return parts.slice(0, -1).join("/") || "~";
  };

  return (
    <div className="rounded-md border">
      <div
        className="flex items-center gap-2 border-b px-3 py-2 text-sm hover:bg-muted/40 cursor-pointer"
        onClick={() => onNavigate(parentOf(path))}
      >
        <ArrowUp aria-hidden="true" className="h-4 w-4 text-muted-foreground" />
        <span className="truncate text-xs text-muted-foreground">..</span>
        <span className="ml-auto truncate font-mono text-xs text-muted-foreground">{path}</span>
      </div>

      {isLoading && (
        <div className="flex items-center gap-2 px-3 py-4 text-sm text-muted-foreground">
          <Loader2 aria-hidden="true" className="h-4 w-4 animate-spin" />
          Loading…
        </div>
      )}

      {error && (
        <p className="px-3 py-4 text-sm text-destructive">Error: {String(error)}</p>
      )}

      {!isLoading && !error && dirs.length === 0 && files.length === 0 && (
        <p className="px-3 py-4 text-sm text-muted-foreground">Empty directory</p>
      )}

      {dirs.map((entry) => (
        <div
          key={entry.path}
          className="flex items-center gap-2 border-b px-3 py-2 text-sm hover:bg-muted/40 cursor-pointer last:border-0"
        >
          <Folder aria-hidden="true" className="h-4 w-4 text-amber-700 dark:text-amber-500 shrink-0" />
          <span
            className="flex-1 truncate"
            onClick={() => onNavigate(entry.path)}
          >
            {entry.name}/
          </span>
          <Button
            variant="outline"
            size="sm"
            className="text-xs h-7 shrink-0"
            onClick={() => onSelect(entry.path)}
          >
            Use this folder
          </Button>
        </div>
      ))}

      {files.length > 0 && (
        <p className="px-3 py-1 text-xs text-muted-foreground">
          {files.length} file{files.length !== 1 ? "s" : ""} (select a folder)
        </p>
      )}
    </div>
  );
}
