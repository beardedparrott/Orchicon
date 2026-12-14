// buttonsig.go — the HMAC-signed chat button payload (Messaging epic, task 5; tasks 6/7/8/11
// reuse it).
//
// A button's payload is opaque to the platform and round-trips through the client, so it MUST
// carry its own proof of origin: `v1.<b64url(json)>.<b64url(HMAC-SHA256)>`, the MAC computed over
// the exact "v1.<payload>" prefix with a key derived from the server's secrets KEK. The link id
// is INSIDE the payload, so it is bound by the MAC: a button minted for one DM is rejected on
// another.
package messaging

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// buttonSigningLabel is the domain-separation label for the KEK→key derivation. Changing it
// invalidates every outstanding button (fail-safe, never unsigned).
const buttonSigningLabel = "orchicon/messaging/button-signing/v1"

// ButtonActionAsk is the action of a task 5 ask card button. Tasks 6 (fullsend) and 7 (alert)
// define their own actions and reuse Sign/Verify.
const ButtonActionAsk = "ask"

// ButtonActionCommand is a slash-command button (task 6): Extra carries a canonical command line
// ("mode iteration", "model use <ref>", ...) re-dispatched through the same handler as typed text.
const ButtonActionCommand = "cmd"

// ButtonActionFullsendConfirm confirms a /fullsend on (task 6). ConvID is the conversation, Extra
// the issue time in unix seconds. NOT typeable as text.
const ButtonActionFullsendConfirm = "fullsend_confirm"

// ButtonActionAlert rides a proactive-alert message's buttons (task 7). Extra carries
// "<verb>:<id>" (verbs: followup, open, diagnose, retry, ideas, promote, approval) and is routed
// to the AlertActionHandler the bridge carries (SetAlertActions); it never re-dispatches as text.
const ButtonActionAlert = "alert"

// ButtonPayload is the signed content of a chat button. Option is 1-based (0 = none) so
// omitempty never hides "option 0"; Choice carries an apiv1.PermissionChoice (question answers
// leave it at UNSPECIFIED=0).
type ButtonPayload struct {
	V      int    `json:"v"`
	Action string `json:"a"`
	LinkID string `json:"l"`
	ConvID string `json:"c,omitempty"`
	AskID  string `json:"k,omitempty"`
	Choice int32  `json:"ch,omitempty"`
	Option int    `json:"o,omitempty"`
	Extra  string `json:"x,omitempty"`
}

// ErrBadButtonSignature is the (deliberately generic) rejection for a payload that fails
// verification: a forged, tampered or foreign-key payload.
var ErrBadButtonSignature = errors.New("messaging: button payload signature invalid")

// ButtonSigner signs and verifies button payloads with one key.
type ButtonSigner struct{ key []byte }

// NewButtonSigner builds a signer. An empty key is a programming error (DeriveButtonKey never
// returns one): it would sign nothing verifiable.
func NewButtonSigner(key []byte) *ButtonSigner {
	if len(key) == 0 {
		panic("messaging: NewButtonSigner with an empty key")
	}
	k := make([]byte, len(key))
	copy(k, key)
	return &ButtonSigner{key: k}
}

// DeriveButtonKey derives the button-signing key from the secrets KEK: HMAC-SHA256(kek, label),
// deterministic so buttons survive restarts. An empty KEK yields 32 random per-process bytes and
// ephemeral=true (callers must Warn: buttons posted before a restart will be rejected — the
// fail-safe direction, never unsigned).
func DeriveButtonKey(kek []byte) (key []byte, ephemeral bool) {
	if len(kek) == 0 {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			panic("messaging: button key generation failed: " + err.Error())
		}
		return buf, true
	}
	m := hmac.New(sha256.New, kek)
	m.Write([]byte(buttonSigningLabel))
	return m.Sum(nil), false
}

// Sign serialises and MACs the payload. It errors when the wire form exceeds the platform's
// per-button payload cap — better a loud build-time failure than a platform-side rejection at
// send time.
func (s *ButtonSigner) Sign(p ButtonPayload) ([]byte, error) {
	p.V = 1
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("messaging: marshal button payload: %w", err)
	}
	body := "v1." + base64.RawURLEncoding.EncodeToString(raw)
	wire := []byte(body + "." + base64.RawURLEncoding.EncodeToString(s.mac(body)))
	if len(wire) > channels.MaxButtonPayload {
		return nil, fmt.Errorf("messaging: signed button payload %d bytes exceeds the %d-byte cap",
			len(wire), channels.MaxButtonPayload)
	}
	return wire, nil
}

// Verify checks the MAC (constant time), then decodes and version-checks the payload. Every
// failure is the same generic error: the caller cannot learn anything useful from the reason, and
// an attacker probing forges gets nothing to tune against.
func (s *ButtonSigner) Verify(raw []byte) (ButtonPayload, error) {
	var p ButtonPayload
	dot1 := indexByte(raw, '.')
	if dot1 <= 0 || dot1 >= len(raw)-1 {
		return p, ErrBadButtonSignature
	}
	if string(raw[:dot1]) != "v1" {
		return p, ErrBadButtonSignature
	}
	body := string(raw[:dot1+1]) + string(raw[dot1+1:])[:0] // unused, keep shape clear
	_ = body
	// Split "v1.<payload>.<sig>" into exactly three parts.
	parts := splitExactly(raw, '.', 3)
	if len(parts) != 3 {
		return p, ErrBadButtonSignature
	}
	bodyStr := string(parts[0]) + "." + string(parts[1])
	sig, err := base64.RawURLEncoding.DecodeString(string(parts[2]))
	if err != nil {
		return p, ErrBadButtonSignature
	}
	if !hmac.Equal(sig, s.mac(bodyStr)) {
		return p, ErrBadButtonSignature
	}
	payload, err := base64.RawURLEncoding.DecodeString(string(parts[1]))
	if err != nil {
		return p, ErrBadButtonSignature
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return p, ErrBadButtonSignature
	}
	if p.V != 1 {
		return p, ErrBadButtonSignature
	}
	return p, nil
}

func (s *ButtonSigner) mac(body string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(body))
	return m.Sum(nil)
}

// indexByte is bytes.IndexByte by hand (avoids the import for one call).
func indexByte(s []byte, b byte) int {
	for i := range s {
		if s[i] == b {
			return i
		}
	}
	return -1
}

// splitExactly splits s on sep into at most n parts.
func splitExactly(s []byte, sep byte, n int) [][]byte {
	var out [][]byte
	for {
		i := indexByte(s, sep)
		if i < 0 {
			return append(out, s)
		}
		out = append(out, s[:i])
		s = s[i+1:]
		if len(out) == n {
			break
		}
	}
	return append(out, s)
}
