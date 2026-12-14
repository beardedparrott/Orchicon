// selftest.go — RunSelfTest (Messaging epic, task 8/11): an end-to-end proof that a Slack
// connection works, driven against the REAL connector (Socket Mode inbound + Web API outbound).
// Basic steps need only the bot credentials; user steps additionally use an optional stored
// test-user token (xoxp-) to DM the bot through Slack's Web API and check the real replies.
// Slack has no API to click a button or invoke a slash command as a user, so slash commands are
// sent as plain-text "/cmd args" messages (the bridge parses that form) and button presses are
// performed via Connector.SimulateBlockAction — the step detail says so honestly.
package messaging

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/slack"
	"github.com/beardedparrott/orchicon/internal/db"
	slackapi "github.com/slack-go/slack"
	"google.golang.org/protobuf/types/known/durationpb"
)

// SelfTestBridge is the bridge surface RunSelfTest needs (*Bridge satisfies it).
type SelfTestBridge interface {
	EnqueueAlert(ctx context.Context, link db.MessagingLinkRow, sourceID, text string, buttons []channels.Button) (bool, error)
	// PostSelfTestPermission posts a synthetic permission card (ask id prefix "selftest-")
	// into the link's DM. It returns the ask id, which keys the messaging_cards row.
	PostSelfTestPermission(ctx context.Context, link db.MessagingLinkRow, chatRef, convID string) (cardID string, err error)
}

var _ SelfTestBridge = (*Bridge)(nil)

// selfTestStepTimeout bounds every step (a var so tests can shrink it).
var selfTestStepTimeout = 20 * time.Second

// tinyPNG is a 1×1 PNG for the image step (the bot only needs to RECEIVE a file).
var tinyPNG = func() []byte {
	b, err := base64.StdEncoding.DecodeString(
		"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		panic("messaging: tiny png decode: " + err.Error())
	}
	return b
}()

// RunSelfTest runs the connection self-test and audits the pass/fail summary. It never echoes
// credential values; step details are plain English about platform state only.
func (s *Service) RunSelfTest(ctx context.Context, req *connect.Request[apiv1.RunSelfTestRequest]) (*connect.Response[apiv1.RunSelfTestResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	caller, ok := auth.FromContext(ctx)
	if !ok || caller.IdentityID == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errNoIdentity)
	}
	connID := req.Msg.GetConnectionId()
	if connID == "" {
		return nil, invalid("connection_id is required")
	}

	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, mapErr("run self test", err)
	}
	row, err := db.GetMessagingConnection(ctx, ttx.Tx, tenantID, connID)
	_ = ttx.Rollback(ctx)
	if err != nil {
		return nil, mapErr("run self test", err)
	}
	if row.Kind != channels.KindSlack {
		return nil, invalid("the self-test is implemented for slack connections only (kind %q)", row.Kind)
	}
	creds, err := s.resolveCredentials(ctx, tenantID, row)
	if err != nil {
		return nil, mapErr("run self test", err)
	}

	var conn *slack.Connector
	if s.rt != nil {
		if c, ok := s.rt.Connector(connID); ok {
			conn, _ = c.(*slack.Connector)
		}
	}

	r := &selfTestRunner{
		svc: s, tenantID: tenantID, connID: connID, conn: conn, creds: creds,
		caller: caller, includeUser: req.Msg.GetIncludeUserSteps(), reqLinkID: req.Msg.GetLinkId(),
	}
	r.runBasicSteps(ctx)
	if r.includeUser {
		if creds["test_user_token"] == "" {
			r.addSkipped("user_steps", "not requested: no test-user token stored")
		} else {
			r.runUserSteps(ctx)
		}
	} else if creds["test_user_token"] != "" {
		r.addSkipped("user_steps", "not requested")
	}

	resp := &apiv1.RunSelfTestResponse{Steps: r.steps, Ok: len(r.steps) > 0}
	for _, st := range r.steps {
		if !st.GetSkipped() && !st.GetOk() {
			resp.Ok = false
			break
		}
	}

	s.auditSelfTest(ctx, tenantID, connID, resp, req.Msg.GetIncludeUserSteps())
	return connect.NewResponse(resp), nil
}

// auditSelfTest writes the pass/fail summary (NEVER step details, never tokens) in its own tx.
func (s *Service) auditSelfTest(ctx context.Context, tenantID, connID string, resp *apiv1.RunSelfTestResponse, includeUser bool) {
	var passed, failed, skipped int
	var failedSteps []string
	for _, st := range resp.GetSteps() {
		switch {
		case st.GetSkipped():
			skipped++
		case st.GetOk():
			passed++
		default:
			failed++
			failedSteps = append(failedSteps, st.GetStep())
		}
	}
	after, _ := json.Marshal(map[string]any{
		"ok": resp.GetOk(), "passed": passed, "failed": failed, "skipped": skipped,
		"include_user_steps": includeUser, "failed_steps": failedSteps,
	})
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		s.log.Warn("self-test: audit tx failed", "connection", connID, "error", err)
		return
	}
	defer ttx.Rollback(ctx)
	if err := recordAudit(ctx, ttx.Tx, tenantID, "messaging.selftest.run",
		"messaging_connection", connID, nil, after); err != nil {
		s.log.Warn("self-test: audit write failed", "connection", connID, "error", err)
		return
	}
	if err := ttx.Commit(ctx); err != nil {
		s.log.Warn("self-test: audit commit failed", "connection", connID, "error", err)
	}
}

// --- runner ---------------------------------------------------------------------

type selfTestRunner struct {
	svc         *Service
	tenantID    string
	connID      string
	conn        *slack.Connector
	creds       map[string]string
	caller      auth.ResolvedIdentity
	includeUser bool
	reqLinkID   string

	steps []*apiv1.SelfTestStep
	failed bool

	// shared state filled by earlier steps
	target    db.MessagingLinkRow // operator link the basic DM steps target
	botUserID string
	testUser  *slack.UserClient // user steps
	testLink  db.MessagingLinkRow
	dmID      string // bot↔test-user DM channel
}

// run executes one step with its own timeout; a failed step makes every later step skipped
// EXCEPT cleanup, which always runs.
func (r *selfTestRunner) run(name string, timeout time.Duration, fn func(ctx context.Context) (string, error)) {
	if r.failed {
		r.addSkipped(name, "skipped: an earlier step failed")
		return
	}
	r.runForce(name, timeout, fn)
}

func (r *selfTestRunner) runForce(name string, timeout time.Duration, fn func(ctx context.Context) (string, error)) {
	start := time.Now()
	st := &apiv1.SelfTestStep{Step: name}
	sctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	detail, err := fn(sctx)
	st.Duration = durationpb.New(time.Since(start))
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		st.Ok = false
		st.Detail = fmt.Sprintf("%s timed out after %s", name, timeout)
		r.failed = true
	case err != nil:
		st.Ok = false
		st.Detail = strings.TrimSpace(detail + ": " + err.Error())
		r.failed = true
	default:
		st.Ok = true
		st.Detail = detail
	}
	r.steps = append(r.steps, st)
}

func (r *selfTestRunner) addSkipped(name, detail string) {
	r.steps = append(r.steps, &apiv1.SelfTestStep{Step: name, Skipped: true, Detail: detail})
}

func (r *selfTestRunner) runBasicSteps(ctx context.Context) {
	r.run("connect", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		if r.conn == nil {
			return "connection is not running — enable it first", errors.New("no live connector")
		}
		if st, ok := r.svc.rt.Status(r.connID); ok && st.State == channels.StateConnected {
			return "connector is live and connected", nil
		}
		return "connection is not running — enable it first", errors.New("state is not connected")
	})

	r.run("auth.test", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		id, err := r.conn.BotUserID(ctx)
		if err != nil {
			return "auth.test failed", err
		}
		r.botUserID = id
		team, _, terr := r.conn.AuthTeam(ctx)
		if terr != nil || team == "" {
			team = "?"
		}
		return fmt.Sprintf("bot user %s on team %s", id, team), nil
	})

	r.run("dm", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		link, err := r.selfTestTargetLink(ctx)
		if err != nil {
			return "", err
		}
		r.target = link
		if r.conn == nil {
			return "connection is not running — enable it first", errors.New("no live connector")
		}
		chatRef, err := r.conn.OpenIM(ctx, link.PlatformUserID)
		if err != nil {
			return "could not open the DM", err
		}
		if _, err := r.conn.Send(ctx, channels.OutMsg{ChatRef: chatRef, Text: "✅ Orchicon self-test"}); err != nil {
			return "could not send the self-test DM", err
		}
		return "DM opened and '✅ Orchicon self-test' delivered", nil
	})

	r.run("button_card", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		if r.conn == nil {
			return "connection is not running — enable it first", errors.New("no live connector")
		}
		if r.target.ID == "" {
			return "no target link", errors.New("dm step did not resolve a link")
		}
		chatRef, err := r.conn.OpenIM(ctx, r.target.PlatformUserID)
		if err != nil {
			return "could not open the DM", err
		}
		// The payload is UNSIGNED on purpose: the bridge's signed-button check rejects a real
		// click harmlessly. The step only proves a card posts.
		ref, err := r.conn.Send(ctx, channels.OutMsg{
			ChatRef: chatRef,
			Text:    "Self-test button card",
			Buttons: []channels.Button{{ID: "selftest", Label: "Self-test OK", Payload: []byte("selftest:noop")}},
		})
		if err != nil {
			return "could not post the button card", err
		}
		if ref.MessageID == "" {
			return "button card returned no message ref", errors.New("empty ref")
		}
		return "button card posted (unsigned payload — a real click is rejected by design)", nil
	})
}

// selfTestTargetLink resolves the link the basic steps DM: req.link_id when given, else the
// caller's own active link on this connection.
func (r *selfTestRunner) selfTestTargetLink(ctx context.Context) (db.MessagingLinkRow, error) {
	ttx, err := r.svc.pool.BeginTenantTx(ctx, r.tenantID)
	if err != nil {
		return db.MessagingLinkRow{}, err
	}
	defer ttx.Rollback(ctx)
	if r.reqLinkID != "" {
		return db.GetMessagingLink(ctx, ttx.Tx, r.tenantID, r.reqLinkID)
	}
	rows, err := db.ListMessagingLinks(ctx, ttx.Tx, r.tenantID, r.connID, false)
	if err != nil {
		return db.MessagingLinkRow{}, err
	}
	for _, l := range rows {
		if l.OrchiconUserID == r.caller.IdentityID && l.RevokedAt == nil {
			return l, nil
		}
	}
	return db.MessagingLinkRow{}, errors.New("link your Slack account first (/link)")
}

func (r *selfTestRunner) runUserSteps(ctx context.Context) {
	r.run("user.auth", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		uc, err := slack.NewUserClient(ctx, r.svc.slackOpts, r.creds["test_user_token"])
		if err != nil {
			return "test-user token rejected", err
		}
		if r.target.ID != "" && uc.UserID() == r.target.PlatformUserID {
			return "", errors.New("the test-user token belongs to the linked operator — use a separate Slack user")
		}
		r.testUser = uc
		return fmt.Sprintf("test user %s authenticated", uc.UserID()), nil
	})

	r.run("user.cleanup_before", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		if err := r.svc.purgeSelfTestUser(ctx, r.tenantID, r.connID, r.testUser.UserID()); err != nil {
			return "pre-run cleanup failed", err
		}
		return "any stale test-user link and conversations removed", nil
	})

	r.run("user.link", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		code, _, err := r.svc.issuePairingCode(ctx, r.tenantID, r.connID, r.caller.IdentityID)
		if err != nil {
			return "could not issue a pairing code", err
		}
		dmID, err := r.testUser.OpenIMWith(ctx, r.botUserID)
		if err != nil {
			return "could not open the DM with the bot", err
		}
		r.dmID = dmID
		after, err := r.testUser.Post(ctx, dmID, "/link "+code)
		if err != nil {
			return "could not send /link", err
		}
		// The gatekeeper consumes the code and creates the link; poll for it AND a bot reply.
		if err := pollUntil(ctx, 200*time.Millisecond, selfTestStepTimeout, func() (bool, error) {
			ttx, terr := r.svc.pool.BeginTenantTx(ctx, r.tenantID)
			if terr != nil {
				return false, terr
			}
			_, gerr := db.GetActiveMessagingLinkByPlatformUser(ctx, ttx.Tx, r.tenantID, r.connID, r.testUser.UserID())
			_ = ttx.Rollback(ctx)
			return gerr == nil, nil
		}); err != nil {
			return "the bot never linked the test user (check the pairing code path)", err
		}
		link, err := r.getActiveTestLink(ctx)
		if err != nil {
			return "link created but could not be loaded", err
		}
		r.testLink = link
		if _, err := r.testUser.WaitForBotReply(ctx, dmID, after, r.botUserID, func(m slackapi.Message) bool {
			return strings.TrimSpace(m.Text) != ""
		}); err != nil {
			return "the link was created but the bot never replied", err
		}
		return fmt.Sprintf("test user %s linked via /link and the bot replied", r.testUser.UserID()), nil
	})

	r.run("user.text", selfTestStepTimeout*3, func(ctx context.Context) (string, error) {
		after, err := r.testUser.Post(ctx, r.dmID, "Reply with the single word: pong")
		if err != nil {
			return "could not send the text", err
		}
		m, err := r.testUser.WaitForBotReply(ctx, r.dmID, after, r.botUserID, func(m slackapi.Message) bool {
			// The FINAL reply: any bot message that is not the bridge's placeholder.
			t := strings.TrimSpace(m.Text)
			return t != "" && !strings.Contains(t, NoticeThinking)
		})
		if err != nil {
			return "no final reply arrived", err
		}
		return "final reply received: " + truncateSelfTest(m.Text, 60), nil
	})

	r.run("user.project", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		after, err := r.testUser.Post(ctx, r.dmID, "/project")
		if err != nil {
			return "could not send /project", err
		}
		if _, err := r.testUser.WaitForBotReply(ctx, r.dmID, after, r.botUserID, nil); err != nil {
			return "no reply to /project", err
		}
		return "/project answered", nil
	})

	r.run("user.mode", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		after, err := r.testUser.Post(ctx, r.dmID, "/mode iteration")
		if err != nil {
			return "could not send /mode iteration", err
		}
		m, err := r.testUser.WaitForBotReply(ctx, r.dmID, after, r.botUserID, func(m slackapi.Message) bool {
			return strings.Contains(m.Text, "iteration")
		})
		if err != nil {
			return "the /mode reply did not mention iteration", err
		}
		return "/mode iteration applied: " + truncateSelfTest(m.Text, 60), nil
	})

	r.run("user.model", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		pair, err := r.modelPair()
		if err != nil {
			return "", err
		}
		after, err := r.testUser.Post(ctx, r.dmID, "/model list "+pair)
		if err != nil {
			return "could not list models", err
		}
		// Wait for the listing page carrying a "Use" button, then click it via SimulateBlockAction
		// (Slack has no user click API — the detail says so).
		var aid, val string
		if err := pollUntil(ctx, 300*time.Millisecond, selfTestStepTimeout, func() (bool, error) {
			msgs, merr := r.testUser.History(ctx, r.dmID, after)
			if merr != nil {
				return false, merr
			}
			for _, m := range msgs {
				if a, v, ok := slack.ButtonValue(m, "Use"); ok {
					aid, val = a, v
					return true, nil
				}
			}
			return false, nil
		}); err != nil {
			return "no model page with a Use button arrived", err
		}
		if err := r.conn.SimulateBlockAction(ctx, r.testUser.UserID(), r.dmID, aid, val); err != nil {
			return "could not simulate the Use click", err
		}
		if _, err := r.testUser.WaitForBotReply(ctx, r.dmID, after, r.botUserID, nil); err != nil {
			return "the Use click produced no reply", err
		}
		return "model Use clicked (click simulated: Slack has no user click API)", nil
	})

	// user.model_turn (Messaging 11/11, AC4): the turn AFTER the Use click must run on the
	// selected model and its usage must be recorded against it. This is the step that makes
	// "the turn after Use recorded usage against the selected model ref" provable: it reports
	// the conversation id and the model ref in its detail, and reads the usage rows back.
	r.run("user.model_turn", selfTestStepTimeout*3, func(ctx context.Context) (string, error) {
		start := time.Now()
		convID, err := r.testConvID(ctx)
		if err != nil {
			return "no test conversation", err
		}
		ttx, terr := r.svc.pool.BeginTenantTx(ctx, r.tenantID)
		if terr != nil {
			return "could not read the conversation", terr
		}
		conv, gerr := db.GetConversation(ctx, ttx.Tx, r.tenantID, convID)
		_ = ttx.Rollback(ctx)
		if gerr != nil {
			return "could not read the conversation", gerr
		}
		want := conv.ModelRef
		if want == "" && r.testLink.DefaultModelRef != nil {
			want = *r.testLink.DefaultModelRef
		}
		if want == "" {
			return "", errors.New("Use did not set a model on the conversation")
		}
		after, err := r.testUser.Post(ctx, r.dmID, "Reply with the single word: ok")
		if err != nil {
			return "could not send the turn after Use", err
		}
		if _, err := r.testUser.WaitForBotReply(ctx, r.dmID, after, r.botUserID, func(m slackapi.Message) bool {
			// The FINAL reply: the same predicate as user.text (not the bridge's placeholder).
			t := strings.TrimSpace(m.Text)
			return t != "" && !strings.Contains(t, NoticeThinking)
		}); err != nil {
			return "the turn after Use got no final reply", err
		}
		// The usage row is written by the recorder just after the final message lands, so poll.
		// Both session ids are queried: the conversation id and the conversation's session id
		// (the two ids the Ask delete path de-links).
		var matched *db.UsageRecordRow
		var seen []string
		if err := pollUntil(ctx, 300*time.Millisecond, selfTestStepTimeout, func() (bool, error) {
			for _, sid := range []string{convID, conv.SessionID} {
				if sid == "" {
					continue
				}
				ttx, terr := r.svc.pool.BeginTenantTx(ctx, r.tenantID)
				if terr != nil {
					return false, terr
				}
				rows, rerr := db.ListUsageRecords(ctx, ttx.Tx, db.ListUsageRecordsFilter{
					TenantID: r.tenantID, SessionID: sid, StartTime: start, PageSize: 20,
				})
				_ = ttx.Rollback(ctx)
				if rerr != nil {
					return false, rerr
				}
				for i := range rows {
					if usageMatchesModel(want, rows[i].Provider, rows[i].Model) {
						matched = &rows[i]
						return true, nil
					}
					seen = append(seen, rows[i].Provider+"/"+rows[i].Model)
				}
			}
			return false, nil
		}); err != nil {
			return "", err
		}
		if matched == nil {
			if len(seen) > 0 {
				return "usage recorded on " + seen[len(seen)-1], errors.New("expected "+want)
			}
			return "", errors.New("the turn after Use recorded no usage")
		}
		return fmt.Sprintf("turn after Use recorded usage on %s (conversation %s, %d prompt / %d completion tokens)",
			want, convID, matched.PromptTokens, matched.CompletionTokens), nil
	})

	r.run("user.image", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		if r.conn == nil {
			return "no live connector", errors.New("no live connector")
		}
		// ARM THE TAP BEFORE THE UPLOAD: fanout is non-blocking, so a tap armed after the
		// event was dispatched would miss it.
		ch, unsub := r.conn.Tap()
		defer unsub()
		fileID, err := r.testUser.UploadImage(ctx, r.dmID, "selftest.png", tinyPNG)
		if err != nil {
			return "could not upload the image", err
		}
		if err := waitTapFileCh(ctx, ch, fileID, r.testUser.UserID()); err != nil {
			return "the bot never received the image", err
		}
		return "image uploaded and received by the bot", nil
	})

	r.run("user.file", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		if err := r.conn.UploadFile(ctx, r.dmID, "selftest.txt", "text/plain",
			strings.NewReader("Orchicon self-test file")); err != nil {
			return "could not upload the file", err
		}
		if err := pollUntil(ctx, 300*time.Millisecond, selfTestStepTimeout, func() (bool, error) {
			msgs, merr := r.testUser.History(ctx, r.dmID, "")
			if merr != nil {
				return false, merr
			}
			for _, m := range msgs {
				for _, f := range m.Files {
					if f.Name == "selftest.txt" {
						return true, nil
					}
				}
			}
			return false, nil
		}); err != nil {
			return "the user never saw the uploaded file", err
		}
		return "file uploaded by the bot and visible to the user", nil
	})

	r.run("user.permission", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		if r.svc.bridge == nil {
			return "bridge not wired on this server", errors.New("no bridge")
		}
		convID, err := r.testConvID(ctx)
		if err != nil {
			return "no conversation on the test link yet (send a text first)", err
		}
		askID, err := r.svc.bridge.PostSelfTestPermission(ctx, r.testLink, r.dmID, convID)
		if err != nil {
			return "could not post the permission card", err
		}
		// Wait for the card in the DM, then click "Allow once" via SimulateBlockAction.
		var aid, val string
		if err := pollUntil(ctx, 300*time.Millisecond, selfTestStepTimeout, func() (bool, error) {
			msgs, merr := r.testUser.History(ctx, r.dmID, "")
			if merr != nil {
				return false, merr
			}
			for _, m := range msgs {
				if a, v, ok := slack.ButtonValue(m, BtnAllowOnce); ok {
					aid, val = a, v
					return true, nil
				}
			}
			return false, nil
		}); err != nil {
			return "the permission card never arrived", err
		}
		if err := r.conn.SimulateBlockAction(ctx, r.testUser.UserID(), r.dmID, aid, val); err != nil {
			return "could not simulate the Allow-once click", err
		}
		// The card settles without an engine call; wait for the card row to leave "open".
		if err := pollUntil(ctx, 200*time.Millisecond, selfTestStepTimeout, func() (bool, error) {
			ttx, terr := r.svc.pool.BeginTenantTx(ctx, r.tenantID)
			if terr != nil {
				return false, terr
			}
			card, gerr := db.GetMessagingCardByAsk(ctx, ttx.Tx, r.tenantID, r.testLink.ID, askID)
			_ = ttx.Rollback(ctx)
			return gerr == nil && card.State != "open", nil
		}); err != nil {
			return "the permission click did not settle the card", err
		}
		return "permission card answered and settled (click simulated: Slack has no user click API)", nil
	})

	r.run("user.alert", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		if r.svc.bridge == nil {
			return "bridge not wired on this server", errors.New("no bridge")
		}
		src := "selftest-" + db.NewID()
		if _, err := r.svc.bridge.EnqueueAlert(ctx, r.testLink, src,
			"✅ Work item *Self-test* succeeded (fake alert)", nil); err != nil {
			return "could not enqueue the fake alert", err
		}
		if err := pollUntil(ctx, 300*time.Millisecond, selfTestStepTimeout, func() (bool, error) {
			msgs, merr := r.testUser.History(ctx, r.dmID, "")
			if merr != nil {
				return false, merr
			}
			for _, m := range msgs {
				if strings.Contains(m.Text, "Self-test") {
					return true, nil
				}
			}
			return false, nil
		}); err != nil {
			return "the fake alert never arrived", err
		}
		return "fake work-item-succeeded alert delivered", nil
	})

	// Cleanup ALWAYS runs when the user steps started, even after a failure (plan §5d).
	r.runForce("user.cleanup", selfTestStepTimeout, func(ctx context.Context) (string, error) {
		if r.testUser == nil {
			return "no test user was authenticated", nil
		}
		if err := r.svc.purgeSelfTestUser(ctx, r.tenantID, r.connID, r.testUser.UserID()); err != nil {
			return "final cleanup failed", err
		}
		ttx, terr := r.svc.pool.BeginTenantTx(ctx, r.tenantID)
		if terr != nil {
			return "could not verify cleanup", terr
		}
		defer ttx.Rollback(ctx)
		if _, err := db.FindMessagingLinkByPlatformUser(ctx, ttx.Tx, r.tenantID, r.connID, r.testUser.UserID()); !errors.Is(err, db.ErrNotFound) {
			return "the test-user link survived cleanup", errors.New("link still present")
		}
		return "test-user link and conversations removed; re-runs are safe", nil
	})
}

// modelPair picks the adapter/provider pair for /model list: the test link's resolved default
// model ref, else the target link's. (The plan's "first entry the reply lists" fallback needs a
// second round-trip; the stored ref is deterministic and seeded in tests.)
func (r *selfTestRunner) modelPair() (string, error) {
	for _, l := range []db.MessagingLinkRow{r.testLink, r.target} {
		if l.DefaultModelRef != nil && *l.DefaultModelRef != "" {
			parts := strings.Split(*l.DefaultModelRef, "/")
			if len(parts) >= 3 && parts[0] != "" && parts[1] != "" {
				return parts[0] + "/" + parts[1], nil
			}
		}
	}
	return "", errors.New("no default model ref on the link — set one before running the user steps")
}

// testConvID returns a conversation id on the test link (messaging_cards.conversation_id is NOT
// NULL), taken from the link's threads.
func (r *selfTestRunner) testConvID(ctx context.Context) (string, error) {
	ttx, err := r.svc.pool.BeginTenantTx(ctx, r.tenantID)
	if err != nil {
		return "", err
	}
	defer ttx.Rollback(ctx)
	convs, err := db.ListMessagingThreadConversationIDs(ctx, ttx.Tx, r.tenantID, r.testLink.ID)
	if err != nil {
		return "", err
	}
	for _, c := range convs {
		if c != "" {
			return c, nil
		}
	}
	return "", errors.New("no conversation")
}

func (r *selfTestRunner) getActiveTestLink(ctx context.Context) (db.MessagingLinkRow, error) {
	ttx, err := r.svc.pool.BeginTenantTx(ctx, r.tenantID)
	if err != nil {
		return db.MessagingLinkRow{}, err
	}
	defer ttx.Rollback(ctx)
	return db.GetActiveMessagingLinkByPlatformUser(ctx, ttx.Tx, r.tenantID, r.connID, r.testUser.UserID())
}

// waitTapFileCh watches an armed connector tap for an EventFile from the test user carrying
// fileID (the image step's "the bot received it" proof). The tap is armed by the caller BEFORE
// the upload, because fanout is non-blocking.
func waitTapFileCh(ctx context.Context, ch <-chan channels.InboundEvent, fileID, userID string) error {
	for {
		select {
		case ev := <-ch:
			if ev.Kind == channels.EventFile && ev.PlatformUserID == userID {
				for _, f := range ev.Files {
					if f.ID == fileID {
						return nil
					}
				}
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// purgeSelfTestUser hard-deletes the test user's link and its conversations. Idempotent: no
// link → nil. Cascades remove threads/deliveries/cards/alerts/grants.
func (s *Service) purgeSelfTestUser(ctx context.Context, tenantID, connID, platformUserID string) error {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	link, err := db.FindMessagingLinkByPlatformUser(ctx, ttx.Tx, tenantID, connID, platformUserID)
	if errors.Is(err, db.ErrNotFound) {
		return ttx.Commit(ctx) // nothing to purge
	}
	if err != nil {
		return err
	}
	convs, err := db.ListMessagingThreadConversationIDs(ctx, ttx.Tx, tenantID, link.ID)
	if err != nil {
		return err
	}
	for _, c := range convs {
		if derr := db.DeleteConversation(ctx, ttx.Tx, tenantID, c); derr != nil && !errors.Is(derr, db.ErrNotFound) {
			return derr
		}
	}
	if err := db.DeleteMessagingLink(ctx, ttx.Tx, tenantID, link.ID); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

// pollUntil calls fn every interval until it returns true, the budget elapses (ctx.Err()), or fn
// errors. The budget is checked independently so a slow fn cannot outlive it.
func pollUntil(ctx context.Context, interval, budget time.Duration, fn func() (bool, error)) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	deadline := time.NewTimer(budget)
	defer deadline.Stop()
	for {
		ok, err := fn()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return context.DeadlineExceeded
		case <-ticker.C:
		}
	}
}

// usageMatchesModel reports whether a usage row's provider/model corresponds to the selected
// model ref. A ref is adapter/provider/model; a usage row stores provider and model WITHOUT the
// adapter kind, so the match is on the trailing two segments (or the bare model id as a last
// resort, for refs whose provider segment differs from the recorded one).
func usageMatchesModel(ref, provider, model string) bool {
	if ref == "" || provider == "" || model == "" {
		return false
	}
	if strings.HasSuffix(ref, "/"+provider+"/"+model) {
		return true
	}
	parts := strings.Split(ref, "/")
	last := parts[len(parts)-1]
	return last != "" && last == model
}

func truncateSelfTest(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}