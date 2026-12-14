package slack

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"

	slackapi "github.com/slack-go/slack"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// DefaultAPIURL is the Slack Web API base. Every URL is overridable (Options.APIURL) so tests
// can point the connector at the fake Slack server.
const DefaultAPIURL = "https://slack.com/api/"

// Options configures the connector. Zero values are safe.
type Options struct {
	// APIURL overrides the Slack Web API base (must end in "/"). Empty ⇒ DefaultAPIURL.
	APIURL string
	// HTTPClient overrides the HTTP client used for Web API calls (tests, proxies).
	HTTPClient *http.Client
	// Suggest answers block_suggestion typeahead queries (external-select, /model browse).
	// Nil ⇒ suggestions are acked with an empty option list.
	Suggest SuggestFunc
	// Log is the connector's logger. Nil ⇒ slog.Default().
	Log *slog.Logger
	// QueueSize is the inbound dispatch buffer. 0 ⇒ 256.
	QueueSize int
}

// SuggestFunc answers a block_suggestion query with the options to show.
type SuggestFunc func(ctx context.Context, userID, actionID, query string) []SuggestOption

// SuggestOption is one typeahead option.
type SuggestOption struct {
	Text  string // rendered label
	Value string // opaque value returned on selection
}

// errDisconnected is what Start returns when the socket drops — the Manager turns that into a
// reconnect with backoff (Start returning nil would STOP the Manager, which is not what we want).
var errDisconnected = errors.New("slack socket: disconnected")

// Connector is the Slack connection: Socket Mode inbound, Web API outbound.
//
// NOTE: deliberately does NOT implement channels.MarkdownProvider — the bridge applies
// ConverterFor inconsistently and Send/Edit convert via ToMrkdwn themselves exactly once
// (plan D22). Do not "fix" this by adding Markdown().
type Connector struct {
	api      *slackapi.Client
	appToken string
	botToken string
	opts     Options
	log      *slog.Logger

	mu        sync.Mutex
	declared  []channels.CommandSpec
	taps      map[int]chan channels.InboundEvent
	tapSeq    int
	botUser   string // cached auth.test user id
	teamName  string // cached auth.test team name
	teamID    string // cached auth.test team id

	// sinkMu guards sink: the Manager-supplied sink Start is running with (nil when not
	// running). SimulateBlockAction delivers through it so a simulated click travels the SAME
	// path as a real one (gatekeeper → bridge), not just the taps.
	sinkMu sync.Mutex
	sink   channels.Sink
}

var _ channels.Connector = (*Connector)(nil)

// New builds a connector from a connection config. Credentials are read from
// cfg.Credentials["app_token"] and ["bot_token"]; both are required.
func New(cfg channels.ConnectionConfig, o Options) (*Connector, error) {
	app := cfg.Credentials["app_token"]
	bot := cfg.Credentials["bot_token"]
	if app == "" || bot == "" {
		return nil, errors.New("slack: app_token and bot_token are required")
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.QueueSize <= 0 {
		o.QueueSize = 256
	}
	api := newClient(bot, app, o)
	return &Connector{
		api:      api,
		appToken: app,
		botToken: bot,
		opts:     o,
		log:      o.Log,
		taps:     map[int]chan channels.InboundEvent{},
	}, nil
}

// NewFactory returns a channels.Factory for the registry.
func NewFactory(o Options) channels.Factory {
	return func(cfg channels.ConnectionConfig, log *slog.Logger) (channels.Connector, error) {
		if o.Log == nil {
			o.Log = log
		}
		return New(cfg, o)
	}
}

// newClient builds the slack-go client. OptionAPIURL makes every base URL overridable so tests
// point at the fake (plan D2).
func newClient(botToken, appToken string, o Options) *slackapi.Client {
	// OptionAppLevelToken is REQUIRED for Socket Mode: socketmode's OpenContext posts
	// apps.connections.open with the client's app-level token, not the bot token.
	opts := []slackapi.Option{
		slackapi.OptionAPIURL(apiURL(o)),
		slackapi.OptionAppLevelToken(appToken),
	}
	if o.HTTPClient != nil {
		opts = append(opts, slackapi.OptionHTTPClient(o.HTTPClient))
	}
	return slackapi.New(botToken, opts...)
}

func apiURL(o Options) string {
	if o.APIURL == "" {
		return DefaultAPIURL
	}
	return o.APIURL
}

// Kind implements channels.Connector.
func (c *Connector) Kind() string { return channels.KindSlack }

// Limits implements channels.Connector (plan D9).
func (c *Connector) Limits() channels.Limits {
	return channels.Limits{
		MaxTextLen:       3000, // Slack section block text cap ~3000; chunked beyond that
		CanEdit:          true,
		SupportsThreads:  true,
		MaxButtonsPerMsg: 25, // Slack caps an actions block at 25 elements (≤ 50 blocks/msg)
		MaxFileBytes:     1 << 30,
	}
}

// RegisterCommands implements channels.Connector as a DRIFT CHECK, not a registration: Slack
// commands live in the app manifest (ManifestCommands), so there is nothing to register. On
// drift it warns and records the set; it returns nil either way — the Manager only logs errors
// anyway, and the shared contract test passes arbitrary commands that must be recorded.
func (c *Connector) RegisterCommands(_ context.Context, cmds []channels.CommandSpec) error {
	manifest := ManifestCommands()
	want := map[string]bool{}
	for _, s := range manifest {
		want[s.Name] = true
	}
	var missing, extra []string
	for _, s := range cmds {
		if !want[s.Name] {
			extra = append(extra, s.Name)
		}
	}
	for _, s := range manifest {
		found := false
		for _, g := range cmds {
			if g.Name == s.Name {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, s.Name)
		}
	}
	if len(missing) > 0 || len(extra) > 0 {
		c.log.Warn("slack: command set differs from the app manifest — re-create/update the Slack app",
			"missing", missing, "extra", extra)
	}
	c.mu.Lock()
	c.declared = append([]channels.CommandSpec(nil), cmds...)
	c.mu.Unlock()
	return nil
}

// Commands returns the last RegisterCommands set (test/inspection helper).
func (c *Connector) Commands() []channels.CommandSpec {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]channels.CommandSpec(nil), c.declared...)
}

// Tap subscribes to a copy of every inbound event dispatched to the sink (plan D18: the
// self-test proves "the bot received X" through it). The returned func unsubscribes.
func (c *Connector) Tap() (<-chan channels.InboundEvent, func()) {
	ch := make(chan channels.InboundEvent, 64)
	c.mu.Lock()
	id := c.tapSeq
	c.tapSeq++
	c.taps[id] = ch
	c.mu.Unlock()
	return ch, func() {
		c.mu.Lock()
		delete(c.taps, id)
		c.mu.Unlock()
		close(ch)
	}
}

// fanout delivers ev to every tap, non-blocking (a slow tap drops, never stalls inbound).
func (c *Connector) fanout(ev channels.InboundEvent) {
	c.mu.Lock()
	taps := make([]chan channels.InboundEvent, 0, len(c.taps))
	for _, ch := range c.taps {
		taps = append(taps, ch)
	}
	c.mu.Unlock()
	for _, ch := range taps {
		select {
		case ch <- ev:
		default:
		}
	}
}

// wrapErr maps slack-go's RateLimitedError onto the shared channels.RateLimitedError so the
// delivery queue honours Retry-After (plan D11).
func wrapErr(err error) error {
	var rl *slackapi.RateLimitedError
	if errors.As(err, &rl) {
		return &channels.RateLimitedError{RetryAfter: rl.RetryAfter, Err: err}
	}
	return err
}

// BotUserID returns (and caches) the bot's user id from auth.test.
func (c *Connector) BotUserID(ctx context.Context) (string, error) {
	c.mu.Lock()
	cached := c.botUser
	c.mu.Unlock()
	if cached != "" {
		return cached, nil
	}
	res, err := c.api.AuthTestContext(ctx)
	if err != nil {
		return "", wrapErr(err)
	}
	c.mu.Lock()
	c.botUser = res.UserID
	c.teamName = res.Team
	c.teamID = res.TeamID
	c.mu.Unlock()
	return res.UserID, nil
}

// AuthTeam returns the bot's team name (and id), calling auth.test when not yet cached. It is the
// self-test's "team" detail; never a token.
func (c *Connector) AuthTeam(ctx context.Context) (name, id string, err error) {
	c.mu.Lock()
	name, id = c.teamName, c.teamID
	c.mu.Unlock()
	if name != "" && id != "" {
		return name, id, nil
	}
	if _, uerr := c.BotUserID(ctx); uerr != nil {
		return "", "", uerr
	}
	c.mu.Lock()
	name, id = c.teamName, c.teamID
	c.mu.Unlock()
	return name, id, nil
}

// OpenIM opens (or resumes) the DM with a platform user and returns its channel id.
func (c *Connector) OpenIM(ctx context.Context, platformUserID string) (string, error) {
	ch, _, _, err := c.api.OpenConversationContext(ctx, &slackapi.OpenConversationParameters{
		Users:    []string{platformUserID},
		ReturnIM: true,
	})
	if err != nil {
		return "", wrapErr(err)
	}
	return ch.ID, nil
}

// readAll is a tiny helper shared by UploadFile implementations.
func readAll(r io.Reader) ([]byte, error) { return io.ReadAll(r) }
