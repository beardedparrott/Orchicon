package slack

import (
	"context"
	"errors"
	"strings"

	slackapi "github.com/slack-go/slack"
)

// Check names for ValidateCredentials (plan §5b).
const (
	CheckAppTokenFormat  = "app_token.format"
	CheckBotTokenFormat  = "bot_token.format"
	CheckAuthTest        = "auth.test"
	CheckConnectionsOpen = "apps.connections.open"
)

// Plain-English failure messages (AC4).
const (
	msgUserToken      = "This looks like a user token (xoxp-). Paste the Bot User OAuth Token (xoxb-)."
	msgAppTokenInBot  = "This looks like an app-level token (xapp-). Paste the Bot User OAuth Token (xoxb-)."
	msgBotTokenInApp  = "This looks like a bot token (xoxb-). Paste the App-Level Token (xapp-, scope connections:write)."
	msgBotTokenInUser = "This looks like a user token (xoxp-). Paste the App-Level Token (xapp-, scope connections:write)."
)

// CredentialCheck is one probe's result. Detail is plain English and NEVER contains token text.
type CredentialCheck struct {
	Name   string
	OK     bool
	Detail string
}

// ValidateResult is the redacted outcome of a validation run.
type ValidateResult struct {
	OK         bool
	Checks     []CredentialCheck
	TeamName   string
	TeamID     string // auth.test team_id — needed by the web "Open DM in Slack" deep link
	BotUserID  string
	SocketOK   bool
}

// Validate checks pasted Slack credentials without ever storing or echoing them.
//
// Order of operations (AC4): prefix checks FIRST (no network call when a token has the wrong
// shape), then auth.test with the bot token, then apps.connections.open with the app-level
// token. Every error is translated to plain English. The result is scrubbed of both token
// strings even if a provider error ever quoted one.
func Validate(ctx context.Context, o Options, appToken, botToken string) (ValidateResult, error) {
	var res ValidateResult
	fail := func(name, detail string) (ValidateResult, error) {
		res.Checks = append(res.Checks, CredentialCheck{Name: name, OK: false, Detail: redact(detail, appToken, botToken)})
		return res, nil // validation "succeeded" in reporting; res.OK stays false
	}

	// --- prefix checks: zero network traffic when they fail -------------------
	app := ""
	switch {
	case appToken == "":
		return fail(CheckAppTokenFormat, "An App-Level Token (xapp-…) is required — create one under your app's Basic Information → App-Level Tokens, with the connections:write scope.")
	case strings.HasPrefix(appToken, "xoxb-"):
		return fail(CheckAppTokenFormat, msgBotTokenInApp)
	case strings.HasPrefix(appToken, "xoxp-"):
		return fail(CheckAppTokenFormat, msgBotTokenInUser)
	case !strings.HasPrefix(appToken, "xapp-"):
		return fail(CheckAppTokenFormat, "That does not look like an App-Level Token. Slack app tokens start with xapp-.")
	default:
		app = appToken
		res.Checks = append(res.Checks, CredentialCheck{Name: CheckAppTokenFormat, OK: true, Detail: "App-Level Token has the xapp- prefix."})
	}

	switch {
	case botToken == "":
		return fail(CheckBotTokenFormat, "A Bot User OAuth Token (xoxb-…) is required — find it under your app's OAuth & Permissions → Bot User OAuth Token.")
	case strings.HasPrefix(botToken, "xoxp-"):
		return fail(CheckBotTokenFormat, msgUserToken)
	case strings.HasPrefix(botToken, "xapp-"):
		return fail(CheckBotTokenFormat, msgAppTokenInBot)
	case !strings.HasPrefix(botToken, "xoxb-"):
		return fail(CheckBotTokenFormat, "That does not look like a Slack token. Bot tokens start with xoxb-.")
	default:
		res.Checks = append(res.Checks, CredentialCheck{Name: CheckBotTokenFormat, OK: true, Detail: "Bot token has the xoxb- prefix."})
	}

	// --- network checks --------------------------------------------------------
	api := slackapi.New(botToken,
		slackapi.OptionAPIURL(apiURL(o)),
		slackapi.OptionAppLevelToken(app),
	)
	if o.HTTPClient != nil {
		api = slackapi.New(botToken,
			slackapi.OptionAPIURL(apiURL(o)),
			slackapi.OptionHTTPClient(o.HTTPClient),
			slackapi.OptionAppLevelToken(app),
		)
	}

	// auth.test (bot)
	auth, err := api.AuthTestContext(ctx)
	if err != nil {
		detail := plainAuthError(err)
		res.Checks = append(res.Checks, CredentialCheck{Name: CheckAuthTest, OK: false, Detail: redact(detail, app, botToken)})
		return finish(res), nil
	}
	res.Checks = append(res.Checks, CredentialCheck{Name: CheckAuthTest, OK: true,
		Detail: "Bot token accepted by Slack."})
	res.TeamName = auth.Team
	res.TeamID = auth.TeamID
	res.BotUserID = auth.UserID

	// apps.connections.open (app token)
	_, _, err = api.StartSocketModeContext(ctx)
	if err != nil {
		res.Checks = append(res.Checks, CredentialCheck{Name: CheckConnectionsOpen, OK: false,
			Detail: redact(plainSocketError(err), app, botToken)})
		return finish(res), nil
	}
	res.Checks = append(res.Checks, CredentialCheck{Name: CheckConnectionsOpen, OK: true,
		Detail: "Socket Mode connection opened (connections:write present)."})
	res.SocketOK = true
	return finish(res), nil
}

func finish(res ValidateResult) ValidateResult {
	for _, c := range res.Checks {
		if !c.OK {
			return res
		}
	}
	res.OK = true
	return res
}

// plainAuthError maps auth.test failures to plain English (AC4: invalid_auth etc.).
// slack-go surfaces ok:false API codes as errors whose message contains the code.
func plainAuthError(err error) string {
	var sErr slackapi.StatusCodeError
	if errors.As(err, &sErr) {
		return plainCode(sErr.Code)
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "invalid_auth"):
		return "Slack rejected the Bot token (invalid_auth). Copy it again from your app's OAuth & Permissions page."
	case strings.Contains(msg, "not_authed"):
		return "No token was sent. Paste the Bot User OAuth Token (xoxb-…)."
	case strings.Contains(msg, "token_revoked"):
		return "Slack says this bot token has been revoked. Regenerate it under OAuth & Permissions."
	case strings.Contains(msg, "account_inactive"):
		return "The workspace hosting this bot is inactive."
	case strings.Contains(msg, "missing_scope"):
		return "The bot token lacks a required scope (for the self-test: chat:write, im:history)."
	default:
		return "Slack returned an error while checking the bot token: " + msg
	}
}

// plainSocketError maps apps.connections.open failures to plain English.
func plainSocketError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "missing_scope"):
		return "The App-Level Token is missing the connections:write scope. Add it under Basic Information → App-Level Tokens, then regenerate the token."
	case strings.Contains(msg, "not_allowed_token_type"):
		return "Slack rejected that token for Socket Mode. It must be an App-Level Token (xapp-…), not a bot or user token."
	case strings.Contains(msg, "invalid_auth"):
		return "Slack rejected the App-Level Token (invalid_auth). Copy it again under Basic Information → App-Level Tokens."
	default:
		return "Could not open a Socket Mode connection: " + msg
	}
}

func plainCode(code int) string { //nolint // kept for transport-level failures
	switch code {
	case 401:
		return "Slack rejected the credentials (invalid_auth). Copy the token again from your app's OAuth & Permissions page."
	case 403:
		return "Slack accepted the token but refused the call — check the app's scopes (bot: chat:write, app-level: connections:write)."
	default:
		return "Slack returned an error while checking the bot token."
	}
}

func redactCode(s string) string { return s }

// redact scrubs any occurrence of the given secrets from s (defence in depth: a provider error
// must never leak token text into the response — AC4).
func redact(s string, secrets ...string) string {
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "[redacted]")
		}
	}
	return s
}