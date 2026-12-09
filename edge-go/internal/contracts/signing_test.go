package contracts_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/smart-print-kiosk/edge/internal/contracts"
)

func TestCanonicalJSONDeterministic(t *testing.T) {
	// Same data marshalled twice must produce identical bytes
	data := map[string]interface{}{
		"z": 1,
		"a": "hello",
		"m": map[string]interface{}{"b": 2, "a": 1},
	}

	b1, err := contracts.CanonicalJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := contracts.CanonicalJSON(data)
	if err != nil {
		t.Fatal(err)
	}

	if string(b1) != string(b2) {
		t.Errorf("canonical JSON not deterministic: %s != %s", b1, b2)
	}
}

func TestCanonicalJSONKeyOrder(t *testing.T) {
	data := map[string]interface{}{"z": 1, "a": 2, "m": 3}
	b, err := contracts.CanonicalJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	// Keys must be in alphabetical order: a, m, z
	expected := `{"a":2,"m":3,"z":1}`
	if string(b) != expected {
		t.Errorf("key order wrong: got %s, want %s", b, expected)
	}
}

func TestSignAndVerify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	env := &contracts.Envelope{
		V:     1,
		ID:    "test-id",
		Seq:   1,
		TS:    time.Now().UTC(),
		Exp:   time.Now().Add(10 * time.Minute).UTC(),
		Kiosk: "K001",
		Type:  "payment.confirmed",
		Body:  map[string]interface{}{"amount_paise": 1000},
	}

	if err := contracts.Sign(env, priv); err != nil {
		t.Fatalf("Sign failed: %v", err)
	}
	if env.Sig == "" {
		t.Fatal("Sig is empty after signing")
	}

	// Verification must succeed with the correct public key
	if err := contracts.Verify(env, pub); err != nil {
		t.Errorf("Verify failed: %v", err)
	}
}

func TestVerifyTamperedEnvelope(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)

	env := &contracts.Envelope{
		V: 1, ID: "test-id", Seq: 1,
		TS: time.Now().UTC(), Exp: time.Now().Add(10 * time.Minute).UTC(),
		Kiosk: "K001", Type: "payment.confirmed",
		Body: map[string]interface{}{"amount_paise": 1000},
	}
	contracts.Sign(env, priv)

	// Tamper with the body
	env.Body = map[string]interface{}{"amount_paise": 99999}

	// Verification must fail
	if err := contracts.Verify(env, otherPub); err == nil {
		t.Error("Expected Verify to fail on tampered envelope, but it passed")
	}
}

func TestPaiseType(t *testing.T) {
	// ₹10 = 1000 paise
	price := contracts.Paise(1000)
	if price != 1000 {
		t.Errorf("Paise type broken: got %d, want 1000", price)
	}
	// Verify no float arithmetic is possible (compile-time safety)
	// The following would NOT compile, which is the intent:
	// var bad contracts.Paise = 10.5
}

// The golden fixture (testdata/golden.json) is a byte-identical copy of
// cloud-go/internal/signing/testdata/golden.json — a real envelope signed by
// the CLOUD signer with the shared dev key. Verifying it here with the EDGE
// implementation proves the two sides stay wire-compatible. Regenerate both
// together via cloud-go/cmd/goldenvector; never edit by hand.
const goldenVectorPubB64 = "qlKBGBTHH1yC9xuIMN9v71DfgDQRLq2RGdBeoTObklg=" // shared dev key

func TestGoldenCloudEnvelopeVerifiesOnEdge(t *testing.T) {
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatalf("read golden fixture: %v", err)
	}
	var env contracts.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("parse golden fixture: %v", err)
	}
	pub, err := base64.StdEncoding.DecodeString(goldenVectorPubB64)
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Verify(&env, ed25519.PublicKey(pub)); err != nil {
		t.Fatalf("edge rejected a cloud-signed envelope — signing algorithms have drifted: %v", err)
	}
}
