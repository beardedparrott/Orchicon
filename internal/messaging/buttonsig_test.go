// buttonsig_test.go — the signed button payload's contract (Messaging epic, task 5).
package messaging

import (
	"bytes"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/channels"
)

func TestButtonSignRoundTrip(t *testing.T) {
	s := NewButtonSigner([]byte("test-button-key-0123456789abcdef"))
	p := ButtonPayload{Action: ButtonActionAsk, LinkID: "lnk_1", ConvID: "conv_1", AskID: "ask_1",
		Choice: 2, Option: 3}
	raw, err := s.Sign(p)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	got, err := s.Verify(raw)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	want := p
	want.V = 1
	if got != want {
		t.Fatalf("Verify = %+v, want %+v", got, want)
	}
}

func TestButtonSignRejectsTampering(t *testing.T) {
	s := NewButtonSigner([]byte("test-button-key-0123456789abcdef"))
	other := NewButtonSigner([]byte("a-different-key-0123456789abcdef"))
	raw, err := s.Sign(ButtonPayload{Action: ButtonActionAsk, LinkID: "lnk_1", AskID: "ask_1", Choice: 1})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	// One byte of the payload flipped.
	tampered := append([]byte(nil), raw...)
	for i := range tampered {
		if tampered[i] == '.' {
			tampered[i+1] ^= 0x01
			break
		}
	}
	if _, err := s.Verify(tampered); err != ErrBadButtonSignature {
		t.Fatalf("tampered payload: err = %v, want ErrBadButtonSignature", err)
	}
	// A payload signed with another key.
	foreign, err := other.Sign(ButtonPayload{Action: ButtonActionAsk, LinkID: "lnk_1", AskID: "ask_1"})
	if err != nil {
		t.Fatalf("Sign other: %v", err)
	}
	if _, err := s.Verify(foreign); err != ErrBadButtonSignature {
		t.Fatalf("foreign key: err = %v, want ErrBadButtonSignature", err)
	}
	// Garbage, truncation, wrong version prefix, missing signature.
	for _, bad := range [][]byte{nil, []byte("garbage"), []byte("v2.x.y"), []byte("v1.abc"), []byte("v1.abc. def"), []byte("x1.abc.def")} {
		if _, err := s.Verify(bad); err != ErrBadButtonSignature {
			t.Fatalf("bad input %q: err = %v, want ErrBadButtonSignature", bad, err)
		}
	}
	// A valid wire form whose signature segment is dropped.
	if _, err := s.Verify(append([]byte(nil), raw[:bytes.LastIndexByte(raw, '.'):len(raw)]...)); err != ErrBadButtonSignature {
		t.Fatalf("payload-only: want error")
	}
}

func TestButtonSignPayloadCap(t *testing.T) {
	s := NewButtonSigner([]byte("test-button-key-0123456789abcdef"))
	huge := strings.Repeat("x", channels.MaxButtonPayload)
	if _, err := s.Sign(ButtonPayload{Action: "fullsend", LinkID: "lnk_1", Extra: huge}); err == nil {
		t.Fatal("Sign of an oversized payload returned nil, want the cap error")
	}
}

func TestDeriveButtonKey(t *testing.T) {
	kek := []byte("a-32-byte-kek-for-button-keys")
	k1, eph1 := DeriveButtonKey(kek)
	k2, eph2 := DeriveButtonKey(kek)
	if eph1 || eph2 {
		t.Fatal("a non-empty KEK must not be ephemeral")
	}
	if !bytes.Equal(k1, k2) || len(k1) != 32 {
		t.Fatalf("derivation not deterministic/32 bytes: %d/%d", len(k1), len(k2))
	}
	k3, _ := DeriveButtonKey([]byte("a-different-kek-for-button-keys!"))
	if bytes.Equal(k1, k3) {
		t.Fatal("different KEKs derived the same key")
	}
	k4, eph4 := DeriveButtonKey(nil)
	if !eph4 || len(k4) != 32 {
		t.Fatalf("empty KEK: ephemeral=%v len=%d, want true/32", eph4, len(k4))
	}
	k5, _ := DeriveButtonKey(nil)
	if bytes.Equal(k4, k5) {
		t.Fatal("ephemeral keys collided across calls")
	}
	// A key derived from one KEK verifies what the other's signer signs, and nothing else.
	a, err := NewButtonSigner(k1).Sign(ButtonPayload{Action: ButtonActionAsk, LinkID: "l"})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if _, err := NewButtonSigner(k3).Verify(a); err != ErrBadButtonSignature {
		t.Fatalf("cross-KEK verify: want ErrBadButtonSignature, got %v", err)
	}
}
