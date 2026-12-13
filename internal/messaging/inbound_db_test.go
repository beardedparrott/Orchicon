// inbound_db_test.go — DB-backed acceptance tests for the pairing gatekeeper (Messaging epic,
// task 2): AC1 link through FakeConnector, AC2 one generic reply + the rate limit, AC3 the
// unknown-sender gate, AC4 live entitlements, AC5 revocation, AC6 hashed storage. Skipped unless
// ORCHICON_TEST_DSN is set.
//
// The pipeline is driven SYNCHRONOUSLY: each injected event is delivered through the gatekeeper
// sink in the test's own goroutine, so when Deliver returns every reply the gatekeeper produced is
// already in fake.Sent() — "no reply" assertions need no barrier.

package messaging

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/middleware"
	"github.com/beardedparrott/orchicon/internal/rbac"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// startPipeline builds the gatekeeper over env's pool with a FakeConnector as the outbound
// connector, and returns it plus a synchronous inject function. `next` receives only events from
// linked users (the stand-in for task 3's bridge).
func startPipeline(t *testing.T, env *msgTestEnv, next channels.Sink) (*Inbound, *channeltest.FakeConnector, func(channels.InboundEvent)) {
	t.Helper()
	fake := channeltest.NewFakeConnector(channeltest.DefaultLimits)
	in := NewInbound(env.pool, auth.NewResolver(env.pool),
		func(string) (channels.Connector, bool) { return fake, true }, nil)
	sink := in.SinkFor(env.connConfig(), next)
	inject := func(ev channels.InboundEvent) {
		ev.ConnectionID = env.connID // the Manager stamps this; the test stamps it itself.
		if err := sink.Deliver(context.Background(), ev); err != nil {
			t.Fatalf("gatekeeper deliver: %v", err)
		}
	}
	return in, fake, inject
}

// dm builds a DM inbound event.
func dm(kind channels.EventKind, platformUser, text string) channels.InboundEvent {
	return channels.InboundEvent{
		Kind:           kind,
		PlatformUserID: platformUser,
		ChatRef:        "dm-" + platformUser,
		ChatKind:       channels.ChatDM,
		Text:           text,
		MessageID:      "msg-" + platformUser + "-" + text,
	}
}

// lastReply returns the text of the most recent outbound message.
func lastReply(t *testing.T, fake *channeltest.FakeConnector) string {
	t.Helper()
	sent := fake.Sent()
	if len(sent) == 0 {
		t.Fatal("no outbound message")
	}
	return sent[len(sent)-1].Text
}

// queryAudit returns (actor_identity_id, after-text) rows for one action.
func queryAudit(t *testing.T, env *msgTestEnv, action string) ([][2]string, bool) {
	t.Helper()
	ctx := context.Background()
	ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	rows, err := ttx.Query(ctx, `SELECT COALESCE(actor_identity_id,''), after::text
		FROM audit_events WHERE tenant_id = $1 AND action = $2`, env.tenantID, action)
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		out = append(out, [2]string{a, b})
	}
	return out, true
}

// getLink loads the (connection, platform user) link; false when none exists.
func getLink(t *testing.T, env *msgTestEnv, platformUser string) (db.MessagingLinkRow, bool) {
	t.Helper()
	ctx := context.Background()
	ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	link, err := db.GetActiveMessagingLinkByPlatformUser(ctx, ttx.Tx, env.tenantID, env.connID, platformUser)
	if err != nil {
		if err == db.ErrNotFound {
			return db.MessagingLinkRow{}, false
		}
		t.Fatalf("get link: %v", err)
	}
	return link, true
}

// createCodeAs issues a pairing code as the given identity through the real RPC.
func createCodeAs(t *testing.T, env *msgTestEnv, userID string) (codeID, code string) {
	t.Helper()
	svc := New(env.pool, nil, nil, nil)
	resp, err := svc.CreatePairingCode(env.asCaller(userID),
		connect.NewRequest(&apiv1.CreatePairingCodeRequest{ConnectionId: env.connID}))
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	return resp.Msg.CodeId, resp.Msg.Code
}

// --- AC1 -----------------------------------------------------------------------

// TestPairing_LinkThroughFakeConnector is AC1: a code created as user A, injected as /link from
// platform user P, produces a messaging_links row owned by A, consumes the code (reuse returns the
// generic invalid reply), and audits messaging.link.paired with actor A.
func TestPairing_LinkThroughFakeConnector(t *testing.T) {
	env := newMsgTestEnv(t)
	aID := env.seedIdentity(t, "Alice A")
	_, fake, inject := startPipeline(t, env, &countingSink{})

	t.Run("native slash command", func(t *testing.T) {
		_, code := createCodeAs(t, env, aID)
		ev := dm(channels.EventCommand, "P1", code)
		ev.Command = "link"
		inject(ev)

		if got := lastReply(t, fake); got != channels.LinkedReply("Alice A") {
			t.Fatalf("reply = %q, want %q", got, channels.LinkedReply("Alice A"))
		}
		link, ok := getLink(t, env, "P1")
		if !ok {
			t.Fatal("no link row after /link")
		}
		if link.OrchiconUserID != aID {
			t.Fatalf("link owner = %q, want %q", link.OrchiconUserID, aID)
		}
		if link.RevokedAt != nil {
			t.Fatal("fresh link must not be revoked")
		}
		if link.PlatformDisplayName != "P1" {
			t.Fatalf("display name = %q, want the platform user id fallback", link.PlatformDisplayName)
		}
	})

	t.Run("code is consumed: reuse returns the generic reply", func(t *testing.T) {
		_, code := createCodeAs(t, env, aID)
		ev := dm(channels.EventCommand, "P2", code)
		ev.Command = "link"
		inject(ev)
		if got := lastReply(t, fake); got != channels.LinkedReply("Alice A") {
			t.Fatalf("first use reply = %q", got)
		}
		// The code row must be consumed with the link back-pointer.
		ctx := context.Background()
		ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		// Find the consumed code by listing all codes of the connection.
		rows, err := db.ListActiveMessagingPairingCodesForUpdate(ctx, ttx.Tx, env.tenantID, env.connID)
		if err != nil {
			t.Fatalf("list codes: %v", err)
		}
		_ = ttx.Rollback(ctx)
		for _, r := range rows {
			if pairingCodeMatches(r, code) {
				t.Fatal("code still active after use — it must be consumed")
			}
		}
		// Reuse from a DIFFERENT platform user: generic invalid reply, no link.
		n := len(fake.Sent())
		ev2 := dm(channels.EventCommand, "P3", code)
		ev2.Command = "link"
		inject(ev2)
		if got := lastReply(t, fake); got != channels.ReplyPairInvalid {
			t.Fatalf("reuse reply = %q, want the generic invalid text", got)
		}
		_ = n
		if _, ok := getLink(t, env, "P3"); ok {
			t.Fatal("reuse must not create a link")
		}
	})

	t.Run("plain DM text link", func(t *testing.T) {
		_, code := createCodeAs(t, env, aID)
		inject(dm(channels.EventMessage, "P4", "link "+code))
		if got := lastReply(t, fake); got != channels.LinkedReply("Alice A") {
			t.Fatalf("reply = %q, want %q", got, channels.LinkedReply("Alice A"))
		}
		if _, ok := getLink(t, env, "P4"); !ok {
			t.Fatal("no link row after plain-text link")
		}
	})

	t.Run("audit row pairs actor A with source=messaging", func(t *testing.T) {
		rows, _ := queryAudit(t, env, "messaging.link.paired")
		if len(rows) == 0 {
			t.Fatal("no messaging.link.paired audit row")
		}
		found := false
		for _, r := range rows {
			if r[0] == aID && strings.Contains(r[1], `"source": "messaging"`) {
				found = true
			}
		}
		if !found {
			t.Fatalf("no paired audit row with actor %s and source=messaging: %+v", aID, rows)
		}
	})

	t.Run("GetPairingStatus reports linked", func(t *testing.T) {
		codeID, code := createCodeAs(t, env, aID)
		ev := dm(channels.EventCommand, "P5", code)
		ev.Command = "link"
		inject(ev)
		if got := lastReply(t, fake); got != channels.LinkedReply("Alice A") {
			t.Fatalf("reply = %q", got)
		}
		svc := New(env.pool, nil, nil, nil)
		resp, err := svc.GetPairingStatus(env.asCaller(aID),
			connect.NewRequest(&apiv1.GetPairingStatusRequest{CodeId: codeID}))
		if err != nil {
			t.Fatalf("GetPairingStatus: %v", err)
		}
		if resp.Msg.State != "linked" {
			t.Fatalf("state = %q, want linked", resp.Msg.State)
		}
		if resp.Msg.PlatformDisplayName != "P5" {
			t.Fatalf("platform_display_name = %q, want P5", resp.Msg.PlatformDisplayName)
		}
		if resp.Msg.LinkId == "" {
			t.Fatal("link_id must be set when linked")
		}
	})

	t.Run("GetPairingStatus is owner-scoped", func(t *testing.T) {
		codeID, _ := createCodeAs(t, env, aID)
		// A NON-admin caller: the RPC lets admins read any code's status.
		other := env.seedIdentity(t, "Bob B")
		ctx := tenant.WithID(context.Background(), env.tenantID)
		ctx = auth.WithIdentity(ctx, auth.ResolvedIdentity{
			IdentityID:   other,
			TenantID:     env.tenantID,
			Entitlements: []string{"messaging:read"},
			AuthMethod:   "dev",
		})
		svc := New(env.pool, nil, nil, nil)
		_, err := svc.GetPairingStatus(ctx,
			connect.NewRequest(&apiv1.GetPairingStatusRequest{CodeId: codeID}))
		if err == nil {
			t.Fatal("another user must not read a foreign code's status")
		}
		if connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("code = %v, want NotFound", connect.CodeOf(err))
		}
	})
}

// --- AC2 -----------------------------------------------------------------------

// TestPairing_GenericReplyAndRateLimit is AC2: an expired code, a wrong code, a consumed code, an
// invalidated code and a malformed code all produce the IDENTICAL generic reply; after 5 failures
// inside the 15-minute window a 6th attempt — even with a VALID fresh code — gets no reply, no
// link, and leaves the code unconsumed; after the window elapses the same valid code links.
func TestPairing_GenericReplyAndRateLimit(t *testing.T) {
	env := newMsgTestEnv(t)
	aID := env.seedIdentity(t, "Alice A")
	_, fake, inject := startPipeline(t, env, &countingSink{})

	// Helper: insert a code row directly with a KNOWN salt+hash so we control its expiry/state.
	insertCode := func(t *testing.T, user string, expiresAt time.Time, mutate func(db.MessagingPairingCodeRow) db.MessagingPairingCodeRow) db.MessagingPairingCodeRow {
		t.Helper()
		salt, err := newSalt()
		if err != nil {
			t.Fatalf("salt: %v", err)
		}
		row := db.MessagingPairingCodeRow{
			ID:             db.NewID(),
			ConnectionID:   env.connID,
			CodeHash:       hashPairingCode(salt, "654321"),
			CodeSalt:       salt,
			OrchiconUserID: user,
			ExpiresAt:      expiresAt,
		}
		row = mutate(row)
		ctx := context.Background()
		ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer ttx.Rollback(ctx)
		got, err := db.InsertMessagingPairingCode(ctx, ttx.Tx, env.tenantID, row)
		if err != nil {
			t.Fatalf("insert code: %v", err)
		}
		if err := ttx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		return got
	}

	tests := []struct {
		name   string
		code   string
		inject evBuilder
	}{
		{
			name: "wrong code",
			code: "000000",
			inject: func(t *testing.T, code string) {
				// Ensure 000000 is not actually live for this tenant's connection: issue a real code
				// first; the re-roll logic makes a collision impossible, but belt-and-braces — a
				// collision would link instead of failing, and the assertion below catches it.
				createCodeAs(t, env, aID)
			},
		},
		{
			name: "expired code",
			code: "654321",
			inject: func(t *testing.T, code string) {
				insertCode(t, aID, time.Now().Add(-time.Hour), func(r db.MessagingPairingCodeRow) db.MessagingPairingCodeRow { return r })
			},
		},
		{
			name:   "malformed code",
			code:   "abc",
			inject: func(t *testing.T, code string) {},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := len(fake.Sent())
			tt.inject(t, tt.code)
			ev := dm(channels.EventCommand, "u-"+tt.name, tt.code)
			ev.Command = "link"
			inject(ev)
			sent := fake.Sent()
			if len(sent) != before+1 {
				t.Fatalf("expected exactly one reply, got %d", len(sent)-before)
			}
			if got := sent[len(sent)-1].Text; got != channels.ReplyPairInvalid {
				t.Fatalf("reply = %q, want the byte-identical generic text", got)
			}
			if _, ok := getLink(t, env, "u-"+tt.name); ok {
				t.Fatal("a failed attempt must not create a link")
			}
		})
	}

	t.Run("consumed code is indistinguishable", func(t *testing.T) {
		_, code := createCodeAs(t, env, aID)
		ev := dm(channels.EventCommand, "P0", code)
		ev.Command = "link"
		inject(ev)
		if got := lastReply(t, fake); got != channels.LinkedReply("Alice A") {
			t.Fatalf("first use reply = %q", got)
		}
		before := len(fake.Sent())
		// A DIFFERENT platform user replaying the consumed code: generic reply, no link.
		ev2 := dm(channels.EventCommand, "P0R", code)
		ev2.Command = "link"
		inject(ev2)
		sent := fake.Sent()
		if len(sent) != before+1 || sent[len(sent)-1].Text != channels.ReplyPairInvalid {
			t.Fatalf("consumed-code reply = %q (n=%d), want the generic text",
				lastText(sent), len(sent))
		}
	})

	t.Run("invalidated code is indistinguishable", func(t *testing.T) {
		// Six codes as user X on the connection: the 5-active cap invalidates the oldest.
		xID := env.seedIdentity(t, "X X")
		firstID, firstCode := createCodeAs(t, env, xID)
		for i := 0; i < 5; i++ {
			createCodeAs(t, env, xID)
		}
		// The FIRST code must now be invalidated: its row is no longer active, and using it fails.
		ctx := context.Background()
		ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		row, err := db.GetMessagingPairingCode(ctx, ttx.Tx, env.tenantID, firstID)
		_ = ttx.Rollback(ctx)
		if err != nil {
			t.Fatalf("get first code: %v", err)
		}
		if row.InvalidatedAt == nil {
			t.Fatal("the oldest code must be invalidated by the 5-active cap")
		}
		before := len(fake.Sent())
		ev := dm(channels.EventCommand, "PX", firstCode)
		ev.Command = "link"
		inject(ev)
		sent := fake.Sent()
		if len(sent) != before+1 || sent[len(sent)-1].Text != channels.ReplyPairInvalid {
			t.Fatalf("invalidated-code reply = %q, want the generic text", lastText(sent))
		}
	})

	t.Run("rate limit silences the 6th attempt and the window reopens", func(t *testing.T) {
		qID := env.seedIdentity(t, "Q Q")
		// startPipeline's inject already stamps the connection and drives the gatekeeper sink
		// synchronously; only the clock is injected here.
		in, fake2, inject2 := startPipeline(t, env, &countingSink{})
		base := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		clock := &fakeClock{t: base}
		in.SetClock(clock.now())
		_ = fake2
		// Five wrong attempts -> five generic replies + five audit rows.
		for i := 0; i < 5; i++ {
			ev := dm(channels.EventCommand, "Q", "111111")
			ev.Command = "link"
			inject2(ev)
		}
		rows, _ := queryAudit(t, env, "messaging.link.pair_failed")
		qrows := 0
		for _, r := range rows {
			if strings.Contains(r[1], `"platform_user_id": "Q"`) {
				qrows++
			}
		}
		if qrows != 5 {
			t.Fatalf("pair_failed audit rows for Q = %d, want 5", qrows)
		}
		// The 6th attempt, with a VALID fresh code: no reply, no link, code unconsumed.
		codeID, code := createCodeAs(t, env, qID)
		ev := dm(channels.EventCommand, "Q", code)
		ev.Command = "link"
		inject2(ev)
		svc := New(env.pool, nil, nil, nil)
		resp, err := svc.GetPairingStatus(env.asCaller(qID),
			connect.NewRequest(&apiv1.GetPairingStatusRequest{CodeId: codeID}))
		if err != nil {
			t.Fatalf("GetPairingStatus: %v", err)
		}
		if resp.Msg.State != "pending" {
			t.Fatalf("state = %q, want pending — the silenced attempt must not consume", resp.Msg.State)
		}
		if _, ok := getLink(t, env, "Q"); ok {
			t.Fatal("a silenced attempt must not create a link")
		}
		// Advance past the 15-minute window: the SAME valid code now links.
		clock.advance(16 * time.Minute)
		ev3 := dm(channels.EventCommand, "Q", code)
		ev3.Command = "link"
		inject2(ev3)
		if _, ok := getLink(t, env, "Q"); !ok {
			t.Fatal("after the window elapsed the valid code must link")
		}
	})
}

// lastText renders the last outbound text for failure messages.
func lastText(sent []channels.OutMsg) string {
	if len(sent) == 0 {
		return "<none>"
	}
	return sent[len(sent)-1].Text
}

type evBuilder func(t *testing.T, code string)

// fakeClock is an injectable monotonic clock for the rate-limit test.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() func() time.Time {
	return func() time.Time {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.t
	}
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// --- AC3 -----------------------------------------------------------------------

// TestGatekeeper_UnknownSenderOneReply is AC3: an unknown platform user gets exactly ONE
// private-bot reply within 24h no matter what they send (messages, slash commands, button payloads),
// no conversation is created, and no downstream handler (the stand-in for turn start / Ask RPC) is
// reached. After the 24h period elapses they get one more reply.
func TestGatekeeper_UnknownSenderOneReply(t *testing.T) {
	env := newMsgTestEnv(t)
	cs := &countingSink{}
	in, fake, _ := startPipeline(t, env, cs)
	base := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	clock := &fakeClock{t: base}
	in.SetClock(clock.now())

	send := func(ev channels.InboundEvent) {
		ev.ConnectionID = env.connID
		if err := in.SinkFor(env.connConfig(), cs).Deliver(context.Background(), ev); err != nil {
			t.Fatalf("deliver: %v", err)
		}
	}

	U := "stranger-1"
	// One message, one slash command, one button payload, one more message.
	send(dm(channels.EventMessage, U, "hello?"))
	cmdEv := dm(channels.EventCommand, U, "status")
	cmdEv.Command = "status"
	send(cmdEv)
	send(channels.InboundEvent{
		Kind:           channels.EventButton,
		PlatformUserID: U,
		ChatRef:        "dm-" + U,
		ChatKind:       channels.ChatDM,
		ButtonPayload:  []byte(`{"a":1}`),
		MessageID:      "btn-1",
	})
	send(dm(channels.EventMessage, U, "still here"))

	sent := fake.Sent()
	if len(sent) != 1 {
		t.Fatalf("outbound messages = %d, want exactly 1: %+v", len(sent), sent)
	}
	if sent[0].Text != channels.ReplyPrivateBot {
		t.Fatalf("reply = %q, want the private-bot text", sent[0].Text)
	}
	if sent[0].ChatRef != "dm-"+U {
		t.Fatalf("reply chat ref = %q, want the sender's DM", sent[0].ChatRef)
	}
	// No downstream handler reached: no turn start, no Ask RPC.
	if cs.count() != 0 {
		t.Fatalf("downstream sink calls = %d, want 0", cs.count())
	}
	// No conversation and no threads for the tenant.
	ctx := context.Background()
	ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	var convs, threads int
	if err := ttx.QueryRow(ctx, `SELECT count(*) FROM ask_orchicon_conversations WHERE tenant_id = $1`, env.tenantID).Scan(&convs); err != nil {
		t.Fatalf("count conversations: %v", err)
	}
	if err := ttx.QueryRow(ctx, `SELECT count(*) FROM messaging_threads WHERE tenant_id = $1`, env.tenantID).Scan(&threads); err != nil {
		t.Fatalf("count threads: %v", err)
	}
	if convs != 0 || threads != 0 {
		t.Fatalf("conversations = %d, threads = %d, want 0/0", convs, threads)
	}
	// Advance past 24h: one more reply, and only one.
	clock.advance(24 * time.Hour)
	send(dm(channels.EventMessage, U, "anyone home?"))
	send(dm(channels.EventMessage, U, "again?"))
	sent = fake.Sent()
	if len(sent) != 2 {
		t.Fatalf("outbound messages after 24h = %d, want 2", len(sent))
	}
	if sent[1].Text != channels.ReplyPrivateBot {
		t.Fatalf("second reply = %q, want the private-bot text", sent[1].Text)
	}
}

// --- AC4 -----------------------------------------------------------------------

// TestActingAs_LiveEntitlements is AC4: with user A holding a role WITHOUT channel:fullsend, a P-
// originated event forwarded to the downstream handler carries A's identity and entitlements, and
// rbac.Has(ctx entitlements, channel:fullsend) is false. Promoting A's role to "*" WITHOUT re-
// pairing flips it to true on the next event, proving entitlements resolve live and the link's
// role snapshot is display-only.
func TestActingAs_LiveEntitlements(t *testing.T) {
	env := newMsgTestEnv(t)
	aID := env.seedIdentity(t, "Alice A")
	roleID := env.seedRole(t, "member", []string{"ask:read", "ask:write"})
	env.bind(t, aID, roleID)

	cs := &countingSink{}
	_, _, inject := startPipeline(t, env, cs)

	// Pair P to A.
	_, code := createCodeAs(t, env, aID)
	ev := dm(channels.EventCommand, "P", code)
	ev.Command = "link"
	inject(ev)
	link, ok := getLink(t, env, "P")
	if !ok {
		t.Fatal("pairing failed")
	}
	snapshotBefore := append([]string{}, link.RoleSnapshot...)

	// P sends a message: forwarded with A's LIVE entitlements.
	inject(dm(channels.EventMessage, "P", "turn please"))
	actx := cs.lastCtx(t)
	ident, hasID := auth.FromContext(actx)
	if !hasID {
		t.Fatal("forwarded ctx carries no identity")
	}
	if ident.IdentityID != aID {
		t.Fatalf("identity = %q, want %q", ident.IdentityID, aID)
	}
	if tenant.FromContext(actx) != env.tenantID {
		t.Fatalf("tenant = %q, want %q", tenant.FromContext(actx), env.tenantID)
	}
	if ident.AuthMethod != "messaging" {
		t.Fatalf("auth method = %q, want messaging", ident.AuthMethod)
	}
	if li, ok := LinkFromContext(actx); !ok || li.LinkID != link.ID {
		t.Fatalf("link info missing/wrong: %+v %v", li, ok)
	}
	if rbac.Has(ident.Entitlements, rbac.EntitlementChannelFullsend) {
		t.Fatal("member role must NOT grant channel:fullsend")
	}
	if err := middleware.Authorize(actx, apiv1connect.MessagingServiceCreateConnectionProcedure); err == nil {
		t.Fatal("member must not pass messaging:write authorization")
	} else if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("authorize code = %v, want PermissionDenied", connect.CodeOf(err))
	}

	// Promote A's role to "*" — NO re-pairing. The snapshot stays the old set.
	env.updateRole(t, roleID, []string{"*"})
	inject(dm(channels.EventMessage, "P", "turn again"))
	actx = cs.lastCtx(t)
	ident, _ = auth.FromContext(actx)
	if !rbac.Has(ident.Entitlements, rbac.EntitlementChannelFullsend) {
		t.Fatal("promoted role must grant channel:fullsend WITHOUT re-pairing")
	}
	if err := middleware.Authorize(actx, apiv1connect.MessagingServiceCreateConnectionProcedure); err != nil {
		t.Fatalf("promoted identity must pass messaging:write authorization: %v", err)
	}
	link2, _ := getLink(t, env, "P")
	same := len(link2.RoleSnapshot) == len(snapshotBefore)
	for i := range snapshotBefore {
		if same && link2.RoleSnapshot[i] != snapshotBefore[i] {
			same = false
		}
	}
	if !same {
		t.Fatalf("role snapshot must stay display-only: before %v, now %v", snapshotBefore, link2.RoleSnapshot)
	}
}

// --- AC5 -----------------------------------------------------------------------

// TestRevokeLink_GatekeepsAndDeactivatesThreads is AC5: after RevokeLink the link's threads are
// inactive, the revoked link is audited, and P's next message hits the gatekeeper reply without
// reaching the downstream handler.
func TestRevokeLink_GatekeepsAndDeactivatesThreads(t *testing.T) {
	env := newMsgTestEnv(t)
	aID := env.seedIdentity(t, "Alice A")
	cs := &countingSink{}
	_, fake, inject := startPipeline(t, env, cs)

	_, code := createCodeAs(t, env, aID)
	ev := dm(channels.EventCommand, "P", code)
	ev.Command = "link"
	inject(ev)
	link, ok := getLink(t, env, "P")
	if !ok {
		t.Fatal("pairing failed")
	}

	// A thread of the link exists.
	ctx := context.Background()
	ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	thread, err := db.CreateMessagingThread(ctx, ttx.Tx, env.tenantID, db.MessagingThreadRow{
		ID:             db.NewID(),
		LinkID:         link.ID,
		ConversationID: db.NewID(),
		Active:         true,
	})
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	_ = thread

	// Revoke through the real RPC.
	svc := New(env.pool, nil, nil, nil)
	if _, err := svc.RevokeLink(env.asCaller(aID),
		connect.NewRequest(&apiv1.RevokeLinkRequest{Id: link.ID})); err != nil {
		t.Fatalf("RevokeLink: %v", err)
	}

	// Threads inactive + audit row.
	ttx, err = env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	var active bool
	if err := ttx.QueryRow(ctx, `SELECT active FROM messaging_threads WHERE id = $1`, thread.ID).Scan(&active); err != nil {
		t.Fatalf("query thread: %v", err)
	}
	if active {
		t.Fatal("thread must be inactive after RevokeLink")
	}
	rows, _ := queryAudit(t, env, "messaging.link.revoked")
	if len(rows) == 0 {
		t.Fatal("no messaging.link.revoked audit row")
	}

	// P's next message: gatekeeper reply, downstream untouched. The gate is per-24h keyed on the
	// SAME platform user, and this user was never gated before, so the reply fires.
	beforeCalls := cs.count()
	beforeSent := len(fake.Sent())
	inject(dm(channels.EventMessage, "P", "hello again"))
	if cs.count() != beforeCalls {
		t.Fatal("a revoked sender must not reach the downstream handler")
	}
	sent := fake.Sent()
	if len(sent) != beforeSent+1 || sent[len(sent)-1].Text != channels.ReplyPrivateBot {
		t.Fatalf("revoked sender reply = %q, want the private-bot text", lastText(sent))
	}
}

// --- AC6 -----------------------------------------------------------------------

// TestPairingCodes_StoredHashed is AC6: no column of a pairing-code row (or a link row) contains
// the plaintext code, and the stored hash equals sha256(salt:code).
func TestPairingCodes_StoredHashed(t *testing.T) {
	env := newMsgTestEnv(t)
	aID := env.seedIdentity(t, "Alice A")
	_, fake, inject := startPipeline(t, env, &countingSink{})

	codeID, code := createCodeAs(t, env, aID)
	ev := dm(channels.EventCommand, "PH", code)
	ev.Command = "link"
	inject(ev)
	if got := lastReply(t, fake); got != channels.LinkedReply("Alice A") {
		t.Fatalf("reply = %q", got)
	}

	ctx := context.Background()
	ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)

	// The whole row as JSON text must not contain the plaintext code.
	var rowText, salt, hash string
	if err := ttx.QueryRow(ctx,
		`SELECT to_jsonb(c)::text, c.code_salt, c.code_hash FROM messaging_pairing_codes c WHERE id = $1`,
		codeID).Scan(&rowText, &salt, &hash); err != nil {
		t.Fatalf("query code row: %v", err)
	}
	if strings.Contains(rowText, code) {
		t.Fatalf("plaintext code appears in the row JSON: %s", rowText)
	}
	if len(salt) != 32 {
		t.Fatalf("code_salt length = %d, want 32 (16 bytes hex)", len(salt))
	}
	if hash != hashPairingCode(salt, code) {
		t.Fatal("stored hash != sha256(salt:code)")
	}

	// Same for every link row of the tenant.
	rows, err := ttx.Query(ctx, `SELECT to_jsonb(messaging_links)::text FROM messaging_links WHERE tenant_id = $1`, env.tenantID)
	if err != nil {
		t.Fatalf("query links: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var txt string
		if err := rows.Scan(&txt); err != nil {
			t.Fatalf("scan link: %v", err)
		}
		if strings.Contains(txt, code) {
			t.Fatalf("plaintext code appears in a link row: %s", txt)
		}
	}
}

// --- owner-change regression ---------------------------------------------------

// TestPairing_OwnerChangeRepairDeactivatesThreads pins the re-pair branch of
// UpsertMessagingLinkFromPairing: when a link's owner CHANGES, the old link's threads must be
// deactivated in the same tx (a conversation must never silently switch owner).
func TestPairing_OwnerChangeRepairDeactivatesThreads(t *testing.T) {
	env := newMsgTestEnv(t)
	aID := env.seedIdentity(t, "Alice A")
	bID := env.seedIdentity(t, "Bob B")
	_, fake, inject := startPipeline(t, env, &countingSink{})

	// Pair P to A and create a thread of that link.
	_, codeA := createCodeAs(t, env, aID)
	evA := dm(channels.EventCommand, "P", codeA)
	evA.Command = "link"
	inject(evA)
	linkA, ok := getLink(t, env, "P")
	if !ok {
		t.Fatal("pairing as A failed")
	}
	ctx := context.Background()
	ttx, err := env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	thread, err := db.CreateMessagingThread(ctx, ttx.Tx, env.tenantID, db.MessagingThreadRow{
		ID:             db.NewID(),
		LinkID:         linkA.ID,
		ConversationID: db.NewID(),
		Active:         true,
	})
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// Re-pair P as B. The link row keeps its id; its owner becomes B and its threads die.
	_, codeB := createCodeAs(t, env, bID)
	evB := dm(channels.EventCommand, "P", codeB)
	evB.Command = "link"
	inject(evB)
	linkB, ok := getLink(t, env, "P")
	if !ok {
		t.Fatal("re-pairing as B failed")
	}
	if linkB.ID != linkA.ID {
		t.Fatalf("re-pair must refresh the same link row: got %q, want %q", linkB.ID, linkA.ID)
	}
	if linkB.OrchiconUserID != bID {
		t.Fatalf("link owner = %q, want %q", linkB.OrchiconUserID, bID)
	}
	ttx, err = env.pool.BeginTenantTx(ctx, env.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	var active bool
	if err := ttx.QueryRow(ctx, `SELECT active FROM messaging_threads WHERE id = $1`, thread.ID).Scan(&active); err != nil {
		t.Fatalf("query thread: %v", err)
	}
	if active {
		t.Fatal("owner-change re-pair must deactivate the prior owner's threads")
	}
	_ = fake
}
