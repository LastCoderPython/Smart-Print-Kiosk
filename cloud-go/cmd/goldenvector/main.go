// goldenvector regenerates the golden envelope fixture consumed by BOTH
// cloud-go/internal/signing and edge-go/internal/contracts test suites.
//
// The fixture is a real envelope signed with the shared dev key. Regenerate
// after an INTENTIONAL change to the envelope format or signing algorithm:
//
//	go run ./cmd/goldenvector -o internal/signing/testdata/golden.json
//	Copy-Item internal/signing/testdata/golden.json ..\edge-go\internal\contracts\testdata\golden.json
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/smart-print-kiosk/cloud/internal/signing"
)

func main() {
	out := flag.String("o", "", "output path for the golden JSON fixture")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "usage: goldenvector -o <path>")
		os.Exit(1)
	}

	priv := mustKey(signing.DevPrivateKeyB64)
	ts := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	exp := time.Date(2026, 11, 22, 0, 5, 0, 0, time.UTC)

	env := &signing.Envelope{
		V:     1,
		ID:    "vec-payment-1",
		Seq:   42,
		TS:    ts,
		Exp:   exp,
		Kiosk: "K001",
		Type:  "payment.confirmed",
		Body: map[string]interface{}{
			"amount_paise": 1000,
			"job_ref":      "J-20261122-K001-001",
			"payment_ref":  "pay_vec_1",
			"provider":     "razorpay",
		},
	}
	if err := signing.Sign(env, priv); err != nil {
		panic(err)
	}

	wire, err := json.Marshal(env)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(*out, wire, 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("wrote %s (%d bytes)\n", *out, len(wire))
}

func mustKey(b64 string) ed25519.PrivateKey {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		panic("DevPrivateKeyB64 is not a valid " + fmt.Sprint(ed25519.PrivateKeySize) + "-byte Ed25519 private key")
	}
	return ed25519.PrivateKey(raw)
}
