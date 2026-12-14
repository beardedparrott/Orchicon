package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/slack"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/secrets"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Secrets is the slice of the tenant secrets store the service needs. Values go in through here and
// never leave through here (the service only records secret ids).
type Secrets interface {
	Create(ctx context.Context, tenantID, name, value, description string) (secrets.Secret, error)
	Update(ctx context.Context, tenantID, id string, value *string, description *string) (secrets.Secret, error)
	Delete(ctx context.Context, tenantID, id string) error
	BatchGetForValidation(ctx context.Context, tenantID string, ids []string) error
	DecryptForInjection(ctx context.Context, tenantID string, ids []string) (map[string]string, error)
}

// Runtime is the slice of the channels Manager the service needs.
type Runtime interface {
	Sync(ctx context.Context, cfg channels.ConnectionConfig, enabled bool)
	Stop(id string)
	Status(id string) (channels.Status, bool)
	// Connector returns the live connector for a connection when the Manager has it running
	// (self-test asserts against the real *slack.Connector). False when not started.
	Connector(id string) (channels.Connector, bool)
}

// Service implements apiv1connect.MessagingServiceHandler.
type Service struct {
	apiv1connect.UnimplementedMessagingServiceHandler
	pool    *db.Pool
	secrets Secrets
	rt      Runtime
	log     *slog.Logger
	// slackOpts configures the Slack connector used by ValidateCredentials (API URL override in
	// tests; default in production). Installed via SetSlackOptions.
	slackOpts slack.Options
	// bridge is the messaging bridge RunSelfTest posts alerts and the permission card through.
	// Installed via SetBridge; nil makes the user self-test steps report "bridge not wired".
	bridge SelfTestBridge
	// kinds is the set of connector kinds registered in the channels registry (ListConnectorKinds,
	// epic 9/11). Installed via SetConnectorKinds.
	kinds map[string]bool
}

// SetSlackOptions installs the Slack connector options used by ValidateCredentials.
func (s *Service) SetSlackOptions(o slack.Options) { s.slackOpts = o }

// SetBridge installs the bridge RunSelfTest drives for the fake alert and permission card.
func (s *Service) SetBridge(b SelfTestBridge) { s.bridge = b }

// SetConnectorKinds records which connector kinds are registered (ListConnectorKinds, epic 9/11).
func (s *Service) SetConnectorKinds(kinds []string) {
	m := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		m[k] = true
	}
	s.kinds = m
}

var _ apiv1connect.MessagingServiceHandler = (*Service)(nil)

// New returns the MessagingService.
func New(pool *db.Pool, sec Secrets, rt Runtime, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{pool: pool, secrets: sec, rt: rt, log: log}
}

// allowedCredentialKeys maps a connection kind to the credential keys it accepts.
var allowedCredentialKeys = map[string][]string{
	channels.KindSlack:    {"bot_token", "app_token", "test_user_token"},
	channels.KindDiscord:  {"bot_token"},
	channels.KindTelegram: {"bot_token"},
}

// credentialKeyAllowed reports whether kind accepts key.
func credentialKeyAllowed(kind, key string) bool {
	for _, k := range allowedCredentialKeys[kind] {
		if k == key {
			return true
		}
	}
	return false
}

// secretName derives the tenant-secret name for a credential: MSG_<KIND>_<SUFFIX>_<KEY> upper-cased,
// where SUFFIX is the last 10 alnum chars of the connection id. It must pass secrets.ValidateName.
func secretName(kind, connID, key string) string {
	suffix := connID
	if len(suffix) > 10 {
		// Last 10 alphanumeric chars.
		var b strings.Builder
		for i := len(suffix) - 1; i >= 0 && b.Len() < 10; i-- {
			if isAlnum(suffix[i]) {
				b.WriteByte(suffix[i])
			}
		}
		suffix = b.String()
	}
	name := strings.ToUpper(fmt.Sprintf("MSG_%s_%s_%s", kind, suffix, key))
	name = strings.NewReplacer("-", "_", ".", "_").Replace(name)
	return name
}

func isAlnum(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// --- helpers ---------------------------------------------------------------------

func requireTenant(ctx context.Context) (string, error) {
	id := tenant.FromContext(ctx)
	if id == "" {
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("no tenant in context"))
	}
	return id, nil
}

// recordAudit writes an actor-based audit row in the caller's tx (mirrors
// internal/askorchicon/service.go recordAudit).
func recordAudit(ctx context.Context, tx pgx.Tx, tenantID, action, targetType, targetID string, before, after json.RawMessage) error {
	e := auth.ActorFromContext(ctx)
	if e.TenantID == "" {
		e.TenantID = tenantID
	}
	e.Action = action
	e.TargetType = targetType
	e.TargetID = targetID
	e.Before = before
	e.After = after
	return audit.Record(ctx, tx, e)
}

// mapErr translates store/validation errors into connect errors.
func mapErr(op string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, db.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case strings.Contains(err.Error(), "KEK not configured"):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	default:
		return connect.NewError(connect.CodeInternal, fmt.Errorf("%s: %w", op, err))
	}
}

func invalid(format string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...))
}

// sortedKeys returns the map's keys in sorted order (deterministic credential lists).
func sortedKeys(m map[string]db.MessagingCredentialSecret) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// syncRuntime resolves the connection's credentials and hands them to the Manager. Never logs them.
func (s *Service) syncRuntime(ctx context.Context, tenantID string, row db.MessagingConnectionRow) {
	if s.rt == nil {
		return
	}
	creds, err := s.resolveCredentials(ctx, tenantID, row)
	if err != nil {
		s.log.Warn("messaging: credential resolution failed for connection sync",
			"connection", row.ID, "error", err)
		creds = map[string]string{}
	}
	cfg := channels.ConnectionConfig{
		ID:          row.ID,
		TenantID:    tenantID,
		Kind:        row.Kind,
		DisplayName: row.DisplayName,
		Credentials: creds,
	}
	s.rt.Sync(ctx, cfg, row.Enabled)
}

// resolveCredentials decrypts a connection's credential secrets into a key→value map. The values
// are used to drive the runtime and self-test and are never logged or returned by any RPC.
func (s *Service) resolveCredentials(ctx context.Context, tenantID string, row db.MessagingConnectionRow) (map[string]string, error) {
	ids := make([]string, 0, len(row.CredentialSecrets))
	for _, c := range row.CredentialSecrets {
		ids = append(ids, c.SecretID)
	}
	creds := map[string]string{}
	if len(ids) == 0 {
		return creds, nil
	}
	byName, err := s.secrets.DecryptForInjection(ctx, tenantID, ids)
	if err != nil {
		return nil, err
	}
	for k := range row.CredentialSecrets {
		// DecryptForInjection returns name -> value; find the value for this key's secret.
		name := secretName(row.Kind, row.ID, k)
		if v, ok := byName[name]; ok {
			creds[k] = v
		}
	}
	return creds, nil
}

// --- RPCs ------------------------------------------------------------------------

// ListConnections returns all connections in the tenant.
func (s *Service) ListConnections(ctx context.Context, _ *connect.Request[apiv1.ListConnectionsRequest]) (*connect.Response[apiv1.ListConnectionsResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("list connections", err)
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListMessagingConnections(ctx, ttx.Tx, tenantID)
	if err != nil {
		return nil, mapErr("list connections", err)
	}
	out := &apiv1.ListConnectionsResponse{}
	for _, r := range rows {
		out.Connections = append(out.Connections, connectionView(r))
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("list connections", err)
	}
	return connect.NewResponse(out), nil
}

// CreateConnection stores credential values in the tenant secrets store, inserts the row, audits, and
// syncs the runtime when enabled. Credential values NEVER appear in the response.
func (s *Service) CreateConnection(ctx context.Context, req *connect.Request[apiv1.CreateConnectionRequest]) (*connect.Response[apiv1.CreateConnectionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	if !channels.ValidKind(msg.Kind) {
		return nil, invalid("kind %q must be one of slack|discord|telegram", msg.Kind)
	}
	if len(msg.DisplayName) > 100 {
		return nil, invalid("display_name must be at most 100 characters")
	}
	for key := range msg.CredentialValues {
		if !credentialKeyAllowed(msg.Kind, key) {
			return nil, invalid("credential key %q is not allowed for kind %q", key, msg.Kind)
		}
	}
	for key := range msg.CredentialSecretIds {
		if !credentialKeyAllowed(msg.Kind, key) {
			return nil, invalid("credential key %q is not allowed for kind %q", key, msg.Kind)
		}
	}
	connID := db.NewID()

	// 1. Create owned secrets FIRST (each in its own tx inside the secrets store).
	createdSecrets := map[string]string{} // key -> secret id
	for key, value := range msg.CredentialValues {
		name := secretName(msg.Kind, connID, key)
		if err := secrets.ValidateName(name); err != nil {
			return nil, mapErr("create connection", err)
		}
		sec, err := s.secrets.Create(ctx, tenantID, name, value,
			fmt.Sprintf("messaging %s connection %s %s", msg.Kind, connID, key))
		if err != nil {
			return nil, mapErr("create connection", err)
		}
		createdSecrets[key] = sec.ID
	}

	// 2. Validate referenced pre-existing secret ids.
	referenced := map[string]string{}
	for key, id := range msg.CredentialSecretIds {
		if id == "" {
			continue
		}
		referenced[key] = id
	}
	if len(referenced) > 0 {
		ids := make([]string, 0, len(referenced))
		for _, id := range referenced {
			ids = append(ids, id)
		}
		if err := s.secrets.BatchGetForValidation(ctx, tenantID, ids); err != nil {
			s.rollbackSecrets(ctx, tenantID, createdSecrets)
			return nil, mapErr("create connection", err)
		}
	}

	// 3. Insert the row + audit in one tenant tx.
	creds := map[string]db.MessagingCredentialSecret{}
	for key, id := range createdSecrets {
		creds[key] = db.MessagingCredentialSecret{SecretID: id, Owned: true}
	}
	for key, id := range referenced {
		if _, exists := creds[key]; !exists {
			creds[key] = db.MessagingCredentialSecret{SecretID: id, Owned: false}
		}
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		s.rollbackSecrets(ctx, tenantID, createdSecrets)
		return nil, mapErr("create connection", err)
	}
	row, err := db.CreateMessagingConnection(ctx, ttx.Tx, tenantID, db.MessagingConnectionRow{
		ID:                connID,
		TenantID:          tenantID,
		Kind:              msg.Kind,
		DisplayName:       msg.DisplayName,
		Enabled:           msg.Enabled,
		CredentialSecrets: creds,
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		s.rollbackSecrets(ctx, tenantID, createdSecrets)
		return nil, mapErr("create connection", err)
	}
	after, _ := json.Marshal(snapshotConnection(row))
	if err := recordAudit(ctx, ttx.Tx, tenantID, "messaging.connection.created", "messaging_connection", connID, nil, after); err != nil {
		_ = ttx.Rollback(ctx)
		s.rollbackSecrets(ctx, tenantID, createdSecrets)
		return nil, mapErr("create connection", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		s.rollbackSecrets(ctx, tenantID, createdSecrets)
		return nil, mapErr("create connection", err)
	}

	// 4. Act on the enabled flag.
	s.syncRuntime(ctx, tenantID, row)

	return connect.NewResponse(&apiv1.CreateConnectionResponse{Connection: connectionView(row)}), nil
}

// rollbackSecrets best-effort deletes secrets created before a failed insert.
func (s *Service) rollbackSecrets(ctx context.Context, tenantID string, created map[string]string) {
	for _, id := range created {
		if err := s.secrets.Delete(ctx, tenantID, id); err != nil {
			s.log.Warn("messaging: rollback secret delete failed", "secret", id, "error", err)
		}
	}
}

// UpdateConnection updates display name / enabled / credentials. An empty-string credential value
// removes the key; a non-empty value rotates (owned) or creates (non-owned) the secret.
func (s *Service) UpdateConnection(ctx context.Context, req *connect.Request[apiv1.UpdateConnectionRequest]) (*connect.Response[apiv1.UpdateConnectionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	if msg.Id == "" {
		return nil, invalid("id is required")
	}
	for key := range msg.CredentialValues {
		if !credentialKeyAllowed(allowedKindFor(ctx, s, tenantID, msg.Id), key) {
			return nil, invalid("credential key %q is not allowed for this connection's kind", key)
		}
	}

	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("update connection", err)
	}
	defer ttx.Rollback(ctx)
	before, err := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, msg.Id)
	if err != nil {
		return nil, mapErr("update connection", err)
	}

	fields := db.UpdateMessagingConnectionFields{}
	if msg.DisplayName != nil {
		if len(*msg.DisplayName) > 100 {
			return nil, invalid("display_name must be at most 100 characters")
		}
		fields.DisplayName = msg.DisplayName
	}
	if msg.Enabled != nil {
		fields.Enabled = msg.Enabled
	}

	// Credential changes: rotate / create / remove. Done BEFORE the tx so secret failures don't
	// leave a half-updated row; the row update carries the new map.
	creds := map[string]db.MessagingCredentialSecret{}
	for k, v := range before.CredentialSecrets {
		creds[k] = v
	}
	newOwnedSecrets := map[string]string{} // key -> secret id created here (for rollback on failure)
	for key, value := range msg.CredentialValues {
		if value == "" {
			// Remove the key.
			if c, ok := creds[key]; ok && c.Owned {
				if derr := s.secrets.Delete(ctx, tenantID, c.SecretID); derr != nil {
					s.log.Warn("messaging: secret delete failed on credential removal", "secret", c.SecretID, "error", derr)
				}
			}
			delete(creds, key)
			continue
		}
		if c, ok := creds[key]; ok && c.Owned {
			// Rotate the existing owned secret.
			newVal := value
			if _, uerr := s.secrets.Update(ctx, tenantID, c.SecretID, &newVal, nil); uerr != nil {
				return nil, mapErr("update connection", uerr)
			}
			continue
		}
		// Non-owned or absent: create a new owned secret.
		name := secretName(before.Kind, before.ID, key)
		if serr := secrets.ValidateName(name); serr != nil {
			return nil, mapErr("update connection", serr)
		}
		sec, cerr := s.secrets.Create(ctx, tenantID, name, value,
			fmt.Sprintf("messaging %s connection %s %s", before.Kind, before.ID, key))
		if cerr != nil {
			return nil, mapErr("update connection", cerr)
		}
		newOwnedSecrets[key] = sec.ID
		creds[key] = db.MessagingCredentialSecret{SecretID: sec.ID, Owned: true}
	}
	for key, id := range msg.CredentialSecretIds {
		if id == "" {
			continue
		}
		if c, ok := creds[key]; ok && c.Owned && c.SecretID != id {
			if derr := s.secrets.Delete(ctx, tenantID, c.SecretID); derr != nil {
				s.log.Warn("messaging: secret delete failed on repoint", "secret", c.SecretID, "error", derr)
			}
		}
		creds[key] = db.MessagingCredentialSecret{SecretID: id, Owned: false}
	}
	fields.CredentialSecrets = &creds

	row, err := db.UpdateMessagingConnection(ctx, ttx.Tx, tenantID, msg.Id, fields)
	if err != nil {
		s.rollbackSecrets(ctx, tenantID, newOwnedSecrets)
		return nil, mapErr("update connection", err)
	}
	beforeJSON, _ := json.Marshal(snapshotConnection(before))
	afterJSON, _ := json.Marshal(snapshotConnection(row))
	if err := recordAudit(ctx, ttx.Tx, tenantID, "messaging.connection.updated", "messaging_connection", msg.Id, beforeJSON, afterJSON); err != nil {
		s.rollbackSecrets(ctx, tenantID, newOwnedSecrets)
		return nil, mapErr("update connection", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		s.rollbackSecrets(ctx, tenantID, newOwnedSecrets)
		return nil, mapErr("update connection", err)
	}

	s.syncRuntime(ctx, tenantID, row)
	return connect.NewResponse(&apiv1.UpdateConnectionResponse{Connection: connectionView(row)}), nil
}

// allowedKindFor loads the connection's kind for credential-key validation.
func allowedKindFor(ctx context.Context, s *Service, tenantID, id string) string {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return ""
	}
	defer ttx.Rollback(ctx)
	row, err := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, id)
	if err != nil {
		return ""
	}
	return row.Kind
}

// DeleteConnection deletes the row (cascades), audits, stops the runtime, and deletes owned secrets.
func (s *Service) DeleteConnection(ctx context.Context, req *connect.Request[apiv1.DeleteConnectionRequest]) (*connect.Response[apiv1.DeleteConnectionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.Id == "" {
		return nil, invalid("id is required")
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("delete connection", err)
	}
	before, err := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapErr("delete connection", err)
	}
	if err := db.DeleteMessagingConnection(ctx, ttx.Tx, tenantID, req.Msg.Id); err != nil {
		return nil, mapErr("delete connection", err)
	}
	beforeJSON, _ := json.Marshal(snapshotConnection(before))
	if err := recordAudit(ctx, ttx.Tx, tenantID, "messaging.connection.deleted", "messaging_connection", req.Msg.Id, beforeJSON, nil); err != nil {
		return nil, mapErr("delete connection", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("delete connection", err)
	}

	if s.rt != nil {
		s.rt.Stop(req.Msg.Id)
	}
	// Best-effort delete of owned secrets (logged, not fatal).
	for _, c := range before.CredentialSecrets {
		if !c.Owned {
			continue
		}
		if derr := s.secrets.Delete(ctx, tenantID, c.SecretID); derr != nil {
			s.log.Warn("messaging: owned secret delete failed after connection delete",
				"secret", c.SecretID, "error", derr)
		}
	}
	return connect.NewResponse(&apiv1.DeleteConnectionResponse{}), nil
}

// GetConnectionStatus returns the live Manager status when the connection is running, else the last
// persisted row values (live=false). The row must exist in the tenant (no cross-tenant probing).
func (s *Service) GetConnectionStatus(ctx context.Context, req *connect.Request[apiv1.GetConnectionStatusRequest]) (*connect.Response[apiv1.GetConnectionStatusResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.Id == "" {
		return nil, invalid("id is required")
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("get connection status", err)
	}
	defer ttx.Rollback(ctx)
	row, err := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapErr("get connection status", err)
	}
	st := &apiv1.MessagingConnectionStatus{ConnectionId: row.ID}
	if s.rt != nil {
		if live, ok := s.rt.Status(req.Msg.Id); ok {
			st.State = string(live.State)
			st.LastError = live.LastError
			st.Restarts = int32(live.Restarts)
			if !live.LastEventAt.IsZero() {
				st.LastEventAt = timestamppb.New(live.LastEventAt)
			}
			if !live.Since.IsZero() {
				st.Since = timestamppb.New(live.Since)
			}
			st.Live = true
		}
	}
	if !st.Live {
		st.State = row.Status
		st.LastError = row.LastError
		if row.LastEventAt != nil {
			st.LastEventAt = timestamppb.New(*row.LastEventAt)
		}
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("get connection status", err)
	}
	return connect.NewResponse(&apiv1.GetConnectionStatusResponse{Status: st}), nil
}

// ListLinks returns links, optionally filtered by connection and including revoked ones.
func (s *Service) ListLinks(ctx context.Context, req *connect.Request[apiv1.ListLinksRequest]) (*connect.Response[apiv1.ListLinksResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("list links", err)
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListMessagingLinks(ctx, ttx.Tx, tenantID, req.Msg.ConnectionId, req.Msg.IncludeRevoked)
	if err != nil {
		return nil, mapErr("list links", err)
	}
	out := &apiv1.ListLinksResponse{}
	for _, r := range rows {
		out.Links = append(out.Links, linkView(r))
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("list links", err)
	}
	return connect.NewResponse(out), nil
}

// UpdateLink validates and applies per-link defaults. Revoked links are refused.
func (s *Service) UpdateLink(ctx context.Context, req *connect.Request[apiv1.UpdateLinkRequest]) (*connect.Response[apiv1.UpdateLinkResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	if msg.Id == "" {
		return nil, invalid("id is required")
	}

	// Validate favourites: max 10, no duplicates, model-ref shape.
	if msg.FavouriteModelRefs != nil {
		favs := msg.FavouriteModelRefs.Refs
		if len(favs) > 10 {
			return nil, invalid("favourite_model_refs: max 10 entries")
		}
		seen := map[string]bool{}
		for _, f := range favs {
			if seen[f] {
				return nil, invalid("favourite_model_refs: duplicate entry %q", f)
			}
			seen[f] = true
			if err := validateModelRef(f); err != nil {
				return nil, invalid("favourite_model_refs: %v", err)
			}
		}
	}
	if msg.DefaultModelRef != nil && *msg.DefaultModelRef != "" {
		if err := validateModelRef(*msg.DefaultModelRef); err != nil {
			return nil, invalid("default_model_ref: %v", err)
		}
	}
	// Quiet hours: both-or-neither HH:MM, valid IANA tz.
	if msg.QuietHours != nil {
		qh := msg.QuietHours
		if (qh.Start == "") != (qh.End == "") {
			return nil, invalid("quiet_hours: start and end must be set together")
		}
		if qh.Start != "" {
			if _, perr := time.Parse("15:04", qh.Start); perr != nil {
				return nil, invalid("quiet_hours.start: %q is not HH:MM", qh.Start)
			}
			if _, perr := time.Parse("15:04", qh.End); perr != nil {
				return nil, invalid("quiet_hours.end: %q is not HH:MM", qh.End)
			}
		}
		if qh.Tz != "" {
			if _, terr := time.LoadLocation(qh.Tz); terr != nil {
				return nil, invalid("quiet_hours.tz: %q is not a valid IANA timezone", qh.Tz)
			}
		}
	}
	if msg.FullsendTtlSeconds != nil {
		ttl := *msg.FullsendTtlSeconds
		if ttl < 60 || ttl > 86400 {
			return nil, invalid("fullsend_ttl_seconds must be in [60, 86400]")
		}
	}
	if msg.AlertPrefsJson != nil {
		var m map[string]any
		if jerr := json.Unmarshal([]byte(*msg.AlertPrefsJson), &m); jerr != nil {
			return nil, invalid("alert_prefs_json must be a JSON object")
		}
	}

	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("update link", err)
	}
	defer ttx.Rollback(ctx)
	before, err := db.GetMessagingLink(ctx, ttx.Tx, tenantID, msg.Id)
	if err != nil {
		return nil, mapErr("update link", err)
	}
	if before.RevokedAt != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			errors.New("link is revoked and cannot be updated"))
	}

	fields := db.UpdateMessagingLinkFields{}
	if msg.DefaultProjectId != nil {
		fields.DefaultProjectID = msg.DefaultProjectId
	}
	if msg.DefaultMode != nil {
		fields.DefaultMode = msg.DefaultMode
	}
	if msg.DefaultModelRef != nil {
		fields.DefaultModelRef = msg.DefaultModelRef
	}
	if msg.FavouriteModelRefs != nil {
		favs := msg.FavouriteModelRefs.Refs
		if favs == nil {
			favs = []string{}
		}
		fields.FavouriteModelRefs = &favs
	}
	if msg.AlertPrefsJson != nil {
		raw := []byte(*msg.AlertPrefsJson)
		fields.AlertPrefs = &raw
	}
	if msg.QuietHours != nil {
		fields.QuietHoursStart = &msg.QuietHours.Start
		fields.QuietHoursEnd = &msg.QuietHours.End
		fields.QuietHoursTZ = &msg.QuietHours.Tz
	}
	if msg.FullsendTtlSeconds != nil {
		ttl := int(*msg.FullsendTtlSeconds)
		fields.FullsendTTLSeconds = &ttl
	}

	row, err := db.UpdateMessagingLink(ctx, ttx.Tx, tenantID, msg.Id, fields)
	if err != nil {
		return nil, mapErr("update link", err)
	}
	beforeJSON, _ := json.Marshal(snapshotLink(before))
	afterJSON, _ := json.Marshal(snapshotLink(row))
	if err := recordAudit(ctx, ttx.Tx, tenantID, "messaging.link.updated", "messaging_link", msg.Id, beforeJSON, afterJSON); err != nil {
		return nil, mapErr("update link", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("update link", err)
	}
	return connect.NewResponse(&apiv1.UpdateLinkResponse{Link: linkView(row)}), nil
}

// validateModelRef checks the shape stated at internal/askorchicon/tool_session.go: at least 3
// non-empty "/"-separated segments. Shape only — registry validation is task 9's picker concern.
func validateModelRef(ref string) error {
	parts := strings.Split(ref, "/")
	if len(parts) < 3 {
		return fmt.Errorf("%q must have at least 3 /-separated segments (adapter/provider/model)", ref)
	}
	for _, p := range parts[:3] {
		if strings.TrimSpace(p) == "" {
			return fmt.Errorf("%q has an empty segment", ref)
		}
	}
	return nil
}

// RevokeLink stamps revoked_at and deactivates threads. Idempotent: an already-revoked link is
// returned without a second audit row.
func (s *Service) RevokeLink(ctx context.Context, req *connect.Request[apiv1.RevokeLinkRequest]) (*connect.Response[apiv1.RevokeLinkResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.Id == "" {
		return nil, invalid("id is required")
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("revoke link", err)
	}
	defer ttx.Rollback(ctx)
	before, err := db.GetMessagingLink(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapErr("revoke link", err)
	}
	alreadyRevoked := before.RevokedAt != nil
	row, err := db.RevokeMessagingLink(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapErr("revoke link", err)
	}
	if !alreadyRevoked {
		beforeJSON, _ := json.Marshal(snapshotLink(before))
		afterJSON, _ := json.Marshal(snapshotLink(row))
		if err := recordAudit(ctx, ttx.Tx, tenantID, "messaging.link.revoked", "messaging_link", req.Msg.Id, beforeJSON, afterJSON); err != nil {
			return nil, mapErr("revoke link", err)
		}
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("revoke link", err)
	}
	return connect.NewResponse(&apiv1.RevokeLinkResponse{Link: linkView(row)}), nil
}

// PersistStatus returns a channels.Manager status hook that writes the connection's persisted
// status row. The Manager calls it after every state transition; failures are logged, never fatal —
// the runtime must not die because a status write failed.
func PersistStatus(pool *db.Pool, log *slog.Logger) func(channels.Status) {
	return func(st channels.Status) {
		if pool == nil || st.TenantID == "" || st.ConnectionID == "" {
			return
		}
		ctx := context.Background()
		ttx, err := pool.BeginTenantTx(ctx, st.TenantID)
		if err != nil {
			log.Warn("messaging: persist status tx failed", "connection", st.ConnectionID, "error", err)
			return
		}
		defer ttx.Rollback(ctx)
		var lastEvent *time.Time
		if !st.LastEventAt.IsZero() {
			lastEvent = &st.LastEventAt
		}
		if err := db.UpdateMessagingConnectionStatus(ctx, ttx.Tx, st.TenantID, st.ConnectionID,
			string(st.State), st.LastError, lastEvent); err != nil {
			log.Warn("messaging: persist status failed", "connection", st.ConnectionID, "error", err)
			return
		}
		if err := ttx.Commit(ctx); err != nil {
			log.Warn("messaging: persist status commit failed", "connection", st.ConnectionID, "error", err)
		}
	}
}
