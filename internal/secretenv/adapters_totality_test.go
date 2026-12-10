package secretenv

import (
	"os"
	"strings"
	"testing"
)

func readSrc(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// THE TOTALITY OF THE SET. A work item's attached secrets must reach EVERY local-mode worker host, and a
// new adapter that spawns a worker without applying them is the bug that made DEV_PLANE_KEY unreachable
// (the attachment was honoured only for container runs). This pins each known site; adding an adapter
// means adding it here, which is the moment someone has to decide how it carries secrets.
func TestEveryLocalWorkerHostAppliesAttachedSecrets(t *testing.T) {
	sites := []struct {
		file, mustContain, why string
	}{
		{"../orchicon/hosttools.go", "secretenv.Merge(env, h.secretEnv)", "native in-process bash"},
		{"../orchicon/bridge.go", "host.SetSecretEnv(manifest.Secrets)", "native worker wiring"},
		{"../claude/session.go", "secretenv.Merge(env, s.manifest.Secrets)", "claude child env"},
		{"../antigravity/launch.go", "secretenv.Merge(env, manifest.Secrets)", "antigravity child env"},
		{"../opencode/servehost.go", "secretenv.Merge(env, attached)", "opencode host serve spawn env"},
		{"../opencode/adapter.go", "ServeForSecrets(ctx, set, manifest.Secrets)", "opencode pool selection per execution"},
	}
	for _, s := range sites {
		if !strings.Contains(readSrc(t, s.file), s.mustContain) {
			t.Errorf("%s no longer applies the work item's attached secrets (%s): expected %q", s.file, s.why, s.mustContain)
		}
	}
}

// EVERY follow-up path rebuilds a manifest from ContinueSessionOpts. One that forgets Secrets continues a
// worker WITHOUT the credentials it was started with.
func TestEveryFollowUpPathCarriesSecrets(t *testing.T) {
	sites := []struct{ file, mustContain, why string }{
		{"../orchicon/bridge.go", "Secrets:            opts.Secrets,", "native follow-up manifest"},
		{"../claude/adapter.go", "Secrets:               opts.Secrets,", "claude follow-up manifest"},
		{"../antigravity/bridge.go", "Secrets:               opts.Secrets,", "antigravity follow-up manifest"},
		{"../opencode/follow_up.go", "followUpSessionWithSecrets", "opencode follow-up session"},
		{"../execution/service.go", "Secrets:            followUpSecrets,", "the follow-up RPC resolving them"},
	}
	for _, s := range sites {
		if !strings.Contains(readSrc(t, s.file), s.mustContain) {
			t.Errorf("%s no longer carries attached secrets through a follow-up (%s): expected %q", s.file, s.why, s.mustContain)
		}
	}
}

// ASK CONVERSATIONS ARE NOT WORK ITEMS: they have no attached secrets and must never be handed any. Their
// spawn paths must not read a manifest's Secrets, and the Ask serve must keep using ServeFor (no secrets).
func TestAskPathsNeverReceiveWorkItemSecrets(t *testing.T) {
	for _, f := range []string{"../claude/ask.go", "../antigravity/ask_turn.go", "../opencode/chatsession.go", "../askorchicon/native_tools.go"} {
		src := readSrc(t, f)
		if strings.Contains(src, "secretenv.") || strings.Contains(src, ".Secrets") && strings.Contains(src, "manifest.Secrets") {
			t.Errorf("%s (an Ask path) references work-item secrets", f)
		}
	}
	if !strings.Contains(readSrc(t, "../opencode/chatsession.go"), "askPool.ServeFor(ctx, set)") {
		t.Error("the opencode Ask path no longer selects its serve through the secret-free ServeFor")
	}
}

// Container mode and local mode must resolve a work item's secrets through the SAME service, so the two
// cannot drift about what "attached" means or how a failure is reported.
func TestContainerAndLocalModeShareTheSecretResolver(t *testing.T) {
	if !strings.Contains(readSrc(t, "../runtime/lifecycle.go"), "DecryptForInjection(") {
		t.Error("container mode no longer resolves attached secrets through secrets.Service.DecryptForInjection")
	}
	if !strings.Contains(readSrc(t, "../scheduler/reconciler.go"), "DecryptForInjection(") {
		t.Error("local-mode dispatch no longer resolves attached secrets through DecryptForInjection")
	}
}
