package messaging

import (
	"context"
	"fmt"
	"time"

	connect "connectrpc.com/connect"

	"github.com/beardedparrott/orchicon/internal/db"
)

// issuePairingCode issues a one-time 6-digit pairing code bound to orchiconUserID on a
// connection, without the RPC plumbing. RunSelfTest's user steps use it to link a test user
// through the real /link gatekeeper path. Returns the plaintext code (once) and the code row id;
// only a salted hash is stored.
func (s *Service) issuePairingCode(ctx context.Context, tenantID, connectionID, orchiconUserID string) (code, codeID string, err error) {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return "", "", err
	}
	defer ttx.Rollback(ctx)
	if _, err := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, connectionID); err != nil {
		return "", "", mapErr("create pairing code", err)
	}
	// Lock the connection's active codes so a code can never be ambiguous against a concurrent
	// issue, then pick one that does not verify against any of them.
	existing, err := db.ListActiveMessagingPairingCodesForUpdate(ctx, ttx.Tx, tenantID, connectionID)
	if err != nil {
		return "", "", mapErr("create pairing code", err)
	}
	for tries := 0; tries < 5; tries++ {
		c, cerr := newPairingCode()
		if cerr != nil {
			return "", "", cerr
		}
		salt, serr := newSalt()
		if serr != nil {
			return "", "", serr
		}
		collision := false
		for _, row := range existing {
			if pairingCodeMatches(row, c) {
				collision = true
				break
			}
		}
		if !collision {
			row, ierr := db.InsertMessagingPairingCode(ctx, ttx.Tx, tenantID, db.MessagingPairingCodeRow{
				ID: db.NewID(), ConnectionID: connectionID,
				CodeHash: hashPairingCode(salt, c), CodeSalt: salt,
				OrchiconUserID: orchiconUserID,
				ExpiresAt:      time.Now().Add(pairingTTL),
			})
			if ierr != nil {
				return "", "", mapErr("create pairing code", ierr)
			}
			if _, ierr := db.InvalidateExcessMessagingPairingCodes(ctx, ttx.Tx, tenantID,
				connectionID, orchiconUserID, maxActiveCodesPerUser); ierr != nil {
				return "", "", mapErr("create pairing code", ierr)
			}
			if err := ttx.Commit(ctx); err != nil {
				return "", "", mapErr("create pairing code", err)
			}
			return c, row.ID, nil
		}
	}
	return "", "", connect.NewError(connect.CodeInternal, fmt.Errorf("messaging: pairing code generation failed"))
}
