# Smart Print Kiosk

Offline-first campus print kiosk. Go edge device (Raspberry Pi) + Go cloud backend + Xender-style captive portal UX.

## Architecture (v4)

- **Edge (Raspberry Pi):** Go binary — captive portal, document pipeline, IPP printing, SQLite ledger, MQTT sync
- **Cloud:** Go — Razorpay payment webhooks, transactional outbox, MQTT delivery to kiosks
- **UI:** React/Vite — kiosk touchscreen UI + phone upload UI (served via captive portal)

Every cloud→kiosk payment confirmation is Ed25519-signed, expiry-bounded, and replay-protected. Money is integer paise everywhere. The edge releases a print job only after cryptographic payment verification.

## Docs

- Phase-by-phase documentation: [`docs/`](./docs/README.md)
- **Active work plan:** [`docs/remediation-plan.md`](./docs/remediation-plan.md) (Waves 0–5, decisions log)

## Quick Start (Local Dev)

Prerequisites: Docker Desktop (running), Go ≥ 1.24. No Raspberry Pi needed.

```bash
# 1. Copy env template
cp .env.example .env

# 2. Start infrastructure (Postgres + Mosquitto)
docker compose -f infra/docker-compose.yml up -d postgres mosquitto
#    First time — generate the mosquitto password file (bash): infra/mosquitto/gen-passwd.sh
#    On Windows hosts, run the docker one-liner in infra/docker-compose.yml's comment instead

# 3. Cloud backend + fake payment provider (two terminals, from cloud-go/)
go run ./cmd/server          # :8000  (Razorpay-style webhooks, outbox → MQTT)
go run ./cmd/fake-provider   # :8002  (signed test webhooks on demand)

# 4. Edge kiosk — Linux/macOS (from edge-go/)
go run ./cmd/kiosk --mode=simulator

#    ...or on Windows without a 64-bit gcc (ledger needs cgo → run it in Docker):
docker build -t kiosk-edge:dev edge-go
docker run -d --name kiosk-edge --network infra_default -e MQTT_URL=tcp://mosquitto:1883 -p 8081:8081 kiosk-edge:dev --mode=simulator

# 5. Drive the flow
curl -F "file=@test.pdf" -F "mac_address=AA:BB:CC:DD:EE:FF" http://localhost:8081/session/file
curl -X POST http://localhost:8002/simulate/payment -H "Content-Type: application/json" \
  -d '{"target_url":"http://localhost:8000/webhooks/razorpay","kiosk_id":"K001","job_id":"J-DEV-001","amount_paise":1000}'
curl http://localhost:8081/api/state   # → "J-DEV-001":"PAID"

# 6. Tests
cd edge-go && go test ./...
cd cloud-go && go test ./...
```

Dev note: with no keys configured and `ENV=dev`, both sides fall back to a shared development signing key (loud warning in logs). Production refuses to start without real keys. Generate a real pair: `cd cloud-go && go run ./cmd/keygen`.

## Repository Layout

```
smart-print-kiosk/
├── edge-go/           # Go code (Raspberry Pi) — API, ledger, state machine, pipeline, MQTT
├── cloud-go/          # Go cloud backend — webhooks, Postgres outbox, signing, keygen, fake provider
├── ui-react/          # React/Vite frontends (kiosk-ui, phone-ui)
├── contracts/         # Shared JSON schemas & enums (source of truth)
├── infra/             # Docker Compose, Mosquitto config, Pi provisioning, e2e script
├── docs/              # Phase documentation + active remediation plan
└── .opencode/skills/  # verify-kiosk (E2E driver), formal-verify-kiosk (state machine proofs)
```
