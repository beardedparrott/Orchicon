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
	ID                 string
	TenantID           string
	ConnectionID       string
	PlatformUserID     string
	PlatformDMRef      string
	OrchiconUserID     string
	RoleSnapshot       []string
	DefaultProjectID   string
	DefaultMode        string
	DefaultModelRef    *string
	FavouriteModelRefs []string
	AlertPrefs         []byte // raw JSON object
	QuietHoursStart    string
	QuietHoursEnd      string
	QuietHoursTZ       string
	FullsendTTLSeconds int
	RevokedAt          *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

const messagingLinkCols = `id, tenant_id, connection_id, platform_user_id, platform_dm_ref,
	orchicon_user_id, role_snapshot, default_project_id, default_mode, default_model_ref,
	favourite_model_refs, alert_prefs, quiet_hours_start, quiet_hours_end, quiet_hours_tz,
	fullsend_ttl_seconds, revoked_at, created_at, updated_at`

func scanMessagingLink(scan func(dest ...any) error) (MessagingLinkRow, error) {
	var r MessagingLinkRow
	var roles, favs []byte
	err := scan(&r.ID, &r.TenantID, &r.ConnectionID, &r.PlatformUserID, &r.PlatformDMRef,
		&r.OrchiconUserID, &roles, &r.DefaultProjectID, &r.DefaultMode, &r.DefaultModelRef,
		&favs, &r.AlertPrefs, &r.QuietHoursStart, &r.QuietHoursEnd, &r.QuietHoursTZ,
		&r.FullsendTTLSeconds, &r.RevokedAt, &r.CreatedAt, &r.UpdatedAt)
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
			orchicon_user_id, role_snapshot, default_project_id, default_mode, default_model_ref,
			favourite_model_refs, alert_prefs, quiet_hours_start, quiet_hours_end, quiet_hours_tz,
			fullsend_ttl_seconds)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, COALESCE($16, 7200))
		RETURNING ` + messagingLinkCols
	ttl := row.FullsendTTLSeconds
	if ttl == 0 {
		ttl = 7200
	}
	got, err := scanMessagingLink(tx.QueryRow(ctx, q,
		row.ID, tenantID, row.ConnectionID, row.PlatformUserID, row.PlatformDMRef,
		row.OrchiconUserID, roles, row.DefaultProjectID, row.DefaultMode, row.DefaultModelRef,
		favs, alertPrefs, row.QuietHoursStart, row.QuietHoursEnd, row.QuietHoursTZ, ttl).Scan)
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
