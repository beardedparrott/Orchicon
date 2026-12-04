import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

// THE BUG THIS PINS.
// 1. DefaultsTab.handleSave coerced every blank stall field via `parseInt(draft) || 0`, silently
//    turning untouched blank fields (meaning "use built-in default") into explicit `0` ("DISABLED")
//    every time the operator clicked Save.
// 2. The stall card copy claimed `0 = default 180s; negative = disabled`, contradicting both the
//    actual 3-state semantics (blank = default, 0 = disabled, negative = rejected) and the raised
//    600s default for tool hang.
describe("Defaults tab stall settings semantics and save payload", () => {
  const src = fs.readFileSync(path.join(__dirname, "settings.tsx"), "utf8");
  const start = src.indexOf("async function handleSave()");
  const payloadStart = src.indexOf("updateSettings.mutateAsync({", start);
  const payloadEnd = src.indexOf("});", payloadStart);
  const payload = src.slice(payloadStart, payloadEnd);

  const stallCardStart = src.indexOf("Recovery stall parameters");
  const stallCardEnd = src.indexOf("</Card>", stallCardStart);
  const stallCard = src.slice(stallCardStart, stallCardEnd);

  const allNineStallKeys = [
    ["stallNoProgressWindowSeconds", "stall_no_progress_window_seconds"],
    ["stallNoFileDiffWindowSeconds", "stall_no_file_diff_window_seconds"],
    ["stallTextLoopWindowSeconds", "stall_text_loop_window_seconds"],
    ["stallRepetitionCount", "stall_repetition_count"],
    ["stallRepetitionWindowSeconds", "stall_repetition_window_seconds"],
    ["stallNudgeMax", "stall_nudge_max"],
    ["stallNudgeReplyWindowSeconds", "stall_nudge_reply_window_seconds"],
    ["stallNudgeCooldownSeconds", "stall_nudge_cooldown_seconds"],
    ["stallToolHangSeconds", "stall_tool_hang_seconds"],
    ["stallAskNoToolWindowSeconds", "stall_ask_no_tool_window_seconds"],
    ["stallAskToolWedgeSeconds", "stall_ask_tool_wedge_seconds"],
  ] as const;

  it("never coerces blank stall fields to 0 in DefaultsTab.handleSave", () => {
    for (const [camel] of allNineStallKeys) {
      const lineRe = new RegExp(`${camel}:[^\\n]+`);
      const match = payload.match(lineRe);
      expect(match, `missing ${camel} in handleSave payload`).not.toBeNull();
      expect(match![0], `${camel} must not fall back to || 0 (which disables it)`).not.toContain("|| 0");
      expect(match![0]).toMatch(/opt(Big)?Int\(/);
    }
  });

  it("tracks clearFields for all nine stall knobs so blank resets stored values to NULL", () => {
    expect(payload).toContain("clearFields");
    const saveFn = src.slice(start, payloadEnd);
    for (const [, snake] of allNineStallKeys) {
      expect(saveFn).toContain(`"${snake}"`);
    }
  });

  it("documents updated defaults (900s tool-hang, 1500s no-diff, 15 rep, 4 nudges) and blank=default / 0=disabled semantics", () => {
    expect(stallCard).toContain('placeholder="900"');
    expect(stallCard).toContain('placeholder="1500"');
    expect(stallCard).toContain('placeholder="15"');
    expect(stallCard).toContain('placeholder="4"');
    expect(stallCard).not.toContain("180");
    expect(stallCard).not.toContain("negative = disabled");
    expect(stallCard).not.toContain("negative value (e.g. -1) to disable");
    expect(stallCard).not.toContain('Zero means "use');
  });
});
