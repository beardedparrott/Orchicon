// pairing.go — the pairing RPCs (Messaging epic, task 2): CreatePairingCode issues a one-time
// 6-digit code bound to the CALLING user (only a salted hash is stored), GetPairingStatus lets the
// GUI/TUI setup step poll for the moment a chat links. The inbound handler that CONSUMES codes
// lives in inbound.go.

package messaging

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"time"

	connect "connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/db"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// pairingTTL is how long an issued code stays usable.
	pairingTTL = 10 * time.Minute
	// maxActiveCodesPerUser caps a user's live codes on one connection; older ones are invalidated.
	maxActiveCodesPerUser = 5
)

// newPairingCode returns a 6-digit numeric code from crypto/rand.
func newPairingCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("messaging: pairing code rand: %w", err)
	}
	return fmt.Sprintf("%06d", n), nil
}

// newSalt returns a 16-byte per-row salt, hex-encoded (32 chars).
func newSalt() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("messaging: salt rand: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// hashPairingCode is the stored form: sha256(salt + ":" + code), hex. The plaintext code never
// reaches the database.
func hashPairingCode(salt, code string) string {
	h := sha256.Sum256([]byte(salt + ":" + code))
	return hex.EncodeToString(h[:])
}

// pairingCodeMatches reports whether code verifies against the row's salted hash, in constant
// time. Codes that are not exactly 6 digits never match.
func pairingCodeMatches(row db.MessagingPairingCodeRow, code string) bool {
	if len(code) != 6 {
		return false
	}
	h := hashPairingCode(row.CodeSalt, code)
	return subtle.ConstantTimeCompare([]byte(h), []byte(row.CodeHash)) == 1
}

// CreatePairingCode issues a one-time 6-digit code for the caller on a connection. The code is
// returned ONCE, here; only a salted hash is stored.
func (s *Service) CreatePairingCode(ctx context.Context, req *connect.Request[apiv1.CreatePairingCodeRequest]) (*connect.Response[apiv1.CreatePairingCodeResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	caller, ok := auth.FromContext(ctx)
	if !ok || caller.IdentityID == "" {
		// A pairing code must bind a real Orchicon user — the link acts as them.
		return nil, connect.NewError(connect.CodeUnauthenticated, errNoIdentity)
	}
	if req.Msg.ConnectionId == "" {
		return nil, invalid("connection_id is required")
	}

	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("create pairing code", err)
	}
	defer ttx.Rollback(ctx)
	if _, err := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, req.Msg.ConnectionId); err != nil {
		return nil, mapErr("create pairing code", err)
	}

	// Lock the connection's active codes so a code can never be ambiguous against a concurrent
	// issue, then pick one that does not verify against any of them.
	existing, err := db.ListActiveMessagingPairingCodesForUpdate(ctx, ttx.Tx, tenantID, req.Msg.ConnectionId)
	if err != nil {
		return nil, mapErr("create pairing code", err)
	}
	var code, salt string
	for tries := 0; tries < 5; tries++ {
		c, cerr := newPairingCode()
		if cerr != nil {
			return nil, mapErr("create pairing code", cerr)
		}
		s, serr := newSalt()
		if serr != nil {
			return nil, mapErr("create pairing code", serr)
		}
		collision := false
		for _, row := range existing {
			if pairingCodeMatches(row, c) {
				collision = true
				break
			}
		}
		if !collision {
			code, salt = c, s
			break
		}
	}
	if code == "" {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("messaging: pairing code generation failed"))
	}

	expiresAt := time.Now().Add(pairingTTL)
	row, err := db.InsertMessagingPairingCode(ctx, ttx.Tx, tenantID, db.MessagingPairingCodeRow{
		ID:             db.NewID(),
		ConnectionID:   req.Msg.ConnectionId,
		CodeHash:       hashPairingCode(salt, code),
		CodeSalt:       salt,
		OrchiconUserID: caller.IdentityID,
		ExpiresAt:      expiresAt,
	})
	if err != nil {
		return nil, mapErr("create pairing code", err)
	}
	if _, err := db.InvalidateExcessMessagingPairingCodes(ctx, ttx.Tx, tenantID,
		req.Msg.ConnectionId, caller.IdentityID, maxActiveCodesPerUser); err != nil {
		return nil, mapErr("create pairing code", err)
	}

	// Audit WITHOUT the code (hash and salt are never logged either).
	if err := recordAudit(ctx, ttx.Tx, tenantID, "messaging.pairing_code.created",
		"messaging_pairing_code", row.ID, nil,
		snapshotPairingCode(req.Msg.ConnectionId, expiresAt)); err != nil {
		return nil, mapErr("create pairing code", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("create pairing code", err)
	}
	return connect.NewResponse(&apiv1.CreatePairingCodeResponse{
		CodeId:    row.ID,
		Code:      code,
		ExpiresAt: timestamppb.New(expiresAt),
	}), nil
}

// GetPairingStatus reports pending | linked | expired for a code. The caller must own the code
// (admins excepted) so code ids cannot be probed across users — a foreign or unknown id is
// NotFound.
func (s *Service) GetPairingStatus(ctx context.Context, req *connect.Request[apiv1.GetPairingStatusRequest]) (*connect.Response[apiv1.GetPairingStatusResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	caller, ok := auth.FromContext(ctx)
	if !ok || caller.IdentityID == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errNoIdentity)
	}
	if req.Msg.CodeId == "" {
		return nil, invalid("code_id is required")
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("get pairing status", err)
	}
	defer ttx.Rollback(ctx)
	row, err := db.GetMessagingPairingCode(ctx, ttx.Tx, tenantID, req.Msg.CodeId)
	if err != nil {
		return nil, mapErr("get pairing status", err)
	}
	if row.OrchiconUserID != caller.IdentityID && !caller.IsAdmin {
		// Not yours: report NotFound rather than leaking that the code exists.
		return nil, connect.NewError(connect.CodeNotFound, errCodeNotFound)
	}
	out := &apiv1.GetPairingStatusResponse{ExpiresAt: timestamppb.New(row.ExpiresAt)}
	switch {
	case row.ConsumedAt != nil:
		out.State = "linked"
		if row.ConsumedLinkID != nil && *row.ConsumedLinkID != "" {
			if link, lerr := db.GetMessagingLink(ctx, ttx.Tx, tenantID, *row.ConsumedLinkID); lerr == nil {
				out.LinkId = link.ID
				if link.PlatformDisplayName != "" {
					out.PlatformDisplayName = link.PlatformDisplayName
				} else {
					out.PlatformDisplayName = link.PlatformUserID
				}
			} else if lerr != db.ErrNotFound {
				return nil, mapErr("get pairing status", lerr)
			}
		}
	case row.InvalidatedAt != nil || !time.Now().Before(row.ExpiresAt):
		out.State = "expired"
	default:
		out.State = "pending"
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, mapErr("get pairing status", err)
	}
	return connect.NewResponse(out), nil
}

var (
	errNoIdentity   = fmt.Errorf("no authenticated identity")
	errCodeNotFound = fmt.Errorf("pairing code not found")
)

// pairingCodeSnapshot is the audit view of a created code: NEVER the code, hash or salt.
type pairingCodeSnapshot struct {
	ConnectionID string `json:"connection_id"`
	ExpiresAt    string `json:"expires_at"`
	Source       string `json:"source"`
}

// snapshotPairingCode renders the audit view of a created code. It NEVER contains the code, its
// hash, or its salt — only the binding and the expiry.
func snapshotPairingCode(connectionID string, expiresAt time.Time) json.RawMessage {
	return auditSnapshot(pairingCodeSnapshot{
		ConnectionID: connectionID,
		ExpiresAt:    expiresAt.UTC().Format(time.RFC3339),
		Source:       "api",
	})
}

func auditSnapshot(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}
