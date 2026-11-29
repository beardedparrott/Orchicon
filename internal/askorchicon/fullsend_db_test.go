package askorchicon

// fullsend_db_test.go — DB-backed persistence, atomic audit, and cold-start restart enforcement
// for FULLSEND. Skipped unless ORCHICON_TEST_DSN is set.

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/guard"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

func TestFullsendPersistsAcrossRestartAndColdStartEnforcement(t *testing.T) {
	pool := chatDBTestPool(t)
	ctx := tenant.WithID(context.Background(), "tnt_dev")
	isolatedPolicy(t, "deny:\n  - \"/p/denied/**\"\naccept: []\n")

	svc1 := newChatService(t, pool, &fakeSessionClient{})
	created, err := svc1.CreateConversation(ctx, connect.NewRequest(&apiv1.CreateConversationRequest{}))
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	convID := created.Msg.Conversation.Id
	t.Cleanup(func() {
		cctx := context.Background()
		ptx, err := pool.BeginTenantTx(cctx, "tnt_dev")
		if err != nil {
			return
		}
		_, _ = ptx.Exec(cctx, `DELETE FROM ask_orchicon_conversations WHERE tenant_id = $1 AND id = $2`, "tnt_dev", convID)
		_ = ptx.Commit(cctx)
	})
	if created.Msg.Conversation.Fullsend {
		t.Fatalf("new conversation started with Fullsend=true")
	}

	// Put a pending permission ask and a pending question ask on svc1 before enabling fullsend.
	ct1 := newConsentTurn(svc1, convID, "tnt_dev", nil, nil)
	ct1.scope = AskFileScope{Dir: "/p/proj", FromConversation: true}
	ct1.scopeOnce.Do(func() {})
	_, permAsk, _ := ct1.decide(ctx, "ses_1", fileAskEvent("per_pending", "write", "/p/sibling/x.md"))
	if permAsk == nil {
		t.Fatalf("expected pending permission ask with fullsend off")
	}
	qAsk := &pendingAsk{
		AskID: "q_pending", ConversationID: convID, SessionID: "ses_1",
		Question: "which branch?", reply: ct1.replies,
	}
	svc1.pending.put(convID, qAsk)

	beforeAudit, err := pool.ListAuditEvents(context.Background(), "tnt_dev", "conversation.fullsend_changed", "", "conversation", convID, "", 50, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("ListAuditEvents before: %v", err)
	}

	// Enable FULLSEND via RPC: must persist to Postgres, write audit row in same tx, and clear pending permission card.
	res, err := svc1.SetConversationFullsend(ctx, connect.NewRequest(&apiv1.SetConversationFullsendRequest{
		Id:      convID,
		Enabled: true,
	}))
	if err != nil {
		t.Fatalf("SetConversationFullsend(true): %v", err)
	}
	if !res.Msg.Conversation.Fullsend {
		t.Fatalf("SetConversationFullsend(true) returned Fullsend=false")
	}
	if choice, ok := permAsk.clientChoice(); !ok || choice != apiv1.PermissionChoice_PERMISSION_CHOICE_ALLOW_ONCE {
		t.Fatalf("pending permission ask was not auto-approved: choice=%v ok=%v", choice, ok)
	}
	if !qAsk.isOpen() {
		t.Fatalf("pending question ask must stay open when fullsend is enabled")
	}

	afterAudit, err := pool.ListAuditEvents(context.Background(), "tnt_dev", "conversation.fullsend_changed", "", "conversation", convID, "", 50, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("ListAuditEvents after: %v", err)
	}
	if len(afterAudit) != len(beforeAudit)+1 {
		t.Fatalf("audit event count = %d, want %d", len(afterAudit), len(beforeAudit)+1)
	}

	// Simulate plane restart: fresh Service with an empty fullsendStore over the SAME DB.
	svc2 := newChatService(t, pool, &fakeSessionClient{})
	if _, known := svc2.fullsend.Lookup(convID); known {
		t.Fatalf("fresh Service cache must start cold for %s", convID)
	}

	// 1. Both GetConversation and ListConversations report Fullsend=true after restart.
	got, err := svc2.GetConversation(ctx, connect.NewRequest(&apiv1.GetConversationRequest{Id: convID}))
	if err != nil {
		t.Fatalf("svc2.GetConversation: %v", err)
	}
	if !got.Msg.Conversation.Fullsend {
		t.Fatalf("svc2.GetConversation after restart: Fullsend=false, want true")
	}
	listed, err := svc2.ListConversations(ctx, connect.NewRequest(&apiv1.ListConversationsRequest{PageSize: 100}))
	if err != nil {
		t.Fatalf("svc2.ListConversations: %v", err)
	}
	foundListed := false
	for _, c := range listed.Msg.Conversations {
		if c.Id == convID {
			foundListed = true
			if !c.Fullsend {
				t.Fatalf("svc2.ListConversations after restart: Fullsend=false, want true")
			}
			break
		}
	}
	if !foundListed {
		t.Fatalf("svc2.ListConversations did not return %s", convID)
	}

	// 2. Cold-start runtime enforcement in consent.go (NO SetConversationFullsend on svc2).
	ct2 := newConsentTurn(svc2, convID, "tnt_dev", nil, nil)
	ct2.scope = AskFileScope{Dir: "/p/proj", FromConversation: true}
	ct2.scopeOnce.Do(func() {})
	resp, ask, refusal := ct2.decide(context.Background(), "ses_2", fileAskEvent("per_cold", "write", "/p/sibling/y.md"))
	if ask != nil || resp != "once" || refusal != "" {
		t.Fatalf("cold-start consent.decide did not honor persisted fullsend: resp=%q ask=%+v refusal=%q", resp, ask, refusal)
	}

	// Deny-list and never-allow refusals remain enforced unchanged after restart.
	denyResp, denyAsk, denyRef := ct2.decide(context.Background(), "ses_2", fileAskEvent("per_deny", "write", "/p/denied/secret.txt"))
	if denyResp != "reject" || denyAsk != nil || denyRef == "" {
		t.Fatalf("persisted fullsend overrode deny entry: resp=%q ask=%+v refusal=%q", denyResp, denyAsk, denyRef)
	}
	neverResp, neverAsk, neverRef := ct2.decide(context.Background(), "ses_2", bashAskEvent("per_never", "sudo rm -rf /"))
	if neverResp != "reject" || neverAsk != nil || neverRef == "" {
		t.Fatalf("persisted fullsend overrode never-allow class: resp=%q ask=%+v refusal=%q", neverResp, neverAsk, neverRef)
	}

	// 3. Cold-start runtime enforcement in ask_guard.go on a THIRD fresh Service (cache completely cold).
	svc3 := newChatService(t, pool, &fakeSessionClient{})
	env := svc3.askGuardEnvironWithContext(ctx, AskFileScope{Dir: "/p/proj", FromConversation: true}, convID)()
	hasFullsendEnv := false
	for _, kv := range env {
		if kv == guard.FullsendEnvVar+"=1" {
			hasFullsendEnv = true
			break
		}
	}
	if !hasFullsendEnv {
		t.Fatalf("cold-start askGuardEnvironWithContext omitted %s=1:\n%s", guard.FullsendEnvVar, strings.Join(env, "\n"))
	}

	// 4. Turning fullsend OFF persists across another restart and restores prompting.
	offRes, err := svc3.SetConversationFullsend(ctx, connect.NewRequest(&apiv1.SetConversationFullsendRequest{
		Id:      convID,
		Enabled: false,
	}))
	if err != nil {
		t.Fatalf("SetConversationFullsend(false): %v", err)
	}
	if offRes.Msg.Conversation.Fullsend {
		t.Fatalf("SetConversationFullsend(false) returned Fullsend=true")
	}

	svc4 := newChatService(t, pool, &fakeSessionClient{})
	ct4 := newConsentTurn(svc4, convID, "tnt_dev", nil, nil)
	ct4.scope = AskFileScope{Dir: "/p/proj", FromConversation: true}
	ct4.scopeOnce.Do(func() {})
	_, askAfterOff, _ := ct4.decide(context.Background(), "ses_4", fileAskEvent("per_off_after", "write", "/p/sibling/z.md"))
	if askAfterOff == nil {
		t.Fatalf("expected permission card after turning fullsend off and restarting")
	}
	envOff := svc4.askGuardEnvironWithContext(ctx, AskFileScope{Dir: "/p/proj", FromConversation: true}, convID)()
	for _, kv := range envOff {
		if kv == guard.FullsendEnvVar+"=1" {
			t.Fatalf("askGuardEnvironWithContext emitted %s=1 after fullsend was turned off", guard.FullsendEnvVar)
		}
	}

	// 5. DeleteConversation clears the cached entry so deleted IDs do not linger in memory.
	if _, err := svc4.DeleteConversation(ctx, connect.NewRequest(&apiv1.DeleteConversationRequest{Id: convID})); err != nil {
		t.Fatalf("DeleteConversation: %v", err)
	}
	if on, known := svc4.fullsend.Lookup(convID); on || known {
		t.Fatalf("DeleteConversation left fullsend cache entry: (%v, %v)", on, known)
	}

	// Suppress unused import warning if any.
	_ = db.ErrNotFound
}
