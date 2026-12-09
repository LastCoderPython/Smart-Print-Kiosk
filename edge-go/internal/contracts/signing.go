package contracts

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
)

// CanonicalJSON produces a deterministic JSON encoding with sorted keys and no
// extra whitespace. This is the canonical form used for Ed25519 signatures.
// Both the Go edge and the Python cloud MUST use the same algorithm.
func CanonicalJSON(v interface{}) ([]byte, error) {
	// First marshal normally to get the key-value pairs
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("canonical JSON marshal: %w", err)
	}

	// Unmarshal into a map to allow key sorting
	var m interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("canonical JSON unmarshal: %w", err)
	}

	return marshalSorted(m)
}

// marshalSorted recursively marshals an interface{} with sorted object keys.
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

// Sign produces an Ed25519 signature over the canonical JSON of the envelope,
// excluding the "sig" field. Sets the Sig field on the envelope.
func Sign(env *Envelope, privateKey ed25519.PrivateKey) error {
	// Create a copy without the sig field for signing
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

// Verify verifies the Ed25519 signature on an envelope.
// Returns an error if the signature is invalid or the envelope is malformed.
func Verify(env *Envelope, publicKey ed25519.PublicKey) error {
	sigBytes, err := base64.StdEncoding.DecodeString(env.Sig)
	if err != nil {
		return fmt.Errorf("%w: base64 decode failed: %v", ErrSignatureInvalid, err)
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
		return fmt.Errorf("%w: signature does not match", ErrSignatureInvalid)
	}
	return nil
}

// errSigningError wraps ErrorCode for use as a Go error.
type errSigningError struct {
	code ErrorCode
	msg  string
}

func (e *errSigningError) Error() string { return fmt.Sprintf("%s: %s", e.code, e.msg) }

var ErrSignatureInvalid = &errSigningError{code: ErrSigInvalid, msg: "signature invalid"}
