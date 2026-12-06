package db

import (
	"context"
	"fmt"
	"time"

	"github.com/beardedparrott/orchicon/internal/antigravity/authmethod"
	"github.com/jackc/pgx/v5"
)

// TenantSettingsRow is the in-memory representation of a tenant_settings row.
type TenantSettingsRow struct {
	TenantID                string
	DefaultWorkerModel      string
	DefaultAskOrchiconModel string
	// Stall thresholds.
	StallNoProgressWindowSeconds     *int64
	StallNoFileDiffWindowSeconds     *int64
	StallTextLoopWindowSeconds       *int64
	StallRepetitionCount             *int32
	StallRepetitionWindowSeconds     *int64
	StallNudgeMax                    *int32
	StallNudgeReplyWindowSeconds     *int64
	StallNudgeCooldownSeconds        *int64
	StallToolHangSeconds             *int64
	// MaxToolOutputBytes is the per-tool-result cap (bytes); nil = unset.
	MaxToolOutputBytes *int64
	// ContextEditingKeepToolCalls is how many of the newest tool results stay verbatim before older
	// ones are stubbed; nil = unset (disabled).
	ContextEditingKeepToolCalls *int32
	// Context-editing batching (typed columns, like keep_tool_calls, so a saved value reads back):
	// trigger_tokens / clear_at_least_tokens nil = unset; exclude_tools is a jsonb array of tool names,
	// nil = unset (the memory tools), [] = exclude nothing.
	ContextEditingTriggerTokens      *int64
	ContextEditingClearAtLeastTokens *int64
	ContextEditingExcludeTools       []byte
	DefaultBudgetOverrides           []byte       // jsonb: default budget JSON transport (see BudgetLadder for the typed source of truth); a worker's budget_overrides overrides these
	Budget                           BudgetLadder // typed budget ladder + gates (authoritative; the jsonb BudgetLadder... is the wire transport)
	ExecutionReapGraceSeconds        int64        // liveness reaper: min age before an execution is reaping-eligible
	ExecutionReapConsecutiveFailures int32        // liveness reaper: consecutive not-alive probes before reaping
	BackupSchedule                   string       // cron expression; empty = disabled
	BackupRetentionDays              int32        // 0 = keep all
	BackupDirectory                  string       // empty = default
	LogDirectory                     string       // serve log dir; empty = env/code default
	LogMaxSizeMB                     int64        // max log file size before rotation (MB); 0 = default
	LogRollIntervalHours             int64        // time-based roll interval (hours); 0 = default
	LogRetentionDays                 int32        // days rotated logs are kept; 0 = default
	// Execution-history retention (scheduled prune + vacuum). Default enabled for new tenants
	// (keeps the newest 150 executions + plain VACUUM).
	ExecutionRetentionEnabled        bool   // true = a scheduled pass prunes old executions
	ExecutionRetentionKeep           *int64 // newest N to keep; nil = built-in default (150)
	ExecutionRetentionVacuum         bool   // run VACUUM after a prune that removed rows
	ExecutionRetentionTimeoutSeconds int32  // wall-clock budget for one pass
	OutboxRetentionDays              int32  // published-outbox retention; 0 = env/code default
	// Antigravity (agy) adapter: how the ACP server authenticates, and whether Google may
	// receive usage telemetry. The JSON tags are part of the MCP `get_settings` surface: that
	// tool marshals this struct DIRECTLY, so these keys are the literal names an operator sees.
	AntigravityAuthMethod         string `json:"antigravity_auth_method"`     // one of authmethod.Methods(); "" = unchanged on update
	AntigravityShareTelemetry     bool   `json:"antigravity_share_telemetry"` // false = pass --disable-telemetry
	// Ask Orchicon stall windows; nil = blank = built-in default, 0 = disabled.
	StallAskNoToolWindowSeconds *int64 `json:"stall_ask_no_tool_window_seconds"`
	StallAskToolWedgeSeconds    *int64 `json:"stall_ask_tool_wedge_seconds"`
	LogMaxFiles                   int32  // max rotated log files kept; 0 = default
	MaxConcurrentRuns             int    // tenant-wide cap on concurrently running executions; 0 = no cap
	MaxConcurrentRunsSet          bool   // true when the update explicitly sets max_concurrent_runs (0 is meaningful)
	SessionAccessTokenTtlSeconds  int64  // access-token TTL in seconds; 0 = leave unchanged on update
	SessionRefreshTokenTtlSeconds int64  // refresh-token TTL in seconds; 0 = leave unchanged on update
	// ContextCompactionEnabled / ContextCompactionPressureFrac / ContextRecentTurns / MemoryEnabled /
	// MemoryDigestEntries are the typed compaction + memory policy columns (migration 20260916000000.
	ContextCompactionEnabled      bool
	ContextCompactionPressureFrac float64
	ContextRecentTurns            int
	MemoryEnabled                 bool
	MemoryDigestEntries           int
	CreatedAt                     time.Time
	UpdatedAt                     time.Time
}

// GetTenantSettings returns the current settings for a tenant. If no row
// exists, it is created with default (zero) values and returned.
func GetTenantSettings(ctx context.Context, tx pgx.Tx, tenantID string) (TenantSettingsRow, error) {
	const q = `SELECT tenant_id, default_worker_model, default_ask_orchicon_model,
		stall_no_progress_window_seconds, stall_no_file_diff_window_seconds,
		stall_text_loop_window_seconds, stall_repetition_count,
		stall_repetition_window_seconds, stall_nudge_max,
		stall_nudge_reply_window_seconds, stall_nudge_cooldown_seconds,
		default_budget_overrides,
		budget_tokens, budget_cost_usd, budget_tool_call_count,
		budget_wall_clock_seconds, budget_compact_max_turns,
		budget_warn_frac_tokens, budget_escalate_frac_tokens, budget_final_frac_tokens,
		budget_warn_frac_cost_usd, budget_escalate_frac_cost_usd, budget_final_frac_cost_usd,
		budget_warn_frac_tool_call_count, budget_escalate_frac_tool_call_count, budget_final_frac_tool_call_count,
		budget_warn_frac_wall_clock_seconds, budget_escalate_frac_wall_clock_seconds, budget_final_frac_wall_clock_seconds,
		budget_warn_msg_tokens, budget_escalate_msg_tokens, budget_final_msg_tokens,
		budget_warn_msg_cost_usd, budget_escalate_msg_cost_usd, budget_final_msg_cost_usd,
		budget_warn_msg_tool_call_count, budget_escalate_msg_tool_call_count, budget_final_msg_tool_call_count,
		budget_warn_msg_wall_clock_seconds, budget_escalate_msg_wall_clock_seconds, budget_final_msg_wall_clock_seconds,
		budget_compact_warn_tier, budget_compact_escalate_tier, budget_compact_final_tier,
		execution_reap_grace_seconds, execution_reap_consecutive_failures,
		COALESCE(backup_schedule, ''), COALESCE(backup_retention_days, 0), COALESCE(backup_directory, ''),
		COALESCE(log_directory, ''), COALESCE(log_max_size_mb, 0), COALESCE(log_roll_interval_hours, 0),
		COALESCE(log_retention_days, 0), COALESCE(log_max_files, 0),
		max_concurrent_runs,
		session_access_token_ttl_seconds, session_refresh_token_ttl_seconds,
		stall_tool_hang_seconds, max_tool_output_bytes, context_editing_keep_tool_calls,
		context_compaction_enabled, context_compaction_pressure_frac,
		context_recent_turns, memory_enabled, memory_digest_entries,
		execution_retention_enabled, execution_retention_keep,
		execution_retention_vacuum, execution_retention_timeout_seconds,
		outbox_retention_days,
		antigravity_auth_method, antigravity_share_telemetry,
		stall_ask_no_tool_window_seconds, stall_ask_tool_wedge_seconds,
		context_editing_trigger_tokens, context_editing_clear_at_least_tokens, context_editing_exclude_tools,
		created_at, updated_at
		FROM tenant_settings WHERE tenant_id = $1`
	row, err := tx.Query(ctx, q, tenantID)
	if err != nil {
		return TenantSettingsRow{}, fmt.Errorf("db: get tenant settings: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanTenantSettings(row)
	}
	// No row exists — create defaults.
	const insertQ = `INSERT INTO tenant_settings (tenant_id) VALUES ($1)
		ON CONFLICT (tenant_id) DO NOTHING RETURNING
		tenant_id, default_worker_model, default_ask_orchicon_model,
		stall_no_progress_window_seconds, stall_no_file_diff_window_seconds,
		stall_text_loop_window_seconds, stall_repetition_count,
		stall_repetition_window_seconds, stall_nudge_max,
		stall_nudge_reply_window_seconds, stall_nudge_cooldown_seconds,
		default_budget_overrides,
		budget_tokens, budget_cost_usd, budget_tool_call_count,
		budget_wall_clock_seconds, budget_compact_max_turns,
		budget_warn_frac_tokens, budget_escalate_frac_tokens, budget_final_frac_tokens,
		budget_warn_frac_cost_usd, budget_escalate_frac_cost_usd, budget_final_frac_cost_usd,
		budget_warn_frac_tool_call_count, budget_escalate_frac_tool_call_count, budget_final_frac_tool_call_count,
		budget_warn_frac_wall_clock_seconds, budget_escalate_frac_wall_clock_seconds, budget_final_frac_wall_clock_seconds,
		budget_warn_msg_tokens, budget_escalate_msg_tokens, budget_final_msg_tokens,
		budget_warn_msg_cost_usd, budget_escalate_msg_cost_usd, budget_final_msg_cost_usd,
		budget_warn_msg_tool_call_count, budget_escalate_msg_tool_call_count, budget_final_msg_tool_call_count,
		budget_warn_msg_wall_clock_seconds, budget_escalate_msg_wall_clock_seconds, budget_final_msg_wall_clock_seconds,
		budget_compact_warn_tier, budget_compact_escalate_tier, budget_compact_final_tier,
		execution_reap_grace_seconds, execution_reap_consecutive_failures,
		COALESCE(backup_schedule, ''), COALESCE(backup_retention_days, 0), COALESCE(backup_directory, ''),
		COALESCE(log_directory, ''), COALESCE(log_max_size_mb, 0), COALESCE(log_roll_interval_hours, 0),
		COALESCE(log_retention_days, 0), COALESCE(log_max_files, 0),
		max_concurrent_runs,
		session_access_token_ttl_seconds, session_refresh_token_ttl_seconds,
		stall_tool_hang_seconds, max_tool_output_bytes, context_editing_keep_tool_calls,
		context_compaction_enabled, context_compaction_pressure_frac,
		context_recent_turns, memory_enabled, memory_digest_entries,
		execution_retention_enabled, execution_retention_keep,
		execution_retention_vacuum, execution_retention_timeout_seconds,
		outbox_retention_days,
		antigravity_auth_method, antigravity_share_telemetry,
		stall_ask_no_tool_window_seconds, stall_ask_tool_wedge_seconds,
		context_editing_trigger_tokens, context_editing_clear_at_least_tokens, context_editing_exclude_tools,
		created_at, updated_at`
	ins, err := tx.Query(ctx, insertQ, tenantID)
	if err != nil {
		return TenantSettingsRow{}, fmt.Errorf("db: create tenant settings: %w", err)
	}
	defer ins.Close()
	if ins.Next() {
		return scanTenantSettings(ins)
	}
	// Race: another goroutine created the row. Re-read.
	return GetTenantSettings(ctx, tx, tenantID)
}

// UpdateTenantSettings upserts the tenant settings row with the provided values.
func UpdateTenantSettings(ctx context.Context, tx pgx.Tx, tenantID string, in TenantSettingsRow) (TenantSettingsRow, error) {
	// A bad auth method must not surface as a raw CHECK-constraint driver error: name the allowed
	// values instead. "" is legal here — the SET clause reads it as "leave unchanged" and a fresh
	// INSERT defaults it.
	if err := authmethod.Validate(in.AntigravityAuthMethod); err != nil {
		return TenantSettingsRow{}, fmt.Errorf("db: update tenant settings: %w", err)
	}
	// The INSERT branch supplies a value for default_budget_overrides, which is jsonb NOT NULL.
	if len(in.DefaultBudgetOverrides) == 0 {
		in.DefaultBudgetOverrides = []byte("{}")
	}
	// The typed budget columns are written unconditionally on the ON CONFLICT DO UPDATE branch below,
	// unlike every other field which is CASE-guarded to preserve the existing value.
	if budgetIsZero(in.Budget) {
		if cur, err := GetTenantSettings(ctx, tx, tenantID); err == nil {
			in.Budget = cur.Budget
		}
	}
	// Same guard for the compaction/memory policy columns: an all-zero policy struct means the caller
	// did not intend to change the policy (an explicit "disable" is never all-zero.
	if !in.policyIsSet() {
		if cur, err := GetTenantSettings(ctx, tx, tenantID); err == nil {
			in.ContextCompactionEnabled = cur.ContextCompactionEnabled
			in.ContextCompactionPressureFrac = cur.ContextCompactionPressureFrac
			in.ContextRecentTurns = cur.ContextRecentTurns
			in.MemoryEnabled = cur.MemoryEnabled
			in.MemoryDigestEntries = cur.MemoryDigestEntries
		}
	}
	// The nine stall threshold columns are ASSIGNED in the SET clause below, not CASE-guarded like
	// every other column: blank (NULL) means "use the built-in default".
	const q = `INSERT INTO tenant_settings (
		tenant_id, default_worker_model, default_ask_orchicon_model,
		stall_no_progress_window_seconds, stall_no_file_diff_window_seconds,
		stall_text_loop_window_seconds, stall_repetition_count,
		stall_repetition_window_seconds, stall_nudge_max,
		stall_nudge_reply_window_seconds, stall_nudge_cooldown_seconds,
		default_budget_overrides,
		execution_reap_grace_seconds, execution_reap_consecutive_failures,
		backup_schedule, backup_retention_days, backup_directory,
		log_directory, log_max_size_mb, log_roll_interval_hours,
		log_retention_days, log_max_files, max_concurrent_runs,
		session_access_token_ttl_seconds, session_refresh_token_ttl_seconds,
		budget_tokens, budget_cost_usd, budget_tool_call_count,
		budget_wall_clock_seconds, budget_compact_max_turns,
		budget_warn_frac_tokens, budget_escalate_frac_tokens, budget_final_frac_tokens,
		budget_warn_frac_cost_usd, budget_escalate_frac_cost_usd, budget_final_frac_cost_usd,
		budget_warn_frac_tool_call_count, budget_escalate_frac_tool_call_count, budget_final_frac_tool_call_count,
		budget_warn_frac_wall_clock_seconds, budget_escalate_frac_wall_clock_seconds, budget_final_frac_wall_clock_seconds,
		budget_warn_msg_tokens, budget_escalate_msg_tokens, budget_final_msg_tokens,
		budget_warn_msg_cost_usd, budget_escalate_msg_cost_usd, budget_final_msg_cost_usd,
		budget_warn_msg_tool_call_count, budget_escalate_msg_tool_call_count, budget_final_msg_tool_call_count,
		budget_warn_msg_wall_clock_seconds, budget_escalate_msg_wall_clock_seconds, budget_final_msg_wall_clock_seconds,
		budget_compact_warn_tier, budget_compact_escalate_tier, budget_compact_final_tier,
		stall_tool_hang_seconds,
		context_compaction_enabled, context_compaction_pressure_frac,
		context_recent_turns, memory_enabled, memory_digest_entries,
		execution_retention_enabled, execution_retention_keep,
		execution_retention_vacuum, execution_retention_timeout_seconds,
		outbox_retention_days,
		antigravity_auth_method, antigravity_share_telemetry,
		-- POSITION MATTERS: these pair with $72/$73 at the END of the VALUES list. Putting the
		-- columns mid-list while their placeholders stayed at the end shifted every value after
		-- them by two, which surfaced as a type error on execution_retention_timeout_seconds.
		max_tool_output_bytes, context_editing_keep_tool_calls,
		stall_ask_no_tool_window_seconds, stall_ask_tool_wedge_seconds,
		context_editing_trigger_tokens, context_editing_clear_at_least_tokens, context_editing_exclude_tools,
		updated_at
	) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40, $41, $42, $43, $44, $45, $46, $47, $48, $49, $50, $51, $52, $53, $54, $55, $56, $57, $58, $59, $60, $61, $62, $63, $64, $65, $66, $67, $68, $69, COALESCE(NULLIF($70, ''), 'oauth-personal'), $71, $72, $73, $74::bigint, $75::bigint, $76::bigint, $77::bigint, $78::jsonb, now())
	ON CONFLICT (tenant_id) DO UPDATE SET
		default_worker_model = CASE WHEN $2 <> '' THEN $2 ELSE tenant_settings.default_worker_model END,
		default_ask_orchicon_model = CASE WHEN $3 <> '' THEN $3 ELSE tenant_settings.default_ask_orchicon_model END,
		stall_no_progress_window_seconds = $4::bigint,
		stall_no_file_diff_window_seconds = $5::bigint,
		stall_text_loop_window_seconds = $6::bigint,
		stall_repetition_count = $7::integer,
		stall_repetition_window_seconds = $8::bigint,
		stall_nudge_max = $9::integer,
		stall_nudge_reply_window_seconds = $10::bigint,
		stall_nudge_cooldown_seconds = $11::bigint,
		default_budget_overrides = CASE WHEN $12 <> '{}'::jsonb THEN $12 ELSE tenant_settings.default_budget_overrides END,
		execution_reap_grace_seconds = CASE WHEN $13 <> 0 THEN $13 ELSE tenant_settings.execution_reap_grace_seconds END,
		execution_reap_consecutive_failures = CASE WHEN $14 <> 0 THEN $14 ELSE tenant_settings.execution_reap_consecutive_failures END,
		backup_schedule = CASE WHEN $15 <> '' THEN $15 ELSE tenant_settings.backup_schedule END,
		backup_retention_days = CASE WHEN $16 <> 0 THEN $16 ELSE tenant_settings.backup_retention_days END,
		backup_directory = CASE WHEN $17 <> '' THEN $17 ELSE tenant_settings.backup_directory END,
		log_directory = CASE WHEN $18 <> '' THEN $18 ELSE tenant_settings.log_directory END,
		log_max_size_mb = CASE WHEN $19 <> 0 THEN $19 ELSE tenant_settings.log_max_size_mb END,
		log_roll_interval_hours = CASE WHEN $20 <> 0 THEN $20 ELSE tenant_settings.log_roll_interval_hours END,
		log_retention_days = CASE WHEN $21 <> 0 THEN $21 ELSE tenant_settings.log_retention_days END,
		log_max_files = CASE WHEN $22 <> 0 THEN $22 ELSE tenant_settings.log_max_files END,
		max_concurrent_runs = CASE WHEN $24 THEN $23 ELSE tenant_settings.max_concurrent_runs END,
		session_access_token_ttl_seconds = CASE WHEN $25 <> 0 THEN $25 ELSE tenant_settings.session_access_token_ttl_seconds END,
		session_refresh_token_ttl_seconds = CASE WHEN $26 <> 0 THEN $26 ELSE tenant_settings.session_refresh_token_ttl_seconds END,
		budget_tokens = $27,
		budget_cost_usd = $28,
		budget_tool_call_count = $29,
		budget_wall_clock_seconds = $30,
		budget_compact_max_turns = $31,
		budget_warn_frac_tokens = $32,
		budget_escalate_frac_tokens = $33,
		budget_final_frac_tokens = $34,
		budget_warn_frac_cost_usd = $35,
		budget_escalate_frac_cost_usd = $36,
		budget_final_frac_cost_usd = $37,
		budget_warn_frac_tool_call_count = $38,
		budget_escalate_frac_tool_call_count = $39,
		budget_final_frac_tool_call_count = $40,
		budget_warn_frac_wall_clock_seconds = $41,
		budget_escalate_frac_wall_clock_seconds = $42,
		budget_final_frac_wall_clock_seconds = $43,
		budget_warn_msg_tokens = $44,
		budget_escalate_msg_tokens = $45,
		budget_final_msg_tokens = $46,
		budget_warn_msg_cost_usd = $47,
		budget_escalate_msg_cost_usd = $48,
		budget_final_msg_cost_usd = $49,
		budget_warn_msg_tool_call_count = $50,
		budget_escalate_msg_tool_call_count = $51,
		budget_final_msg_tool_call_count = $52,
		budget_warn_msg_wall_clock_seconds = $53,
		budget_escalate_msg_wall_clock_seconds = $54,
		budget_final_msg_wall_clock_seconds = $55,
		budget_compact_warn_tier = $56,
		budget_compact_escalate_tier = $57,
		budget_compact_final_tier = $58,
		stall_tool_hang_seconds = $59::bigint,
		-- NULL = unset (fall back to env / built-in default); 0 is an explicit operator value.
		max_tool_output_bytes = $72::bigint,
		context_editing_keep_tool_calls = $73::integer,
		context_compaction_enabled = $60,
		context_compaction_pressure_frac = $61,
		context_recent_turns = $62,
		memory_enabled = $63,
		memory_digest_entries = $64,
		execution_retention_enabled = $65,
		execution_retention_keep = $66,
		execution_retention_vacuum = $67,
		execution_retention_timeout_seconds = $68,
		outbox_retention_days = $69,
		-- '' = "leave unchanged" (an old client, or the MCP tool with the key omitted). A fresh
		-- INSERT has no row to inherit, so the VALUES expression above defaults it instead.
		antigravity_auth_method = CASE WHEN $70 <> '' THEN $70 ELSE tenant_settings.antigravity_auth_method END,
		antigravity_share_telemetry = $71,
		stall_ask_no_tool_window_seconds = $74::bigint,
		stall_ask_tool_wedge_seconds = $75::bigint,
		context_editing_trigger_tokens = $76::bigint,
		context_editing_clear_at_least_tokens = $77::bigint,
		context_editing_exclude_tools = $78::jsonb,
		updated_at = now()
	RETURNING tenant_id, default_worker_model, default_ask_orchicon_model,
		stall_no_progress_window_seconds, stall_no_file_diff_window_seconds,
		stall_text_loop_window_seconds, stall_repetition_count,
		stall_repetition_window_seconds, stall_nudge_max,
		stall_nudge_reply_window_seconds, stall_nudge_cooldown_seconds,
		default_budget_overrides,
		budget_tokens, budget_cost_usd, budget_tool_call_count,
		budget_wall_clock_seconds, budget_compact_max_turns,
		budget_warn_frac_tokens, budget_escalate_frac_tokens, budget_final_frac_tokens,
		budget_warn_frac_cost_usd, budget_escalate_frac_cost_usd, budget_final_frac_cost_usd,
		budget_warn_frac_tool_call_count, budget_escalate_frac_tool_call_count, budget_final_frac_tool_call_count,
		budget_warn_frac_wall_clock_seconds, budget_escalate_frac_wall_clock_seconds, budget_final_frac_wall_clock_seconds,
		budget_warn_msg_tokens, budget_escalate_msg_tokens, budget_final_msg_tokens,
		budget_warn_msg_cost_usd, budget_escalate_msg_cost_usd, budget_final_msg_cost_usd,
		budget_warn_msg_tool_call_count, budget_escalate_msg_tool_call_count, budget_final_msg_tool_call_count,
		budget_warn_msg_wall_clock_seconds, budget_escalate_msg_wall_clock_seconds, budget_final_msg_wall_clock_seconds,
		budget_compact_warn_tier, budget_compact_escalate_tier, budget_compact_final_tier,
		execution_reap_grace_seconds, execution_reap_consecutive_failures,
		COALESCE(backup_schedule, ''), COALESCE(backup_retention_days, 0), COALESCE(backup_directory, ''),
		COALESCE(log_directory, ''), COALESCE(log_max_size_mb, 0), COALESCE(log_roll_interval_hours, 0),
		COALESCE(log_retention_days, 0), COALESCE(log_max_files, 0),
		max_concurrent_runs,
		session_access_token_ttl_seconds, session_refresh_token_ttl_seconds,
		stall_tool_hang_seconds, max_tool_output_bytes, context_editing_keep_tool_calls,
		context_compaction_enabled, context_compaction_pressure_frac,
		context_recent_turns, memory_enabled, memory_digest_entries,
		execution_retention_enabled, execution_retention_keep,
		execution_retention_vacuum, execution_retention_timeout_seconds,
		outbox_retention_days,
		antigravity_auth_method, antigravity_share_telemetry,
		stall_ask_no_tool_window_seconds, stall_ask_tool_wedge_seconds,
		context_editing_trigger_tokens, context_editing_clear_at_least_tokens, context_editing_exclude_tools,
		created_at, updated_at`
	row, err := tx.Query(ctx, q,
		tenantID, in.DefaultWorkerModel, in.DefaultAskOrchiconModel,
		in.StallNoProgressWindowSeconds, in.StallNoFileDiffWindowSeconds,
		in.StallTextLoopWindowSeconds, in.StallRepetitionCount,
		in.StallRepetitionWindowSeconds, in.StallNudgeMax,
		in.StallNudgeReplyWindowSeconds, in.StallNudgeCooldownSeconds,
		in.DefaultBudgetOverrides,
		in.ExecutionReapGraceSeconds, in.ExecutionReapConsecutiveFailures,
		in.BackupSchedule, in.BackupRetentionDays, in.BackupDirectory,
		in.LogDirectory, in.LogMaxSizeMB, in.LogRollIntervalHours,
		in.LogRetentionDays, in.LogMaxFiles, in.MaxConcurrentRuns,
		in.MaxConcurrentRunsSet,
		in.SessionAccessTokenTtlSeconds, in.SessionRefreshTokenTtlSeconds,
		in.Budget.Tokens, in.Budget.CostUSD, in.Budget.ToolCallCount,
		in.Budget.WallClockSecs, in.Budget.CompactMaxTurns,
		in.Budget.WarnFracTokens, in.Budget.EscFracTokens, in.Budget.FinalFracTokens,
		in.Budget.WarnFracCostUSD, in.Budget.EscFracCostUSD, in.Budget.FinalFracCostUSD,
		in.Budget.WarnFracTools, in.Budget.EscFracTools, in.Budget.FinalFracTools,
		in.Budget.WarnFracTime, in.Budget.EscFracTime, in.Budget.FinalFracTime,
		in.Budget.WarnMsgTokens, in.Budget.EscMsgTokens, in.Budget.FinalMsgTokens,
		in.Budget.WarnMsgCostUSD, in.Budget.EscMsgCostUSD, in.Budget.FinalMsgCostUSD,
		in.Budget.WarnMsgTools, in.Budget.EscMsgTools, in.Budget.FinalMsgTools,
		in.Budget.WarnMsgTime, in.Budget.EscMsgTime, in.Budget.FinalMsgTime,
		in.Budget.CompactWarnTier, in.Budget.CompactEscalTier, in.Budget.CompactFinalTier,
		in.StallToolHangSeconds,
		in.ContextCompactionEnabled, in.ContextCompactionPressureFrac,
		in.ContextRecentTurns, in.MemoryEnabled, in.MemoryDigestEntries,
		in.ExecutionRetentionEnabled, in.ExecutionRetentionKeep,
		in.ExecutionRetentionVacuum, in.ExecutionRetentionTimeoutSeconds,
		in.OutboxRetentionDays,
		in.AntigravityAuthMethod, in.AntigravityShareTelemetry,
		in.MaxToolOutputBytes, in.ContextEditingKeepToolCalls,
		in.StallAskNoToolWindowSeconds, in.StallAskToolWedgeSeconds,
		in.ContextEditingTriggerTokens, in.ContextEditingClearAtLeastTokens, in.ContextEditingExcludeTools,
	)
	if err != nil {
		return TenantSettingsRow{}, fmt.Errorf("db: update tenant settings: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanTenantSettings(row)
	}
	return TenantSettingsRow{}, fmt.Errorf("db: update tenant settings: no row returned")
}

// DeleteTenantSettings removes a tenant's settings row.
func DeleteTenantSettings(ctx context.Context, tx pgx.Tx, tenantID string) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM tenant_settings WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return 0, fmt.Errorf("db: delete tenant settings: %w", err)
	}
	return tag.RowsAffected(), nil
}

func scanTenantSettings(row pgx.Rows) (TenantSettingsRow, error) {
	var r TenantSettingsRow
	if err := row.Scan(
		&r.TenantID, &r.DefaultWorkerModel, &r.DefaultAskOrchiconModel,
		&r.StallNoProgressWindowSeconds, &r.StallNoFileDiffWindowSeconds,
		&r.StallTextLoopWindowSeconds, &r.StallRepetitionCount,
		&r.StallRepetitionWindowSeconds, &r.StallNudgeMax,
		&r.StallNudgeReplyWindowSeconds, &r.StallNudgeCooldownSeconds,
		&r.DefaultBudgetOverrides,
		&r.Budget.Tokens, &r.Budget.CostUSD, &r.Budget.ToolCallCount,
		&r.Budget.WallClockSecs, &r.Budget.CompactMaxTurns,
		&r.Budget.WarnFracTokens, &r.Budget.EscFracTokens, &r.Budget.FinalFracTokens,
		&r.Budget.WarnFracCostUSD, &r.Budget.EscFracCostUSD, &r.Budget.FinalFracCostUSD,
		&r.Budget.WarnFracTools, &r.Budget.EscFracTools, &r.Budget.FinalFracTools,
		&r.Budget.WarnFracTime, &r.Budget.EscFracTime, &r.Budget.FinalFracTime,
		&r.Budget.WarnMsgTokens, &r.Budget.EscMsgTokens, &r.Budget.FinalMsgTokens,
		&r.Budget.WarnMsgCostUSD, &r.Budget.EscMsgCostUSD, &r.Budget.FinalMsgCostUSD,
		&r.Budget.WarnMsgTools, &r.Budget.EscMsgTools, &r.Budget.FinalMsgTools,
		&r.Budget.WarnMsgTime, &r.Budget.EscMsgTime, &r.Budget.FinalMsgTime,
		&r.Budget.CompactWarnTier, &r.Budget.CompactEscalTier, &r.Budget.CompactFinalTier,
		&r.ExecutionReapGraceSeconds, &r.ExecutionReapConsecutiveFailures,
		&r.BackupSchedule, &r.BackupRetentionDays, &r.BackupDirectory,
		&r.LogDirectory, &r.LogMaxSizeMB, &r.LogRollIntervalHours,
		&r.LogRetentionDays, &r.LogMaxFiles,
		&r.MaxConcurrentRuns,
		&r.SessionAccessTokenTtlSeconds, &r.SessionRefreshTokenTtlSeconds,
		&r.StallToolHangSeconds, &r.MaxToolOutputBytes, &r.ContextEditingKeepToolCalls,
		&r.ContextCompactionEnabled, &r.ContextCompactionPressureFrac,
		&r.ContextRecentTurns, &r.MemoryEnabled, &r.MemoryDigestEntries,
		&r.ExecutionRetentionEnabled, &r.ExecutionRetentionKeep,
		&r.ExecutionRetentionVacuum, &r.ExecutionRetentionTimeoutSeconds,
		&r.OutboxRetentionDays,
		&r.AntigravityAuthMethod, &r.AntigravityShareTelemetry,
		&r.StallAskNoToolWindowSeconds, &r.StallAskToolWedgeSeconds,
		&r.ContextEditingTriggerTokens, &r.ContextEditingClearAtLeastTokens, &r.ContextEditingExcludeTools,
		&r.CreatedAt, &r.UpdatedAt,
	); err != nil {
		return TenantSettingsRow{}, fmt.Errorf("db: scan tenant settings: %w", err)
	}
	return r, nil
}

// AuditFields is the audited shape of a settings row: the map an `audit.Snapshot` records for a
// `settings.updated` entry.
func (r TenantSettingsRow) AuditFields() map[string]any {
	return map[string]any{
		"default_worker_model":       r.DefaultWorkerModel,
		"default_ask_orchicon_model": r.DefaultAskOrchiconModel,

		"session_access_token_ttl_seconds":  r.SessionAccessTokenTtlSeconds,
		"session_refresh_token_ttl_seconds": r.SessionRefreshTokenTtlSeconds,

		// The stall thresholds — every one of them, so a blanked window is visible as null.
		"stall_no_progress_window_seconds":  r.StallNoProgressWindowSeconds,
		"stall_no_file_diff_window_seconds": r.StallNoFileDiffWindowSeconds,
		"stall_text_loop_window_seconds":    r.StallTextLoopWindowSeconds,
		"stall_repetition_count":            r.StallRepetitionCount,
		"stall_repetition_window_seconds":   r.StallRepetitionWindowSeconds,
		"stall_nudge_max":                   r.StallNudgeMax,
		"stall_nudge_reply_window_seconds":  r.StallNudgeReplyWindowSeconds,
		"stall_nudge_cooldown_seconds":      r.StallNudgeCooldownSeconds,
		"stall_tool_hang_seconds":           r.StallToolHangSeconds,
		"max_tool_output_bytes":             r.MaxToolOutputBytes,
		"context_editing_keep_tool_calls":   r.ContextEditingKeepToolCalls,

		"execution_reap_grace_seconds":        r.ExecutionReapGraceSeconds,
		"execution_reap_consecutive_failures": r.ExecutionReapConsecutiveFailures,
		"max_concurrent_runs":                 r.MaxConcurrentRuns,
		"max_concurrent_runs_set":             r.MaxConcurrentRunsSet,

		"context_compaction_enabled":       r.ContextCompactionEnabled,
		"context_compaction_pressure_frac": r.ContextCompactionPressureFrac,
		"context_recent_turns":             r.ContextRecentTurns,
		"memory_enabled":                   r.MemoryEnabled,
		"memory_digest_entries":            r.MemoryDigestEntries,

		"backup_schedule":                     r.BackupSchedule,
		"backup_retention_days":               r.BackupRetentionDays,
		"backup_directory":                    r.BackupDirectory,
		"log_directory":                       r.LogDirectory,
		"log_max_size_mb":                     r.LogMaxSizeMB,
		"log_roll_interval_hours":             r.LogRollIntervalHours,
		"log_retention_days":                  r.LogRetentionDays,
		"log_max_files":                       r.LogMaxFiles,
		"execution_retention_enabled":         r.ExecutionRetentionEnabled,
		"execution_retention_keep":            r.ExecutionRetentionKeep,
		"execution_retention_vacuum":          r.ExecutionRetentionVacuum,
		"execution_retention_timeout_seconds": r.ExecutionRetentionTimeoutSeconds,
		"outbox_retention_days":               r.OutboxRetentionDays,

		"antigravity_auth_method":     r.AntigravityAuthMethod,
		"antigravity_share_telemetry": r.AntigravityShareTelemetry,
		"stall_ask_no_tool_window_seconds": r.StallAskNoToolWindowSeconds,
		"stall_ask_tool_wedge_seconds":     r.StallAskToolWedgeSeconds,

		"context_editing_trigger_tokens":        r.ContextEditingTriggerTokens,
		"context_editing_clear_at_least_tokens": r.ContextEditingClearAtLeastTokens,
		"context_editing_exclude_tools":         string(r.ContextEditingExcludeTools),
	}
}
