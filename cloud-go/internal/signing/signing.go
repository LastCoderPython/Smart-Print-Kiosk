// Package signing produces and verifies the Ed25519-signed envelopes the
// cloud sends to kiosks over MQTT.
//
// The canonical-JSON algorithm and the signed field set MUST stay
// byte-identical to edge-go/internal/contracts (the kiosk's verifier).
// signing_test.go locks both sides together with a golden vector generated
// by the edge implementation — if that test fails, the two have drifted.
package signing

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"time"
)

// Shared development keypair (cloud-go/cmd/keygen output). Used only when
// ENV=dev and SIGNING_PRIVATE_KEY is unset; the kiosk edge has the matching
// public half. Production startup fails without a real key.
const (
	DevPrivateKeyB64 = "ljpNdK7GFQD5xE13JEtNYwPTisWD5cxMt2mKHt9E1z6qUoEYFMcfXIL3G4gw32/vUN+ANBEurZEZ0F6hM5uSWA=="
	DevPublicKeyB64  = "qlKBGBTHH1yC9xuIMN9v71DfgDQRLq2RGdBeoTObklg="
)

// Envelope is the signed wrapper for all cloud→kiosk messages.
// JSON tags MUST match edge-go contracts.Envelope exactly.
type Envelope struct {
	V     int         `json:"v"`
	ID    string      `json:"id"`
	Seq   int64       `json:"seq"`
	TS    time.Time   `json:"ts"`
	Exp   time.Time   `json:"exp"`
	Kiosk string      `json:"kiosk"`
	Type  string      `json:"type"`
	Body  interface{} `json:"body"`
	Sig   string      `json:"sig"`
}

// CanonicalJSON produces a deterministic JSON encoding with sorted keys and
// no extra whitespace. This is the canonical form used for Ed25519
// signatures. MUST match edge-go/internal/contracts.CanonicalJSON.
func CanonicalJSON(v interface{}) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("canonical JSON marshal: %w", err)
	}

	var m interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("canonical JSON unmarshal: %w", err)
	}

	return marshalSorted(m)
}

func marshalSorted(v interface{}) ([]byte, error) {
	switch val := v.(type) {
	case map[string]interface{}:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		buf := []byte{'{'}
		for i, k := range keys {
			keyBytes, _ := json.Marshal(k)
			valBytes, err := marshalSorted(val[k])
			if err != nil {
				return nil, err
			}
			if i > 0 {
				buf = append(buf, ',')
			}
			buf = append(buf, keyBytes...)
			buf = append(buf, ':')
			buf = append(buf, valBytes...)
		}
		buf = append(buf, '}')
		return buf, nil

	case []interface{}:
		buf := []byte{'['}
		for i, item := range val {
			if i > 0 {
				buf = append(buf, ',')
			}
			itemBytes, err := marshalSorted(item)
			if err != nil {
				return nil, err
			}
			buf = append(buf, itemBytes...)
		}
		buf = append(buf, ']')
		return buf, nil

	default:
		return json.Marshal(v)
	}
}

// Sign produces an Ed25519 signature over the canonical JSON of the envelope
// (all fields except sig) and sets env.Sig.
func Sign(env *Envelope, privateKey ed25519.PrivateKey) error {
	toSign := map[string]interface{}{
		"v":     env.V,
		"id":    env.ID,
		"seq":   env.Seq,
		"ts":    env.TS,
		"exp":   env.Exp,
		"kiosk": env.Kiosk,
		"type":  env.Type,
		"body":  env.Body,
	}

	canonical, err := CanonicalJSON(toSign)
	if err != nil {
		return fmt.Errorf("sign: %w", err)
	}

	sig := ed25519.Sign(privateKey, canonical)
	env.Sig = base64.StdEncoding.EncodeToString(sig)
	return nil
}

// Verify checks the Ed25519 signature on an envelope.
func Verify(env *Envelope, publicKey ed25519.PublicKey) error {
	sigBytes, err := base64.StdEncoding.DecodeString(env.Sig)
	if err != nil {
		return fmt.Errorf("verify: base64 decode failed: %w", err)
	}

	toVerify := map[string]interface{}{
		"v":     env.V,
		"id":    env.ID,
		"seq":   env.Seq,
		"ts":    env.TS,
		"exp":   env.Exp,
		"kiosk": env.Kiosk,
		"type":  env.Type,
		"body":  env.Body,
	}

	canonical, err := CanonicalJSON(toVerify)
	if err != nil {
		return fmt.Errorf("verify: canonical JSON: %w", err)
	}

	if !ed25519.Verify(publicKey, canonical, sigBytes) {
		return fmt.Errorf("verify: signature does not match")
	}
	return nil
}

// LoadPrivateKey returns the Ed25519 private key for signing envelopes.
//
// Order of precedence:
//  1. SIGNING_PRIVATE_KEY env (base64, 64-byte Ed25519 private key — output
//     of cloud-go/cmd/keygen)
//  2. ENV=dev only: the shared development keypair (loud warning)
//  3. ENV=production|staging with no key: startup error
func LoadPrivateKey(env string) (ed25519.PrivateKey, error) {
	if b64 := os.Getenv("SIGNING_PRIVATE_KEY"); b64 != "" {
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(raw) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("SIGNING_PRIVATE_KEY must be a base64 %d-byte Ed25519 private key (run cmd/keygen)", ed25519.PrivateKeySize)
		}
		return ed25519.PrivateKey(raw), nil
	}

	if env == "production" || env == "staging" {
		return nil, fmt.Errorf("SIGNING_PRIVATE_KEY is required when ENV=%s", env)
	}

	slog.Warn("SIGNING_PRIVATE_KEY unset — using the shared DEV signing key. Never do this in production.")
	raw, err := base64.StdEncoding.DecodeString(DevPrivateKeyB64)
	if err != nil {
		return nil, fmt.Errorf("decode dev key: %w", err)
	}
	return ed25519.PrivateKey(raw), nil
}
