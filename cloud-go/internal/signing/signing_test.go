package signing_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/smart-print-kiosk/cloud/internal/signing"
)

// The golden fixture (testdata/golden.json) is a real envelope signed with
// the shared dev key by cmd/goldenvector. The SAME file is copied to
// edge-go/internal/contracts/testdata/golden.json, where the edge verifies
// it with its own implementation. Regenerate both together (see
// cmd/goldenvector) after an intentional algorithm change — never edit it.
func loadGolden(t *testing.T) signing.Envelope {
	t.Helper()
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatalf("read golden fixture: %v", err)
	}
	var env signing.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("parse golden fixture: %v", err)
	}
	return env
}

func devKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	privRaw, err := base64.StdEncoding.DecodeString(signing.DevPrivateKeyB64)
	if err != nil {
		t.Fatal(err)
	}
	pubRaw, err := base64.StdEncoding.DecodeString(signing.DevPublicKeyB64)
	if err != nil {
		t.Fatal(err)
	}
	return ed25519.PublicKey(pubRaw), ed25519.PrivateKey(privRaw)
}

func TestGoldenFixtureVerifies(t *testing.T) {
	env := loadGolden(t)
	pub, _ := devKey(t)
	if err := signing.Verify(&env, pub); err != nil {
		t.Fatalf("verify failed on golden fixture (algorithm drift vs the pinned fixture): %v", err)
	}
}

func TestGoldenSignatureIsReproducible(t *testing.T) {
	env := loadGolden(t)
	want := env.Sig
	_, priv := devKey(t)

	env.Sig = ""
	if err := signing.Sign(&env, priv); err != nil {
		t.Fatal(err)
	}
	if env.Sig != want {
		t.Fatalf("signing is not deterministic across the fixture:\n got %s\nwant %s", env.Sig, want)
	}
}

func TestVerifyRejectsTamperedBody(t *testing.T) {
	env := loadGolden(t)
	body := env.Body.(map[string]interface{})
	body["amount_paise"] = 999999 // raise the amount after signing

	pub, _ := devKey(t)
	if err := signing.Verify(&env, pub); err == nil {
		t.Fatal("verify accepted a tampered envelope")
	}
}

func TestVerifyRejectsWrongKey(t *testing.T) {
	env := loadGolden(t)
	otherPub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := signing.Verify(&env, otherPub); err == nil {
		t.Fatal("verify accepted an envelope signed by another key")
	}
}

func TestCanonicalJSONKeyOrder(t *testing.T) {
	data := map[string]interface{}{"z": 1, "a": 2, "m": 3}
	b, err := signing.CanonicalJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"a":2,"m":3,"z":1}` {
		t.Errorf("key order wrong: got %s", b)
	}
}

func TestRoundTripThroughJSONPreservesSignature(t *testing.T) {
	// Envelopes travel as JSON; signing must survive the round trip
	// (numbers become float64, times re-format). Mirrors the real path.
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	env := &signing.Envelope{
		V: 1, ID: "rt-1", Seq: 7,
		TS: now, Exp: now.Add(5 * time.Minute),
		Kiosk: "K001", Type: "payment.confirmed",
		Body: map[string]interface{}{"amount_paise": 500, "job_ref": "J-1"},
	}
	pub, priv := devKey(t)
	if err := signing.Sign(env, priv); err != nil {
		t.Fatal(err)
	}

	wire, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var decoded signing.Envelope
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := signing.Verify(&decoded, pub); err != nil {
		t.Fatalf("verify failed after JSON round trip: %v", err)
	}
}
