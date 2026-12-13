package askorchicon

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/beardedparrott/orchicon/internal/db"
)

// The three-step model resolution (Messaging epic, task 1): conversation > messaging link default
// > tenant default. Before this the fallback was two copies of conversation > tenant_default.
const (
	modelSourceConversation  = "conversation"
	modelSourceMessagingLink = "messaging_link"
	modelSourceTenantDefault = "tenant_default"
)

// chooseModelRef is the pure precedence rule: conversation > messaging link default > tenant
// default. It performs no I/O, so the rule itself is unit-testable.
func chooseModelRef(convRef, linkRef, tenantRef string) (ref, source string) {
	if convRef != "" {
		return convRef, modelSourceConversation
	}
	if linkRef != "" {
		return linkRef, modelSourceMessagingLink
	}
	return tenantRef, modelSourceTenantDefault
}

// resolveConversationModel loads the link default (only when convRef is empty) and the tenant
// default (only when both are empty) inside tx, then applies chooseModelRef.
//
// A web-console conversation (no messaging_threads row) takes exactly one extra query only when it
// has no own ref — and that query is the ErrNotFound fall-through, so its behaviour is unchanged
// from the pre-epic two-step rule.
func resolveConversationModel(ctx context.Context, tx pgx.Tx, tenantID, convID, convRef string) (ref, source string, err error) {
	if convRef != "" {
		return convRef, modelSourceConversation, nil
	}
	linkRef, err := db.MessagingLinkDefaultModelForConversation(ctx, tx, tenantID, convID)
	if err != nil && !errors.Is(err, db.ErrNotFound) {
		return "", "", err
	}
	if err == nil && linkRef != "" {
		return linkRef, modelSourceMessagingLink, nil
	}
	settings, err := db.GetTenantSettings(ctx, tx, tenantID)
	if err != nil {
		return "", "", err
	}
	return settings.DefaultAskOrchiconModel, modelSourceTenantDefault, nil
}
