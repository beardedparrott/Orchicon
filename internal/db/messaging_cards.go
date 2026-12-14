// messaging_cards.go — data access for the Messaging epic task 5 (interactive cards): one card
// per ask per DM, keyed by the unique (link_id, ask_id) index. Conventions follow internal/db:
// every function takes a pgx.Tx plus tenantID (RLS is the backstop), misses return ErrNotFound.
package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// MessagingCardRow is one messaging_cards row.
type MessagingCardRow struct {
	ID             string
	TenantID       string
	LinkID         string
	ConversationID string
	AskID          string
	Kind           string // "permission" | "question"
	Body           string
	Options        []string
	AllowOther     bool
	Overflow       bool
	DeliveryID     string
	State          string // open | answering | settled | expired
	Outcome        string
	CreatedAt      time.Time
	SettledAt      *time.Time
}

const messagingCardCols = `id, tenant_id, link_id, conversation_id, ask_id, kind, body,
	options, allow_other, overflow, delivery_id, state, outcome, created_at, settled_at`

func scanMessagingCard(scan func(dest ...any) error) (MessagingCardRow, error) {
	var r MessagingCardRow
	var opts []byte
	err := scan(&r.ID, &r.TenantID, &r.LinkID, &r.ConversationID, &r.AskID, &r.Kind, &r.Body,
		&opts, &r.AllowOther, &r.Overflow, &r.DeliveryID, &r.State, &r.Outcome,
		&r.CreatedAt, &r.SettledAt)
	if err != nil {
		return MessagingCardRow{}, err
	}
	if len(opts) > 0 {
		if uerr := json.Unmarshal(opts, &r.Options); uerr != nil {
			return MessagingCardRow{}, fmt.Errorf("db: parse card options: %w", uerr)
		}
	}
	if r.Options == nil {
		r.Options = []string{}
	}
	return r, nil
}

// InsertMessagingCard inserts a card row and reports whether THIS call inserted it (false = a
// card for the same (link_id, ask_id) already exists — the card source loses the race and the
// delivery row must be rolled back).
func InsertMessagingCard(ctx context.Context, tx pgx.Tx, tenantID string, r MessagingCardRow) (bool, error) {
	opts, err := json.Marshal(orEmptySlice(r.Options))
	if err != nil {
		return false, fmt.Errorf("db: marshal card options: %w", err)
	}
	q := `INSERT INTO messaging_cards (id, tenant_id, link_id, conversation_id, ask_id, kind,
			body, options, allow_other, overflow, delivery_id, state, outcome)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10, $11, $12, $13)
		ON CONFLICT (link_id, ask_id) DO NOTHING`
	tag, err := tx.Exec(ctx, q, r.ID, tenantID, r.LinkID, r.ConversationID, r.AskID, r.Kind,
		r.Body, string(opts), r.AllowOther, r.Overflow, r.DeliveryID,
		orEmpty(r.State, "open"), r.Outcome)
	if err != nil {
		return false, fmt.Errorf("db: insert messaging card: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func orEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// GetMessagingCardByAsk loads the card posted for one ask on one link. ErrNotFound when there is
// no card (the ask was never carded).
func GetMessagingCardByAsk(ctx context.Context, tx pgx.Tx, tenantID, linkID, askID string) (MessagingCardRow, error) {
	q := `SELECT ` + messagingCardCols + ` FROM messaging_cards
		WHERE tenant_id = $1 AND link_id = $2 AND ask_id = $3`
	got, err := scanMessagingCard(tx.QueryRow(ctx, q, tenantID, linkID, askID).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingCardRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingCardRow{}, fmt.Errorf("db: get messaging card: %w", err)
	}
	return got, nil
}

// TransitionMessagingCard moves a card's state conditionally on it currently being in `from`,
// stamping settled_at for the terminal states. It returns true when THIS call made the
// transition — the claim-then-call idempotency key for button clicks.
func TransitionMessagingCard(ctx context.Context, tx pgx.Tx, tenantID, id string, from []string, to, outcome string) (bool, error) {
	q := `UPDATE messaging_cards
		SET state = $3, outcome = $4,
		    settled_at = CASE WHEN $3 IN ('settled','expired') THEN now() ELSE settled_at END
		WHERE tenant_id = $1 AND id = $2 AND state = ANY($5)`
	tag, err := tx.Exec(ctx, q, tenantID, id, to, outcome, from)
	if err != nil {
		return false, fmt.Errorf("db: transition messaging card: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// FindOpenMessagingCardByPlatformMsg finds the OPEN card whose delivery was posted as the given
// platform message (a threaded reply on a card resolves here).
func FindOpenMessagingCardByPlatformMsg(ctx context.Context, tx pgx.Tx, tenantID, linkID, platformMsgID string) (MessagingCardRow, error) {
	q := `SELECT c.` + `id, c.tenant_id, c.link_id, c.conversation_id, c.ask_id, c.kind, c.body,
			c.options, c.allow_other, c.overflow, c.delivery_id, c.state, c.outcome, c.created_at, c.settled_at
		FROM messaging_cards c
		JOIN messaging_deliveries d ON d.id = c.delivery_id
		WHERE c.tenant_id = $1 AND c.link_id = $2 AND c.state = 'open'
		  AND d.platform_msg_ref->>'MessageID' = $3
		ORDER BY c.created_at DESC LIMIT 1`
	got, err := scanMessagingCard(tx.QueryRow(ctx, q, tenantID, linkID, platformMsgID).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingCardRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingCardRow{}, fmt.Errorf("db: find open card by platform msg: %w", err)
	}
	return got, nil
}

// FindOpenMessagingQuestionCard returns the newest OPEN question card for the conversation — the
// free-text answer target when the reply is not threaded onto a card's own message.
func FindOpenMessagingQuestionCard(ctx context.Context, tx pgx.Tx, tenantID, linkID, convID string) (MessagingCardRow, error) {
	q := `SELECT ` + messagingCardCols + ` FROM messaging_cards
		WHERE tenant_id = $1 AND link_id = $2 AND conversation_id = $3
		  AND state = 'open' AND kind = 'question'
		ORDER BY created_at DESC, id DESC LIMIT 1`
	got, err := scanMessagingCard(tx.QueryRow(ctx, q, tenantID, linkID, convID).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessagingCardRow{}, ErrNotFound
	}
	if err != nil {
		return MessagingCardRow{}, fmt.Errorf("db: find open question card: %w", err)
	}
	return got, nil
}

// ListOpenMessagingCards lists the conversation's OPEN cards, newest first (the overflow-number
// rule and diagnostics read these).
func ListOpenMessagingCards(ctx context.Context, tx pgx.Tx, tenantID, linkID, convID string) ([]MessagingCardRow, error) {
	q := `SELECT ` + messagingCardCols + ` FROM messaging_cards
		WHERE tenant_id = $1 AND link_id = $2 AND conversation_id = $3 AND state = 'open'
		ORDER BY created_at DESC, id DESC`
	rows, err := tx.Query(ctx, q, tenantID, linkID, convID)
	if err != nil {
		return nil, fmt.Errorf("db: list open messaging cards: %w", err)
	}
	defer rows.Close()
	var out []MessagingCardRow
	for rows.Next() {
		got, serr := scanMessagingCard(rows.Scan)
		if serr != nil {
			return nil, serr
		}
		out = append(out, got)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list open messaging cards: %w", err)
	}
	return out, nil
}
