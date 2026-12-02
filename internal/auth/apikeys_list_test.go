package auth

import (
	"testing"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
)

func TestListApiKeysFiltersAndPagination(t *testing.T) {
	pool, svc, ctx, tenantID := newIdentityCRUDService(t)

	// Create a throwaway service identity so cleanup cascades cleanly.
	identResp, err := svc.CreateIdentity(ctx, connect.NewRequest(&apiv1.CreateIdentityRequest{
		IdentityType: "service",
		DisplayName:  "apikey-list-test",
	}))
	if err != nil {
		t.Fatalf("CreateIdentity: %v", err)
	}
	identID := identResp.Msg.Identity.Id
	t.Cleanup(func() {
		_, _ = svc.SetIdentityStatus(ctx, connect.NewRequest(&apiv1.SetIdentityStatusRequest{Id: identID, Status: "disabled"}))
		_, _ = svc.DeleteIdentity(ctx, connect.NewRequest(&apiv1.DeleteIdentityRequest{Id: identID}))
	})

	// Seed 2 human keys (one active, one revoked) + 1 machine-minted automation:run:* key.
	k1, err := svc.CreateApiKey(ctx, connect.NewRequest(&apiv1.CreateApiKeyRequest{
		IdentityId: identID, Name: "cli-prod-alpha", Scopes: []string{"project:read"},
	}))
	if err != nil {
		t.Fatalf("CreateApiKey k1: %v", err)
	}
	k2, err := svc.CreateApiKey(ctx, connect.NewRequest(&apiv1.CreateApiKeyRequest{
		IdentityId: identID, Name: "cli-dev-beta", Scopes: []string{"project:read"},
	}))
	if err != nil {
		t.Fatalf("CreateApiKey k2: %v", err)
	}
	if _, err := svc.RevokeApiKey(ctx, connect.NewRequest(&apiv1.RevokeApiKeyRequest{Id: k2.Msg.ApiKey.Id})); err != nil {
		t.Fatalf("RevokeApiKey k2: %v", err)
	}
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		t.Fatalf("BeginTenantTx: %v", err)
	}
	_, prefix, hash := GenerateApiKey()
	if _, err := db.CreateApiKey(ctx, ttx.Tx, db.ApiKeyRow{
		TenantID: tenantID, IdentityID: identID, Name: "automation:run:01TESTRUN",
		KeyPrefix: prefix, KeyHash: hash, Scopes: []string{"work_item:read"}, Status: "active",
	}); err != nil {
		t.Fatalf("CreateApiKey automation: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Default list excludes automation:run:* keys and sets NextPageToken="" on final page.
	defResp, err := svc.ListApiKeys(ctx, connect.NewRequest(&apiv1.ListApiKeysRequest{
		IdentityId: identID, PageSize: 10,
	}))
	if err != nil {
		t.Fatalf("ListApiKeys default: %v", err)
	}
	if len(defResp.Msg.ApiKeys) != 2 {
		t.Fatalf("default keys = %d, want 2 (automation key must be hidden)", len(defResp.Msg.ApiKeys))
	}
	if defResp.Msg.NextPageToken != "" {
		t.Fatalf("NextPageToken = %q on final page, want empty", defResp.Msg.NextPageToken)
	}

	// IncludeAutomation=true surfaces all 3.
	allResp, err := svc.ListApiKeys(ctx, connect.NewRequest(&apiv1.ListApiKeysRequest{
		IdentityId: identID, PageSize: 10, IncludeAutomation: true,
	}))
	if err != nil {
		t.Fatalf("ListApiKeys include_automation: %v", err)
	}
	if len(allResp.Msg.ApiKeys) != 3 {
		t.Fatalf("include_automation keys = %d, want 3", len(allResp.Msg.ApiKeys))
	}

	// Search matches name case-insensitively and prefix.
	searchResp, err := svc.ListApiKeys(ctx, connect.NewRequest(&apiv1.ListApiKeysRequest{
		IdentityId: identID, Search: "ALPHA",
	}))
	if err != nil || len(searchResp.Msg.ApiKeys) != 1 || searchResp.Msg.ApiKeys[0].Id != k1.Msg.ApiKey.Id {
		t.Fatalf("search ALPHA = %+v (err=%v), want only k1", searchResp.Msg.ApiKeys, err)
	}

	// Status filter returns only revoked.
	revResp, err := svc.ListApiKeys(ctx, connect.NewRequest(&apiv1.ListApiKeysRequest{
		IdentityId: identID, Status: "revoked",
	}))
	if err != nil || len(revResp.Msg.ApiKeys) != 1 || revResp.Msg.ApiKeys[0].Id != k2.Msg.ApiKey.Id {
		t.Fatalf("status=revoked = %+v (err=%v), want only k2", revResp.Msg.ApiKeys, err)
	}

	// PageSize=1 sets NextPageToken on page 1 and clears it on page 2.
	p1, err := svc.ListApiKeys(ctx, connect.NewRequest(&apiv1.ListApiKeysRequest{
		IdentityId: identID, PageSize: 1,
	}))
	if err != nil || len(p1.Msg.ApiKeys) != 1 || p1.Msg.NextPageToken == "" {
		t.Fatalf("page 1 = len %d next %q (err=%v), want len 1 + non-empty next", len(p1.Msg.ApiKeys), p1.Msg.NextPageToken, err)
	}
	p2, err := svc.ListApiKeys(ctx, connect.NewRequest(&apiv1.ListApiKeysRequest{
		IdentityId: identID, PageSize: 1, PageToken: p1.Msg.NextPageToken,
	}))
	if err != nil || len(p2.Msg.ApiKeys) != 1 || p2.Msg.NextPageToken != "" {
		t.Fatalf("page 2 = len %d next %q (err=%v), want len 1 + empty next", len(p2.Msg.ApiKeys), p2.Msg.NextPageToken, err)
	}
}
