package antigravity

// spawn_local_test.go — the local-mode worker spawn transport pin (Part 1).
//
// WHY THIS TEST EXISTS. `spawnFactory()` took no manifest argument and returned
// `acp.ContainerFactory(b.rt)` whenever the bridge held a runtime client — even
// for a local-mode execution that has no run id to lease a container by. The
// container transport refuses such a spec outright ("no workflow run id for
// container spawn"), and on a live plane that surfaced as the 45s runtime-daemon
// handshake timeout that failed every `local`-mode worker run.
//
// The bridge HERE holds a REAL non-nil *runtime.Client deliberately (no
// SetSpawnOverride / factoryOverride — an override would return its own
// factory and make the bug invisible, which is exactly why the fixtures never
// caught it). The assertions are BEHAVIOURAL: hand the selector the manifest
// and ProcSpec a worker run really has and require the transport that serves
// that shape — a real host child for local specs (the local transport runs
// it), the container factory only for a container-shaped manifest.
import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/runtime"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// localBridge builds the bridge a real local-mode plane holds: a runtime client
// wired (every real plane has one), no factory override.
func localBridge() *Bridge {
	b := New(quiet())
	b.SetRuntimeClient(runtime.NewClient("", "test"))
	return b
}

// runLocalChild runs a trivial host command through fn and returns its first
// output line: the local transport really spawns, the container transport
// refuses a spec with no run id before it ever reaches a daemon.
func runLocalChild(t *testing.T, fn acp.ProcFactory, spec acp.ProcSpec) string {
	t.Helper()
	p, err := fn(context.Background(), spec)
	if err != nil {
		t.Fatalf("the worker transport refused the spec a real run spawns with: %v — that is the "+
			"container transport, and this run would fail against the daemon", err)
	}
	defer func() { _ = p.Close() }()
	select {
	case line := <-p.Lines():
		return string(line)
	case <-time.After(10 * time.Second):
		t.Fatal("the worker child produced no output — the local transport did not run it")
		return ""
	}
}

func TestSpawnFactoryLocalModeRunsOnTheHost(t *testing.T) {
	b := localBridge()
	m := scheduler.ExecutionManifest{ExecutionMode: "local", RuntimeWorkflowID: "run_123"}
	fn := b.spawnFactory(m)
	if fn == nil {
		t.Fatal("spawnFactory returned nil")
	}
	// The container transport refuses this exact shape (no run id to lease by),
	// so reaching a running child proves the LOCAL transport was selected.
	out := runLocalChild(t, fn, acp.ProcSpec{
		Argv: []string{"sh", "-c", "echo worker-local-ok"}, ExecID: "exec_1",
	})
	if !strings.Contains(out, "worker-local-ok") {
		t.Fatalf("child output = %q, want it to contain worker-local-ok", out)
	}
}

func TestSpawnFactoryEmptyRunIDRunsOnTheHost(t *testing.T) {
	b := localBridge()
	m := scheduler.ExecutionManifest{ExecutionMode: "container", RuntimeWorkflowID: ""}
	fn := b.spawnFactory(m)
	if fn == nil {
		t.Fatal("spawnFactory returned nil")
	}
	out := runLocalChild(t, fn, acp.ProcSpec{
		Argv: []string{"sh", "-c", "echo worker-local-ok"}, ExecID: "exec_1",
	})
	if !strings.Contains(out, "worker-local-ok") {
		t.Fatalf("child output = %q, want it to contain worker-local-ok", out)
	}
}

func TestSpawnFactoryContainerRunSelectsTheContainerTransport(t *testing.T) {
	b := localBridge()
	m := scheduler.ExecutionManifest{ExecutionMode: "container", RuntimeWorkflowID: "run_123"}
	fn := b.spawnFactory(m)
	if fn == nil {
		t.Fatal("spawnFactory returned nil")
	}
	// The factory must refuse a run-less spec exactly the way ContainerFactory
	// does ("no workflow run id"): that refusal is the container transport's
	// signature, and the local transport would instead have spawned. A worker
	// run that needs its run container must never spawn on the host.
	if _, err := fn(context.Background(), acp.ProcSpec{Argv: []string{"agy", "acp"}}); err == nil ||
		!strings.Contains(err.Error(), "no workflow run id") {
		t.Fatalf("spawnFactory for a container manifest did not select the container transport "+
			"(refusal = %v) — a worker run that needs its run container would spawn on the host", err)
	}
}

func TestSpawnFactoryWithoutARuntimeClientIsAlwaysLocal(t *testing.T) {
	b := New(quiet()) // no runtime client at all
	for name, m := range map[string]scheduler.ExecutionManifest{
		"container manifest": {ExecutionMode: "container", RuntimeWorkflowID: "run_123"},
		"local manifest":     {ExecutionMode: "local", RuntimeWorkflowID: "run_123"},
		"empty manifest":     {},
	} {
		fn := b.spawnFactory(m)
		if fn == nil {
			t.Fatalf("%s: spawnFactory returned nil", name)
		}
		out := runLocalChild(t, fn, acp.ProcSpec{
			Argv: []string{"sh", "-c", "echo worker-local-ok"}, ExecID: "exec_1",
		})
		if !strings.Contains(out, "worker-local-ok") {
			t.Fatalf("%s: child output = %q, want it to contain worker-local-ok", name, out)
		}
	}
}

// TestSpawnFactoryHonoursTheTestOverride keeps the fixtures honest: every
// worker test in this package drives the recorded wire through
// SetSpawnOverride, so a spawnFactory(m) that ignored the override would
// silently send the whole suite at the host's real agy.
func TestSpawnFactoryHonoursTheTestOverride(t *testing.T) {
	b := localBridge()
	called := false
	b.SetSpawnOverride(func(context.Context, acp.ProcSpec) (acp.Proc, error) {
		called = true
		return newFakeACP(t, script{}), nil
	})
	p, err := b.spawnFactory(scheduler.ExecutionManifest{ExecutionMode: "local"})(context.Background(), acp.ProcSpec{Argv: []string{"agy", "acp"}})
	if err != nil {
		t.Fatalf("the overridden factory returned an error: %v", err)
	}
	_ = p.Close()
	if !called {
		t.Fatal("spawnFactory did not honour SetSpawnOverride — the worker fixtures would drive the host's real agy")
	}
}
