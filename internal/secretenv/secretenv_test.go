package secretenv

import (
	"reflect"
	"strings"
	"testing"
)

func TestMergeAppliesSecretsAndReplacesInheritedSameName(t *testing.T) {
	base := []string{"A=1", "DEV_PLANE_KEY=stale", "B=2"}
	got, skipped := Merge(base, map[string]string{"DEV_PLANE_KEY": "fresh", "OTHER": "x"})
	if len(skipped) != 0 {
		t.Fatalf("nothing should be refused, got %v", skipped)
	}
	want := []string{"A=1", "B=2", "DEV_PLANE_KEY=fresh", "OTHER=x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
}

func TestMergeDoesNotModifyBase(t *testing.T) {
	base := []string{"A=1", "K=old"}
	_, _ = Merge(base, map[string]string{"K": "new"})
	if !reflect.DeepEqual(base, []string{"A=1", "K=old"}) {
		t.Fatalf("Merge mutated its input: %v", base)
	}
}

func TestMergeIsDeterministic(t *testing.T) {
	secrets := map[string]string{"Z": "1", "A": "2", "M": "3"}
	first, _ := Merge(nil, secrets)
	for i := 0; i < 20; i++ {
		again, _ := Merge(nil, secrets)
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("Merge order is not stable: %v vs %v", first, again)
		}
	}
	if first[0] != "A=2" || first[2] != "Z=1" {
		t.Fatalf("expected sorted-name order, got %v", first)
	}
}

// A secret is named by the operator and ^[A-Z][A-Z0-9_]+$ admits PATH and GIT_DIR. A secret must never be
// able to redirect the worker's PATH/HOME or point its git at another repository — and the refusal must
// report the NAME so the operator can see why a credential did not arrive, never the value.
func TestMergeRefusesReservedNamesAndReportsOnlyNames(t *testing.T) {
	const sentinel = "SENTINEL-VALUE-MUST-NOT-LEAK"
	base := []string{"PATH=/usr/bin", "HOME=/home/x"}
	secrets := map[string]string{
		"PATH": sentinel, "HOME": sentinel, "GIT_DIR": sentinel, "GIT_WORK_TREE": sentinel,
		"ORCHICON_URL": sentinel, "LD_PRELOAD": sentinel, "XDG_DATA_HOME": sentinel,
		"DEV_PLANE_KEY": "ok",
	}
	env, skipped := Merge(base, secrets)

	joined := strings.Join(env, "\n")
	for _, bad := range []string{"PATH=" + sentinel, "HOME=" + sentinel, "GIT_DIR=", "GIT_WORK_TREE=", "ORCHICON_URL=", "LD_PRELOAD=", "XDG_DATA_HOME="} {
		if strings.Contains(joined, bad) {
			t.Errorf("reserved name was applied: %q in %v", bad, env)
		}
	}
	if !strings.Contains(joined, "DEV_PLANE_KEY=ok") {
		t.Errorf("an ordinary secret was not applied: %v", env)
	}
	if !strings.Contains(joined, "PATH=/usr/bin") || !strings.Contains(joined, "HOME=/home/x") {
		t.Errorf("the inherited PATH/HOME were lost: %v", env)
	}
	wantSkipped := []string{"GIT_DIR", "GIT_WORK_TREE", "HOME", "LD_PRELOAD", "ORCHICON_URL", "PATH", "XDG_DATA_HOME"}
	if !reflect.DeepEqual(skipped, wantSkipped) {
		t.Errorf("skipped = %v, want %v", skipped, wantSkipped)
	}
	if strings.Contains(strings.Join(skipped, ","), sentinel) {
		t.Errorf("a secret VALUE leaked into the skipped report")
	}
}

func TestMergeRejectsMalformedNamesAndValues(t *testing.T) {
	env, skipped := Merge(nil, map[string]string{"BAD=NAME": "v", "OK": "has\x00nul"})
	if len(env) != 0 {
		t.Fatalf("malformed entries must not reach the environment: %v", env)
	}
	if len(skipped) != 2 {
		t.Fatalf("both malformed entries must be reported: %v", skipped)
	}
}

func TestMergeWithNoSecretsReturnsBaseUntouched(t *testing.T) {
	base := []string{"A=1"}
	got, skipped := Merge(base, nil)
	if !reflect.DeepEqual(got, base) || skipped != nil {
		t.Fatalf("got %v / %v", got, skipped)
	}
}

func TestDigest(t *testing.T) {
	if Digest(nil) != "" || Digest(map[string]string{}) != "" {
		t.Fatal("an empty set must have the EMPTY digest, so 'no secrets' keys exactly as it did before secrets existed")
	}
	a := Digest(map[string]string{"K1": "v1", "K2": "v2"})
	if a == "" || a != Digest(map[string]string{"K2": "v2", "K1": "v1"}) {
		t.Fatal("the digest must be stable and independent of map order")
	}
	if a == Digest(map[string]string{"K1": "v1", "K2": "ROTATED"}) {
		t.Fatal("a rotated VALUE must change the digest (that is how a rotated secret reaches the next serve)")
	}
	if a == Digest(map[string]string{"K1": "v1"}) {
		t.Fatal("a different set of names must change the digest")
	}
	// name/value boundaries must not collide: {"AB":"C"} vs {"A":"BC"}
	if Digest(map[string]string{"AB": "C"}) == Digest(map[string]string{"A": "BC"}) {
		t.Fatal("name/value boundary collision")
	}
	if strings.Contains(a, "v1") {
		t.Fatal("the digest must not embed a value")
	}
}
