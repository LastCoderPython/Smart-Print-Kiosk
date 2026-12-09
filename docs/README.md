# Smart Print Kiosk — Documentation Index

**Version:** v4 (Go Edge + Python Cloud + IPP Everywhere + Xender-Style UX)  
**Last Updated:** October 2026

This is the master index for all Smart Print Kiosk documentation. Start here.

---

## Quick Summary

A self-contained, offline-first kiosk that:
1. Broadcasts a Wi-Fi hotspot; students scan a QR code to connect.
2. The captive portal serves a React upload app directly to the student's phone.
3. Once the file is in tmpfs, the phone is kicked off Wi-Fi so it can use 4G for UPI payment.
4. Payment is confirmed via Razorpay/Cashfree webhook → Python cloud → MQTT → Raspberry Pi.
5. The Go engine on the Pi releases the CUPS print job only after cryptographic payment confirmation.

---

## Phase Documentation

| Phase | Document | Status | Risk |
|---|---|---|---|
| **Phase 1** | Foundation & Walking Skeleton | [phase-1-foundation.md](./phase-1-foundation.md) | Low |
| **Phase 2** | The "Xender" Network (Captive Portal) | [phase-2-network.md](./phase-2-network.md) | **HIGH** |
| **Phase 3** | Edge Core & Print Pipeline (Go) | [phase-3-edge-core.md](./phase-3-edge-core.md) | High |
| **Phase 4** | Cloud Backend & Payments (Python) | [phase-4-cloud-backend.md](./phase-4-cloud-backend.md) | Medium |
| **Phase 5** | Handshake & E2E Integration | [phase-5-integration.md](./phase-5-integration.md) | Medium |
| **Phase 6** | Hardware Bench & Chaos Engineering | [phase-6-chaos.md](./phase-6-chaos.md) | High |
| **Phase 7** | Pilot Deployment (Live Payments) | [phase-7-pilot.md](./phase-7-pilot.md) | High |

> **Active work:** post-audit remediation and completion tracking lives in [remediation-plan.md](./remediation-plan.md) (Wave 0–5, Nov 2026). Where a phase doc disagrees with reality, the remediation plan wins.

---

## Architecture Decisions (Quick Reference)

| Decision | Choice | Why |
|---|---|---|
| Edge language | **Go (Golang)** | Single-binary compile for reliable OTA. Low memory for Pi. Goroutines for concurrent I/O. |
| Cloud language | **Python (FastAPI)** | Fast prototyping. Rich payment ecosystem. No Pi memory constraints. |
| Edge database | **SQLite (WAL mode)** | Embedded, append-only, survives power cuts with WAL+FULL sync. |
| Cloud database | **PostgreSQL** | ACID, supports the Transactional Outbox pattern. |
| Messaging | **MQTT (Mosquitto)** | Lightweight, QoS-1 at-least-once delivery, per-kiosk ACLs. |
| UI upload method | **Captive Portal (Xender-style)** | No cloud storage costs. Zero Wi-Fi friction (QR → auto-connect → popup). |
| Payment handoff | **MAC eviction (`hostapd_cli deauth`)** | Forces phone back to 4G so UPI apps can reach payment networks. |
| Money type | **Integer paise (`int64`)** | Eliminates all float precision bugs. ₹1 = 100 paise, no exceptions. |
| Printer protocol | **IPP Everywhere (mandatory)** | Driverless. `job-media-sheets-completed` provides mechanical page truth for refunds. |
| Payment outbox | **Transactional Outbox** | Guarantees payment confirmation is NEVER lost even if MQTT is down. |

---

## Repository Layout

```
smart-print-kiosk/
├── edge-go/                   # Go code for Raspberry Pi
│   ├── cmd/kiosk/             # Entry point (main.go)
│   └── internal/
│       ├── api/               # HTTP (captive portal + kiosk API + SSE)
│       ├── network/           # hostapd / dnsmasq management
│       ├── pipeline/          # Document intake, LibreOffice conversion, wipe
│       ├── print/             # IPP Everywhere client (CUPS)
│       ├── ledger/            # SQLite WAL event log + hash chain
│       ├── statemachine/      # Pure job state transitions
│       ├── sync/              # MQTT subscriber + outbox + HTTP polling fallback
│       └── simulator/         # FakePrinter, FakeClock, FakeNetwork (for tests)
│
├── cloud-python/              # Python FastAPI backend (Cloud)
│   └── app/
│       ├── routers/           # /webhooks/{provider}, /admin
│       ├── services/          # razorpay.py, cashfree.py, fake.py adapters
│       ├── outbox/            # Outbox worker (DB → MQTT)
│       ├── reconciliation/    # Daily reconciliation job
│       └── db/                # SQLAlchemy models, Alembic migrations
│
├── ui-react/
│   ├── kiosk-ui/              # Touchscreen kiosk interface (driven by SSE)
│   └── phone-ui/              # Captive portal upload interface (< 200KB bundle)
│
├── contracts/                 # Shared JSON schemas, enums (source of truth)
├── infra/                     # Docker Compose, Mosquitto config, Postgres init
├── tools/
│   └── wh_replay/             # Webhook replay CLI (dev only — disabled in prod)
└── docs/                      # All phase documentation (this directory)
```

---

## Key Interfaces (Source of Truth)

### 1. `Printer` (Go)
```go
type Printer interface {
    SubmitHeld(pdfPath string, opts PrintOptions) (JobHandle, error)
    Release(handle JobHandle) error
    Progress(handle JobHandle) (PrintProgress, error)  // bills from SheetsCompleted
    Cancel(handle JobHandle) error
    Health() (PrinterHealth, error)
}
```
Implementations: `CUPSPrinter` (production) | `FakePrinter` (simulator)

### 2. `PaymentProviderAdapter` (Python)
```python
class PaymentProviderAdapter(ABC):
    def create_intent(job_id, amount_paise, expires_in_sec) -> dict
    def parse_webhook(headers, raw_body) -> NormalizedPaymentEvent
    def get_payment_status(provider_ref) -> NormalizedPaymentEvent
```
Implementations: `RazorpayAdapter` | `CashfreeAdapter` | `FakeAdapter`

### 3. MQTT Envelope (Shared)
```json
{ "v":1, "id":"<UUIDv7>", "seq":1234, "ts":"UTC", "exp":"UTC",
  "kiosk":"K001", "type":"payment.confirmed", "body":{},
  "sig":"<Ed25519 base64 over canonical JSON of all other fields>" }
```

---

## Complete Scenario Test Matrix

All 28 scenarios must pass at L1 (simulator) before Phase 7 starts.

| ID | Scenario | Phase it covers |
|---|---|---|
| P01 | Happy path (captive portal upload + UPI payment) | 5 |
| P02 | Webhook delivered twice (duplicate) | 4 |
| P03 | Webhook before kiosk polls | 4 |
| P04 | Push lost, HTTP poll succeeds | 5 |
| P05 | Bad webhook signature | 4 |
| P06 | Replay of old signed MQTT message | 5 |
| P07 | Overpayment | 3, 4 |
| P08 | Underpayment (partial) | 3, 4 |
| P09 | Payment after QR expiry | 3 |
| P10 | Payment after job cancelled | 3 |
| P11 | Two simultaneous sessions on same kiosk | 3 |
| P12 | Paper jam on page N of M | 6 |
| P13 | Paper out before first page | 6 |
| P14 | Power cut at each ledger write | 3, 6 |
| P15 | Internet cut during payment wait | 5 |
| P16 | Link flapping | 5 |
| P17 | Clock jump / RTC reset | 3 |
| P18 | Provider status API: pending then success | 4 |
| P19 | Provider 5xx on intent creation | 4 |
| P20 | Out-of-order payment events | 4 |
| P21 | Token redemption valid | 3 |
| P22 | Token replayed | 3 |
| P23 | Token bad signature or expired | 3 |
| P24 | PDF bomb (2GB file) | 3, 6 |
| P25 | Idle session timeout | 5 |
| P26 | Admin approves job from dashboard | 7 |
| P27 | Refund via provider API | 4 |
| P28 | Kill switch received | 7 |

---

## Delivery Timeline

```
Week 1    Phase 1: Foundation
Week 2-3  Phase 2: Captive Portal Networking (HIGH RISK — do first)
Week 4-5  Phase 3: Edge Core (State Machine, Ledger, Pipeline, IPP)
Week 6-7  Phase 4: Cloud Backend + Payment Webhooks
Week 8    Phase 5: E2E Integration + Walking Skeleton Demo
Week 9-10 Phase 6: Bench Chaos Engineering (real hardware)
Week 11+  Phase 7: Pilot with live payments
```

---

## Open Questions (Carry Forward)

| # | Question | Owner | Status |
|---|---|---|---|
| 1 | Can Razorpay UPI QR codes be created in **test mode**? What does the `qr_code.credited` webhook contain (UTR field name)? | Dev | Open |
| 2 | How does Cashfree's `qrcode` channel work in sandbox, and what events fire on expiry? | Dev | Open |
| 3 | Final printer model selected and verified for IPP Everywhere over USB? | Hardware | Open |
| 4 | Does the selected printer's firmware report `job-media-sheets-completed` via IPP? | Hardware | Open |
| 5 | Who has on-call duties during the pilot, and what is the escalation path? | Ops | Open |
| 6 | Settlement report formats from Razorpay and Cashfree — CSV or API? | Finance | Open |
