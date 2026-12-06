package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeSecretResolver struct {
	vals  map[string]string
	err   error
	calls int
	gotID []string
}

func (f *fakeSecretResolver) DecryptForInjection(_ context.Context, _ string, ids []string) (map[string]string, error) {
	f.calls++
	f.gotID = ids
	return f.vals, f.err
}

// An item that attached nothing must not touch the secrets store at all — no resolver call, no error,
// and in particular no failure on a plane whose secrets store is disabled.
func TestResolveAttachedSecretsNoneAttachedIsANoop(t *testing.T) {
	fr := &fakeSecretResolver{}
	r := &TaskReconciler{secretResolver: fr}
	got, err := r.resolveAttachedSecrets(context.Background(), "t1", nil)
	if err != nil || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
	if fr.calls != 0 {
		t.Fatalf("the resolver was called for an item with no secrets")
	}
	bare := &TaskReconciler{} // no resolver wired, no KEK
	if got, err := bare.resolveAttachedSecrets(context.Background(), "t1", nil); err != nil || got != nil {
		t.Fatalf("an item with no secrets must dispatch on a plane with no secrets store: %v %v", got, err)
	}
}

func TestResolveAttachedSecretsReturnsDecryptedValues(t *testing.T) {
	fr := &fakeSecretResolver{vals: map[string]string{"DEV_PLANE_KEY": "v"}}
	r := &TaskReconciler{secretResolver: fr}
	got, err := r.resolveAttachedSecrets(context.Background(), "t1", []string{"id-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got["DEV_PLANE_KEY"] != "v" || len(fr.gotID) != 1 || fr.gotID[0] != "id-1" {
		t.Fatalf("got %v (ids %v)", got, fr.gotID)
	}
}

// THE INCIDENT THIS EXISTS FOR: a worker that silently starts without the credential it was promised
// fails later with no obvious cause. Every way of not being able to supply it must be an ERROR.
func TestResolveAttachedSecretsFailsLoudWhenItCannotSupplyThem(t *testing.T) {
	t.Run("no resolver wired", func(t *testing.T) {
		r := &TaskReconciler{}
		if _, err := r.resolveAttachedSecrets(context.Background(), "t1", []string{"id-1"}); err == nil {
			t.Fatal("an item that attaches a secret must fail when the plane cannot resolve secrets")
		}
	})
	t.Run("resolver error", func(t *testing.T) {
		r := &TaskReconciler{secretResolver: &fakeSecretResolver{err: errors.New("one or more secrets not found")}}
		_, err := r.resolveAttachedSecrets(context.Background(), "t1", []string{"id-1"})
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("the cause must be surfaced, got %v", err)
		}
	})
}

// The manifest is marshalled into logs and resume seeds in places; a plaintext credential must never ride
// along. The json:"-" tag is the guard, so pin it.
func TestManifestNeverSerialisesSecrets(t *testing.T) {
	const sentinel = "SENTINEL-SECRET-VALUE"
	m := ExecutionManifest{ExecutionID: "e1", Secrets: map[string]string{"DEV_PLANE_KEY": sentinel}}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), sentinel) || strings.Contains(string(b), "DEV_PLANE_KEY") {
		t.Fatalf("ExecutionManifest serialised its Secrets: %s", b)
	}
	o := ContinueSessionOpts{ExecutionID: "e1", Secrets: map[string]string{"DEV_PLANE_KEY": sentinel}}
	b, err = json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), sentinel) || strings.Contains(string(b), "DEV_PLANE_KEY") {
		t.Fatalf("ContinueSessionOpts serialised its Secrets: %s", b)
	}
}
