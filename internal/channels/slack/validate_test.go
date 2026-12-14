package slack_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/channels/slack"
	"github.com/beardedparrott/orchicon/internal/channels/slack/slacktest"
)

// TestValidateCredentials is the AC4 table test. Prefix checks run FIRST and must make ZERO
// network calls (proved by pointing APIURL at a closed port — a network attempt would surface a
// dial error, not the prefix message). Then auth.test / apps.connections.open run against the
// fake, translating failures to plain English. No response ever contains token text.
func TestValidateCredentials(t *testing.T) {
	const (
		appTok = slacktest.AppToken // xapp-1-fake-app
		botTok = slacktest.BotToken // xoxb-fake-bot
		// closed port: any network attempt fails fast with a connection error.
		deadURL = "http://127.0.0.1:1/"
	)

	tests := []struct {
		name     string
		// deadURLCase routes to a closed port so a stray network call cannot succeed silently.
		deadURLCase bool
		opts        []slacktest.Option
		app, bot    string
		wantOK      bool
		wantFail    string // check name expected to fail ("" when wantOK)
		wantHas     string // substring the failing Detail must contain
	}{
		// --- prefix checks: no network, closed port proves it ---
		{"user token in bot field", true, nil, appTok, slacktest.UserToken, false, slack.CheckBotTokenFormat, "user token (xoxp-)"},
		{"app token in bot field", true, nil, appTok, appTok, false, slack.CheckBotTokenFormat, "app-level token (xapp-)"},
		{"bot token in app field", true, nil, botTok, botTok, false, slack.CheckAppTokenFormat, "bot token (xoxb-)"},
		{"missing app token", true, nil, "", botTok, false, slack.CheckAppTokenFormat, "App-Level Token"},
		{"missing bot token", true, nil, appTok, "", false, slack.CheckBotTokenFormat, "Bot User OAuth Token"},
		{"garbage app token", true, nil, "not-a-token", botTok, false, slack.CheckAppTokenFormat, "does not look like"},
		{"garbage bot token", true, nil, appTok, "not-a-token", false, slack.CheckBotTokenFormat, "does not look like"},

		// --- network checks against the fake ---
		{"happy path", false, nil, appTok, botTok, true, "", ""},
		{"invalid_auth from fake", false, []slacktest.Option{slacktest.WithAuthError(botTok, "invalid_auth")}, appTok, botTok, false, slack.CheckAuthTest, "invalid_auth"},
		{"app token missing connections:write", false, []slacktest.Option{slacktest.WithAuthError(appTok, "missing_scope")}, appTok, botTok, false, slack.CheckConnectionsOpen, "connections:write"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			url := deadURL
			if !tc.deadURLCase {
				s := slacktest.New(t, tc.opts...)
				url = s.URL
				defer func() {
					// Socket Mode open must never have been attempted on a prefix failure.
					if !tc.wantOK && tc.wantFail == slack.CheckAppTokenFormat && s.AppConnectionsOpenCalls() != 0 {
						t.Errorf("prefix failure made a network call: %d apps.connections.open", s.AppConnectionsOpenCalls())
					}
				}()
			}

			res, err := slack.Validate(context.Background(), slack.Options{APIURL: url}, tc.app, tc.bot)
			if err != nil {
				t.Fatalf("Validate returned error %v (want nil — failures are reported in Checks)", err)
			}
			if res.OK != tc.wantOK {
				t.Errorf("OK = %v, want %v (checks: %+v)", res.OK, tc.wantOK, res.Checks)
			}

			if tc.wantOK {
				if res.TeamName != slacktest.TeamName || res.TeamID != slacktest.TeamID || res.BotUserID != slacktest.BotUserID || !res.SocketOK {
					t.Errorf("result missing identity/socket: team=%q teamID=%q bot=%q socketOK=%v", res.TeamName, res.TeamID, res.BotUserID, res.SocketOK)
				}
			} else {
				var failed *slack.CredentialCheck
				for i := range res.Checks {
					if !res.Checks[i].OK {
						failed = &res.Checks[i]
						break
					}
				}
				if failed == nil {
					t.Fatalf("want a failing check %q, got none", tc.wantFail)
				}
				if failed.Name != tc.wantFail {
					t.Errorf("failing check = %q, want %q", failed.Name, tc.wantFail)
				}
				if !strings.Contains(failed.Detail, tc.wantHas) {
					t.Errorf("Detail %q lacks %q", failed.Detail, tc.wantHas)
				}
			}

			// AC4: responses never contain token text.
			blob, _ := json.Marshal(res)
			for _, tok := range []string{tc.app, tc.bot, appTok, botTok, slacktest.UserToken} {
				if tok != "" && strings.Contains(string(blob), tok) {
					t.Errorf("result leaked token %q", tok)
				}
			}
		})
	}
}

// TestValidateNoEchoOnNetworkError feeds a token that would be quoted by a hostile error and
// asserts the redactor scrubs it even from a provider-supplied message.
func TestValidateNoEchoOnNetworkError(t *testing.T) {
	s := slacktest.New(t, slacktest.WithAuthError(slacktest.BotToken, "invalid_auth"))
	res, err := slack.Validate(context.Background(), slack.Options{APIURL: s.URL}, slacktest.AppToken, slacktest.BotToken)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if res.OK {
		t.Fatalf("want failure for invalid_auth, got OK")
	}
	blob, _ := json.Marshal(res)
	if strings.Contains(string(blob), slacktest.BotToken) {
		t.Errorf("bot token leaked into result: %s", blob)
	}
}