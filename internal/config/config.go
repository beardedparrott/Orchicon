// Package config loads Orchicon control-plane configuration from the environment.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/localtls"
)

// DeploymentMode selects how the control plane validates its runtime environment.
type DeploymentMode string

const (
	ModeLocal      DeploymentMode = "local"
	ModeProduction DeploymentMode = "production"
)

// maxTenantIDLen bounds the deployment tenant id (the tenant slugs across
// the schema follow the same bound).
const maxTenantIDLen = 63

// tenantIDRE is the canonical tenant-id charset: lowercase alphanumerics plus '-'/'_', must start
// and end alphanumeric.
var tenantIDRE = regexp.MustCompile(`^[a-z0-9]+(?:[-_][a-z0-9]+)*$`)

// AuthConfig holds OIDC + token-issuance configuration (docs/07 §6.1).
type AuthConfig struct {
	Issuer       string // OIDC issuer URL; "local" = no external IdP (embedded OP is the issuer)
	ClientID     string // OIDC client id
	ClientSecret string // OIDC client secret (only for confidential flows)
	RedirectURL  string // OIDC redirect URL (e.g. http://localhost:5173/auth/callback)
	SigningKey   string // HMAC key for minting/verifying Orchicon access tokens
	AccessTTL    time.Duration
	RefreshTTL   time.Duration

	// EmbeddedOP enables the in-process OpenID Provider (zitadel/oidc v3, pkg/op) mounted on the plane
	// origin.
	EmbeddedOP bool
	// OPRedirectURIs are the registered redirect URIs for the OP's built-in public client,
	// comma-separated.
	OPRedirectURIs string
	// OPIssuer pins the OP issuer URL (ORCHICON_OP_ISSUER). Empty derives
	// the issuer from the request Host on every request.
	OPIssuer string
	// PlaneURL is this plane's own origin (scheme://host:port), derived from
	// HTTPAddr. The embedded OP ALWAYS registers it as a redirect URI.
	//
	// WHY IT IS NOT OPTIONAL. The default RedirectURL is the Vite dev server
	// (http://localhost:5173/auth/callback), which is right for `make fe-dev` and wrong for every
	// other way of reaching the UI. The plane's own origin was only registered when OPIssuer was
	// PINNED, and a local install leaves it unpinned — so on a plain install the OP accepted a
	// callback on a port nothing was serving:
	//
	//	GET /authorize?client_id=orchicon&redirect_uri=http://localhost:8080/auth/callback
	//	400  The requested redirect_uri is missing in the client configuration
	//
	// i.e. login was impossible in the browser, before any password was checked, on the product's
	// default dev-server-less shape. The plane serves the SPA at its own port; that origin must be a
	// valid callback always.
	PlaneURL string
}

// BlobStoreConfig selects the object-storage backend (docs/01 §2).
type BlobStoreConfig struct {
	Kind       string // "local" | "s3"
	LocalDir   string
	S3Bucket   string
	S3Region   string
	S3Endpoint string // empty for AWS; set for MinIO/other S3-compatible
}

// TLSConfig controls HTTPS + HTTP/2 (ALPN "h2") termination on the control
// plane's primary listener.
//
// Modes:
//   - "auto" (default): provisions/reuses the per-user local Root CA + localhost
//     leaf cert in Dir and serves BOTH HTTPS/HTTP2 and plain HTTP/h2c on HTTPAddr
//     (redirecting plain-HTTP browser HTML navigations to https:// unless
//     RedirectHTTP is false).
//   - "on": strict TLS-only (HTTP/2 + HTTP/1.1 over TLS); fails boot if certs
//     cannot be loaded or generated.
//   - "off": plain HTTP (+ h2c) only, e.g. behind an external TLS reverse proxy.
type TLSConfig struct {
	Mode         string   // "auto" | "on" | "off" ("" treated as "off" in struct literals)
	Dir          string   // directory for auto-provisioned local CA/leaf (ORCHICON_TLS_DIR)
	CertFile     string   // optional explicit server cert PEM (ORCHICON_TLS_CERT_FILE)
	KeyFile      string   // optional explicit server key PEM (ORCHICON_TLS_KEY_FILE)
	ExtraHosts   []string // optional extra DNS names or IP literals for auto-minted leaf SANs
	RedirectHTTP bool     // in "auto" mode, 307-redirect plain-HTTP browser HTML GETs to https://
}

// Config holds all control-plane runtime configuration.
type Config struct {
	HTTPAddr string
	// ExtraBind is an optional SECOND HTTP bind (ORCHICON_HTTP_EXTRA_BIND): a concrete docker-bridge
	// "host:port".
	ExtraBind    string
	TLS          TLSConfig
	GRPCAddr     string
	PostgresDSN  string
	NATSURL      string
	OTelEndpoint string
	// Telemetry selects the OTel pipeline mode.
	Telemetry string
	// Telemetry backends (docs/08 §5): the query endpoints the control plane reads tenant-scoped
	// telemetry from.
	TempoURL      string
	LokiURL       string
	VMURL         string
	BlobStoreDir  string
	MigrateOnBoot bool

	// RuntimeSocket is the unix socket of the host-side workflow runtime daemon.
	RuntimeSocket string

	// DeploymentTenantID is the single tenant this deployment owns (ORCHICON_DEPLOYMENT_TENANT_ID,
	// default "tnt_dev").
	DeploymentTenantID string

	// Instance identifies this control plane ("dev"/"prod").
	Instance string

	Mode      DeploymentMode
	Auth      AuthConfig
	BlobStore BlobStoreConfig

	ReadHeaderTimeout time.Duration
	ShutdownTimeout   time.Duration

	// IndexCheckInterval controls how often the control plane runs the amcheck-based index-integrity
	// sweep (boot + every interval).
	IndexCheckInterval time.Duration

	// OutboxRetentionDays is the retention window for PUBLISHED outbox rows
	// (ORCHICON_OUTBOX_RETENTION_DAYS, default 7).
	OutboxRetentionDays int

	// OutboxPruneBatch bounds how many rows one prune statement deletes (ORCHICON_OUTBOX_PRUNE_BATCH,
	// default 10000), keeping the lock window and WAL spike per statement small.
	OutboxPruneBatch int

	// OutboxPruneInterval is how often the relay runs a retention pass (ORCHICON_OUTBOX_PRUNE_INTERVAL,
	// default 1h).
	OutboxPruneInterval time.Duration

	// ExecutionRetentionInterval is how often the control plane runs a scheduled execution-history
	// retention pass (ORCHICON_EXECUTION_RETENTION_INTERVAL, default 24h). The pass itself does
	// NOTHING unless a tenant has enabled it in Settings — this knob only says how often to look.
	// 0 or negative disables the scheduler entirely.
	ExecutionRetentionInterval time.Duration

	// DispatchConcurrency bounds how many ready work items the TaskReconciler scan pass dispatches
	// CONCURRENTLY in one pass (ORCHICON_DISPATCH_CONCURRENCY, default 4).
	DispatchConcurrency int

	// SecretsKEK is the 32-byte KEK for tenant secrets (ORCHICON_SECRETS_KEK).
	// Base64-encoded 32 bytes or raw 32 chars. Empty = secrets disabled (fail-closed at service layer).
	SecretsKEK string

	// DataDir is the control plane's state directory (ORCHICON_DATA_DIR, default /var/lib/orchicon on
	// Unix, %LOCALAPPDATA%\\orchicon on Windows — see defaults_*.go).
	DataDir string

	// PermissionPolicyPath is the operator's persistent permission policy file
	// (ORCHICON_PERMISSION_POLICY, default <DataDir>/permission-policy.yaml).
	PermissionPolicyPath string
}

// Default returns a Config populated with local-dev defaults that match
// the docker-compose stack in deploy/compose.
func Default() Config {
	// One value drives both the state dir and the policy default: the policy lives IN the state dir
	// unless the operator points it elsewhere, and a second env read could silently disagree.
	dataDir := env("ORCHICON_DATA_DIR", defaultDataDir())
	// The KEK's path is `filepath.Join(DataDir, "secrets", "kek")`, so the ONLY way it can land in a
	// process's working directory is a relative DataDir.
	if abs, aerr := filepath.Abs(dataDir); aerr == nil {
		dataDir = abs
	}
	tlsMode := strings.ToLower(strings.TrimSpace(env("ORCHICON_TLS_MODE", "auto")))
	var extraTLSHosts []string
	if raw := strings.TrimSpace(os.Getenv("ORCHICON_TLS_EXTRA_HOSTS")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				extraTLSHosts = append(extraTLSHosts, p)
			}
		}
	}
	return Config{
		HTTPAddr:  env("ORCHICON_HTTP_ADDR", ":8080"),
		ExtraBind: env("ORCHICON_HTTP_EXTRA_BIND", ""),
		TLS: TLSConfig{
			Mode:         tlsMode,
			Dir:          env("ORCHICON_TLS_DIR", localtls.DefaultDir()),
			CertFile:     env("ORCHICON_TLS_CERT_FILE", ""),
			KeyFile:      env("ORCHICON_TLS_KEY_FILE", ""),
			ExtraHosts:   extraTLSHosts,
			RedirectHTTP: envBool("ORCHICON_TLS_REDIRECT", true),
		},
		GRPCAddr:           env("ORCHICON_GRPC_ADDR", ":9090"),
		PostgresDSN:        env("ORCHICON_POSTGRES_DSN", "postgres://orchicon:orchicon@localhost:5432/orchicon?sslmode=disable"),
		NATSURL:            env("ORCHICON_NATS_URL", "nats://localhost:4222"),
		OTelEndpoint:       env("ORCHICON_OTEL_ENDPOINT", "localhost:4317"),
		Telemetry:          env("ORCHICON_TELEMETRY", ""),
		TempoURL:           env("ORCHICON_TEMPO_URL", "http://localhost:3200"),
		LokiURL:            env("ORCHICON_LOKI_URL", "http://localhost:3100"),
		VMURL:              env("ORCHICON_VM_URL", "http://localhost:8428"),
		BlobStoreDir:       env("ORCHICON_BLOB_DIR", "./data/blobs"),
		MigrateOnBoot:      envBool("ORCHICON_MIGRATE_ON_BOOT", true),
		RuntimeSocket:      env("ORCHICON_RUNTIME_SOCKET", defaultRuntimeSocket()),
		DeploymentTenantID: env("ORCHICON_DEPLOYMENT_TENANT_ID", "tnt_dev"),
		Instance:           env("ORCHICON_INSTANCE", "dev"),
		Mode:               DeploymentMode(env("ORCHICON_MODE", "local")),
		Auth: AuthConfig{
			Issuer:         env("ORCHICON_OIDC_ISSUER", "local"),
			ClientID:       env("ORCHICON_OIDC_CLIENT_ID", "orchicon"),
			ClientSecret:   env("ORCHICON_OIDC_CLIENT_SECRET", ""),
			RedirectURL:    env("ORCHICON_OIDC_REDIRECT_URL", "http://localhost:5173/auth/callback"),
			SigningKey:     env("ORCHICON_AUTH_SIGNING_KEY", "orchicon-dev-signing-key-change-in-production"),
			AccessTTL:      15 * time.Minute,
			RefreshTTL:     24 * time.Hour,
			EmbeddedOP:     envBool("ORCHICON_OP_ENABLED", true),
			OPRedirectURIs: env("ORCHICON_OP_REDIRECT_URIS", ""),
			OPIssuer:       env("ORCHICON_OP_ISSUER", ""),
			PlaneURL:       planeOriginFrom(env("ORCHICON_HTTP_ADDR", ":8080")),
		},
		BlobStore: BlobStoreConfig{
			Kind:       env("ORCHICON_BLOB_STORE", "local"),
			LocalDir:   env("ORCHICON_BLOB_DIR", "./data/blobs"),
			S3Bucket:   env("ORCHICON_S3_BUCKET", ""),
			S3Region:   env("ORCHICON_S3_REGION", ""),
			S3Endpoint: env("ORCHICON_S3_ENDPOINT", ""),
		},
		ReadHeaderTimeout:          10 * time.Second,
		ShutdownTimeout:            15 * time.Second,
		IndexCheckInterval:         envDuration("ORCHICON_INDEX_CHECK_INTERVAL", 6*time.Hour),
		OutboxRetentionDays:        envInt("ORCHICON_OUTBOX_RETENTION_DAYS", 7),
		OutboxPruneBatch:           envInt("ORCHICON_OUTBOX_PRUNE_BATCH", 10000),
		OutboxPruneInterval:        envDuration("ORCHICON_OUTBOX_PRUNE_INTERVAL", time.Hour),
		ExecutionRetentionInterval: envDuration("ORCHICON_EXECUTION_RETENTION_INTERVAL", 24*time.Hour),
		DispatchConcurrency:        envInt("ORCHICON_DISPATCH_CONCURRENCY", 4),
		SecretsKEK:                 env("ORCHICON_SECRETS_KEK", ""),
		DataDir:                    dataDir,
		PermissionPolicyPath: env("ORCHICON_PERMISSION_POLICY",
			filepath.Join(dataDir, "permission-policy.yaml")),
	}
}

func envInt(key string, fallback int) int {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v, ok := os.LookupEnv(key); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

// validateExtraBind checks the optional second HTTP bind (ORCHICON_HTTP_EXTRA_BIND).
func validateExtraBind(addr string) error {
	if addr == "" {
		return nil
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("config: ORCHICON_HTTP_EXTRA_BIND %q must be host:port (e.g. 172.17.0.1:8091)", addr)
	}
	if host == "" {
		return fmt.Errorf("config: ORCHICON_HTTP_EXTRA_BIND %q has no host part; the bridge bind must name a concrete interface address", addr)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("config: ORCHICON_HTTP_EXTRA_BIND %q host %q is not an IP literal (hostnames cannot be bound)", addr, host)
	}
	if ip.IsUnspecified() {
		return fmt.Errorf("config: ORCHICON_HTTP_EXTRA_BIND %q is a wildcard bind — the plane must not be reachable from another machine; bind the docker bridge address instead", addr)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("config: ORCHICON_HTTP_EXTRA_BIND %q port must be 1..65535", addr)
	}
	return nil
}

// Validate reports configuration errors before the process starts serving.
func (c Config) Validate() error {
	if c.HTTPAddr == "" {
		return fmt.Errorf("config: HTTPAddr must be set")
	}
	if err := validateExtraBind(c.ExtraBind); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(c.TLS.Mode)) {
	case "", "auto", "on", "off":
	default:
		return fmt.Errorf("config: ORCHICON_TLS_MODE %q must be \"auto\", \"on\", or \"off\"", c.TLS.Mode)
	}
	if (c.TLS.CertFile != "") != (c.TLS.KeyFile != "") {
		return fmt.Errorf("config: ORCHICON_TLS_CERT_FILE and ORCHICON_TLS_KEY_FILE must both be set when either is specified")
	}
	if c.DeploymentTenantID == "" {
		return fmt.Errorf("config: DeploymentTenantID must be set (ORCHICON_DEPLOYMENT_TENANT_ID)")
	}
	if len(c.DeploymentTenantID) > maxTenantIDLen || !tenantIDRE.MatchString(c.DeploymentTenantID) {
		return fmt.Errorf("config: DeploymentTenantID %q invalid: must be %d chars max, lowercase alphanumerics plus '-'/'_' (ORCHICON_DEPLOYMENT_TENANT_ID)", c.DeploymentTenantID, maxTenantIDLen)
	}
	if c.PermissionPolicyPath == "" {
		return fmt.Errorf("config: PermissionPolicyPath must be set (ORCHICON_PERMISSION_POLICY)")
	}
	if c.PostgresDSN == "" {
		return fmt.Errorf("config: PostgresDSN must be set")
	}
	if c.NATSURL == "" {
		return fmt.Errorf("config: NATSURL must be set")
	}
	switch c.Mode {
	case ModeLocal, ModeProduction:
	default:
		return fmt.Errorf("config: Mode must be %q or %q", ModeLocal, ModeProduction)
	}
	// OIDC is the base auth path in every mode: a plane must have a real IdP — the embedded OP or an
	// external issuer.
	if !c.Auth.EmbeddedOP && (c.Auth.Issuer == "" || c.Auth.Issuer == "local") {
		return fmt.Errorf("config: an OIDC issuer is required in every mode: enable the embedded OP (ORCHICON_OP_ENABLED) or set ORCHICON_OIDC_ISSUER to an external IdP")
	}
	if c.Mode == ModeProduction {
		// Production keeps its stricter BYO-IdP posture: a real external issuer is required even when the
		// embedded OP is enabled — the embedded OP alone is not a production trust surface.
		if c.Auth.Issuer == "" || c.Auth.Issuer == "local" {
			return fmt.Errorf("config: production mode requires ORCHICON_OIDC_ISSUER (not local)")
		}
		if c.Auth.SigningKey == "" || c.Auth.SigningKey == "orchicon-dev-signing-key-change-in-production" {
			return fmt.Errorf("config: production mode requires a real ORCHICON_AUTH_SIGNING_KEY")
		}
		if c.Auth.ClientID == "" {
			return fmt.Errorf("config: production mode requires ORCHICON_OIDC_CLIENT_ID")
		}
	}
	if c.Auth.SigningKey == "" {
		return fmt.Errorf("config: Auth.SigningKey must be set")
	}
	switch c.BlobStore.Kind {
	case "local", "s3":
	default:
		return fmt.Errorf("config: BlobStore.Kind must be \"local\" or \"s3\"")
	}
	if c.BlobStore.Kind == "s3" && c.BlobStore.S3Bucket == "" {
		return fmt.Errorf("config: s3 BlobStore requires ORCHICON_S3_BUCKET")
	}
	return nil
}

// planeOriginFrom turns the plane's HTTP bind address into an origin the OP can register as a
// redirect URI: ":8080" -> "http://localhost:8080", "127.0.0.1:8091" -> "http://127.0.0.1:8091".
func planeOriginFrom(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	if port == "" {
		return ""
	}
	return "http://" + net.JoinHostPort(host, port)
}
