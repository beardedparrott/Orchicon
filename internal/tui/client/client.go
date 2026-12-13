// Package client builds the Connect client set orch uses to talk to a remote Orchicon plane.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/localtls"
)

// VersionzResponse is the JSON body of GET /versionz (public endpoint,
// internal/api/api.go: `{"version":"<tag>"}`).
type VersionzResponse struct {
	Version string `json:"version"`
}

// LoginRequest / LoginResponse mirror POST /auth/local-login (internal/auth/handlers.go
// tokenResponse: snake_case JSON).
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type LoginResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
	IdentityID  string `json:"identity_id"`
	TenantID    string `json:"tenant_id"`
	IsAdmin     bool   `json:"is_admin"`
	// RefreshToken is extracted from the HttpOnly orchicon_refresh Set-Cookie (never in the JSON body).
	RefreshToken string `json:"-"`
}

// bearerInterceptor injects `Authorization: Bearer <cred>` on every request (unary + streams).
type bearerInterceptor struct {
	cred    string
	current func() string
}

func (b *bearerInterceptor) token() string {
	if b.current != nil {
		return b.current()
	}
	return b.cred
}

func (b *bearerInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if t := b.token(); t != "" {
			req.Header().Set("Authorization", "Bearer "+t)
		}
		return next(ctx, req)
	}
}

func (b *bearerInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		if t := b.token(); t != "" {
			conn.RequestHeader().Set("Authorization", "Bearer "+t)
		}
		return conn
	}
}

func (b *bearerInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next // client-side only; server half is a passthrough
}

// unaryDeadlineInterceptor bounds unary RPCs to d when the caller's context carries no deadline of
// its own (call-site deadlines win).
type unaryDeadlineInterceptor struct{ d time.Duration }

func (u *unaryDeadlineInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if _, ok := ctx.Deadline(); !ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, u.d)
			defer cancel()
		}
		return next(ctx, req)
	}
}

func (u *unaryDeadlineInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next // streams are never capped
}

func (u *unaryDeadlineInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next // client-side only
}

// Options carries the resolved connection parameters.
type Options struct {
	BaseURL            string
	Token              string
	InsecureSkipVerify bool
	Timeout            time.Duration // unary RPC deadline (0 → 30s); streams never capped
	// RefreshToken is password mode's stored refresh token (from the HttpOnly orchicon_refresh
	// Set-Cookie on POST /auth/local-login).
	RefreshToken string
}

// Clients is the v1 client set orch consumes (read-only v1 surface; §6 of
// the plan). Streams are requested through the same clients.
type Clients struct {
	Ask        apiv1connect.AskOrchiconServiceClient
	Projects   apiv1connect.ProjectServiceClient
	WorkItems  apiv1connect.WorkItemServiceClient
	Executions apiv1connect.ExecutionServiceClient
	Workflows  apiv1connect.WorkflowServiceClient
	Policies   apiv1connect.PolicyServiceClient
	Approvals  apiv1connect.ApprovalServiceClient
	Recovery   apiv1connect.RecoveryServiceClient
	Workers    apiv1connect.WorkerServiceClient
	Images     apiv1connect.RuntimeImageServiceClient
	Secrets    apiv1connect.SecretsServiceClient
	MCP        apiv1connect.MCPServiceClient
	Settings   apiv1connect.SettingsServiceClient
	Auth       apiv1connect.AuthServiceClient
	Telemetry  apiv1connect.TelemetryServiceClient
	AIGateway  apiv1connect.AIGatewayServiceClient
	FileEdits  apiv1connect.FileEditServiceClient
	Providers  apiv1connect.ProviderServiceClient
	Webhooks   apiv1connect.WebhookServiceClient
	// Messaging: consumed by the Messaging screen (epic task 10); no TUI surface in task 1 by design.
	Messaging  apiv1connect.MessagingServiceClient
	Adapters   apiv1connect.RuntimeAdapterServiceClient
	Categories apiv1connect.CategoryServiceClient

	HTTP *http.Client // underlying client (tests can stub transports)

	// Session is the refreshable-session plumbing when a refresh token was stored (password mode); nil
	// for api-key mode.
	Session *SessionClient
}

// sessionHolder returns the session's LIVE mutable token cell (tests read the refreshed access
// token through it; SetToken mutates this exact cell).
func (c *Clients) sessionHolder() *tokenHolder {
	if c.Session == nil {
		return nil
	}
	return c.Session.Holder()
}

// New builds the client set for the given options.
func New(opts Options) *Clients {
	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:     localtls.ClientTLSConfig("", opts.InsecureSkipVerify),
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 10 * time.Second,
			DialContext: (&net.Dialer{
				Timeout:   15 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
		},
	}
	return NewWithHTTPClient(opts, httpClient)
}

// NewWithHTTPClient builds the client set over a caller-supplied HTTP
// client (tests inject one backed by httptest).
func NewWithHTTPClient(opts Options, httpClient *http.Client) *Clients {
	base := opts.BaseURL
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	// Refreshable session: when a refresh token is stored (password mode), the interceptor stack is
	// [refresh, bearer, deadline].
	var sc *SessionClient
	interceptors := []connect.Interceptor{}
	if opts.RefreshToken != "" {
		holder := &tokenHolder{token: opts.Token}
		sc = &SessionClient{Token: holder.get, SetToken: holder.set, cell: holder}
		sc.Refresh = func(ctx context.Context) (string, error) {
			lr, err := RefreshToken(ctx, base, opts.InsecureSkipVerify, opts.RefreshToken)
			if err != nil {
				return "", err
			}
			return lr.AccessToken, nil
		}
		interceptors = append(interceptors, &refreshingInterceptor{sc: sc})
	}
	if opts.Token != "" || sc != nil {
		interceptors = append(interceptors, &bearerInterceptor{cred: opts.Token, current: scCurrent(sc)})
	}
	interceptors = append(interceptors, &unaryDeadlineInterceptor{d: timeout})
	opts2 := []connect.ClientOption{connect.WithInterceptors(interceptors...)}
	c := &Clients{HTTP: httpClient, Session: sc}
	c.Ask = newClient(apiv1connect.NewAskOrchiconServiceClient, httpClient, base, opts2)
	c.Projects = newClient(apiv1connect.NewProjectServiceClient, httpClient, base, opts2)
	c.WorkItems = newClient(apiv1connect.NewWorkItemServiceClient, httpClient, base, opts2)
	c.Executions = newClient(apiv1connect.NewExecutionServiceClient, httpClient, base, opts2)
	c.Workflows = newClient(apiv1connect.NewWorkflowServiceClient, httpClient, base, opts2)
	c.Policies = newClient(apiv1connect.NewPolicyServiceClient, httpClient, base, opts2)
	c.Approvals = newClient(apiv1connect.NewApprovalServiceClient, httpClient, base, opts2)
	c.Recovery = newClient(apiv1connect.NewRecoveryServiceClient, httpClient, base, opts2)
	c.Workers = newClient(apiv1connect.NewWorkerServiceClient, httpClient, base, opts2)
	c.Images = newClient(apiv1connect.NewRuntimeImageServiceClient, httpClient, base, opts2)
	c.Secrets = newClient(apiv1connect.NewSecretsServiceClient, httpClient, base, opts2)
	c.MCP = newClient(apiv1connect.NewMCPServiceClient, httpClient, base, opts2)
	c.Settings = newClient(apiv1connect.NewSettingsServiceClient, httpClient, base, opts2)
	c.Auth = newClient(apiv1connect.NewAuthServiceClient, httpClient, base, opts2)
	c.Telemetry = newClient(apiv1connect.NewTelemetryServiceClient, httpClient, base, opts2)
	c.AIGateway = newClient(apiv1connect.NewAIGatewayServiceClient, httpClient, base, opts2)
	c.FileEdits = newClient(apiv1connect.NewFileEditServiceClient, httpClient, base, opts2)
	c.Providers = newClient(apiv1connect.NewProviderServiceClient, httpClient, base, opts2)
	c.Webhooks = newClient(apiv1connect.NewWebhookServiceClient, httpClient, base, opts2)
	// Messaging: consumed by the Messaging screen (epic task 10); no TUI surface in task 1 by design.
	c.Messaging = newClient(apiv1connect.NewMessagingServiceClient, httpClient, base, opts2)
	c.Categories = newClient(apiv1connect.NewCategoryServiceClient, httpClient, base, opts2)
	c.Adapters = newClient(apiv1connect.NewRuntimeAdapterServiceClient, httpClient, base, opts2)
	// The streaming half of the token refresh.
	if sc != nil {
		c.wireStreamReDial()
	}
	return c
}

// newClient is a generic shim over the generated constructor shape
// (httpClient, baseURL, opts...).
func newClient[T any](fn func(connect.HTTPClient, string, ...connect.ClientOption) T, httpClient connect.HTTPClient, baseURL string, opts []connect.ClientOption) T {
	return fn(httpClient, baseURL, opts...)
}

// scCurrent adapts the optional SessionClient into the bearer
// interceptor's dynamic-token hook (nil session → nil hook).
func scCurrent(sc *SessionClient) func() string {
	if sc == nil {
		return nil
	}
	return sc.Token
}

// Ping probes GET <base>/versionz. It is a plain HTTP endpoint, not a
// Connect RPC. serverVersion == "" means unreachable/malformed.
func Ping(ctx context.Context, baseURL string, insecure bool) (*VersionzResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tr := &http.Transport{
		TLSClientConfig:   localtls.ClientTLSConfig("", insecure),
		ForceAttemptHTTP2: true,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/versionz", nil)
	if err != nil {
		return nil, fmt.Errorf("versionz request: %w", err)
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("versionz: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("versionz: unexpected status %d", resp.StatusCode)
	}
	var vr VersionzResponse
	if err := json.NewDecoder(resp.Body).Decode(&vr); err != nil {
		return nil, fmt.Errorf("versionz decode: %w", err)
	}
	return &vr, nil
}

// ConnectRecv adapts a Connect server-stream into the recv-func shape the tui/stream engine
// consumes: each call returns the next message (as a pointer.
func ConnectRecv[Resp any](stream *connect.ServerStreamForClient[Resp]) func() (*Resp, error) {
	return func() (*Resp, error) {
		if !stream.Receive() {
			err := stream.Err()
			if err == nil {
				err = io.EOF
			}
			return nil, err
		}
		return stream.Msg(), nil
	}
}

// Login performs POST /auth/local-login and returns the access token response plus the refresh
// token from the HttpOnly orchicon_refresh Set-Cookie (the body never carries it — docs/10 §7).
func Login(ctx context.Context, baseURL string, insecure bool, username, password string) (*LoginResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	body, err := json.Marshal(LoginRequest{Username: username, Password: password})
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		TLSClientConfig:   localtls.ClientTLSConfig("", insecure),
		ForceAttemptHTTP2: true,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/auth/local-login", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("login failed: HTTP %d", resp.StatusCode)
	}
	var lr LoginResponse
	if err := json.NewDecoder(resp.Body).Decode(&lr); err != nil {
		return nil, fmt.Errorf("login decode: %w", err)
	}
	if lr.AccessToken == "" {
		return nil, fmt.Errorf("login failed: no access token in response")
	}
	// Store the refresh token (24h TTL) for the TUI's auto-refresh: the server sets it ONLY as the
	// HttpOnly orchicon_refresh cookie; a non-browser client replays the value on POST /auth/refresh.
	for _, c := range resp.Cookies() {
		if c.Name == "orchicon_refresh" && c.Value != "" {
			lr.RefreshToken = c.Value
			break
		}
	}
	return &lr, nil
}
