# Phase 7: Pilot & End-to-End Testing

**Status:** ✅ Complete  
**Risk Level:** Low  
**Estimated Duration:** 1 day  
**Goal:** Deploy a Fake Payment Provider to test the entire architecture (Cloud DB -> Outbox -> MQTT -> Edge -> State Machine -> Ledger) end-to-end without real money.

---

## What Was Built (Implementation Log)

| File | Description |
|---|---|
| [cloud-go/cmd/fake-provider/main.go](../cloud-go/cmd/fake-provider/main.go) | A Go HTTP server simulating the Razorpay API. It generates mock payloads and signs them with valid HMAC-SHA256 signatures. |
| [infra/test_e2e.sh](../infra/test_e2e.sh) | An automated Bash script that spins up Postgres, Mosquitto, Cloud Go, Edge Go, and fires a mock payment to verify the entire Transactional Outbox flow. |

---

## 7.1 End-to-End Architecture Validation

The E2E test validates our core architectural thesis:
1. **Webhook Idempotency:** The Fake Provider hits `POST /webhooks/razorpay` on the Cloud Go server.
2. **Transactional Outbox:** The Cloud server atomically writes the `payment_events` row and the `outbox_messages` row to PostgreSQL.
3. **MQTT Delivery:** The Go background worker polls the DB and publishes the message over TCP to Mosquitto.
4. **Edge Reception:** The Edge Go server receives the message and cryptographically verifies the `Ed25519` signature.
5. **State Transition:** The Edge State Machine transitions the job from `PENDING` to `PAID`.
6. **Ledger Immutability:** The Edge writes the event to the SQLite WAL hash-chain.

## 7.2 Reconciliation (Data Science)

While the live backend is 100% Go, we strongly recommend building an offline Python script (e.g., using `pandas`) to handle reconciliation. 
This script would run locally once a day to compare:
1. The Cloud PostgreSQL `payment_events` table.
2. The Edge SQLite `ledger_events` table.
3. The CSV settlement report downloaded from the Razorpay/Cashfree dashboard.

By keeping Python offline, we maintain our ultra-low 20MB memory footprint on the cloud server.

## 7.3 Pilot Deployment Readiness

The system is now fully implemented and hardened. 
To deploy this physically:
1. Burn Raspberry Pi OS Lite to an SD card.
2. Run `infra/pi/install.sh`.
3. Connect a printer via USB (IPP Driverless).
4. Connect an HDMI screen for the UI.
5. Launch the Docker stack on a free-tier Cloud VPS.
