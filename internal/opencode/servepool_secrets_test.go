package opencode

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/mcpclient"
)

func mcpOnlySet() mcpclient.Resolution {
	return mcpclient.Resolution{
		Servers: []mcpclient.ScopedServer{{Spec: mcpclient.ServerSpec{
			ID: "pixellab", URL: "https://api.pixellab.ai/mcp",
		}}},
		SelectedIDs: []string{"pixellab"},
	}
}

func newSecretsPool(t *testing.T) *HostServePool {
	t.Helper()
	return NewHostServePool(slog.New(slog.DiscardHandler), t.TempDir(), "", ProfileWorker)
}

// An item that attached nothing keeps today's behaviour EXACTLY: the default serve, no new key.
func TestServeForSecretsWithoutSecretsIsTheExistingBehaviour(t *testing.T) {
	ctx := context.Background()
	p := newSecretsPool(t)

	def, err := p.ServeForSecrets(ctx, mcpclient.Resolution{}, nil)
	if err != nil || def != p.DefaultServe() {
		t.Fatalf("no MCP set and no secrets must get the default serve (err=%v)", err)
	}
	a, _ := p.ServeFor(ctx, mcpOnlySet())
	b, _ := p.ServeForSecrets(ctx, mcpOnlySet(), nil)
	if a != b {
		t.Fatal("ServeFor and ServeForSecrets(nil) must be the same serve — the Ask path calls ServeFor")
	}
	if got, want := hostServeSetKey(ProfileWorker, mcpOnlySet()), hostServeSetKeyWithSecrets(ProfileWorker, mcpOnlySet(), ""); got != want {
		t.Fatal("an empty secret digest changed the pool key; existing serves would be orphaned")
	}
}

// THE POINT OF THE DESIGN: a serve's env is fixed at spawn, so two executions share one only when their
// secret sets are IDENTICAL — and an execution that attached nothing never receives someone else's.
func TestServeForSecretsKeysOnTheSecretSet(t *testing.T) {
	ctx := context.Background()
	p := newSecretsPool(t)
	s1 := map[string]string{"DEV_PLANE_KEY": "v1"}

	first, err := p.ServeForSecrets(ctx, mcpclient.Resolution{}, s1)
	if err != nil {
		t.Fatal(err)
	}
	if first == p.DefaultServe() {
		t.Fatal("an item with secrets was handed the default serve, whose env has none")
	}
	if again, _ := p.ServeForSecrets(ctx, mcpclient.Resolution{}, map[string]string{"DEV_PLANE_KEY": "v1"}); again != first {
		t.Fatal("an identical secret set must reuse the serve (no respawn per execution)")
	}
	if rotated, _ := p.ServeForSecrets(ctx, mcpclient.Resolution{}, map[string]string{"DEV_PLANE_KEY": "v2"}); rotated == first {
		t.Fatal("a ROTATED value reused the old serve; the next execution would keep the stale credential")
	}
	if other, _ := p.ServeForSecrets(ctx, mcpclient.Resolution{}, map[string]string{"OTHER": "v1"}); other == first {
		t.Fatal("a different secret NAME reused the serve")
	}
	if mcpWith, _ := p.ServeForSecrets(ctx, mcpOnlySet(), s1); mcpWith == first {
		t.Fatal("the same secrets under a different MCP set must be a different serve")
	}
	if plain, _ := p.ServeFor(ctx, mcpOnlySet()); plain == first {
		t.Fatal("an execution with no secrets was handed a serve that carries some")
	}
	if first.secretEnv["DEV_PLANE_KEY"] != "v1" {
		t.Fatal("the serve was not given its secrets")
	}
}

func TestServeForSecretsNeverLogsAValueOrTheDigest(t *testing.T) {
	var sb strings.Builder
	p := NewHostServePool(slog.New(slog.NewTextHandler(&sb, nil)), t.TempDir(), "", ProfileWorker)
	if _, err := p.ServeForSecrets(context.Background(), mcpclient.Resolution{}, map[string]string{"DEV_PLANE_KEY": "SENTINEL-VALUE"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sb.String(), "SENTINEL-VALUE") {
		t.Fatalf("a secret value reached the log: %s", sb.String())
	}
}

// A serve holds its secrets in its process env for as long as it lives, so an unused one is evicted — and
// ONLY secret-bearing serves are: MCP-only serves and the default keep the pool's existing lifetime.
func TestEvictIdleSecretServesOnlyTouchesIdleSecretBearingServes(t *testing.T) {
	ctx := context.Background()
	p := newSecretsPool(t)
	secretServe, _ := p.ServeForSecrets(ctx, mcpclient.Resolution{}, map[string]string{"K": "v"})
	mcpServe, _ := p.ServeFor(ctx, mcpOnlySet())
	if p.Size() != 2 {
		t.Fatalf("pool size = %d, want 2", p.Size())
	}

	if n := p.EvictIdleSecretServes(time.Now(), time.Hour); n != 0 {
		t.Fatalf("a just-used serve was evicted (n=%d)", n)
	}
	if n := p.EvictIdleSecretServes(time.Now().Add(2*time.Hour), time.Hour); n != 1 {
		t.Fatalf("evicted %d, want exactly the idle secret-bearing serve", n)
	}
	if p.Size() != 1 {
		t.Fatalf("pool size after eviction = %d, want 1", p.Size())
	}
	if again, _ := p.ServeFor(ctx, mcpOnlySet()); again != mcpServe {
		t.Fatal("the MCP-only serve was disturbed by secret eviction")
	}
	if fresh, _ := p.ServeForSecrets(ctx, mcpclient.Resolution{}, map[string]string{"K": "v"}); fresh == secretServe {
		t.Fatal("an evicted serve was handed out again instead of a fresh one")
	}
}

func TestHandingOutASecretServeRefreshesItsIdleClock(t *testing.T) {
	ctx := context.Background()
	p := newSecretsPool(t)
	s := map[string]string{"K": "v"}
	first, _ := p.ServeForSecrets(ctx, mcpclient.Resolution{}, s)
	p.mu.Lock()
	for k := range p.secretUsed {
		p.secretUsed[k] = time.Now().Add(-3 * time.Hour) // looks long idle
	}
	p.mu.Unlock()
	if again, _ := p.ServeForSecrets(ctx, mcpclient.Resolution{}, s); again != first {
		t.Fatal("expected the same serve")
	}
	if n := p.EvictIdleSecretServes(time.Now(), time.Hour); n != 0 {
		t.Fatal("a serve that was just handed out was evicted as idle")
	}
}

func TestStopCancelsTheReaperAndClearsSecretBookkeeping(t *testing.T) {
	p := newSecretsPool(t)
	_, _ = p.ServeForSecrets(context.Background(), mcpclient.Resolution{}, map[string]string{"K": "v"})
	if p.stopReaper == nil {
		t.Fatal("the idle reaper was not started with the first secret-bearing serve")
	}
	p.Stop()
	if p.stopReaper != nil || len(p.secretUsed) != 0 || p.Size() != 0 {
		t.Fatal("Stop left secret bookkeeping behind")
	}
}
