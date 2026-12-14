// messaging.go — data access for the Messaging epic (task 1 foundation).
//
// Conventions follow the rest of internal/db: every function takes a pgx.Tx plus tenantID (RLS is
// the backstop, an explicit tenant_id predicate is defence in depth), and misses return ErrNotFound.
package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// MessagingCredentialSecret is one entry of the credential_secrets jsonb map: a reference to a
// tenant secret. Values NEVER live here — only the id of the secret in internal/secrets.
type MessagingCredentialSecret struct {
	SecretID string `json:"secret_id"`
	Owned    bool   `json:"owned"`
}

// MessagingConnectionRow is one messaging_connections row.
type MessagingConnectionRow struct {
	ID                string
	TenantID          string
	Kind              string
	DisplayName       string
	Enabled           bool
	CredentialSecrets map[string]MessagingCredentialSecret
	Status            string
	LastError         string
	LastEventAt       *time.Time
	StatusChangedAt   *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

const messagingConnectionCols = `id, tenant_id, kind, display_name, enabled, credential_secrets,
	status, last_error, last_event_at, status_changed_at, created_at, updated_at`

func scanMessagingConnection(scan func(dest ...any) error) (MessagingConnectionRow, error) {
	var r MessagingConnectionRow
	var credsRaw []byte
	err := scan(&r.ID, &r.TenantID, &r.Kind, &r.DisplayName, &r.Enabled, &credsRaw,
		&r.Status, &r.LastError, &r.LastEventAt, &r.StatusChangedAt, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return MessagingConnectionRow{}, err
	}
	if len(credsRaw) > 0 {
		if err := json.Unmarshal(credsRaw, &r.CredentialSecrets); err != nil {
			return MessagingConnectionRow{}, fmt.Errorf("db: parse credential_secrets: %w", err)
		}
	}
	if r.CredentialSecrets == nil {
		r.CredentialSecrets = map[string]MessagingCredentialSecret{}
	}
	return r, nil
}

// CreateMessagingConnection inserts a connection row.
func CreateMessagingConnection(ctx context.Context, tx pgx.Tx, tenantID string, row MessagingConnectionRow) (MessagingConnectionRow, error) {
	if row.CredentialSecrets == nil {
		row.CredentialSecrets = map[string]MessagingCredentialSecret{}
	}
	creds, err := json.Marshal(row.CredentialSecrets)
	if err != nil {
		return MessagingConnectionRow{}, fmt.Errorf("db: marshal credential_secrets: %w", err)
	}
	q := `INSERT INTO messaging_connections (id, tenant_id, kind, display_name, enabled, credential_secrets)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING ` + messagingConnectionCols
	got, err := scanMessagingConnection(tx.QueryRow(ctx, q,
		row.ID, tenantID, row.Kind, row.DisplayName, row.Enabled, creds).Scan)
	if err != nil {
		return MessagingConnectionRow{}, fmt.Errorf("db: create messaging connection: %w", err)
	}
	return got, nil
}

// GetMessagingConnection loads one connection by id.
func GetMessagingConnection(ctx context.Context, tx pgx.Tx, tenantID, id string) (MessagingConnectionRow, error) {
	q := `SELECT ` + messagingConnectionCols + ` FROM messaging_connections WHERE tenant_id = $1 AND id = $2`
	got, err := scanMessagingConnection(tx.QueryRow(ctx, q, tenantID, id).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingConnectionRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingConnectionRow{}, fmt.Errorf("db: get messaging connection: %w", err)
	}
	return got, nil
}

// ListMessagingConnections lists all connections in the tenant, oldest first.
func ListMessagingConnections(ctx context.Context, tx pgx.Tx, tenantID string) ([]MessagingConnectionRow, error) {
	q := `SELECT ` + messagingConnectionCols + ` FROM messaging_connections WHERE tenant_id = $1 ORDER BY created_at, id`
	rows, err := tx.Query(ctx, q, tenantID)
	if err != nil {
		return nil, fmt.Errorf("db: list messaging connections: %w", err)
	}
	defer rows.Close()
	var out []MessagingConnectionRow
	for rows.Next() {
		got, err := scanMessagingConnection(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, got)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list messaging connections: %w", err)
	}
	return out, nil
}

// UpdateMessagingConnectionFields carries the mutable parts of a connection row. Nil pointers mean
// "leave unchanged"; CredentialSecrets nil means "leave unchanged".
type UpdateMessagingConnectionFields struct {
	DisplayName       *string
	Enabled           *bool
	CredentialSecrets *map[string]MessagingCredentialSecret
}

// UpdateMessagingConnection applies the field updates and returns the new row.
func UpdateMessagingConnection(ctx context.Context, tx pgx.Tx, tenantID, id string, f UpdateMessagingConnectionFields) (MessagingConnectionRow, error) {
	q := `UPDATE messaging_connections SET updated_at = now()`
	args := []any{tenantID, id}
	n := 2
	if f.DisplayName != nil {
		n++
		q += fmt.Sprintf(", display_name = $%d", n)
		args = append(args, *f.DisplayName)
	}
	if f.Enabled != nil {
		n++
		q += fmt.Sprintf(", enabled = $%d", n)
		args = append(args, *f.Enabled)
	}
	if f.CredentialSecrets != nil {
		creds, err := json.Marshal(*f.CredentialSecrets)
		if err != nil {
			return MessagingConnectionRow{}, fmt.Errorf("db: marshal credential_secrets: %w", err)
		}
		n++
		q += fmt.Sprintf(", credential_secrets = $%d", n)
		args = append(args, creds)
	}
	q += ` WHERE tenant_id = $1 AND id = $2 RETURNING ` + messagingConnectionCols
	got, err := scanMessagingConnection(tx.QueryRow(ctx, q, args...).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingConnectionRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingConnectionRow{}, fmt.Errorf("db: update messaging connection: %w", err)
	}
	return got, nil
}

// UpdateMessagingConnectionStatus persists the runtime status written by the channels Manager.
func UpdateMessagingConnectionStatus(ctx context.Context, tx pgx.Tx, tenantID, id, status, lastError string, lastEventAt *time.Time) error {
	q := `UPDATE messaging_connections
		SET status = $3, last_error = $4, last_event_at = $5, status_changed_at = now(), updated_at = now()
		WHERE tenant_id = $1 AND id = $2`
	tag, err := tx.Exec(ctx, q, tenantID, id, status, lastError, lastEventAt)
	if err != nil {
		return fmt.Errorf("db: update messaging connection status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteMessagingConnection deletes a connection row; links/threads/codes/deliveries/seen/grants
// cascade via their FKs.
func DeleteMessagingConnection(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	q := `DELETE FROM messaging_connections WHERE tenant_id = $1 AND id = $2`
	tag, err := tx.Exec(ctx, q, tenantID, id)
	if err != nil {
		return fmt.Errorf("db: delete messaging connection: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MessagingLinkRow is one messaging_links row.
type MessagingLinkRow struct {
	ID                  string
	TenantID            string
	ConnectionID        string
	PlatformUserID      string
	PlatformDMRef       string
	PlatformDisplayName string
	OrchiconUserID      string
	RoleSnapshot        []string
	DefaultProjectID    string
	DefaultMode         string
	DefaultModelRef     *string
	FavouriteModelRefs  []string
	AlertPrefs          []byte // raw JSON object
	QuietHoursStart     string
	QuietHoursEnd       string
	QuietHoursTZ        string
	FullsendTTLSeconds  int
	RevokedAt           *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

const messagingLinkCols = `id, tenant_id, connection_id, platform_user_id, platform_dm_ref,
	platform_display_name, orchicon_user_id, role_snapshot, default_project_id, default_mode,
	default_model_ref, favourite_model_refs, alert_prefs, quiet_hours_start, quiet_hours_end,
	quiet_hours_tz, fullsend_ttl_seconds, revoked_at, created_at, updated_at`

func scanMessagingLink(scan func(dest ...any) error) (MessagingLinkRow, error) {
	var r MessagingLinkRow
	var roles, favs []byte
	err := scan(&r.ID, &r.TenantID, &r.ConnectionID, &r.PlatformUserID, &r.PlatformDMRef,
		&r.PlatformDisplayName, &r.OrchiconUserID, &roles, &r.DefaultProjectID, &r.DefaultMode,
		&r.DefaultModelRef, &favs, &r.AlertPrefs, &r.QuietHoursStart, &r.QuietHoursEnd,
		&r.QuietHoursTZ, &r.FullsendTTLSeconds, &r.RevokedAt, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return MessagingLinkRow{}, err
	}
	if len(roles) > 0 {
		_ = json.Unmarshal(roles, &r.RoleSnapshot)
	}
	if len(favs) > 0 {
		_ = json.Unmarshal(favs, &r.FavouriteModelRefs)
	}
	if r.FavouriteModelRefs == nil {
		r.FavouriteModelRefs = []string{}
	}
	if len(r.AlertPrefs) == 0 {
		r.AlertPrefs = []byte(`{}`)
	}
	return r, nil
}

// CreateMessagingLink inserts a link row. Pairing (task 2) is the production writer; tests use
// this today.
func CreateMessagingLink(ctx context.Context, tx pgx.Tx, tenantID string, row MessagingLinkRow) (MessagingLinkRow, error) {
	roles, err := json.Marshal(orEmptySlice(row.RoleSnapshot))
	if err != nil {
		return MessagingLinkRow{}, fmt.Errorf("db: marshal role_snapshot: %w", err)
	}
	favs, err := json.Marshal(orEmptySlice(row.FavouriteModelRefs))
	if err != nil {
		return MessagingLinkRow{}, fmt.Errorf("db: marshal favourite_model_refs: %w", err)
	}
	alertPrefs := row.AlertPrefs
	if len(alertPrefs) == 0 {
		alertPrefs = []byte(`{}`)
	}
	q := `INSERT INTO messaging_links (id, tenant_id, connection_id, platform_user_id, platform_dm_ref,
			platform_display_name, orchicon_user_id, role_snapshot, default_project_id, default_mode,
			default_model_ref, favourite_model_refs, alert_prefs, quiet_hours_start, quiet_hours_end,
			quiet_hours_tz, fullsend_ttl_seconds)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, COALESCE($17, 7200))
		RETURNING ` + messagingLinkCols
	ttl := row.FullsendTTLSeconds
	if ttl == 0 {
		ttl = 7200
	}
	got, err := scanMessagingLink(tx.QueryRow(ctx, q,
		row.ID, tenantID, row.ConnectionID, row.PlatformUserID, row.PlatformDMRef,
		row.PlatformDisplayName, row.OrchiconUserID, roles, row.DefaultProjectID, row.DefaultMode,
		row.DefaultModelRef, favs, alertPrefs, row.QuietHoursStart, row.QuietHoursEnd, row.QuietHoursTZ,
		ttl).Scan)
	if err != nil {
		return MessagingLinkRow{}, fmt.Errorf("db: create messaging link: %w", err)
	}
	return got, nil
}

func orEmptySlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// GetMessagingThreadByConversation finds the ACTIVE thread row bound to a conversation (the
// fullsend expiry notice needs the thread ref to reply into). ErrNotFound when none.
func GetMessagingThreadByConversation(ctx context.Context, tx pgx.Tx, tenantID, conversationID string) (MessagingThreadRow, error) {
	q := `SELECT id, tenant_id, link_id, platform_thread_ref, conversation_id, active, created_at, updated_at
		FROM messaging_threads
		WHERE tenant_id = $1 AND conversation_id = $2 AND active
		ORDER BY updated_at DESC LIMIT 1`
	r, err := scanMessagingThread(tx.QueryRow(ctx, q, tenantID, conversationID).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingThreadRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingThreadRow{}, fmt.Errorf("db: get messaging thread by conversation: %w", err)
	}
	return r, nil
}

// GetMessagingLink loads one link by id.
func GetMessagingLink(ctx context.Context, tx pgx.Tx, tenantID, id string) (MessagingLinkRow, error) {
	q := `SELECT ` + messagingLinkCols + ` FROM messaging_links WHERE tenant_id = $1 AND id = $2`
	got, err := scanMessagingLink(tx.QueryRow(ctx, q, tenantID, id).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingLinkRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingLinkRow{}, fmt.Errorf("db: get messaging link: %w", err)
	}
	return got, nil
}

// ListMessagingLinks lists links, optionally filtered by connection. When includeRevoked is false
// revoked links are excluded.
func ListMessagingLinks(ctx context.Context, tx pgx.Tx, tenantID, connectionID string, includeRevoked bool) ([]MessagingLinkRow, error) {
	q := `SELECT ` + messagingLinkCols + ` FROM messaging_links WHERE tenant_id = $1`
	args := []any{tenantID}
	if connectionID != "" {
		q += ` AND connection_id = $2`
		args = append(args, connectionID)
	}
	if !includeRevoked {
		q += ` AND revoked_at IS NULL`
	}
	q += ` ORDER BY created_at, id`
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("db: list messaging links: %w", err)
	}
	defer rows.Close()
	var out []MessagingLinkRow
	for rows.Next() {
		got, err := scanMessagingLink(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, got)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list messaging links: %w", err)
	}
	return out, nil
}

// UpdateMessagingLinkFields carries the mutable parts of a link row. Nil pointers mean "leave
// unchanged"; pointers-to-pointer semantics are handled by the caller (a *string == nil for
// default_model_ref means "no change"; a non-nil pointer whose target is "" means "set NULL").
type UpdateMessagingLinkFields struct {
	DefaultProjectID   *string
	DefaultMode        *string
	DefaultModelRef    *string // value "" sets NULL; nil = no change
	FavouriteModelRefs *[]string
	AlertPrefs         *[]byte
	QuietHoursStart    *string
	QuietHoursEnd      *string
	QuietHoursTZ       *string
	FullsendTTLSeconds *int
}

// UpdateMessagingLink applies the field updates and returns the new row.
func UpdateMessagingLink(ctx context.Context, tx pgx.Tx, tenantID, id string, f UpdateMessagingLinkFields) (MessagingLinkRow, error) {
	q := `UPDATE messaging_links SET updated_at = now()`
	args := []any{tenantID, id}
	n := 2
	add := func(col string, v any) {
		n++
		q += fmt.Sprintf(", %s = $%d", col, n)
		args = append(args, v)
	}
	if f.DefaultProjectID != nil {
		add("default_project_id", *f.DefaultProjectID)
	}
	if f.DefaultMode != nil {
		add("default_mode", *f.DefaultMode)
	}
	if f.DefaultModelRef != nil {
		var v any
		if *f.DefaultModelRef == "" {
			v = nil
		} else {
			v = *f.DefaultModelRef
		}
		add("default_model_ref", v)
	}
	if f.FavouriteModelRefs != nil {
		favs, err := json.Marshal(orEmptySlice(*f.FavouriteModelRefs))
		if err != nil {
			return MessagingLinkRow{}, fmt.Errorf("db: marshal favourite_model_refs: %w", err)
		}
		add("favourite_model_refs", favs)
	}
	if f.AlertPrefs != nil {
		v := *f.AlertPrefs
		if len(v) == 0 {
			v = []byte(`{}`)
		}
		add("alert_prefs", v)
	}
	if f.QuietHoursStart != nil {
		add("quiet_hours_start", *f.QuietHoursStart)
	}
	if f.QuietHoursEnd != nil {
		add("quiet_hours_end", *f.QuietHoursEnd)
	}
	if f.QuietHoursTZ != nil {
		add("quiet_hours_tz", *f.QuietHoursTZ)
	}
	if f.FullsendTTLSeconds != nil {
		add("fullsend_ttl_seconds", *f.FullsendTTLSeconds)
	}
	if n == 2 {
		// Nothing to change; just return the row as-is.
		return GetMessagingLink(ctx, tx, tenantID, id)
	}
	q += ` WHERE tenant_id = $1 AND id = $2 RETURNING ` + messagingLinkCols
	got, err := scanMessagingLink(tx.QueryRow(ctx, q, args...).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingLinkRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingLinkRow{}, fmt.Errorf("db: update messaging link: %w", err)
	}
	return got, nil
}

// RevokeMessagingLink stamps revoked_at and deactivates the link's threads. It is a no-op (returns
// the row) when the link is already revoked.
func RevokeMessagingLink(ctx context.Context, tx pgx.Tx, tenantID, id string) (MessagingLinkRow, error) {
	q := `UPDATE messaging_links SET revoked_at = now(), updated_at = now()
		WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL
		RETURNING ` + messagingLinkCols
	got, err := scanMessagingLink(tx.QueryRow(ctx, q, tenantID, id).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		// Either the link does not exist, or it was already revoked (idempotent).
		row, gerr := GetMessagingLink(ctx, tx, tenantID, id)
		if gerr != nil {
			return MessagingLinkRow{}, gerr
		}
		return row, nil
	}
	if err != nil {
		return MessagingLinkRow{}, fmt.Errorf("db: revoke messaging link: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE messaging_threads SET active = false, updated_at = now()
		WHERE tenant_id = $1 AND link_id = $2`, tenantID, id); err != nil {
		return MessagingLinkRow{}, fmt.Errorf("db: deactivate messaging threads: %w", err)
	}
	return got, nil
}

// CreateMessagingThread inserts a thread row. A nil PlatformThreadRef (or one pointing at "")
// stores NULL — the DM root.
func CreateMessagingThread(ctx context.Context, tx pgx.Tx, tenantID string, row MessagingThreadRow) (MessagingThreadRow, error) {
	var ref any
	if row.PlatformThreadRef != nil && *row.PlatformThreadRef != "" {
		ref = *row.PlatformThreadRef
	}
	q := `INSERT INTO messaging_threads (id, tenant_id, link_id, platform_thread_ref, conversation_id)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, tenant_id, link_id, platform_thread_ref, conversation_id, active, created_at, updated_at`
	got, err := scanMessagingThread(tx.QueryRow(ctx, q,
		row.ID, tenantID, row.LinkID, ref, row.ConversationID).Scan)
	if err != nil {
		return MessagingThreadRow{}, fmt.Errorf("db: create messaging thread: %w", err)
	}
	return got, nil
}

// MessagingThreadRow is one messaging_threads row.
type MessagingThreadRow struct {
	ID                string
	TenantID          string
	LinkID            string
	PlatformThreadRef *string // nil = the DM root
	ConversationID    string
	Active            bool
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func scanMessagingThread(scan func(dest ...any) error) (MessagingThreadRow, error) {
	var r MessagingThreadRow
	err := scan(&r.ID, &r.TenantID, &r.LinkID, &r.PlatformThreadRef, &r.ConversationID,
		&r.Active, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

// MessagingLinkDefaultModelForConversation returns the default_model_ref of the link whose thread
// binds convID, for model resolution step 2. No active link with a non-empty default → ErrNotFound.
func MessagingLinkDefaultModelForConversation(ctx context.Context, tx pgx.Tx, tenantID, convID string) (string, error) {
	q := `SELECT l.default_model_ref FROM messaging_threads t
		JOIN messaging_links l ON l.id = t.link_id AND l.tenant_id = t.tenant_id
		WHERE t.tenant_id = $1 AND t.conversation_id = $2 AND t.active
		  AND l.revoked_at IS NULL AND COALESCE(l.default_model_ref, '') <> ''
		ORDER BY t.updated_at DESC LIMIT 1`
	var ref string
	err := tx.QueryRow(ctx, q, tenantID, convID).Scan(&ref)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("db: messaging link default model: %w", err)
	}
	return ref, nil
}

// PruneMessagingInboundSeen deletes seen rows older than olderThan and returns the count. The
// retention is clamped to at least 24h — the dedupe window must outlive any plausible platform
// redelivery. The only writer of messaging_inbound_seen is the bridge (epic task 3), which calls
// this periodically.
func PruneMessagingInboundSeen(ctx context.Context, tx pgx.Tx, tenantID string, olderThan time.Duration) (int64, error) {
	if olderThan < 24*time.Hour {
		olderThan = 24 * time.Hour
	}
	q := `DELETE FROM messaging_inbound_seen
		WHERE tenant_id = $1 AND seen_at < now() - $2::interval`
	tag, err := tx.Exec(ctx, q, tenantID, olderThan.String())
	if err != nil {
		return 0, fmt.Errorf("db: prune messaging inbound seen: %w", err)
	}
	return tag.RowsAffected(), nil
}

// MessagingFullsendGrantRow is one messaging_fullsend_grants row: the durable EXPIRY record for a
// fullsend grant turned on from chat. ask_orchicon_conversations.fullsend remains the on/off flag.
type MessagingFullsendGrantRow struct {
	ID             string
	TenantID       string
	ConversationID string
	LinkID         string
	ExpiresAt      time.Time
	CreatedAt      time.Time
}

// UpsertMessagingFullsendGrant inserts or replaces the grant for a conversation.
func UpsertMessagingFullsendGrant(ctx context.Context, tx pgx.Tx, tenantID string, row MessagingFullsendGrantRow) (MessagingFullsendGrantRow, error) {
	q := `INSERT INTO messaging_fullsend_grants (id, tenant_id, conversation_id, link_id, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (tenant_id, conversation_id)
		DO UPDATE SET link_id = EXCLUDED.link_id, expires_at = EXCLUDED.expires_at
		RETURNING id, tenant_id, conversation_id, link_id, expires_at, created_at`
	var got MessagingFullsendGrantRow
	err := tx.QueryRow(ctx, q, row.ID, tenantID, row.ConversationID, row.LinkID, row.ExpiresAt).
		Scan(&got.ID, &got.TenantID, &got.ConversationID, &got.LinkID, &got.ExpiresAt, &got.CreatedAt)
	if err != nil {
		return MessagingFullsendGrantRow{}, fmt.Errorf("db: upsert messaging fullsend grant: %w", err)
	}
	return got, nil
}

// DeleteExpiredMessagingFullsendGrants deletes grants past expires_at and returns what was deleted.
// Consumed by the fullsend expiry sweep (epic task 6).
func DeleteExpiredMessagingFullsendGrants(ctx context.Context, tx pgx.Tx, now time.Time) ([]MessagingFullsendGrantRow, error) {
	q := `DELETE FROM messaging_fullsend_grants WHERE expires_at < $1
		RETURNING id, tenant_id, conversation_id, link_id, expires_at, created_at`
	rows, err := tx.Query(ctx, q, now)
	if err != nil {
		return nil, fmt.Errorf("db: delete expired messaging fullsend grants: %w", err)
	}
	defer rows.Close()
	var out []MessagingFullsendGrantRow
	for rows.Next() {
		var r MessagingFullsendGrantRow
		if err := rows.Scan(&r.ID, &r.TenantID, &r.ConversationID, &r.LinkID, &r.ExpiresAt, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: delete expired messaging fullsend grants: %w", err)
	}
	return out, nil
}

// GetMessagingFullsendGrant loads the fullsend grant for one conversation. ErrNotFound when the
// conversation has no grant.
func GetMessagingFullsendGrant(ctx context.Context, tx pgx.Tx, tenantID, conversationID string) (MessagingFullsendGrantRow, error) {
	q := `SELECT id, tenant_id, conversation_id, link_id, expires_at, created_at
		FROM messaging_fullsend_grants WHERE tenant_id = $1 AND conversation_id = $2`
	var r MessagingFullsendGrantRow
	err := tx.QueryRow(ctx, q, tenantID, conversationID).Scan(&r.ID, &r.TenantID, &r.ConversationID, &r.LinkID, &r.ExpiresAt, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingFullsendGrantRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingFullsendGrantRow{}, fmt.Errorf("db: get messaging fullsend grant: %w", err)
	}
	return r, nil
}

// DeleteMessagingFullsendGrant removes the grant for one conversation ("/fullsend off"). No-op
// when the conversation has no grant.
func DeleteMessagingFullsendGrant(ctx context.Context, tx pgx.Tx, tenantID, conversationID string) error {
	q := `DELETE FROM messaging_fullsend_grants WHERE tenant_id = $1 AND conversation_id = $2`
	if _, err := tx.Exec(ctx, q, tenantID, conversationID); err != nil {
		return fmt.Errorf("db: delete messaging fullsend grant: %w", err)
	}
	return nil
}

// RecentThreadConversation is one of this link's conversations, newest first — the /resume list
// and the /project "recent use" ranking.
type RecentThreadConversation struct {
	ConversationID string
	ProjectID      string
	Title          string
	UpdatedAt      time.Time
}

// ListRecentMessagingThreadConversations returns up to limit conversations of this link's active
// threads, ordered by the most recent activity.
func ListRecentMessagingThreadConversations(ctx context.Context, tx pgx.Tx, tenantID, linkID string, limit int) ([]RecentThreadConversation, error) {
	q := `SELECT c.id, c.project_id, c.title, max(c.updated_at) AS updated_at
		FROM messaging_threads t
		JOIN ask_orchicon_conversations c ON c.tenant_id = t.tenant_id AND c.id = t.conversation_id
		WHERE t.tenant_id = $1 AND t.link_id = $2 AND t.active
		GROUP BY c.id, c.project_id, c.title
		ORDER BY max(c.updated_at) DESC
		LIMIT $3`
	rows, err := tx.Query(ctx, q, tenantID, linkID, limit)
	if err != nil {
		return nil, fmt.Errorf("db: list recent messaging thread conversations: %w", err)
	}
	defer rows.Close()
	var out []RecentThreadConversation
	for rows.Next() {
		var r RecentThreadConversation
		if err := rows.Scan(&r.ConversationID, &r.ProjectID, &r.Title, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("db: scan recent messaging thread conversation: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateMessagingPairingCode inserts a pairing code row (sha256 hash only). The pairing flow
// (epic task 2) is the production writer; this exists for its tests and the schema round-trip.
func CreateMessagingPairingCode(ctx context.Context, tx pgx.Tx, tenantID string, id, connectionID, codeHash, orchiconUserID string, expiresAt time.Time) error {
	q := `INSERT INTO messaging_pairing_codes (id, tenant_id, connection_id, code_hash, orchicon_user_id, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`
	if _, err := tx.Exec(ctx, q, id, tenantID, connectionID, codeHash, orchiconUserID, expiresAt); err != nil {
		return fmt.Errorf("db: create messaging pairing code: %w", err)
	}
	return nil
}

// MessagingPairingCodeRow is one messaging_pairing_codes row.
type MessagingPairingCodeRow struct {
	ID             string
	TenantID       string
	ConnectionID   string
	CodeHash       string
	CodeSalt       string
	OrchiconUserID string
	ExpiresAt      time.Time
	ConsumedAt     *time.Time
	InvalidatedAt  *time.Time
	ConsumedLinkID *string
	CreatedAt      time.Time
}

const messagingPairingCodeCols = `id, tenant_id, connection_id, code_hash, code_salt, orchicon_user_id,
	expires_at, consumed_at, invalidated_at, consumed_link_id, created_at`

func scanMessagingPairingCode(scan func(dest ...any) error) (MessagingPairingCodeRow, error) {
	var r MessagingPairingCodeRow
	err := scan(&r.ID, &r.TenantID, &r.ConnectionID, &r.CodeHash, &r.CodeSalt, &r.OrchiconUserID,
		&r.ExpiresAt, &r.ConsumedAt, &r.InvalidatedAt, &r.ConsumedLinkID, &r.CreatedAt)
	if err != nil {
		return MessagingPairingCodeRow{}, err
	}
	return r, nil
}

// InsertMessagingPairingCode inserts a salted pairing code row (the production writer, epic task
// 2). Only the hash ever reaches the database.
func InsertMessagingPairingCode(ctx context.Context, tx pgx.Tx, tenantID string, r MessagingPairingCodeRow) (MessagingPairingCodeRow, error) {
	q := `INSERT INTO messaging_pairing_codes (id, tenant_id, connection_id, code_hash, code_salt,
			orchicon_user_id, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING ` + messagingPairingCodeCols
	got, err := scanMessagingPairingCode(tx.QueryRow(ctx, q,
		r.ID, tenantID, r.ConnectionID, r.CodeHash, r.CodeSalt, r.OrchiconUserID, r.ExpiresAt).Scan)
	if err != nil {
		return MessagingPairingCodeRow{}, fmt.Errorf("db: insert messaging pairing code: %w", err)
	}
	return got, nil
}

// InvalidateExcessMessagingPairingCodes keeps the newest `keep` active codes of
// (connection, user) and stamps invalidated_at on the rest. Active = unconsumed, not
// invalidated, unexpired. Returns the number invalidated.
func InvalidateExcessMessagingPairingCodes(ctx context.Context, tx pgx.Tx, tenantID, connectionID, userID string, keep int) (int64, error) {
	q := `UPDATE messaging_pairing_codes SET invalidated_at = now()
		WHERE id IN (
			SELECT id FROM messaging_pairing_codes
			WHERE tenant_id = $1 AND connection_id = $2 AND orchicon_user_id = $3
				AND consumed_at IS NULL AND invalidated_at IS NULL AND expires_at > now()
			ORDER BY created_at DESC, id DESC
			OFFSET $4
		)`
	tag, err := tx.Exec(ctx, q, tenantID, connectionID, userID, keep)
	if err != nil {
		return 0, fmt.Errorf("db: invalidate excess messaging pairing codes: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ListActiveMessagingPairingCodesForUpdate returns the connection's active codes (unconsumed, not
// invalidated, unexpired) with row locks held until the tx ends — the pairing handler verifies a
// candidate code against this set.
func ListActiveMessagingPairingCodesForUpdate(ctx context.Context, tx pgx.Tx, tenantID, connectionID string) ([]MessagingPairingCodeRow, error) {
	q := `SELECT ` + messagingPairingCodeCols + ` FROM messaging_pairing_codes
		WHERE tenant_id = $1 AND connection_id = $2
			AND consumed_at IS NULL AND invalidated_at IS NULL AND expires_at > now()
		ORDER BY created_at DESC, id DESC
		FOR UPDATE`
	rows, err := tx.Query(ctx, q, tenantID, connectionID)
	if err != nil {
		return nil, fmt.Errorf("db: list active messaging pairing codes: %w", err)
	}
	defer rows.Close()
	var out []MessagingPairingCodeRow
	for rows.Next() {
		r, serr := scanMessagingPairingCode(rows.Scan)
		if serr != nil {
			return nil, serr
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list active messaging pairing codes: %w", err)
	}
	return out, nil
}

// GetMessagingPairingCode loads one pairing code by id.
func GetMessagingPairingCode(ctx context.Context, tx pgx.Tx, tenantID, id string) (MessagingPairingCodeRow, error) {
	q := `SELECT ` + messagingPairingCodeCols + ` FROM messaging_pairing_codes WHERE tenant_id = $1 AND id = $2`
	got, err := scanMessagingPairingCode(tx.QueryRow(ctx, q, tenantID, id).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingPairingCodeRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingPairingCodeRow{}, fmt.Errorf("db: get messaging pairing code: %w", err)
	}
	return got, nil
}

// ConsumeMessagingPairingCode stamps consumed_at + consumed_link_id on an otherwise-active code.
// Zero rows means the code was consumed, invalidated or expired between list and consume (a lost
// race) and is reported as ErrNotFound.
func ConsumeMessagingPairingCode(ctx context.Context, tx pgx.Tx, tenantID, id, linkID string) error {
	q := `UPDATE messaging_pairing_codes SET consumed_at = now(), consumed_link_id = $3
		WHERE tenant_id = $1 AND id = $2
			AND consumed_at IS NULL AND invalidated_at IS NULL AND expires_at > now()`
	tag, err := tx.Exec(ctx, q, tenantID, id, linkID)
	if err != nil {
		return fmt.Errorf("db: consume messaging pairing code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetActiveMessagingLinkByPlatformUser loads the connection's active (non-revoked) link for a
// platform user. ErrNotFound when there is none — the gatekeeper's unknown-sender path.
func GetActiveMessagingLinkByPlatformUser(ctx context.Context, tx pgx.Tx, tenantID, connectionID, platformUserID string) (MessagingLinkRow, error) {
	q := `SELECT ` + messagingLinkCols + ` FROM messaging_links
		WHERE tenant_id = $1 AND connection_id = $2 AND platform_user_id = $3 AND revoked_at IS NULL`
	got, err := scanMessagingLink(tx.QueryRow(ctx, q, tenantID, connectionID, platformUserID).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingLinkRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingLinkRow{}, fmt.Errorf("db: get active messaging link: %w", err)
	}
	return got, nil
}

// UpsertMessagingLinkFromPairing inserts or refreshes the (connection, platform_user_id) link:
// platform DM ref, display name, the code's creator as orchicon_user_id, the live role snapshot,
// and revoked_at cleared (a re-pair revives a revoked link). When an existing link CHANGES owner,
// its threads are deactivated in the same tx — a conversation must never silently switch owner.
// Returns the link row and whether it was created by this call.
func UpsertMessagingLinkFromPairing(ctx context.Context, tx pgx.Tx, tenantID string, row MessagingLinkRow) (MessagingLinkRow, bool, error) {
	roles, err := json.Marshal(orEmptySlice(row.RoleSnapshot))
	if err != nil {
		return MessagingLinkRow{}, false, fmt.Errorf("db: marshal role_snapshot: %w", err)
	}
	// Lock the existing row so a concurrent re-pair cannot interleave.
	var existingID, existingOwner string
	exists := true
	qe := `SELECT id, orchicon_user_id FROM messaging_links
		WHERE tenant_id = $1 AND connection_id = $2 AND platform_user_id = $3 FOR UPDATE`
	switch err := tx.QueryRow(ctx, qe, tenantID, row.ConnectionID, row.PlatformUserID).Scan(&existingID, &existingOwner); {
	case errors.Is(err, pgx.ErrNoRows):
		exists = false
	case err != nil:
		return MessagingLinkRow{}, false, fmt.Errorf("db: lock messaging link: %w", err)
	}
	if exists && existingOwner != row.OrchiconUserID {
		if _, err := tx.Exec(ctx, `UPDATE messaging_threads SET active = false, updated_at = now()
			WHERE tenant_id = $1 AND link_id = $2`, tenantID, existingID); err != nil {
			return MessagingLinkRow{}, false, fmt.Errorf("db: deactivate messaging threads on re-pair: %w", err)
		}
	}
	q := `INSERT INTO messaging_links (id, tenant_id, connection_id, platform_user_id, platform_dm_ref,
			platform_display_name, orchicon_user_id, role_snapshot)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (connection_id, platform_user_id) DO UPDATE SET
			platform_dm_ref = EXCLUDED.platform_dm_ref,
			platform_display_name = EXCLUDED.platform_display_name,
			orchicon_user_id = EXCLUDED.orchicon_user_id,
			role_snapshot = EXCLUDED.role_snapshot,
			revoked_at = NULL,
			updated_at = now()
		RETURNING ` + messagingLinkCols
	got, err := scanMessagingLink(tx.QueryRow(ctx, q,
		row.ID, tenantID, row.ConnectionID, row.PlatformUserID, row.PlatformDMRef,
		row.PlatformDisplayName, row.OrchiconUserID, roles).Scan)
	if err != nil {
		return MessagingLinkRow{}, false, fmt.Errorf("db: upsert messaging link from pairing: %w", err)
	}
	return got, exists, nil
}

// CreateMessagingDelivery inserts a delivery-queue row (the bridge's writer, epic task 3; exists
// here so the queue schema round-trips and the retry index is exercised).
func CreateMessagingDelivery(ctx context.Context, tx pgx.Tx, tenantID, id, linkID, kind string, payload []byte) error {
	if len(payload) == 0 {
		payload = []byte(`{}`)
	}
	q := `INSERT INTO messaging_deliveries (id, tenant_id, link_id, kind, payload)
		VALUES ($1, $2, $3, $4, $5)`
	if _, err := tx.Exec(ctx, q, id, tenantID, linkID, kind, payload); err != nil {
		return fmt.Errorf("db: create messaging delivery: %w", err)
	}
	return nil
}

// RecordMessagingInboundSeen inserts the dedupe row (ON CONFLICT DO NOTHING — a redelivery is not
// an error).
func RecordMessagingInboundSeen(ctx context.Context, tx pgx.Tx, tenantID, connectionID, platformMessageID string) error {
	q := `INSERT INTO messaging_inbound_seen (tenant_id, connection_id, platform_message_id)
		VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`
	if _, err := tx.Exec(ctx, q, tenantID, connectionID, platformMessageID); err != nil {
		return fmt.Errorf("db: record messaging inbound seen: %w", err)
	}
	return nil
}

// --- Messaging epic, task 3 (bridge): threads, dedupe claim, delivery queue ------------

// ClaimMessagingInboundSeen inserts the dedupe row and reports whether THIS call inserted it
// (false = the platform message id was already seen; the bridge drops it silently). Same
// ON CONFLICT DO NOTHING shape as RecordMessagingInboundSeen.
func ClaimMessagingInboundSeen(ctx context.Context, tx pgx.Tx, tenantID, connectionID, platformMessageID string) (bool, error) {
	q := `INSERT INTO messaging_inbound_seen (tenant_id, connection_id, platform_message_id)
		VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`
	tag, err := tx.Exec(ctx, q, tenantID, connectionID, platformMessageID)
	if err != nil {
		return false, fmt.Errorf("db: claim messaging inbound seen: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// GetActiveMessagingThread loads the active thread row for (link, thread ref). The DM root's ref
// coalesces to ” so both shapes share one unique key. ErrNotFound when the thread does not exist.
func GetActiveMessagingThread(ctx context.Context, tx pgx.Tx, tenantID, linkID, threadRef string) (MessagingThreadRow, error) {
	q := `SELECT id, tenant_id, link_id, platform_thread_ref, conversation_id, active, created_at, updated_at
		FROM messaging_threads
		WHERE tenant_id = $1 AND link_id = $2 AND COALESCE(platform_thread_ref, '') = $3 AND active
		ORDER BY created_at DESC LIMIT 1`
	got, err := scanMessagingThread(tx.QueryRow(ctx, q, tenantID, linkID, threadRef).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingThreadRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingThreadRow{}, fmt.Errorf("db: get active messaging thread: %w", err)
	}
	return got, nil
}

// DeactivateMessagingThread deactivates the (link, thread ref)'s active rows — called before
// creating a replacement thread so the unique active-key never collides. No-op when none exist.
func DeactivateMessagingThread(ctx context.Context, tx pgx.Tx, tenantID, linkID, threadRef string) error {
	q := `UPDATE messaging_threads SET active = false, updated_at = now()
		WHERE tenant_id = $1 AND link_id = $2 AND COALESCE(platform_thread_ref, '') = $3 AND active`
	if _, err := tx.Exec(ctx, q, tenantID, linkID, threadRef); err != nil {
		return fmt.Errorf("db: deactivate messaging thread: %w", err)
	}
	return nil
}

// MessagingDeliveryRow is one messaging_deliveries row.
type MessagingDeliveryRow struct {
	ID              string
	TenantID        string
	LinkID          string
	Kind            string
	Payload         []byte
	Status          string
	Attempts        int
	NextAttemptAt   *time.Time
	LastError       string
	PlatformMsgRef  []byte
	SourceMessageID string
	Seq             int
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

const messagingDeliveryCols = `id, tenant_id, link_id, kind, payload, status, attempts, next_attempt_at,
	last_error, platform_msg_ref, source_message_id, seq, created_at, updated_at`

func scanMessagingDelivery(scan func(dest ...any) error) (MessagingDeliveryRow, error) {
	var r MessagingDeliveryRow
	err := scan(&r.ID, &r.TenantID, &r.LinkID, &r.Kind, &r.Payload, &r.Status, &r.Attempts,
		&r.NextAttemptAt, &r.LastError, &r.PlatformMsgRef, &r.SourceMessageID, &r.Seq,
		&r.CreatedAt, &r.UpdatedAt)
	return r, err
}

// InsertMessagingDelivery inserts a queue row, honouring the (link, source_message_id, seq) unique
// index. It reports whether THIS call inserted it: false means the same final chunk already exists
// (the live watcher and the poller race on seq=1; the loser's insert is a no-op).
func InsertMessagingDelivery(ctx context.Context, tx pgx.Tx, tenantID string, r MessagingDeliveryRow) (bool, error) {
	if len(r.Payload) == 0 {
		r.Payload = []byte(`{}`)
	}
	q := `INSERT INTO messaging_deliveries (id, tenant_id, link_id, kind, payload, source_message_id, seq)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT DO NOTHING`
	tag, err := tx.Exec(ctx, q, r.ID, tenantID, r.LinkID, r.Kind, r.Payload, r.SourceMessageID, r.Seq)
	if err != nil {
		return false, fmt.Errorf("db: insert messaging delivery: %w", err)
	}
	// ON CONFLICT DO NOTHING reports zero affected rows on a conflict. The boolean must come from
	// RowsAffected(): returning a constant true made every caller's "did THIS call insert it?"
	// check always win the race, so a duplicate final could be enqueued twice.
	return tag.RowsAffected() == 1, nil
}

// GetMessagingDelivery loads one delivery row by id.
func GetMessagingDelivery(ctx context.Context, tx pgx.Tx, tenantID, id string) (MessagingDeliveryRow, error) {
	q := `SELECT ` + messagingDeliveryCols + ` FROM messaging_deliveries WHERE tenant_id = $1 AND id = $2`
	got, err := scanMessagingDelivery(tx.QueryRow(ctx, q, tenantID, id).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingDeliveryRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingDeliveryRow{}, fmt.Errorf("db: get messaging delivery: %w", err)
	}
	return got, nil
}

// ListDueMessagingDeliveries returns the due rows for one tenant, in per-link creation order,
// head-of-line: a row whose link has an EARLIER undelivered row still waiting for a retry is not
// returned, so per-link order is preserved across retries.
func ListDueMessagingDeliveries(ctx context.Context, tx pgx.Tx, tenantID string, limit int) ([]MessagingDeliveryRow, error) {
	q := `SELECT d.id, d.tenant_id, d.link_id, d.kind, d.payload, d.status, d.attempts, d.next_attempt_at,
		d.last_error, d.platform_msg_ref, d.source_message_id, d.seq, d.created_at, d.updated_at
		FROM messaging_deliveries d
		WHERE d.tenant_id = $1 AND d.status IN ('pending','retrying')
		  AND (d.next_attempt_at IS NULL OR d.next_attempt_at <= now())
		  AND NOT EXISTS (SELECT 1 FROM messaging_deliveries e
			WHERE e.link_id = d.link_id AND e.status IN ('pending','retrying')
			  AND (e.created_at, e.seq) < (d.created_at, d.seq)
			  AND e.next_attempt_at > now())
		ORDER BY d.created_at, d.seq LIMIT $2`
	rows, err := tx.Query(ctx, q, tenantID, limit)
	if err != nil {
		return nil, fmt.Errorf("db: list due messaging deliveries: %w", err)
	}
	defer rows.Close()
	var out []MessagingDeliveryRow
	for rows.Next() {
		got, err := scanMessagingDelivery(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, got)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list due messaging deliveries: %w", err)
	}
	return out, nil
}

// MarkMessagingDeliveryDelivered stamps the row delivered, recording the platform ref and an
// optional note (e.g. "dropped: …" for a live edit that failed and will not be retried).
func MarkMessagingDeliveryDelivered(ctx context.Context, tx pgx.Tx, tenantID, id string, ref []byte, note string) error {
	q := `UPDATE messaging_deliveries SET status = 'delivered', platform_msg_ref = $3, last_error = $4, updated_at = now()
		WHERE tenant_id = $1 AND id = $2`
	if _, err := tx.Exec(ctx, q, tenantID, id, ref, note); err != nil {
		return fmt.Errorf("db: mark messaging delivery delivered: %w", err)
	}
	return nil
}

// MarkMessagingDeliveryRetry schedules another attempt (exponential backoff or the platform's
// Retry-After; the caller computes next).
func MarkMessagingDeliveryRetry(ctx context.Context, tx pgx.Tx, tenantID, id string, attempts int, next time.Time, lastErr string) error {
	q := `UPDATE messaging_deliveries SET status = 'retrying', attempts = $3, next_attempt_at = $4, last_error = $5, updated_at = now()
		WHERE tenant_id = $1 AND id = $2`
	if _, err := tx.Exec(ctx, q, tenantID, id, attempts, next, lastErr); err != nil {
		return fmt.Errorf("db: mark messaging delivery retry: %w", err)
	}
	return nil
}

// MarkMessagingDeliveryDeadLetter stops retrying a permanently failing row.
func MarkMessagingDeliveryDeadLetter(ctx context.Context, tx pgx.Tx, tenantID, id string, attempts int, lastErr string) error {
	q := `UPDATE messaging_deliveries SET status = 'dead_letter', attempts = $3, last_error = $4, updated_at = now()
		WHERE tenant_id = $1 AND id = $2`
	if _, err := tx.Exec(ctx, q, tenantID, id, attempts, lastErr); err != nil {
		return fmt.Errorf("db: mark messaging delivery dead letter: %w", err)
	}
	return nil
}

// ListDeadLetterMessagingDeliveries returns the newest dead-lettered deliveries of one
// connection (join through the link), for the status page "Recent delivery failures" table
// (messaging epic 9/11). limit <= 0 means 50.
func ListDeadLetterMessagingDeliveries(ctx context.Context, tx pgx.Tx, tenantID, connectionID string, limit int) ([]MessagingDeliveryRow, error) {
	if limit <= 0 {
		limit = 50
	}
	q := `SELECT d.id, d.tenant_id, d.link_id, d.kind, d.payload, d.status, d.attempts, d.next_attempt_at,
		d.last_error, d.platform_msg_ref, d.source_message_id, d.seq, d.created_at, d.updated_at
		FROM messaging_deliveries d
		JOIN messaging_links l ON l.id = d.link_id
		WHERE d.tenant_id = $1 AND l.connection_id = $2 AND d.status = 'dead_letter'
		ORDER BY d.updated_at DESC LIMIT $3`
	rows, err := tx.Query(ctx, q, tenantID, connectionID, limit)
	if err != nil {
		return nil, fmt.Errorf("db: list dead letter messaging deliveries: %w", err)
	}
	defer rows.Close()
	var out []MessagingDeliveryRow
	for rows.Next() {
		got, err := scanMessagingDelivery(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, got)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list dead letter messaging deliveries: %w", err)
	}
	return out, nil
}

// RequeueMessagingDelivery moves one dead_letter row back to pending (attempts reset, next
// attempt due immediately) so the worker loop picks it up again. ErrNotFound when the row is
// missing or not dead_lettered.
func RequeueMessagingDelivery(ctx context.Context, tx pgx.Tx, tenantID, id string) (MessagingDeliveryRow, error) {
	q := `UPDATE messaging_deliveries SET status = 'pending', attempts = 0, next_attempt_at = NULL,
		last_error = '', updated_at = now()
		WHERE tenant_id = $1 AND id = $2 AND status = 'dead_letter'
		RETURNING ` + messagingDeliveryCols
	got, err := scanMessagingDelivery(tx.QueryRow(ctx, q, tenantID, id).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingDeliveryRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingDeliveryRow{}, fmt.Errorf("db: requeue messaging delivery: %w", err)
	}
	return got, nil
}

// ListActiveMessagingFullsendGrants returns the not-yet-expired fullsend grants whose link belongs
// to the connection, earliest expiry first (messaging epic 9/11 status page chips).
func ListActiveMessagingFullsendGrants(ctx context.Context, tx pgx.Tx, tenantID, connectionID string, now time.Time) ([]MessagingFullsendGrantRow, error) {
	q := `SELECT g.id, g.tenant_id, g.conversation_id, g.link_id, g.expires_at, g.created_at
		FROM messaging_fullsend_grants g
		JOIN messaging_links l ON l.id = g.link_id
		WHERE g.tenant_id = $1 AND l.connection_id = $2 AND g.expires_at > $3
		ORDER BY g.expires_at`
	rows, err := tx.Query(ctx, q, tenantID, connectionID, now)
	if err != nil {
		return nil, fmt.Errorf("db: list active messaging fullsend grants: %w", err)
	}
	defer rows.Close()
	var out []MessagingFullsendGrantRow
	for rows.Next() {
		var r MessagingFullsendGrantRow
		if err := rows.Scan(&r.ID, &r.TenantID, &r.ConversationID, &r.LinkID, &r.ExpiresAt, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list active messaging fullsend grants: %w", err)
	}
	return out, nil
}

// CoalesceMessagingLiveEdit updates the PENDING live-edit row that targets the given placeholder
// delivery, or inserts a fresh one when there is none yet. Live edits coalesce: only the newest
// text of a streaming turn is ever in the queue.
func CoalesceMessagingLiveEdit(ctx context.Context, tx pgx.Tx, tenantID, linkID, targetDeliveryID string, payload []byte) (string, error) {
	q := `UPDATE messaging_deliveries SET payload = $3, updated_at = now()
		WHERE tenant_id = $1 AND link_id = $2 AND kind = 'edit' AND status = 'pending'
		  AND source_message_id = '' AND payload->>'target_delivery_id' = $4
		  AND (payload->>'live')::boolean
		RETURNING id`
	var id string
	err := tx.QueryRow(ctx, q, tenantID, linkID, payload, targetDeliveryID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("db: coalesce messaging live edit: %w", err)
	}
	id = NewID()
	iq := `INSERT INTO messaging_deliveries (id, tenant_id, link_id, kind, payload)
		VALUES ($1, $2, $3, 'edit', $4)`
	if _, err := tx.Exec(ctx, iq, id, tenantID, linkID, payload); err != nil {
		return "", fmt.Errorf("db: insert messaging live edit: %w", err)
	}
	return id, nil
}

// SupersedeMessagingLiveEdits marks the pending live edits of a placeholder as delivered with the
// "superseded" note: the final reply replaces them, so they are never sent.
func SupersedeMessagingLiveEdits(ctx context.Context, tx pgx.Tx, tenantID, targetDeliveryID string) error {
	q := `UPDATE messaging_deliveries SET status = 'delivered', last_error = 'superseded', updated_at = now()
		WHERE tenant_id = $1 AND kind = 'edit' AND status = 'pending' AND source_message_id = ''
		  AND payload->>'target_delivery_id' = $2`
	if _, err := tx.Exec(ctx, q, tenantID, targetDeliveryID); err != nil {
		return fmt.Errorf("db: supersede messaging live edits: %w", err)
	}
	return nil
}

// MessagingUndeliveredReply is one persisted final (or stale partial) assistant reply the bridge
// still has to deliver.
type MessagingUndeliveredReply struct {
	ThreadID       string
	LinkID         string
	ConnectionID   string
	ChatRef        string // the link's platform DM ref
	ThreadRef      *string
	ConversationID string
	MessageID      string
	Final          bool
	CreatedAt      time.Time
}

// ListUndeliveredMessagingReplies returns final assistant messages created after their thread's
// creation with no delivery row yet, plus stale partials (a turn interrupted by a restart — older
// than staleBefore and never finalized) so NO reply is ever lost.
func ListUndeliveredMessagingReplies(ctx context.Context, tx pgx.Tx, tenantID string, staleBefore time.Time, limit int) ([]MessagingUndeliveredReply, error) {
	q := `SELECT t.id, t.link_id, l.connection_id, l.platform_dm_ref, t.platform_thread_ref, t.conversation_id,
		m.id, COALESCE(m.metadata->>'final','') = 'true', m.created_at
		FROM messaging_threads t
		JOIN messaging_links l ON l.id = t.link_id AND l.tenant_id = t.tenant_id AND l.revoked_at IS NULL
		JOIN ask_orchicon_messages m ON m.tenant_id = t.tenant_id AND m.conversation_id = t.conversation_id
			AND m.role = 'assistant' AND m.created_at > t.created_at
		WHERE t.tenant_id = $1 AND t.active
		  AND (COALESCE(m.metadata->>'final','') = 'true' OR m.created_at < $2)
		  AND NOT EXISTS (SELECT 1 FROM messaging_deliveries d
			WHERE d.link_id = t.link_id AND d.source_message_id = m.id)
		ORDER BY m.created_at LIMIT $3`
	rows, err := tx.Query(ctx, q, tenantID, staleBefore, limit)
	if err != nil {
		return nil, fmt.Errorf("db: list undelivered messaging replies: %w", err)
	}
	defer rows.Close()
	var out []MessagingUndeliveredReply
	for rows.Next() {
		var r MessagingUndeliveredReply
		if err := rows.Scan(&r.ThreadID, &r.LinkID, &r.ConnectionID, &r.ChatRef, &r.ThreadRef,
			&r.ConversationID, &r.MessageID, &r.Final, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("db: scan undelivered messaging reply: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list undelivered messaging replies: %w", err)
	}
	return out, nil
}

// FindMessagingLinkByPlatformUser loads the (connection, platform_user_id) link whether or not
// it is revoked. ErrNotFound when there is none. Used by the self-test cleanup, which must see
// links revoked by an earlier run too (plan §5e).
func FindMessagingLinkByPlatformUser(ctx context.Context, tx pgx.Tx, tenantID, connectionID, platformUserID string) (MessagingLinkRow, error) {
	q := `SELECT ` + messagingLinkCols + ` FROM messaging_links
		WHERE tenant_id = $1 AND connection_id = $2 AND platform_user_id = $3`
	got, err := scanMessagingLink(tx.QueryRow(ctx, q, tenantID, connectionID, platformUserID).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingLinkRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingLinkRow{}, fmt.Errorf("db: find messaging link by platform user: %w", err)
	}
	return got, nil
}

// ListMessagingThreadConversationIDs returns every conversation id referenced by the link's
// threads, active or revoked (self-test cleanup deletes them all; plan §5e).
func ListMessagingThreadConversationIDs(ctx context.Context, tx pgx.Tx, tenantID, linkID string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT conversation_id FROM messaging_threads
		WHERE tenant_id = $1 AND link_id = $2`, tenantID, linkID)
	if err != nil {
		return nil, fmt.Errorf("db: list messaging thread conversation ids: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("db: scan messaging thread conversation id: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: iterate messaging thread conversation ids: %w", err)
	}
	return out, nil
}

// DeleteMessagingLink removes a messaging_links row; its messaging_threads cascade (FK
// ON DELETE CASCADE) so callers must still delete the referenced conversations. Idempotent.
func DeleteMessagingLink(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM messaging_links WHERE tenant_id = $1 AND id = $2`,
		tenantID, id); err != nil {
		return fmt.Errorf("db: delete messaging link: %w", err)
	}
	return nil
}
