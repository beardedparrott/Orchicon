package opencode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/beardedparrott/orchicon/internal/mcpclient"
	"github.com/beardedparrott/orchicon/internal/secretenv"
)

// secretServeIdleEnv overrides how long a secret-bearing serve may go without being handed out before the
// pool stops it (a Go duration, e.g. "2h"). A serve holds its attached secrets in its process env for as
// long as it lives, so an unused one is a credential left sitting in a process nobody is using.
const secretServeIdleEnv = "ORCHICON_SECRET_SERVE_IDLE"

// defaultSecretServeIdle is generous on purpose: eviction is measured from the last time an execution was
// handed the serve, and the serve cannot tell the pool that a long execution is still running on it, so
// the bound has to outlast any plausible single run.
const defaultSecretServeIdle = 12 * time.Hour

func secretServeIdle() time.Duration {
	if v := os.Getenv(secretServeIdleEnv); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return defaultSecretServeIdle
}

// HostServePool hands out a HostServe per RESOLVED MCP set for the in-process (local) execution
// population.
type HostServePool struct {
	log         *slog.Logger
	baseDataDir string
	home        string
	profile     PermissionProfile

	mu      sync.Mutex
	entries map[string]*HostServe
	// defaultServe is the EMPTY-set serve: today's single host serve, on the base data dir.
	defaultServe *HostServe
	// secretUsed records, per SECRET-BEARING entry key, when it was last handed out. Only these entries are
	// evicted when idle; MCP-only serves keep the pool's existing lifetime (until the plane stops).
	secretUsed map[string]time.Time
	// stopReaper cancels the idle-eviction goroutine (started lazily with the first secret-bearing serve).
	stopReaper context.CancelFunc
}

// NewHostServePool constructs the pool.
func NewHostServePool(log *slog.Logger, baseDataDir, home string, profile PermissionProfile) *HostServePool {
	return &HostServePool{
		log:         log,
		baseDataDir: baseDataDir,
		home:        home,
		profile:     profile,
		entries:     map[string]*HostServe{},
		secretUsed:  map[string]time.Time{},
	}
}

// SetDefaultServe adopts an ALREADY-CONSTRUCTED serve as the pool's empty-set default, so the plane
// keeps exactly ONE default host serve (the object the server already holds and supervises).
func (p *HostServePool) SetDefaultServe(hs *HostServe) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.defaultServe = hs
}

// DefaultServe returns the empty-set serve (the pre-pool single host serve).
func (p *HostServePool) DefaultServe() *HostServe {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.defaultServe == nil {
		p.defaultServe = p.newServe(p.baseDataDir, mcpclient.Resolution{})
	}
	return p.defaultServe
}

// ServeFor returns the serve whose baked config matches set, starting nothing (the caller still
// calls EnsureStarted).
func (p *HostServePool) ServeFor(ctx context.Context, set mcpclient.Resolution) (*HostServe, error) {
	return p.ServeForSecrets(ctx, set, nil)
}

// ServeForSecrets is ServeFor for an execution that attached tenant secrets (work_items.secret_ids).
//
// WHY THE POOL, NOT A PER-EXECUTION ENV. An opencode serve is ONE long-lived process hosting many
// sessions, and its environment is fixed when it spawns — a session cannot be given its own. So the
// secrets ride the serve, and the serve is keyed by them: the key hashes the secret NAMES AND VALUES
// (secretenv.Digest), so two executions share a serve only when their secret sets are identical, a
// rotated value reaches the next execution, and an execution that attached nothing can never be handed
// a serve holding someone else's credentials. It is the same mechanism, for the same reason, as keying on
// the resolved MCP credentials (serverFingerprint).
//
// An execution with no MCP set AND no secrets still gets the default serve, unchanged.
func (p *HostServePool) ServeForSecrets(ctx context.Context, set mcpclient.Resolution, secrets map[string]string) (*HostServe, error) {
	if len(set.Servers) == 0 && len(set.Skills) == 0 && len(secrets) == 0 {
		return p.DefaultServe(), nil
	}
	key := hostServeSetKeyWithSecrets(p.profile, set, secretenv.Digest(secrets))

	p.mu.Lock()
	defer p.mu.Unlock()
	if hs, ok := p.entries[key]; ok {
		if len(secrets) > 0 {
			p.secretUsed[key] = time.Now()
		}
		return hs, nil
	}
	hs := p.newServe(filepath.Join(p.baseDataDir, "serve-"+key[:16]), set)
	if len(secrets) > 0 {
		hs.SetSecrets(secrets)
		p.secretUsed[key] = time.Now()
		p.startReaperLocked()
	}
	p.entries[key] = hs
	// NAMES and counts only — never a value (and never the digest, which is derived from them).
	p.log.Info("host serve pool: added serve for MCP set",
		"key", key[:16], "data_dir", hs.dataDir, "servers", describeSet(set), "secrets", len(secrets))
	return hs, nil
}

// startReaperLocked starts the idle-eviction goroutine on the first secret-bearing serve. p.mu is held.
func (p *HostServePool) startReaperLocked() {
	if p.stopReaper != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.stopReaper = cancel
	idle := secretServeIdle()
	interval := idle / 4
	if interval > 10*time.Minute {
		interval = 10 * time.Minute
	}
	if interval < time.Second {
		interval = time.Second
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				if n := p.EvictIdleSecretServes(now, idle); n > 0 {
					p.log.Info("host serve pool: stopped idle secret-bearing serves", "count", n)
				}
			}
		}
	}()
}

// EvictIdleSecretServes stops and forgets every secret-bearing serve not handed out within maxIdle of
// now, returning how many it stopped. Serves without secrets are never touched here. The next execution
// that needs an evicted set simply gets a fresh serve.
func (p *HostServePool) EvictIdleSecretServes(now time.Time, maxIdle time.Duration) int {
	p.mu.Lock()
	var evicted []*HostServe
	for key, last := range p.secretUsed {
		if now.Sub(last) <= maxIdle {
			continue
		}
		if hs, ok := p.entries[key]; ok {
			evicted = append(evicted, hs)
			delete(p.entries, key)
		}
		delete(p.secretUsed, key)
	}
	p.mu.Unlock()
	for _, hs := range evicted {
		hs.Stop()
	}
	return len(evicted)
}

// Size reports how many NON-default pooled serves exist (the default serve is
// not counted — it is today's serve, not an addition).
func (p *HostServePool) Size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

// Stop kills every pooled serve and the default one. Called with the plane.
func (p *HostServePool) Stop() {
	p.mu.Lock()
	serves := make([]*HostServe, 0, len(p.entries)+1)
	for _, hs := range p.entries {
		serves = append(serves, hs)
	}
	if p.defaultServe != nil {
		serves = append(serves, p.defaultServe)
	}
	p.entries = map[string]*HostServe{}
	p.secretUsed = map[string]time.Time{}
	p.defaultServe = nil
	if p.stopReaper != nil {
		p.stopReaper()
		p.stopReaper = nil
	}
	p.mu.Unlock()
	for _, hs := range serves {
		hs.Stop()
	}
}

// newServe builds one pooled serve with its OWN data dir. dataDir is created
// by HostServe.Start/seedAuth; the pool only names it.
func (p *HostServePool) newServe(dataDir string, set mcpclient.Resolution) *HostServe {
	var hs *HostServe
	if p.profile == ProfileInteractive {
		hs = NewAskHostServe(p.log, dataDir, p.home)
	} else {
		hs = NewHostServe(p.log, dataDir, p.home)
	}
	hs.SetMCPSet(set)
	return hs
}

// hostServeSetKey is the stable identity of a resolved set: a sha256 over the permission profile,
// every server's id + transport-relevant fingerprint (command/url/env/headers.
func hostServeSetKey(profile PermissionProfile, set mcpclient.Resolution) string {
	return hostServeSetKeyWithSecrets(profile, set, "")
}

// hostServeSetKeyWithSecrets is hostServeSetKey plus the digest of the attached secret set. An empty
// digest writes NOTHING extra, so a set with no secrets keys byte-for-byte as it did before secrets
// existed (pinned by TestHostServeSetKeyWithoutSecretsIsUnchanged).
func hostServeSetKeyWithSecrets(profile PermissionProfile, set mcpclient.Resolution, secretDigest string) string {
	srv := make([]string, 0, len(set.Servers))
	for _, s := range set.Servers {
		srv = append(srv, serverFingerprint(s.Spec))
	}
	sort.Strings(srv)
	skill := make([]string, 0, len(set.Skills))
	for _, s := range set.Skills {
		skill = append(skill, s.Path+"\x00"+sha256Hex(s.Content))
	}
	sort.Strings(skill)

	h := sha256.New()
	_, _ = io.WriteString(h, "profile="+string(profile)+"\n")
	for _, l := range srv {
		_, _ = io.WriteString(h, l+"\n")
	}
	for _, l := range skill {
		_, _ = io.WriteString(h, "skill="+l+"\n")
	}
	if secretDigest != "" {
		_, _ = io.WriteString(h, "secrets="+secretDigest+"\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// It is NEVER logged — it carries resolved env/headers values; only the server IDS (describeSet /
// ProvenanceString) are ever logged.
//
// THE RESOLVED VALUES ARE LOAD-BEARING, NOT DECORATION. This is the pool key, so a credential that
// changes has to change the key — that is how a ROTATED SECRET reaches the next turn on this adapter
// (a pooled serve bakes its config once, at creation). Trimming this to ids/url/command "because the
// values are sensitive" would silently restore the stale-credential bug for opencode ask and the local
// worker population: the key would not move, the old serve would be handed back, and every call would
// keep sending the previous token. Sensitive is handled by never logging it, not by not hashing it.
//
// Pinned by TestHostServePoolKeysOnTheResolvedCredential.
func serverFingerprint(s mcpclient.ServerSpec) string {
	envKeys := make([]string, 0, len(s.Env))
	for k := range s.Env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	hdrKeys := make([]string, 0, len(s.Headers))
	for k := range s.Headers {
		hdrKeys = append(hdrKeys, k)
	}
	sort.Strings(hdrKeys)

	h := sha256.New()
	_, _ = io.WriteString(h, "id="+s.ID+"\ntype="+string(s.TransportType())+"\n")
	_, _ = io.WriteString(h, "url="+s.URL+"\n")
	for _, c := range s.Command {
		_, _ = io.WriteString(h, "cmd="+c+"\n")
	}
	for _, k := range envKeys {
		_, _ = io.WriteString(h, "env="+k+"="+s.Env[k]+"\n")
	}
	for _, k := range hdrKeys {
		_, _ = io.WriteString(h, "hdr="+k+"="+s.Headers[k]+"\n")
	}
	return s.ID + ":" + hex.EncodeToString(h.Sum(nil))
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// describeSet renders a resolved set's server IDS for a LOG or an error message.
func describeSet(set mcpclient.Resolution) string {
	ids := make([]string, 0, len(set.Servers))
	for _, s := range set.Servers {
		if s.Spec.ID != "" {
			ids = append(ids, s.Spec.ID)
		}
	}
	if len(ids) == 0 && len(set.Skills) == 0 {
		return ""
	}
	sort.Strings(ids)
	out := ""
	for i, id := range ids {
		if i > 0 {
			out += ","
		}
		out += id
	}
	if len(set.Skills) > 0 {
		out += fmt.Sprintf(" (+%d skills)", len(set.Skills))
	}
	return out
}
