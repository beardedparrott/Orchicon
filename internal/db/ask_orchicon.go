package db

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/beardedparrott/orchicon/internal/textutil"
)

// ConversationRow is the in-memory representation of an ask_orchicon_conversations row.
type ConversationRow struct {
	ID        string
	TenantID  string
	Title     string
	ModelRef  string
	SessionID string
	// Mode is the per-conversation persona: 'brainstorm' (default, open systems-thinking partner) —
	// brainstorm is the sole mode since 2026-08-26.
	Mode string
	// ProjectID is the project this conversation belongs to, or "" when unassigned.
	ProjectID string
	// SkillFiles is the jsonb array of absolute skill file/directory paths selected for THIS
	// CONVERSATION.
	SkillFiles []byte
	// DisabledMCPServers is the jsonb array of MCP server ids the operator switched OFF for THIS
	// conversation only. mcpsettings.Resolver.resolveConversation drops them from the conversation scope
	// and reports them in Resolution.Excluded; the server's own `enabled` column is never touched, so
	// other conversations in the project still see it. Same shape and meaning as
	// WorkItemRow.DisabledMCPServers.
	DisabledMCPServers []byte
	// EnabledMCPServers is the jsonb array of project-disabled MCP server ids the operator switched
	// ON for THIS conversation only. mcpsettings.Resolver.resolveConversation promotes them to enabled
	// in the conversation scope without mutating mcp_servers.enabled.
	EnabledMCPServers []byte
	// Fullsend reports whether the operator waived the permission prompt for this conversation.
	Fullsend  bool
	CreatedAt time.Time
	UpdatedAt time.Time
	// MessageCount is populated by the LIST query only (ListConversations); the single-row queries
	// leave it 0 because their callers compute the count separately via CountConversationMessages.
	MessageCount int
}

// MessageRow is the in-memory representation of an ask_orchicon_messages row.
type MessageRow struct {
	ID             string
	TenantID       string
	ConversationID string
	Role           string
	Content        string
	ToolCalls      []byte
	ToolResults    []byte
	Attachments    []byte
	Metadata       []byte
	Reasoning      []string
	CreatedAt      time.Time
}

// AgentConfigRow is the in-memory representation of an ask_orchicon_agent_config row.
type AgentConfigRow struct {
	ID       string
	TenantID string
	// THEY ARE A PROMPT SECTION ONLY, and they must NOT grow into a scope: there is no tenant MCP tier
	// and no tenant skill_files tier.
	SystemPrompt    string
	Role            string
	Skills          string
	Behavior        string
	AgentsMD        string
	ToolDefinitions []byte
	ContextSources  []byte
	Permissions     []byte
	BudgetOverrides []byte
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// conversationCols is the column list every conversation query returns, in scanConversation's
// order.
var conversationCols = []string{
	"id", "tenant_id", "title", "model_ref", "session_id", "mode", "project_id", "skill_files", "disabled_mcp_servers", "enabled_mcp_servers", "fullsend", "created_at", "updated_at",
}

// conversationSelect renders conversationCols for a query, optionally qualified (the LIST query aliases the
// table as `c` because it computes a correlated message count).
func conversationSelect(qualifier string) string {
	parts := make([]string, 0, len(conversationCols))
	for _, c := range conversationCols {
		if qualifier != "" {
			parts = append(parts, qualifier+"."+c)
			continue
		}
		parts = append(parts, c)
	}
	return strings.Join(parts, ", ")
}

// --- Conversations ---

func CreateConversation(ctx context.Context, tx pgx.Tx, c ConversationRow) (ConversationRow, error) {
	// An empty mode falls back to the migration's 'brainstorm' default (COALESCE guards any caller that
	// omits it), so absent/unspecified always lands on the default persona.
	q := `INSERT INTO ask_orchicon_conversations (id, tenant_id, title, model_ref, mode, project_id, skill_files)
		VALUES ($1, $2, $3, $4, COALESCE(NULLIF($5, ''), 'brainstorm'), $6, COALESCE($7, '[]'::jsonb))
		RETURNING ` + conversationSelect("")
	row := c
	err := tx.QueryRow(ctx, q, c.ID, c.TenantID, c.Title, c.ModelRef, c.Mode, c.ProjectID, c.SkillFiles).Scan(
		&row.ID, &row.TenantID, &row.Title, &row.ModelRef, &row.SessionID, &row.Mode, &row.ProjectID, &row.SkillFiles,
		&row.DisabledMCPServers, &row.EnabledMCPServers, &row.Fullsend, &row.CreatedAt, &row.UpdatedAt,
	)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: create conversation: %w", err)
	}
	return row, nil
}

func GetConversation(ctx context.Context, tx pgx.Tx, tenantID, id string) (ConversationRow, error) {
	q := `SELECT ` + conversationSelect("") + ` FROM ask_orchicon_conversations WHERE tenant_id = $1 AND id = $2`
	row, err := tx.Query(ctx, q, tenantID, id)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: get conversation: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanConversation(row)
	}
	return ConversationRow{}, ErrNotFound
}

func ListConversations(ctx context.Context, tx pgx.Tx, tenantID string, limit int, afterID string) ([]ConversationRow, error) {
	var rows []ConversationRow
	var q string
	var args []any
	// message_count is part of the LIST shape (scanConversationWithCount).
	listCols := `SELECT ` + conversationSelect("c") + `,
			(SELECT COUNT(*) FROM ask_orchicon_messages m
			  WHERE m.tenant_id = c.tenant_id AND m.conversation_id = c.id)
		FROM ask_orchicon_conversations c`
	// THE ORDER IS TOTAL, AND THE CURSOR COMPARES THE WHOLE TUPLE.
	if afterID != "" {
		q = listCols + `
			WHERE c.tenant_id = $1
			  AND (c.updated_at, c.id) < (
				SELECT p.updated_at, p.id FROM ask_orchicon_conversations p
				WHERE p.tenant_id = $1 AND p.id = $2)
			ORDER BY c.updated_at DESC, c.id DESC LIMIT $3`
		args = []any{tenantID, afterID, limit}
	} else {
		q = listCols + `
			WHERE c.tenant_id = $1
			ORDER BY c.updated_at DESC, c.id DESC LIMIT $2`
		args = []any{tenantID, limit}
	}
	iter, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("db: list conversations: %w", err)
	}
	defer iter.Close()
	for iter.Next() {
		r, err := scanConversationWithCount(iter)
		if err != nil {
			return nil, err
		}
		rows = append(rows, r)
	}
	if rows == nil {
		rows = []ConversationRow{}
	}
	return rows, nil
}

func UpdateConversationTitle(ctx context.Context, tx pgx.Tx, tenantID, id, title string) (ConversationRow, error) {
	q := `UPDATE ask_orchicon_conversations SET title = $3, updated_at = now()
		WHERE tenant_id = $1 AND id = $2
		RETURNING ` + conversationSelect("")
	row, err := tx.Query(ctx, q, tenantID, id, title)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: update conversation title: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanConversation(row)
	}
	return ConversationRow{}, ErrNotFound
}

// UpdateConversationMode switches a conversation's persona (brainstorm / orchicon).
func UpdateConversationMode(ctx context.Context, tx pgx.Tx, tenantID, id, mode string) (ConversationRow, error) {
	q := `UPDATE ask_orchicon_conversations SET mode = $3, updated_at = now()
		WHERE tenant_id = $1 AND id = $2
		RETURNING ` + conversationSelect("")
	row, err := tx.Query(ctx, q, tenantID, id, mode)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: update conversation mode: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanConversation(row)
	}
	return ConversationRow{}, ErrNotFound
}

// UpdateConversationModel persists a conversation's model_ref override.
func UpdateConversationModel(ctx context.Context, tx pgx.Tx, tenantID, id, modelRef string) (ConversationRow, error) {
	q := `UPDATE ask_orchicon_conversations SET model_ref = $3, updated_at = now()
		WHERE tenant_id = $1 AND id = $2
		RETURNING ` + conversationSelect("")
	row, err := tx.Query(ctx, q, tenantID, id, modelRef)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: update conversation model: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanConversation(row)
	}
	return ConversationRow{}, ErrNotFound
}

// SetConversationProject moves a conversation into a project, or clears the association when
// projectID is empty.
func SetConversationProject(ctx context.Context, tx pgx.Tx, tenantID, id, projectID string) (ConversationRow, error) {
	q := `UPDATE ask_orchicon_conversations SET project_id = $3, updated_at = now()
		WHERE tenant_id = $1 AND id = $2
		RETURNING ` + conversationSelect("")
	row, err := tx.Query(ctx, q, tenantID, id, projectID)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: set conversation project: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanConversation(row)
	}
	return ConversationRow{}, ErrNotFound
}

// SetConversationSkillFiles replaces the conversation's skill_files path array.
func SetConversationSkillFiles(ctx context.Context, tx pgx.Tx, tenantID, id string, skillFiles []byte) (ConversationRow, error) {
	q := `UPDATE ask_orchicon_conversations SET skill_files = COALESCE($3, '[]'::jsonb), updated_at = now()
		WHERE tenant_id = $1 AND id = $2
		RETURNING ` + conversationSelect("")
	row, err := tx.Query(ctx, q, tenantID, id, skillFiles)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: set conversation skill files: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanConversation(row)
	}
	return ConversationRow{}, ErrNotFound
}

// SetConversationDisabledMCPServers replaces the conversation's per-conversation MCP denylist. It writes
// ONLY this column — the servers' own `enabled` flags are untouched, so every other conversation in the
// project still resolves them. An empty list clears the denylist.
func SetConversationDisabledMCPServers(ctx context.Context, tx pgx.Tx, tenantID, id string, ids []byte) (ConversationRow, error) {
	q := `UPDATE ask_orchicon_conversations SET disabled_mcp_servers = COALESCE($3, '[]'::jsonb), updated_at = now()
		WHERE tenant_id = $1 AND id = $2
		RETURNING ` + conversationSelect("")
	row, err := tx.Query(ctx, q, tenantID, id, ids)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: set conversation disabled mcp servers: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanConversation(row)
	}
	return ConversationRow{}, ErrNotFound
}

// DisabledMCPServerList decodes DisabledMCPServers; nil on error or an empty list.
func (c ConversationRow) DisabledMCPServerList() []string {
	return decodeJSONStringSlice(c.DisabledMCPServers)
}

// SetConversationEnabledMCPServers replaces the conversation's per-conversation MCP allowlist
// (project-disabled servers switched ON for this conversation only).
func SetConversationEnabledMCPServers(ctx context.Context, tx pgx.Tx, tenantID, id string, ids []byte) (ConversationRow, error) {
	q := `UPDATE ask_orchicon_conversations SET enabled_mcp_servers = COALESCE($3, '[]'::jsonb), updated_at = now()
		WHERE tenant_id = $1 AND id = $2
		RETURNING ` + conversationSelect("")
	row, err := tx.Query(ctx, q, tenantID, id, ids)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: set conversation enabled mcp servers: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanConversation(row)
	}
	return ConversationRow{}, ErrNotFound
}

// EnabledMCPServerList decodes EnabledMCPServers; nil on error or an empty list.
func (c ConversationRow) EnabledMCPServerList() []string {
	return decodeJSONStringSlice(c.EnabledMCPServers)
}

func decodeJSONStringSlice(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

// UpdateConversationFullsend persists a conversation's fullsend permission-prompt waiver flag.
func UpdateConversationFullsend(ctx context.Context, tx pgx.Tx, tenantID, id string, enabled bool) (ConversationRow, error) {
	q := `UPDATE ask_orchicon_conversations SET fullsend = $3, updated_at = now()
		WHERE tenant_id = $1 AND id = $2
		RETURNING ` + conversationSelect("")
	row, err := tx.Query(ctx, q, tenantID, id, enabled)
	if err != nil {
		return ConversationRow{}, fmt.Errorf("db: update conversation fullsend: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanConversation(row)
	}
	return ConversationRow{}, ErrNotFound
}

func UpdateConversationSessionID(ctx context.Context, tx pgx.Tx, tenantID, id, sessionID string) error {
	const q = `UPDATE ask_orchicon_conversations SET session_id = $3, updated_at = now()
		WHERE tenant_id = $1 AND id = $2`
	_, err := tx.Exec(ctx, q, tenantID, id, sessionID)
	if err != nil {
		return fmt.Errorf("db: update conversation session id: %w", err)
	}
	return nil
}

func UpdateConversationTimestamp(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	const q = `UPDATE ask_orchicon_conversations SET updated_at = now()
		WHERE tenant_id = $1 AND id = $2`
	_, err := tx.Exec(ctx, q, tenantID, id)
	if err != nil {
		return fmt.Errorf("db: update conversation timestamp: %w", err)
	}
	return nil
}

func DeleteConversation(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	const q = `DELETE FROM ask_orchicon_conversations WHERE tenant_id = $1 AND id = $2`
	_, err := tx.Exec(ctx, q, tenantID, id)
	if err != nil {
		return fmt.Errorf("db: delete conversation: %w", err)
	}
	return nil
}

// RequireConversation checks that an Ask conversation with the given id exists in the tenant scope.
func RequireConversation(ctx context.Context, tx pgx.Tx, tenantID, conversationID string) error {
	const q = `SELECT 1 FROM ask_orchicon_conversations WHERE tenant_id = $1 AND id = $2`
	var one int
	err := tx.QueryRow(ctx, q, tenantID, conversationID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("db: require conversation: %w", err)
	}
	return nil
}

// --- Messages ---

// nulEscape and nulByte are the two shapes a NUL takes on its way to this table.
var (
	nulEscape = []byte(`\u0000`)
	nulByte   = "\x00"
)

// sanitizeMessage makes a message row storable, replacing every NUL with U+FFFD.
func sanitizeMessage(m MessageRow) MessageRow {
	m.Content = strings.ReplaceAll(m.Content, nulByte, "\uFFFD")
	m.ToolCalls = jsonSafe(m.ToolCalls)
	m.ToolResults = jsonSafe(m.ToolResults)
	m.Attachments = jsonSafe(m.Attachments)
	m.Metadata = jsonSafe(m.Metadata)
	for i, r := range m.Reasoning {
		m.Reasoning[i] = strings.ReplaceAll(r, nulByte, "\uFFFD")
	}
	return m
}

// jsonSafe strips the `\u0000` escape from already-marshaled JSON. Nil-safe; returns the input unchanged when
// there is nothing to strip (the common case, so the hot path allocates nothing).
func jsonSafe(b []byte) []byte {
	if len(b) == 0 || !bytes.Contains(b, nulEscape) {
		return b
	}
	return bytes.ReplaceAll(b, nulEscape, []byte(`\uFFFD`))
}

func CreateMessage(ctx context.Context, tx pgx.Tx, m MessageRow) (MessageRow, error) {
	m = sanitizeMessage(m)
	// The reasoning jsonb column is NOT NULL DEFAULT '[]': a nil slice is
	// marshaled as an empty array so inserts never violate the constraint.
	reasoningJSON := []byte("[]")
	if m.Reasoning != nil {
		reasoningJSON, _ = json.Marshal(m.Reasoning)
	}
	const q = `INSERT INTO ask_orchicon_messages
		(id, tenant_id, conversation_id, role, content, tool_calls, tool_results, attachments, metadata, reasoning)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, tenant_id, conversation_id, role, content, tool_calls, tool_results, attachments, metadata, reasoning, created_at`
	row := m
	err := tx.QueryRow(ctx, q, m.ID, m.TenantID, m.ConversationID, m.Role, m.Content,
		m.ToolCalls, m.ToolResults, m.Attachments, m.Metadata, reasoningJSON).Scan(
		&row.ID, &row.TenantID, &row.ConversationID, &row.Role, &row.Content,
		&row.ToolCalls, &row.ToolResults, &row.Attachments, &row.Metadata, &row.Reasoning, &row.CreatedAt,
	)
	if err != nil {
		return MessageRow{}, fmt.Errorf("db: create message: %w", err)
	}
	return row, nil
}

// UpsertMessage creates a message row under its id or replaces the existing one's
// content/reasoning/metadata AND tool ledger (tool_calls/tool_results are part of the conflict.
func UpsertMessage(ctx context.Context, tx pgx.Tx, m MessageRow) (MessageRow, error) {
	m = sanitizeMessage(m)
	reasoningJSON := []byte("[]")
	if m.Reasoning != nil {
		reasoningJSON, _ = json.Marshal(m.Reasoning)
	}
	const q = `INSERT INTO ask_orchicon_messages
		(id, tenant_id, conversation_id, role, content, tool_calls, tool_results, attachments, metadata, reasoning)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (tenant_id, id) DO UPDATE SET
			content = EXCLUDED.content,
			reasoning = EXCLUDED.reasoning,
			metadata = EXCLUDED.metadata,
			tool_calls = EXCLUDED.tool_calls,
			tool_results = EXCLUDED.tool_results
		RETURNING id, tenant_id, conversation_id, role, content, tool_calls, tool_results, attachments, metadata, reasoning, created_at`
	row := m
	err := tx.QueryRow(ctx, q, m.ID, m.TenantID, m.ConversationID, m.Role, m.Content,
		m.ToolCalls, m.ToolResults, m.Attachments, m.Metadata, reasoningJSON).Scan(
		&row.ID, &row.TenantID, &row.ConversationID, &row.Role, &row.Content,
		&row.ToolCalls, &row.ToolResults, &row.Attachments, &row.Metadata, &row.Reasoning, &row.CreatedAt,
	)
	if err != nil {
		return MessageRow{}, fmt.Errorf("db: upsert message: %w", err)
	}
	return row, nil
}

func ListMessages(ctx context.Context, tx pgx.Tx, tenantID, conversationID string, limit int, afterID string) ([]MessageRow, error) {
	var rows []MessageRow
	var q string
	var args []any
	if afterID != "" {
		q = `SELECT id, tenant_id, conversation_id, role, content, tool_calls, tool_results, attachments, metadata, reasoning, created_at
			FROM ask_orchicon_messages
			WHERE tenant_id = $1 AND conversation_id = $2 AND created_at < (
				SELECT created_at FROM ask_orchicon_messages WHERE tenant_id = $1 AND id = $3
			)
			ORDER BY created_at DESC LIMIT $4`
		args = []any{tenantID, conversationID, afterID, limit}
	} else {
		q = `SELECT id, tenant_id, conversation_id, role, content, tool_calls, tool_results, attachments, metadata, reasoning, created_at
			FROM ask_orchicon_messages
			WHERE tenant_id = $1 AND conversation_id = $2
			ORDER BY created_at DESC LIMIT $3`
		args = []any{tenantID, conversationID, limit}
	}
	iter, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("db: list messages: %w", err)
	}
	defer iter.Close()
	for iter.Next() {
		r, err := scanMessage(iter)
		if err != nil {
			return nil, err
		}
		rows = append(rows, r)
	}
	if rows == nil {
		rows = []MessageRow{}
	}
	return rows, nil
}

// MessageBelongsToConversation reports whether the message exists in that conversation for this
// tenant.
func MessageBelongsToConversation(ctx context.Context, tx pgx.Tx, tenantID, conversationID, messageID string) (bool, error) {
	const q = `SELECT 1 FROM ask_orchicon_messages WHERE tenant_id = $1 AND conversation_id = $2 AND id = $3`
	var one int
	if err := tx.QueryRow(ctx, q, tenantID, conversationID, messageID).Scan(&one); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("db: message lookup: %w", err)
	}
	return true, nil
}

// GetMessage loads one message row by id (the bridge reads the PERSISTED final reply from here
// after a turn finalizes; Messaging epic 3/11). ErrNotFound when the message does not exist.
func GetMessage(ctx context.Context, tx pgx.Tx, tenantID, conversationID, messageID string) (MessageRow, error) {
	const q = `SELECT id, tenant_id, conversation_id, role, content, tool_calls, tool_results, attachments, metadata, reasoning, created_at
		FROM ask_orchicon_messages
		WHERE tenant_id = $1 AND conversation_id = $2 AND id = $3`
	rows, err := tx.Query(ctx, q, tenantID, conversationID, messageID)
	if err != nil {
		return MessageRow{}, fmt.Errorf("db: get message: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return MessageRow{}, fmt.Errorf("db: get message: %w", err)
		}
		return MessageRow{}, ErrNotFound
	}
	got, err := scanMessage(rows)
	if err != nil {
		return MessageRow{}, fmt.Errorf("db: get message: %w", err)
	}
	return got, nil
}

// DeleteMessage deletes exactly ONE message row.
func DeleteMessage(ctx context.Context, tx pgx.Tx, tenantID, conversationID, messageID string) (int64, error) {
	const q = `DELETE FROM ask_orchicon_messages WHERE tenant_id = $1 AND conversation_id = $2 AND id = $3`
	tag, err := tx.Exec(ctx, q, tenantID, conversationID, messageID)
	if err != nil {
		return 0, fmt.Errorf("db: delete message: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteMessagesFrom deletes the named message AND every message after it.
func DeleteMessagesFrom(ctx context.Context, tx pgx.Tx, tenantID, conversationID, messageID string) (int64, error) {
	const target = `SELECT created_at, id FROM ask_orchicon_messages
		WHERE tenant_id = $1 AND conversation_id = $2 AND id = $3`
	var at time.Time
	var id string
	if err := tx.QueryRow(ctx, target, tenantID, conversationID, messageID).Scan(&at, &id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, fmt.Errorf("db: locate message: %w", err)
	}
	const q = `DELETE FROM ask_orchicon_messages
		WHERE tenant_id = $1 AND conversation_id = $2
		  AND (created_at, id) >= ($3, $4)`
	tag, err := tx.Exec(ctx, q, tenantID, conversationID, at, id)
	if err != nil {
		return 0, fmt.Errorf("db: delete messages from: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteConversationMessages deletes all messages for a conversation.
func DeleteConversationMessages(ctx context.Context, tx pgx.Tx, tenantID, conversationID string) error {
	const q = `DELETE FROM ask_orchicon_messages WHERE tenant_id = $1 AND conversation_id = $2`
	_, err := tx.Exec(ctx, q, tenantID, conversationID)
	if err != nil {
		return fmt.Errorf("db: delete conversation messages: %w", err)
	}
	return nil
}

// CountConversationMessages returns the number of messages in a conversation.
func CountConversationMessages(ctx context.Context, tx pgx.Tx, tenantID, conversationID string) (int, error) {
	const q = `SELECT COUNT(*) FROM ask_orchicon_messages WHERE tenant_id = $1 AND conversation_id = $2`
	var count int
	err := tx.QueryRow(ctx, q, tenantID, conversationID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("db: count conversation messages: %w", err)
	}
	return count, nil
}

// LastMessagePreview returns the content of the most recent message in a conversation.
func LastMessagePreview(ctx context.Context, tx pgx.Tx, tenantID, conversationID string) (string, error) {
	const q = `SELECT content FROM ask_orchicon_messages
		WHERE tenant_id = $1 AND conversation_id = $2 AND role = 'user'
		ORDER BY created_at DESC LIMIT 1`
	row, err := tx.Query(ctx, q, tenantID, conversationID)
	if err != nil {
		return "", fmt.Errorf("db: last message preview: %w", err)
	}
	defer row.Close()
	if row.Next() {
		var content string
		if err := row.Scan(&content); err != nil {
			return "", err
		}
		// RUNE-SAFE, NOT content[:120]: a byte cut inside a multibyte glyph yields invalid UTF-8,
		// and protobuf refuses to marshal the whole ListConversations response over it — every
		// conversation vanishes from the rail instead of one preview looking odd.
		return textutil.TruncateUTF8(content, 120), nil
	}
	return "", nil
}

// --- Agent Config ---

func GetAgentConfig(ctx context.Context, tx pgx.Tx, tenantID string) (AgentConfigRow, error) {
	const q = `SELECT id, tenant_id, system_prompt, role, skills, behavior, agents_md,
		tool_definitions, context_sources, permissions, budget_overrides, created_at, updated_at
		FROM ask_orchicon_agent_config WHERE tenant_id = $1 AND id = 'default'`
	row, err := tx.Query(ctx, q, tenantID)
	if err != nil {
		return AgentConfigRow{}, fmt.Errorf("db: get agent config: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanAgentConfig(row)
	}
	return AgentConfigRow{}, ErrNotFound
}

func UpsertAgentConfig(ctx context.Context, tx pgx.Tx, tenantID string, c AgentConfigRow) (AgentConfigRow, error) {
	const q = `INSERT INTO ask_orchicon_agent_config
		(id, tenant_id, system_prompt, role, skills, behavior, agents_md,
		 tool_definitions, context_sources, permissions, budget_overrides, updated_at)
		VALUES ('default', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now())
		ON CONFLICT (tenant_id, id) DO UPDATE SET
			system_prompt = CASE WHEN $2 <> '' THEN $2 ELSE ask_orchicon_agent_config.system_prompt END,
			role = CASE WHEN $3 <> '' THEN $3 ELSE ask_orchicon_agent_config.role END,
			skills = CASE WHEN $4 <> '' THEN $4 ELSE ask_orchicon_agent_config.skills END,
			behavior = CASE WHEN $5 <> '' THEN $5 ELSE ask_orchicon_agent_config.behavior END,
			agents_md = CASE WHEN $6 <> '' THEN $6 ELSE ask_orchicon_agent_config.agents_md END,
			tool_definitions = CASE WHEN $7 <> '[]'::jsonb THEN $7 ELSE ask_orchicon_agent_config.tool_definitions END,
			context_sources = CASE WHEN $8 <> '[]'::jsonb THEN $8 ELSE ask_orchicon_agent_config.context_sources END,
			permissions = CASE WHEN $9 <> '[]'::jsonb THEN $9 ELSE ask_orchicon_agent_config.permissions END,
			budget_overrides = CASE WHEN $10 <> '{}'::jsonb THEN $10 ELSE ask_orchicon_agent_config.budget_overrides END,
			updated_at = now()
		RETURNING id, tenant_id, system_prompt, role, skills, behavior, agents_md,
			tool_definitions, context_sources, permissions, budget_overrides, created_at, updated_at`
	row, err := tx.Query(ctx, q, tenantID,
		c.SystemPrompt, c.Role, c.Skills, c.Behavior, c.AgentsMD,
		c.ToolDefinitions, c.ContextSources, c.Permissions, c.BudgetOverrides,
	)
	if err != nil {
		return AgentConfigRow{}, fmt.Errorf("db: upsert agent config: %w", err)
	}
	defer row.Close()
	if row.Next() {
		return scanAgentConfig(row)
	}
	return AgentConfigRow{}, fmt.Errorf("db: upsert agent config: no row returned")
}

// --- Scanners ---

func scanConversation(row pgx.Rows) (ConversationRow, error) {
	var r ConversationRow
	if err := row.Scan(&r.ID, &r.TenantID, &r.Title, &r.ModelRef, &r.SessionID, &r.Mode, &r.ProjectID, &r.SkillFiles,
		&r.DisabledMCPServers, &r.EnabledMCPServers, &r.Fullsend, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return ConversationRow{}, fmt.Errorf("db: scan conversation: %w", err)
	}
	return r, nil
}

// scanConversationWithCount scans the LIST shape: scanConversation's columns plus the trailing
// per-conversation message count.
func scanConversationWithCount(row pgx.Rows) (ConversationRow, error) {
	var r ConversationRow
	if err := row.Scan(&r.ID, &r.TenantID, &r.Title, &r.ModelRef, &r.SessionID, &r.Mode, &r.ProjectID, &r.SkillFiles,
		&r.DisabledMCPServers, &r.EnabledMCPServers, &r.Fullsend, &r.CreatedAt, &r.UpdatedAt, &r.MessageCount); err != nil {
		return ConversationRow{}, fmt.Errorf("db: scan conversation with count: %w", err)
	}
	return r, nil
}

func scanMessage(row pgx.Rows) (MessageRow, error) {
	var r MessageRow
	if err := row.Scan(&r.ID, &r.TenantID, &r.ConversationID, &r.Role, &r.Content,
		&r.ToolCalls, &r.ToolResults, &r.Attachments, &r.Metadata, &r.Reasoning, &r.CreatedAt,
	); err != nil {
		return MessageRow{}, fmt.Errorf("db: scan message: %w", err)
	}
	if r.Reasoning == nil {
		r.Reasoning = []string{}
	}
	return r, nil
}

func scanAgentConfig(row pgx.Rows) (AgentConfigRow, error) {
	var r AgentConfigRow
	if err := row.Scan(&r.ID, &r.TenantID, &r.SystemPrompt, &r.Role, &r.Skills, &r.Behavior, &r.AgentsMD,
		&r.ToolDefinitions, &r.ContextSources, &r.Permissions, &r.BudgetOverrides,
		&r.CreatedAt, &r.UpdatedAt,
	); err != nil {
		return AgentConfigRow{}, fmt.Errorf("db: scan agent config: %w", err)
	}
	return r, nil
}
