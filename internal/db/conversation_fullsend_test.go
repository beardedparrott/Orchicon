package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestConversationFullsendRoundTrip(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()
	const tenant = "tnt_dev"

	if err := db.SeedDevTenant(ctx, pool, tenant); err != nil {
		t.Fatalf("seed dev tenant: %v", err)
	}

	var convID string
	t.Cleanup(func() {
		if convID != "" {
			deleteProbeConversations(t, pool, tenant, []string{convID})
		}
	})

	ttx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	created, err := db.CreateConversation(ctx, ttx.Tx, db.ConversationRow{
		ID:       db.NewID(),
		TenantID: tenant,
		Title:    "fullsend round-trip probe",
	})
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("create conversation: %v", err)
	}
	convID = created.ID
	if created.Fullsend {
		_ = ttx.Rollback(ctx)
		t.Fatalf("created conversation defaulted Fullsend=true; want false")
	}

	// Update to true and verify returned row + re-read via GetConversation + ListConversations.
	updated, err := db.UpdateConversationFullsend(ctx, ttx.Tx, tenant, convID, true)
	if err != nil {
		_ = ttx.Rollback(ctx)
		t.Fatalf("UpdateConversationFullsend(true): %v", err)
	}
	if !updated.Fullsend {
		_ = ttx.Rollback(ctx)
		t.Fatalf("UpdateConversationFullsend(true) returned Fullsend=false")
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// Re-read in a fresh transaction via GetConversation and ListConversations.
	rtx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin read tx: %v", err)
	}
	defer rtx.Rollback(ctx)

	got, err := db.GetConversation(ctx, rtx.Tx, tenant, convID)
	if err != nil {
		t.Fatalf("GetConversation: %v", err)
	}
	if !got.Fullsend {
		t.Fatalf("GetConversation after commit: Fullsend=false, want true")
	}
	list, err := db.ListConversations(ctx, rtx.Tx, tenant, 100, "")
	if err != nil {
		t.Fatalf("ListConversations: %v", err)
	}
	foundInList := false
	for _, item := range list {
		if item.ID == convID {
			foundInList = true
			if !item.Fullsend {
				t.Fatalf("ListConversations row has Fullsend=false, want true")
			}
			break
		}
	}
	if !foundInList {
		t.Fatalf("ListConversations did not return %s", convID)
	}

	// Missing conversation ID returns ErrNotFound.
	if _, err := db.UpdateConversationFullsend(ctx, rtx.Tx, tenant, "nonexistent-conv-id", true); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("UpdateConversationFullsend(nonexistent) err = %v, want ErrNotFound", err)
	}

	// Cross-tenant update returns ErrNotFound (does not leak or mutate another tenant's row).
	otherTx, err := pool.BeginTenantTx(ctx, "tnt_other_probe")
	if err != nil {
		t.Fatalf("begin other tenant tx: %v", err)
	}
	defer otherTx.Rollback(ctx)
	if _, err := db.UpdateConversationFullsend(ctx, otherTx.Tx, "tnt_other_probe", convID, false); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("UpdateConversationFullsend(wrong tenant) err = %v, want ErrNotFound", err)
	}

	// Update back to false and verify re-read.
	wtx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin off tx: %v", err)
	}
	offRow, err := db.UpdateConversationFullsend(ctx, wtx.Tx, tenant, convID, false)
	if err != nil {
		_ = wtx.Rollback(ctx)
		t.Fatalf("UpdateConversationFullsend(false): %v", err)
	}
	if offRow.Fullsend {
		_ = wtx.Rollback(ctx)
		t.Fatalf("UpdateConversationFullsend(false) returned Fullsend=true")
	}
	if err := wtx.Commit(ctx); err != nil {
		t.Fatalf("commit off: %v", err)
	}

	vtx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatalf("begin verify off tx: %v", err)
	}
	defer vtx.Rollback(ctx)
	reRead, err := db.GetConversation(ctx, vtx.Tx, tenant, convID)
	if err != nil {
		t.Fatalf("GetConversation(off): %v", err)
	}
	if reRead.Fullsend {
		t.Fatalf("GetConversation after disabling fullsend: Fullsend=true, want false")
	}
}
