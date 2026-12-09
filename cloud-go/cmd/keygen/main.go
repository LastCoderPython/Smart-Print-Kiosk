// keygen prints a fresh Ed25519 keypair for signing cloud→kiosk envelopes.
//
// Copy the lines into .env:
//
//	SIGNING_PRIVATE_KEY  → cloud backend (cloud-go)
//	CLOUD_PUBLIC_KEY     → kiosk edge (edge-go)
//
// Dev note: when neither variable is set and ENV=dev, both sides fall back to
// a shared development keypair compiled into the binaries. Production startup
// fails loudly if real keys are missing.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

func main() {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	fmt.Println("SIGNING_PRIVATE_KEY=" + base64.StdEncoding.EncodeToString(priv))
	fmt.Println("CLOUD_PUBLIC_KEY=" + base64.StdEncoding.EncodeToString(pub))
}
