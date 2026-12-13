// pairing_test.go — unit tests for the pairing helpers (Messaging epic, task 2). No DB.
package messaging

import (
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
)

// TestNewPairingCode asserts codes are always exactly 6 digits.
func TestNewPairingCode(t *testing.T) {
	for i := 0; i < 1000; i++ {
		code, err := newPairingCode()
		if err != nil {
			t.Fatalf("newPairingCode: %v", err)
		}
		if len(code) != 6 {
			t.Fatalf("code %q has length %d, want 6", code, len(code))
		}
		for _, c := range code {
			if c < '0' || c > '9' {
				t.Fatalf("code %q has non-digit %q", code, c)
			}
		}
	}
}

// TestHashPairingCodeSaltDependent asserts the same code under different salts hashes differently,
// and the result is stable for a fixed salt.
func TestHashPairingCodeSaltDependent(t *testing.T) {
	saltA, err := newSalt()
	if err != nil {
		t.Fatalf("newSalt: %v", err)
	}
	saltB, err := newSalt()
	if err != nil {
		t.Fatalf("newSalt: %v", err)
	}
	if len(saltA) != 32 || len(saltB) != 32 {
		t.Fatalf("salt lengths = %d/%d, want 32/32", len(saltA), len(saltB))
	}
	if saltA == saltB {
		t.Fatal("two salts must differ")
	}
	hA := hashPairingCode(saltA, "123456")
	hB := hashPairingCode(saltB, "123456")
	if hA == hB {
		t.Fatal("the same code under different salts must hash differently")
	}
	if hA != hashPairingCode(saltA, "123456") {
		t.Fatal("hashing must be stable for a fixed salt")
	}
}

// TestPairingCodeMatches pins the verification rules: exact 6-digit codes verify against their
// row; 5- and 7-digit codes, and wrong codes, never match.
func TestPairingCodeMatches(t *testing.T) {
	salt, err := newSalt()
	if err != nil {
		t.Fatalf("newSalt: %v", err)
	}
	row := db.MessagingPairingCodeRow{
		CodeSalt: salt,
		CodeHash: hashPairingCode(salt, "424242"),
	}
	if !pairingCodeMatches(row, "424242") {
		t.Fatal("the correct code must match")
	}
	if pairingCodeMatches(row, "42424") {
		t.Fatal("a 5-digit code must not match")
	}
	if pairingCodeMatches(row, "4242424") {
		t.Fatal("a 7-digit code must not match")
	}
	if pairingCodeMatches(row, "424243") {
		t.Fatal("a wrong code must not match")
	}
	if pairingCodeMatches(row, "") {
		t.Fatal("an empty code must not match")
	}
	if pairingCodeMatches(row, "abc123") {
		t.Fatal("a non-numeric 6-char code must not match")
	}
}

// TestIsSixDigits pins the shape check the handler applies before matching.
func TestIsSixDigits(t *testing.T) {
	for _, s := range []string{"000000", "999999", "123456"} {
		if !isSixDigits(s) {
			t.Errorf("isSixDigits(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "12345", "1234567", "12345a", " 12345"} {
		if isSixDigits(s) {
			t.Errorf("isSixDigits(%q) = true, want false", s)
		}
	}
	_ = strings.TrimSpace // keep strings imported for future helpers
}
