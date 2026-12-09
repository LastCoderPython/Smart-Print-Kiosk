# Phase 1: Foundation & Walking Skeleton

**Status:** ✅ Complete  
**Risk Level:** Low  
**Estimated Duration:** 3–4 days  
**Goal:** Establish the monorepo, local developer environment, contracts, and a CI pipeline so every subsequent phase has a solid launchpad.

---

## What Was Built (Implementation Log)

| File | Description |
|---|---|
| [README.md](../README.md) | Root monorepo README with quick-start instructions |
| [.env.example](../.env.example) | All environment variables with safe defaults |
| [.gitignore](../.gitignore) | Repo-wide gitignore |
| [contracts/enums.json](../contracts/enums.json) | All shared enums (JobState, LedgerEventType, ErrorCode, etc.) |
| [contracts/envelope.schema.json](../contracts/envelope.schema.json) | JSON Schema for the signed MQTT envelope |
| [contracts/payment_event.schema.json](../contracts/payment_event.schema.json) | JSON Schema for normalized payment events |
| [edge-go/go.mod](../edge-go/go.mod) | Go module with pinned dependencies |
| [edge-go/cmd/kiosk/main.go](../edge-go/cmd/kiosk/main.go) | Edge entry point with startup guard and structured logging |
| [edge-go/internal/config/config.go](../edge-go/internal/config/config.go) | Config loader from env vars |
| [edge-go/internal/contracts/types.go](../edge-go/internal/contracts/types.go) | Go types: Paise, JobState, LedgerEventType, Envelope, ErrorCode |
| [edge-go/internal/contracts/signing.go](../edge-go/internal/contracts/signing.go) | Canonical JSON + Ed25519 Sign/Verify |
| [edge-go/internal/contracts/signing_test.go](../edge-go/internal/contracts/signing_test.go) | Tests: determinism, key order, sign/verify, tamper detection |
| [infra/docker-compose.yml](../infra/docker-compose.yml) | Local stack: Postgres, Mosquitto, Cloud API, Outbox Worker, Fake Provider |
| [infra/mosquitto/mosquitto.conf](../infra/mosquitto/mosquitto.conf) | Mosquitto broker config |
| [infra/mosquitto/acl.conf](../infra/mosquitto/acl.conf) | Per-kiosk MQTT topic ACLs |
| [cloud-python/pyproject.toml](../cloud-python/pyproject.toml) | Python dependencies, ruff, mypy, pytest config |
| [cloud-python/app/main.py](../cloud-python/app/main.py) | FastAPI app with startup guard |
| [cloud-python/app/db/models.py](../cloud-python/app/db/models.py) | SQLAlchemy models: PaymentIntent, PaymentEvent, OutboxMessage |
| [cloud-python/app/db/session.py](../cloud-python/app/db/session.py) | Database session factory |
| [cloud-python/tests/test_phase1_foundation.py](../cloud-python/tests/test_phase1_foundation.py) | Phase 1 acceptance tests |
| [.github/workflows/ci.yml](../.github/workflows/ci.yml) | CI: Go tests + Python lint/test + Contract validation |

---

## 1.1 Monorepo Structure

Create the following directory structure at the repository root:

```
smart-print-kiosk/
├── edge-go/                    # All Go code running on the Raspberry Pi
│   ├── cmd/
│   │   └── kiosk/              # main.go entry point
│   ├── internal/
│   │   ├── api/                # HTTP handlers (captive portal + kiosk API)
│   │   ├── network/            # hostapd/dnsmasq management goroutine
│   │   ├── pipeline/           # Document intake + conversion
│   │   ├── print/              # IPP Everywhere printer client
│   │   ├── ledger/             # SQLite WAL ledger
│   │   ├── statemachine/       # Pure job state transitions
│   │   ├── sync/               # MQTT client (outbox + subscriber)
│   │   └── simulator/          # FakePrinter, FakeClock, FakeNetwork for tests
│   ├── go.mod
│   └── go.sum
│
├── cloud-python/               # Python FastAPI backend (Cloud)
│   ├── app/
│   │   ├── main.py
│   │   ├── routers/
│   │   │   ├── payments.py     # Webhook endpoint
│   │   │   └── admin.py
│   │   ├── services/
│   │   │   ├── razorpay.py
│   │   │   └── cashfree.py
│   │   ├── outbox/             # Outbox worker (DB -> MQTT)
│   │   └── db/                 # SQLAlchemy models, Alembic migrations
│   ├── pyproject.toml
│   └── requirements.lock
│
├── ui-react/                   # React / Vite frontend
│   ├── kiosk-ui/               # Touchscreen kiosk interface
│   └── phone-ui/               # Captive portal upload interface
│
├── contracts/                  # Shared JSON schemas and enums (source of truth)
│   ├── enums.json
│   ├── envelope.schema.json
│   └── job.schema.json
│
├── infra/
│   ├── docker-compose.yml      # Local dev stack
│   ├── mosquitto/
│   │   ├── mosquitto.conf
│   │   └── acl.conf
│   └── postgres/
│       └── init.sql
│
├── tools/
│   └── wh_replay/              # Webhook replay CLI
│
└── docs/                       # All phase documentation (this directory)
    ├── phase-1-foundation.md
    ├── phase-2-network.md
    ├── phase-3-edge-core.md
    ├── phase-4-cloud-backend.md
    ├── phase-5-integration.md
    ├── phase-6-chaos.md
    └── phase-7-pilot.md
```

---

## 1.2 Contracts (Source of Truth)

Before writing a single Go or Python function, define the data shapes. These live in `contracts/` and are imported by both codebases.

### 1.2.1 Enums (`contracts/enums.json`)

```json
{
  "JobState": [
    "CREATED", "UPLOADED", "PRICED",
    "AWAITING_PAYMENT", "PAID", "RELEASED",
    "PRINTING", "COMPLETED", "EXPIRED",
    "CANCELLED", "FAILED", "LATE_CREDIT"
  ],
  "IntentState": [
    "CREATED", "PENDING", "CONFIRMED",
    "CONSUMED", "EXPIRED", "FAILED", "REFUNDED"
  ],
  "EvidenceSource": [
    "CLOUD_PUSH", "CLOUD_POLL", "TOKEN"
  ],
  "LedgerEventType": [
    "JOB_CREATED", "JOB_PRICED", "INTENT_REQUESTED",
    "INTENT_CREATED", "EVIDENCE_RECEIVED", "PAYMENT_ACCEPTED",
    "JOB_RELEASED", "PAGE_PRINTED", "JOB_COMPLETED",
    "JOB_FAILED", "CREDIT_ISSUED", "CREDIT_USED",
    "JOB_EXPIRED", "LATE_CREDIT_STORED"
  ]
}
```

### 1.2.2 MQTT Message Envelope (`contracts/envelope.schema.json`)

```json
{
  "v": 1,
  "id": "<UUIDv7 event_id>",
  "seq": 1234,
  "ts": "2026-10-07T10:00:00Z",
  "exp": "2026-10-07T10:10:00Z",
  "kiosk": "K001",
  "type": "payment.confirmed",
  "body": {},
  "sig": "<base64 Ed25519 over canonical JSON of all other fields>"
}
```

**Rules:**
- Canonical JSON = UTF-8, sorted keys, no extra whitespace.
- `exp` is validated by the receiver. Messages older than 5 minutes are rejected.
- `sig` is computed using Ed25519. The public key is distributed at provisioning time.
- A shared Go package (`contracts/signing.go`) and Python module (`contracts/signing.py`) implement `sign()` and `verify()`. Both use the same test vectors.

### 1.2.3 Money Rule
- All amounts are stored and transmitted as **integer paise** (₹1 = 100 paise).
- Go type: `type Paise int64`
- Python type: `int` — never `float`. Cashfree sends rupees as decimals; parse with `Decimal`, then multiply by 100, then cast to int.

---

## 1.3 Docker Compose Local Stack

File: `infra/docker-compose.yml`

```yaml
version: "3.9"

services:
  postgres:
    image: postgres:16-alpine
    environment:
      POSTGRES_DB: kiosk
      POSTGRES_USER: kiosk
      POSTGRES_PASSWORD: kiosk
    ports:
      - "5432:5432"
    volumes:
      - postgres_data:/var/lib/postgresql/data

  mosquitto:
    image: eclipse-mosquitto:2
    volumes:
      - ./mosquitto/mosquitto.conf:/mosquitto/config/mosquitto.conf
      - ./mosquitto/acl.conf:/mosquitto/config/acl.conf
    ports:
      - "1883:1883"   # MQTT (dev, no TLS)
      - "8883:8883"   # MQTT over TLS (staging)

  cloud-backend:
    build:
      context: ../cloud-python
    ports:
      - "8000:8000"
    env_file:
      - ../.env
    depends_on:
      - postgres
      - mosquitto

  fake-provider:
    build:
      context: ../tools/fake_provider
    ports:
      - "9000:9000"

volumes:
  postgres_data:
```

### Mosquitto ACL (`infra/mosquitto/acl.conf`)
```
# Each kiosk can only publish/subscribe to its own topics
user K001
topic readwrite kiosk/K001/#
topic read cloud/broadcast/#
```

---

## 1.4 Environment & Secrets

File: `.env.example` (committed to repo — never `.env` itself)

```env
# === CLOUD BACKEND ===
DATABASE_URL=postgresql://kiosk:kiosk@localhost:5432/kiosk
MQTT_URL=mqtt://localhost:1883

# === PAYMENT PROVIDERS ===
RAZORPAY_KEY_ID=
RAZORPAY_KEY_SECRET=
RAZORPAY_WEBHOOK_SECRET=
CASHFREE_APP_ID=
CASHFREE_SECRET_KEY=
CASHFREE_ENV=sandbox          # sandbox | production
PROVIDER_ROUTING=fake         # fake | razorpay | cashfree | split

# === SIGNING ===
SIGNING_PRIVATE_KEY=          # Ed25519 PEM

# === GUARD RAILS ===
ENV=dev                       # dev | staging | production
# Startup check: refuse to run with production keys when ENV=dev
```

---

## 1.5 CI Pipeline

File: `.github/workflows/ci.yml`

```yaml
name: CI

on: [push, pull_request]

jobs:
  go-edge:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version: "1.22"
      - name: Test
        run: go test ./... -race -coverprofile=coverage.out
        working-directory: edge-go
      - name: Lint
        run: go vet ./...
        working-directory: edge-go

  python-cloud:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-python@v5
        with:
          python-version: "3.12"
      - name: Install
        run: pip install -r requirements.lock
        working-directory: cloud-python
      - name: Lint
        run: ruff check .
        working-directory: cloud-python
      - name: Test
        run: pytest
        working-directory: cloud-python
```

---

## 1.6 Phase 1 Acceptance Criteria

- [ ] `git clone` + `docker compose up` starts Postgres, Mosquitto, Cloud Backend stub, and Fake Provider.
- [ ] `cd edge-go && go test ./...` runs clean (even with empty stubs).
- [ ] `cd cloud-python && pytest` runs clean.
- [ ] CI pipeline goes green on first push.
- [ ] `.env.example` is committed. `.env` is in `.gitignore`.
- [ ] `contracts/` directory is populated with all enums and schemas.

---

## 1.7 Key Decisions Logged

| Decision | Rationale |
|---|---|
| Go for Edge, Python for Cloud | Go's single-binary compile is essential for reliable OTA updates on the Pi. Python's ecosystem is faster for cloud prototyping. |
| Integer Paise for all money | Eliminates float precision errors across all providers and languages. |
| Contracts directory as source of truth | Prevents state enum drift between Go and Python codebases. |
| Mosquitto per-kiosk ACLs | Prevents a compromised kiosk from reading other kiosks' payment messages. |
