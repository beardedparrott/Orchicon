package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// --- identities (extended in Phase 9) -------------------------------------

// IdentityRow is the data-access shape of an identities table row.
type IdentityRow struct {
	ID           string
	TenantID     string
	Subject      string
	DisplayName  string
	IdentityType string
	Status       string
	Version      int
	CreatedAt    time.Time
	UpdatedAt    time.Time
	// Username is the local-account login handle bound to this identity via local_credentials,
	// populated by the LEFT JOIN on the identity read paths (GetIdentity/ListIdentities).
	Username string
}

// GetOrCreateIdentity finds an identity by (tenant_id, subject), or creates one if none exists.
func GetOrCreateIdentity(ctx context.Context, tx pgx.Tx, tenantID, subject, displayName, identityType string) (IdentityRow, bool, error) {
	const sel = `SELECT id, tenant_id, subject, display_name, identity_type, status, version,
		created_at, updated_at
		FROM identities WHERE tenant_id = $1 AND subject = $2`
	var r IdentityRow
	err := tx.QueryRow(ctx, sel, tenantID, subject).Scan(
		&r.ID, &r.TenantID, &r.Subject, &r.DisplayName, &r.IdentityType, &r.Status,
		&r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if err == nil {
		return r, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return IdentityRow{}, false, fmt.Errorf("db: get identity: %w", err)
	}
	row := IdentityRow{
		ID:           NewID(),
		TenantID:     tenantID,
		Subject:      subject,
		DisplayName:  displayName,
		IdentityType: identityType,
		Status:       "active",
	}
	const ins = `INSERT INTO identities (id, tenant_id, subject, display_name, identity_type, status)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, tenant_id, subject, display_name, identity_type, status, version, created_at, updated_at`
	err = tx.QueryRow(ctx, ins, row.ID, row.TenantID, row.Subject, nullableStr(row.DisplayName),
		row.IdentityType, row.Status).Scan(
		&row.ID, &row.TenantID, &row.Subject, &row.DisplayName, &row.IdentityType, &row.Status,
		&row.Version, &row.CreatedAt, &row.UpdatedAt,
	)
	if err != nil {
		return IdentityRow{}, false, fmt.Errorf("db: create identity: %w", err)
	}
	return row, true, nil
}

// GetIdentity fetches a single identity by id within the tenant scope.
func GetIdentity(ctx context.Context, tx pgx.Tx, tenantID, id string) (IdentityRow, error) {
	const q = `SELECT i.id, i.tenant_id, i.subject, i.display_name, i.identity_type,
		i.status, i.version, i.created_at, i.updated_at, lc.username
		FROM identities i
		LEFT JOIN local_credentials lc
			ON lc.tenant_id = i.tenant_id AND lc.identity_id = i.id
		WHERE i.id = $1 AND i.tenant_id = $2`
	var r IdentityRow
	var username *string
	err := tx.QueryRow(ctx, q, id, tenantID).Scan(
		&r.ID, &r.TenantID, &r.Subject, &r.DisplayName, &r.IdentityType,
		&r.Status, &r.Version, &r.CreatedAt, &r.UpdatedAt, &username,
	)
	if username != nil {
		r.Username = *username
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return IdentityRow{}, ErrNotFound
	}
	if err != nil {
		return IdentityRow{}, fmt.Errorf("db: get identity: %w", err)
	}
	return r, nil
}

// ListIdentitiesFilter scopes a list query to a tenant.
type ListIdentitiesFilter struct {
	TenantID string
	PageSize int
	AfterID  string
}

// ListIdentities returns a page of identities for the tenant.
func ListIdentities(ctx context.Context, tx pgx.Tx, f ListIdentitiesFilter) ([]IdentityRow, error) {
	if f.PageSize <= 0 || f.PageSize > 1000 {
		f.PageSize = 100
	}
	const q = `SELECT i.id, i.tenant_id, i.subject, i.display_name, i.identity_type,
		i.status, i.version, i.created_at, i.updated_at, lc.username
		FROM identities i
		LEFT JOIN local_credentials lc
			ON lc.tenant_id = i.tenant_id AND lc.identity_id = i.id
		WHERE i.tenant_id = $1 AND ($2 = '' OR i.id > $2)
		ORDER BY i.id ASC LIMIT $3`
	rows, err := tx.Query(ctx, q, f.TenantID, f.AfterID, f.PageSize)
	if err != nil {
		return nil, fmt.Errorf("db: list identities: %w", err)
	}
	defer rows.Close()
	var out []IdentityRow
	for rows.Next() {
		var r IdentityRow
		var username *string
		if err := rows.Scan(&r.ID, &r.TenantID, &r.Subject, &r.DisplayName, &r.IdentityType,
			&r.Status, &r.Version, &r.CreatedAt, &r.UpdatedAt, &username); err != nil {
			return nil, fmt.Errorf("db: scan identity: %w", err)
		}
		if username != nil {
			r.Username = *username
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateIdentity inserts a new identity row for the tenant.
func CreateIdentity(ctx context.Context, tx pgx.Tx, r IdentityRow) (IdentityRow, error) {
	if r.ID == "" {
		r.ID = NewID()
	}
	if r.Status == "" {
		r.Status = "active"
	}
	if r.IdentityType == "" {
		r.IdentityType = "user"
	}
	const q = `INSERT INTO identities (id, tenant_id, subject, display_name, identity_type, status)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, tenant_id, subject, display_name, identity_type, status, version, created_at, updated_at`
	err := tx.QueryRow(ctx, q, r.ID, r.TenantID, r.Subject, nullableStr(r.DisplayName),
		r.IdentityType, r.Status).Scan(
		&r.ID, &r.TenantID, &r.Subject, &r.DisplayName, &r.IdentityType, &r.Status,
		&r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return IdentityRow{}, fmt.Errorf("db: create identity: %w", err)
	}
	return r, nil
}

// UpdateIdentityDisplayName edits an identity's display name with optimistic concurrency.
func UpdateIdentityDisplayName(ctx context.Context, tx pgx.Tx, tenantID, id, displayName string, expectedVersion int) (IdentityRow, error) {
	const q = `UPDATE identities SET display_name = $1, updated_at = now(), version = version + 1
		WHERE tenant_id = $2 AND id = $3 AND ($4 < 0 OR version = $4)
		RETURNING id, tenant_id, subject, display_name, identity_type, status, version, created_at, updated_at`
	var r IdentityRow
	err := tx.QueryRow(ctx, q, nullableStr(displayName), tenantID, id, expectedVersion).Scan(
		&r.ID, &r.TenantID, &r.Subject, &r.DisplayName, &r.IdentityType, &r.Status,
		&r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return IdentityRow{}, ErrNotFound
	}
	if err != nil {
		return IdentityRow{}, fmt.Errorf("db: update identity display name: %w", err)
	}
	return r, nil
}

// SetIdentityStatus flips an identity between "active" and "disabled" with optimistic concurrency
// (expectedVersion < 0 disables the check).
func SetIdentityStatus(ctx context.Context, tx pgx.Tx, tenantID, id, status string, expectedVersion int) (IdentityRow, error) {
	const q = `UPDATE identities SET status = $1, updated_at = now(), version = version + 1
		WHERE tenant_id = $2 AND id = $3 AND ($4 < 0 OR version = $4)
		RETURNING id, tenant_id, subject, display_name, identity_type, status, version, created_at, updated_at`
	var r IdentityRow
	err := tx.QueryRow(ctx, q, status, tenantID, id, expectedVersion).Scan(
		&r.ID, &r.TenantID, &r.Subject, &r.DisplayName, &r.IdentityType, &r.Status,
		&r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return IdentityRow{}, ErrNotFound
	}
	if err != nil {
		return IdentityRow{}, fmt.Errorf("db: set identity status: %w", err)
	}
	return r, nil
}

// DeleteIdentity hard-deletes an identity plus the dependent rows that reference it.
func DeleteIdentity(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	for _, q := range []string{
		`DELETE FROM role_bindings WHERE tenant_id = $1 AND identity_id = $2`,
		`DELETE FROM api_keys WHERE tenant_id = $1 AND identity_id = $2`,
		`DELETE FROM local_credentials WHERE tenant_id = $1 AND identity_id = $2`,
	} {
		if _, err := tx.Exec(ctx, q, tenantID, id); err != nil {
			return fmt.Errorf("db: delete identity dependents: %w", err)
		}
	}
	const q = `DELETE FROM identities WHERE tenant_id = $1 AND id = $2`
	ct, err := tx.Exec(ctx, q, tenantID, id)
	if err != nil {
		return fmt.Errorf("db: delete identity: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- tenants (no tenant_id; admin reads cross-tenant via a BYPASSRLS-free
// direct read on the tenants table which has no RLS by design) ---------

// TenantRow is the data-access shape of a tenants table row.
type TenantRow struct {
	ID        string
	Slug      string
	Name      string
	Status    string
	Version   int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ListTenants returns a page of tenants.
func ListTenants(ctx context.Context, p *Pool, pageSize int, afterID string) ([]TenantRow, error) {
	if pageSize <= 0 || pageSize > 1000 {
		pageSize = 100
	}
	const q = `SELECT id, slug, name, status, version, created_at, updated_at
		FROM tenants
		WHERE ($1 = '' OR id > $1)
		ORDER BY id ASC LIMIT $2`
	rows, err := p.Query(ctx, q, afterID, pageSize)
	if err != nil {
		return nil, fmt.Errorf("db: list tenants: %w", err)
	}
	defer rows.Close()
	var out []TenantRow
	for rows.Next() {
		var r TenantRow
		if err := rows.Scan(&r.ID, &r.Slug, &r.Name, &r.Status, &r.Version, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("db: scan tenant: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateTenant inserts a new tenant row within the caller's transaction.
func CreateTenant(ctx context.Context, tx pgx.Tx, slug, name, budgetEnvelopeJSON string) (TenantRow, error) {
	if budgetEnvelopeJSON == "" {
		budgetEnvelopeJSON = "{}"
	}
	const q = `INSERT INTO tenants (id, slug, name, status, budget_envelope, version)
		VALUES ($1, $2, $3, 'active', $4::jsonb, 1)
		RETURNING id, slug, name, status, version, created_at, updated_at`
	id := newULID()
	row := tx.QueryRow(ctx, q, id, slug, name, budgetEnvelopeJSON)
	var r TenantRow
	if err := row.Scan(&r.ID, &r.Slug, &r.Name, &r.Status, &r.Version, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return TenantRow{}, fmt.Errorf("db: insert tenant: %w", err)
	}
	return r, nil
}

// --- roles -----------------------------------------------------------------

// RoleRow is the data-access shape of a roles table row.
type RoleRow struct {
	ID           string
	TenantID     string
	Name         string
	Scope        string
	ScopeRef     string
	Entitlements []string
	Version      int
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// scanEntitlements scans a jsonb column into a []string slice. pgx
// scans jsonb into []byte by default; this helper unmarshals it.
func scanEntitlements(src []byte) []string {
	if len(src) == 0 {
		return nil
	}
	var es []string
	if err := json.Unmarshal(src, &es); err != nil {
		return nil
	}
	return es
}

// CreateRole inserts a new role.
func CreateRole(ctx context.Context, tx pgx.Tx, r RoleRow) (RoleRow, error) {
	if r.ID == "" {
		r.ID = NewID()
	}
	if r.Scope == "" {
		r.Scope = "tenant"
	}
	ent, err := json.Marshal(r.Entitlements)
	if err != nil {
		return RoleRow{}, fmt.Errorf("db: marshal entitlements: %w", err)
	}
	const q = `INSERT INTO roles (id, tenant_id, name, scope, scope_ref, entitlements)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, tenant_id, name, scope, scope_ref, entitlements, version, created_at, updated_at`
	var entBytes []byte
	err = tx.QueryRow(ctx, q, r.ID, r.TenantID, r.Name, r.Scope, r.ScopeRef, ent).Scan(
		&r.ID, &r.TenantID, &r.Name, &r.Scope, &r.ScopeRef, &entBytes, &r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return RoleRow{}, fmt.Errorf("db: create role: %w", err)
	}
	r.Entitlements = scanEntitlements(entBytes)
	return r, nil
}

// GetRole fetches a single role by id within the tenant scope.
func GetRole(ctx context.Context, tx pgx.Tx, tenantID, id string) (RoleRow, error) {
	const q = `SELECT id, tenant_id, name, scope, scope_ref, entitlements, version,
		created_at, updated_at
		FROM roles WHERE id = $1 AND tenant_id = $2`
	var r RoleRow
	var entBytes []byte
	err := tx.QueryRow(ctx, q, id, tenantID).Scan(
		&r.ID, &r.TenantID, &r.Name, &r.Scope, &r.ScopeRef, &entBytes, &r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return RoleRow{}, ErrNotFound
	}
	if err != nil {
		return RoleRow{}, fmt.Errorf("db: get role: %w", err)
	}
	r.Entitlements = scanEntitlements(entBytes)
	return r, nil
}

// UpdateRole edits a role's name and entitlements with optimistic concurrency (expectedVersion < 0
// disables the version check).
func UpdateRole(ctx context.Context, tx pgx.Tx, tenantID, id, name string, entitlements []string, expectedVersion int) (RoleRow, error) {
	ent, err := json.Marshal(entitlements)
	if err != nil {
		return RoleRow{}, fmt.Errorf("db: marshal entitlements: %w", err)
	}
	const q = `UPDATE roles SET name = $1, entitlements = $2, updated_at = now(), version = version + 1
		WHERE tenant_id = $3 AND id = $4 AND ($5 < 0 OR version = $5)
		RETURNING id, tenant_id, name, scope, scope_ref, entitlements, version, created_at, updated_at`
	var r RoleRow
	var entBytes []byte
	err = tx.QueryRow(ctx, q, name, ent, tenantID, id, expectedVersion).Scan(
		&r.ID, &r.TenantID, &r.Name, &r.Scope, &r.ScopeRef, &entBytes, &r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return RoleRow{}, ErrNotFound
	}
	if err != nil {
		return RoleRow{}, fmt.Errorf("db: update role: %w", err)
	}
	r.Entitlements = scanEntitlements(entBytes)
	return r, nil
}

// DeleteRole hard-deletes a role.
func DeleteRole(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	const q = `DELETE FROM roles WHERE tenant_id = $1 AND id = $2`
	ct, err := tx.Exec(ctx, q, tenantID, id)
	if err != nil {
		return fmt.Errorf("db: delete role: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteRoleBindingsByRole removes all role bindings referencing a role within the tenant scope.
func DeleteRoleBindingsByRole(ctx context.Context, tx pgx.Tx, tenantID, roleID string) error {
	const q = `DELETE FROM role_bindings WHERE tenant_id = $1 AND role_id = $2`
	if _, err := tx.Exec(ctx, q, tenantID, roleID); err != nil {
		return fmt.Errorf("db: delete role bindings by role: %w", err)
	}
	return nil
}

// ListRoles returns a page of roles for the tenant.
func ListRoles(ctx context.Context, tx pgx.Tx, tenantID string, pageSize int, afterID string) ([]RoleRow, error) {
	if pageSize <= 0 || pageSize > 1000 {
		pageSize = 100
	}
	const q = `SELECT id, tenant_id, name, scope, scope_ref, entitlements, version,
		created_at, updated_at
		FROM roles
		WHERE tenant_id = $1 AND ($2 = '' OR id > $2)
		ORDER BY id ASC LIMIT $3`
	rows, err := tx.Query(ctx, q, tenantID, afterID, pageSize)
	if err != nil {
		return nil, fmt.Errorf("db: list roles: %w", err)
	}
	defer rows.Close()
	var out []RoleRow
	for rows.Next() {
		var r RoleRow
		var entBytes []byte
		if err := rows.Scan(&r.ID, &r.TenantID, &r.Name, &r.Scope, &r.ScopeRef, &entBytes,
			&r.Version, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("db: scan role: %w", err)
		}
		r.Entitlements = scanEntitlements(entBytes)
		out = append(out, r)
	}
	return out, rows.Err()
}

// --- role_bindings ---------------------------------------------------------

// RoleBindingRow is the data-access shape of a role_bindings table row.
type RoleBindingRow struct {
	ID         string
	TenantID   string
	IdentityID string
	RoleID     string
	Scope      string
	ScopeRef   string
	CreatedAt  time.Time
}

// CreateRoleBinding attaches a role to an identity within a scope.
func CreateRoleBinding(ctx context.Context, tx pgx.Tx, b RoleBindingRow) (RoleBindingRow, error) {
	if b.ID == "" {
		b.ID = NewID()
	}
	if b.Scope == "" {
		b.Scope = "tenant"
	}
	const q = `INSERT INTO role_bindings (id, tenant_id, identity_id, role_id, scope, scope_ref)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, tenant_id, identity_id, role_id, scope, scope_ref, created_at`
	err := tx.QueryRow(ctx, q, b.ID, b.TenantID, b.IdentityID, b.RoleID, b.Scope, b.ScopeRef).Scan(
		&b.ID, &b.TenantID, &b.IdentityID, &b.RoleID, &b.Scope, &b.ScopeRef, &b.CreatedAt,
	)
	if err != nil {
		return RoleBindingRow{}, fmt.Errorf("db: create role binding: %w", err)
	}
	return b, nil
}

// DeleteRoleBinding removes a role binding by id within the tenant scope.
func DeleteRoleBinding(ctx context.Context, tx pgx.Tx, tenantID, id string) error {
	const q = `DELETE FROM role_bindings WHERE id = $1 AND tenant_id = $2`
	ct, err := tx.Exec(ctx, q, id, tenantID)
	if err != nil {
		return fmt.Errorf("db: delete role binding: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetRoleBinding fetches a single role binding by id within the tenant
// scope (used to snapshot before/after for the audit trail).
func GetRoleBinding(ctx context.Context, tx pgx.Tx, tenantID, id string) (RoleBindingRow, error) {
	const q = `SELECT id, tenant_id, identity_id, role_id, scope, scope_ref, created_at
		FROM role_bindings WHERE id = $1 AND tenant_id = $2`
	var b RoleBindingRow
	err := tx.QueryRow(ctx, q, id, tenantID).Scan(
		&b.ID, &b.TenantID, &b.IdentityID, &b.RoleID, &b.Scope, &b.ScopeRef, &b.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return RoleBindingRow{}, ErrNotFound
	}
	if err != nil {
		return RoleBindingRow{}, fmt.Errorf("db: get role binding: %w", err)
	}
	return b, nil
}

// ListRoleBindings returns a page of role bindings for the tenant,
// optionally filtered by identity.
func ListRoleBindings(ctx context.Context, tx pgx.Tx, tenantID, identityID string, pageSize int, afterID string) ([]RoleBindingRow, error) {
	if pageSize <= 0 || pageSize > 1000 {
		pageSize = 100
	}
	q := `SELECT id, tenant_id, identity_id, role_id, scope, scope_ref, created_at
		FROM role_bindings
		WHERE tenant_id = $1 AND ($2 = '' OR identity_id = $2) AND ($3 = '' OR id > $3)
		ORDER BY id ASC LIMIT $4`
	rows, err := tx.Query(ctx, q, tenantID, identityID, afterID, pageSize)
	if err != nil {
		return nil, fmt.Errorf("db: list role bindings: %w", err)
	}
	defer rows.Close()
	var out []RoleBindingRow
	for rows.Next() {
		var r RoleBindingRow
		if err := rows.Scan(&r.ID, &r.TenantID, &r.IdentityID, &r.RoleID, &r.Scope, &r.ScopeRef, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("db: scan role binding: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListIdentityEntitlements returns the set of entitlements granted to an identity across all its
// active role bindings, plus the direct scopes on any API keys (the latter enforced at the API-key.
func ListIdentityEntitlements(ctx context.Context, tx pgx.Tx, tenantID, identityID string) (ents []string, isAdmin bool, err error) {
	const q = `SELECT r.name, r.entitlements
		FROM role_bindings b
		JOIN roles r ON r.id = b.role_id
		WHERE b.tenant_id = $1 AND b.identity_id = $2`
	rows, err := tx.Query(ctx, q, tenantID, identityID)
	if err != nil {
		return nil, false, fmt.Errorf("db: list entitlements: %w", err)
	}
	defer rows.Close()
	seen := map[string]struct{}{}
	for rows.Next() {
		var name string
		var entBytes []byte
		if err := rows.Scan(&name, &entBytes); err != nil {
			return nil, false, fmt.Errorf("db: scan entitlements: %w", err)
		}
		if name == "admin" {
			isAdmin = true
		}
		var es []string
		if err := json.Unmarshal(entBytes, &es); err == nil {
			for _, e := range es {
				if _, ok := seen[e]; !ok {
					seen[e] = struct{}{}
					ents = append(ents, e)
				}
			}
		}
	}
	return ents, isAdmin, rows.Err()
}

// --- api_keys --------------------------------------------------------------

// ApiKeyRow is the data-access shape of an api_keys table row.
type ApiKeyRow struct {
	ID         string
	TenantID   string
	IdentityID string
	Name       string
	KeyPrefix  string
	KeyHash    string
	Scopes     []string
	Status     string
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	Version    int
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// CreateApiKey inserts a new hashed API key.
func CreateApiKey(ctx context.Context, tx pgx.Tx, r ApiKeyRow) (ApiKeyRow, error) {
	if r.ID == "" {
		r.ID = NewID()
	}
	if r.Status == "" {
		r.Status = "active"
	}
	scopes, err := json.Marshal(r.Scopes)
	if err != nil {
		return ApiKeyRow{}, fmt.Errorf("db: marshal scopes: %w", err)
	}
	var scopesBytes []byte
	const q = `INSERT INTO api_keys (id, tenant_id, identity_id, name, key_prefix, key_hash, scopes, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, tenant_id, identity_id, name, key_prefix, key_hash, scopes, status, expires_at, last_used_at, version, created_at, updated_at`
	err = tx.QueryRow(ctx, q, r.ID, r.TenantID, r.IdentityID, r.Name, r.KeyPrefix, r.KeyHash, scopes, r.Status, r.ExpiresAt).Scan(
		&r.ID, &r.TenantID, &r.IdentityID, &r.Name, &r.KeyPrefix, &r.KeyHash, &scopesBytes, &r.Status, &r.ExpiresAt,
		&r.LastUsedAt, &r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return ApiKeyRow{}, fmt.Errorf("db: create api key: %w", err)
	}
	r.Scopes = scanEntitlements(scopesBytes)
	return r, nil
}

// GetApiKey fetches a single API key by id within the tenant scope.
func GetApiKey(ctx context.Context, tx pgx.Tx, tenantID, id string) (ApiKeyRow, error) {
	const q = `SELECT id, tenant_id, identity_id, name, key_prefix, key_hash, scopes, status, expires_at,
		last_used_at, version, created_at, updated_at
		FROM api_keys WHERE id = $1 AND tenant_id = $2`
	var r ApiKeyRow
	var scopesBytes []byte
	err := tx.QueryRow(ctx, q, id, tenantID).Scan(
		&r.ID, &r.TenantID, &r.IdentityID, &r.Name, &r.KeyPrefix, &r.KeyHash, &scopesBytes, &r.Status, &r.ExpiresAt,
		&r.LastUsedAt, &r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApiKeyRow{}, ErrNotFound
	}
	if err != nil {
		return ApiKeyRow{}, fmt.Errorf("db: get api key: %w", err)
	}
	r.Scopes = scanEntitlements(scopesBytes)
	return r, nil
}

// ListApiKeysFilter narrows ListApiKeysFiltered results.
type ListApiKeysFilter struct {
	IdentityID        string
	Search            string
	Status            string
	IncludeAutomation bool
}

// ListApiKeys returns a page of API keys for the tenant, optionally
// filtered by identity. Kept as a thin wrapper for callers that do not pass filters.
func ListApiKeys(ctx context.Context, tx pgx.Tx, tenantID, identityID string, pageSize int, afterID string) ([]ApiKeyRow, error) {
	return ListApiKeysFiltered(ctx, tx, tenantID, ListApiKeysFilter{
		IdentityID:        identityID,
		IncludeAutomation: true,
	}, pageSize, afterID)
}

// ListApiKeysFiltered returns a page of API keys for the tenant applying optional identity,
// status, search (case-insensitive substring on name or key_prefix), and automation-key filters.
// Machine-minted per-run keys ("automation:run:*") are excluded unless f.IncludeAutomation is true.
func ListApiKeysFiltered(ctx context.Context, tx pgx.Tx, tenantID string, f ListApiKeysFilter, pageSize int, afterID string) ([]ApiKeyRow, error) {
	if pageSize <= 0 || pageSize > 1001 {
		pageSize = 100
	}
	const q = `SELECT id, tenant_id, identity_id, name, key_prefix, key_hash, scopes, status, expires_at,
		last_used_at, version, created_at, updated_at
		FROM api_keys
		WHERE tenant_id = $1
			AND ($2 = '' OR identity_id = $2)
			AND ($3 = '' OR id > $3)
			AND ($4 = '' OR status = $4)
			AND ($5 = '' OR name ILIKE '%' || $5 || '%' OR key_prefix ILIKE '%' || $5 || '%')
			AND ($6 OR name NOT LIKE 'automation:run:%')
		ORDER BY id ASC LIMIT $7`
	rows, err := tx.Query(ctx, q, tenantID, f.IdentityID, afterID, f.Status, f.Search, f.IncludeAutomation, pageSize)
	if err != nil {
		return nil, fmt.Errorf("db: list api keys: %w", err)
	}
	defer rows.Close()
	var out []ApiKeyRow
	for rows.Next() {
		var r ApiKeyRow
		var scopesBytes []byte
		if err := rows.Scan(&r.ID, &r.TenantID, &r.IdentityID, &r.Name, &r.KeyPrefix, &r.KeyHash,
			&scopesBytes, &r.Status, &r.ExpiresAt, &r.LastUsedAt, &r.Version, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("db: scan api key: %w", err)
		}
		r.Scopes = scanEntitlements(scopesBytes)
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateApiKeyStatus sets the status (e.g. "revoked") with optimistic
// concurrency.
func UpdateApiKeyStatus(ctx context.Context, tx pgx.Tx, tenantID, id, status string, expectedVersion int) (ApiKeyRow, error) {
	const q = `UPDATE api_keys SET status = $1, updated_at = now(), version = version + 1
		WHERE tenant_id = $2 AND id = $3 AND version = $4
		RETURNING id, tenant_id, identity_id, name, key_prefix, key_hash, scopes, status, expires_at, last_used_at, version, created_at, updated_at`
	var r ApiKeyRow
	var scopesBytes []byte
	err := tx.QueryRow(ctx, q, status, tenantID, id, expectedVersion).Scan(
		&r.ID, &r.TenantID, &r.IdentityID, &r.Name, &r.KeyPrefix, &r.KeyHash, &scopesBytes, &r.Status, &r.ExpiresAt,
		&r.LastUsedAt, &r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApiKeyRow{}, ErrNotFound
	}
	if err != nil {
		return ApiKeyRow{}, fmt.Errorf("db: update api key: %w", err)
	}
	r.Scopes = scanEntitlements(scopesBytes)
	return r, nil
}

// RotateApiKeyHash replaces the hash + prefix (the plaintext is shown
// once to the caller) and bumps the version.
func RotateApiKeyHash(ctx context.Context, tx pgx.Tx, tenantID, id, prefix, hash string, expectedVersion int) (ApiKeyRow, error) {
	const q = `UPDATE api_keys SET key_prefix = $1, key_hash = $2, status = 'active', updated_at = now(), version = version + 1
		WHERE tenant_id = $3 AND id = $4 AND version = $5
		RETURNING id, tenant_id, identity_id, name, key_prefix, key_hash, scopes, status, expires_at, last_used_at, version, created_at, updated_at`
	var r ApiKeyRow
	var scopesBytes []byte
	err := tx.QueryRow(ctx, q, prefix, hash, tenantID, id, expectedVersion).Scan(
		&r.ID, &r.TenantID, &r.IdentityID, &r.Name, &r.KeyPrefix, &r.KeyHash, &scopesBytes, &r.Status, &r.ExpiresAt,
		&r.LastUsedAt, &r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApiKeyRow{}, ErrNotFound
	}
	if err != nil {
		return ApiKeyRow{}, fmt.Errorf("db: rotate api key: %w", err)
	}
	r.Scopes = scanEntitlements(scopesBytes)
	return r, nil
}

// LookupApiKeyByHash finds an active API key by its hash (no tenant scope — the key identifies the
// tenant).
func LookupApiKeyByHash(ctx context.Context, p *Pool, hash string) (ApiKeyRow, error) {
	const q = `SELECT id, tenant_id, identity_id, name, key_prefix, key_hash, scopes, status, expires_at,
		last_used_at, version, created_at, updated_at
		FROM api_keys WHERE key_hash = $1 AND status = 'active' AND (expires_at IS NULL OR expires_at > now())`
	var r ApiKeyRow
	var scopesBytes []byte
	err := p.QueryRow(ctx, q, hash).Scan(
		&r.ID, &r.TenantID, &r.IdentityID, &r.Name, &r.KeyPrefix, &r.KeyHash, &scopesBytes, &r.Status, &r.ExpiresAt,
		&r.LastUsedAt, &r.Version, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApiKeyRow{}, ErrNotFound
	}
	if err != nil {
		return ApiKeyRow{}, fmt.Errorf("db: lookup api key: %w", err)
	}
	r.Scopes = scanEntitlements(scopesBytes)
	return r, nil
}

// TouchApiKeyLastUsed records the last-used timestamp. Best-effort; the
// middleware does not fail the request if this update loses.
func TouchApiKeyLastUsed(ctx context.Context, p *Pool, id string) {
	const q = `UPDATE api_keys SET last_used_at = now() WHERE id = $1`
	_, _ = p.Exec(ctx, q, id)
}
