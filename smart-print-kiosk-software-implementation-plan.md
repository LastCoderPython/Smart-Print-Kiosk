# Smart Print Kiosk: Software Implementation Plan (Sandbox First)

Status: draft v1 for review
Scope: all software (edge, backend, interfaces, tooling). Hardware assembly is out of scope except where software needs a bench device.
Tags: **[VERIFY]** = check before relying on it. **[PROPOSED]** = default to tune.
Companion documents: `smart-print-kiosk-architecture.md`, `smart-print-kiosk-payment-plan.md`.

---

## 1. Objective and approach

Build the whole kiosk software stack and prove it in sandbox environments before any real money or campus install. "Sandbox" here means four layers, used in order:

| Layer | What it is | What it proves |
|---|---|---|
| L0 Pure tests | Unit and property tests with a fake clock | Money, pricing, state machines, ledger recovery, matcher logic |
| L1 Local simulation | Docker Compose: backend, database, MQTT broker, fake payment provider, kiosk simulator with a fake printer | The whole flow end to end with no external accounts or hardware |
| L2 Provider sandboxes | Razorpay test mode and Cashfree sandbox, webhooks reaching your local backend through a tunnel | Adapter correctness, signature checks, real payload shapes |
| L3 Bench device | Raspberry Pi with real printer and SIM | Print pipeline, tmpfs, latency (done after software is stable) |
| L4 Small live payments | A few real rupee payments | The real UPI QR path, which sandboxes may not cover |

The first sandbox milestone covers L0 to L2. L3 and L4 follow.

### 1.1 Working principles
1. **Risk first.** Do the things that could force a redesign before the laborious things.
2. **Walking skeleton.** One fake payment releasing one fake print, end to end, as early as possible. Then thicken it.
3. **Contracts before code.** Message formats, state names, money type and error codes are fixed first.
4. **Hardware-independent core.** Business logic runs on a laptop against a kiosk simulator.
5. **One provider interface, three implementations:** fake, Razorpay, Cashfree.
6. **Everything injectable.** Clock, random IDs, network, printer, provider. Nothing in core logic reads wall-clock time or the network directly.
7. **Integer paise everywhere.** No floats for money, ever.

---

## 2. What the provider sandboxes can and cannot test

Findings from provider documentation (check again when you start, since these pages change):

| Provider | Can test | Cannot or unclear | Plan |
|---|---|---|---|
| Razorpay (test mode) | Orders and checkout flows with test UPI IDs (`success@razorpay` succeeds, `failure@razorpay` fails). Webhook setup in test mode including `qr_code.credited` and `qr_code.closed` events. Signed webhooks | Razorpay's test-integration page says UPI Intent and QR payments need Live mode. So scanning a real QR cannot be simulated in test mode. A separate BharatQR test route exists, but that is a different product **[VERIFY]** whether UPI QR codes can even be created in test mode | Create a QR in test mode to validate request/response shape if allowed. Simulate `qr_code.credited` by sending locally signed replay payloads. Cover the true scan-to-pay path with small live payments (L4) |
| Cashfree (sandbox) | UPI payments using test VPAs (`testsuccess@gocash`, `testfailure@gocash`, `testinvalid@gocash`). Refunds and webhooks mirror production. An Android UPI Intent simulator app for intent flows | Whether the `qrcode` channel of Order Pay works in sandbox and how a "scan" is simulated is unclear **[VERIFY]** | Create orders through your adapter, trigger success and failure with the test VPAs, receive real sandbox webhooks. Confirm QR channel behaviour in a spike. Cover the true scan path at L4 |

Consequences for the design:
- Every adapter exposes a **test hook** `simulate_payment(intent, outcome)`. Fake provider: direct. Cashfree: pay through the sandbox with the test VPA. Razorpay: send a signed replay payload.
- A **webhook replay tool** (section 8.3) is a first-class deliverable, not an afterthought.
- Sandbox success does not prove real-scan behaviour. L4 stays in the plan for that reason.

---

## 3. Technology stack **[PROPOSED]**

Use the current stable or LTS versions at project start and pin them.

| Concern | Choice |
|---|---|
| Language | Python 3.12 for edge and backend |
| Dependency management | uv (or Poetry), lock files committed |
| API framework | FastAPI + uvicorn, Pydantic v2 |
| Database (backend) | PostgreSQL, SQLAlchemy 2.x, Alembic migrations |
| Database (edge) | SQLite in WAL mode |
| Messaging | Mosquitto (or EMQX) MQTT broker with TLS and ACLs, `aiomqtt`/`paho-mqtt` client |
| Crypto | `cryptography` or PyNaCl (Ed25519 signatures, HMAC, AES-GCM for the relay) |
| HTTP client | httpx |
| Edge printing | pycups, ipp-usb, CUPS |
| PDF | pikepdf/qpdf, MuPDF for previews |
| Office conversion | Headless LibreOffice (warm listener) |
| Kiosk and phone UI | Preact or React + Vite + Tailwind, small bundle |
| Admin dashboard and token page | Next.js + Tailwind |
| Testing | pytest, pytest-asyncio, Hypothesis (property tests), respx (HTTP mocking), testcontainers |
| Quality | ruff, mypy (strict on core), pre-commit |
| CI | GitHub Actions (lint, types, tests, migration check, container build) |
| Tunnel for webhooks | Cloudflare Tunnel or ngrok |
| Containers | Docker Compose for local and staging |

---

## 4. Repository layout

Monorepo to keep contracts shared.

```
smart-print-kiosk/
  /packages
    /contracts        # Pydantic models, JSON schemas, enums, error codes (shared)
    /core             # pure domain: money, pricing, state machines, matcher, credits, ledger interface
  /edge
    /kiosk_api        # local FastAPI (session, upload, options, status)
    /job_engine       # orchestrates state machines, timers, locks
    /doc_pipeline     # validate, convert, count, preview, range extract
    /print_manager    # CUPS wrapper + fake printer implementation
    /ledger           # SQLite ledger implementation, recovery
    /payment_module   # evidence matcher wiring, token verifier
    /sync_agent       # MQTT client, outbox, signature checks
    /device_monitor   # printer, temperature, link, RTC
    /wifi_ap          # hotspot control (later)
    /relay_client     # encrypted relay (later)
    /wipe
    /simulator        # kiosk simulator: fake clock, fake printer, fake link
  /backend
    /payment_service  # adapters: fake, razorpay, cashfree; intents; webhooks
    /signing
    /kiosk_gateway    # MQTT publisher/consumer, outbox publisher worker
    /sync_service
    /token_service
    /reconciliation
    /admin_api
    /notifications
    /config_ota
  /tools
    /wh_replay        # signed webhook replay CLI
    /fake_provider    # fake aggregator server with scriptable behaviours
    /keygen           # key and credential generation scripts
    /load             # simple load and chaos scripts
  /ui
    /kiosk_ui  /phone_ui
  /dashboard          # Next.js admin
  /infra              # compose files, broker config, proxy, backups
  /docs               # ADRs, runbooks, these plans
  /tests              # cross-package integration and e2e
```

Dependency rule: `contracts` and `core` depend on nothing else. `edge` and `backend` depend on them. Nothing in `core` imports `edge`, `backend` or any I/O library.

---

## 5. Contracts (build first)

### 5.1 Identifiers and money
- `job_id`: `J-<yyyymmdd>-<kiosk>-<seq>` generated on the kiosk.
- `intent_id`, `event_id`, `token_id`: UUIDv7 or ULID.
- `Money`: integer paise. Provider adapters convert at the boundary (Razorpay uses paise, Cashfree uses rupees as decimals; parse the raw JSON with `Decimal`, never `float`).

### 5.2 Enums

```
JobState:        CREATED UPLOADED PRICED AWAITING_PAYMENT PAID RELEASED PRINTING
                 COMPLETED EXPIRED CANCELLED FAILED LATE_CREDIT
IntentState:     CREATED PENDING CONFIRMED CONSUMED EXPIRED FAILED REFUNDED CREDITED
EvidenceSource:  CLOUD_PUSH CLOUD_POLL TOKEN SMS_HINT CASH CARD
TrustLevel:      CONFIRMED LOCAL_VERIFIED PROVISIONAL
LedgerEventType: JOB_CREATED JOB_PRICED INTENT_REQUESTED INTENT_CREATED EVIDENCE_RECEIVED
                 PAYMENT_ACCEPTED JOB_RELEASED PAGE_PRINTED JOB_COMPLETED JOB_FAILED
                 CREDIT_ISSUED CREDIT_USED TOKEN_REDEEMED JOB_EXPIRED LATE_CREDIT_STORED
                 ADMIN_APPROVED CONFIG_APPLIED
```

### 5.3 Message envelope (MQTT and HTTP)

```json
{ "v": 1, "id": "<event_id>", "seq": 1234, "ts": "2026-10-07T10:00:00Z",
  "exp": "2026-10-07T10:10:00Z", "kiosk": "K001", "type": "payment.confirmed",
  "body": { }, "sig": "<base64 ed25519 over canonical JSON of all other fields>" }
```

Canonical JSON: sorted keys, no extra whitespace, UTF-8. A shared function in `contracts` signs and verifies, used by both sides.

### 5.4 Normalized payment event

```
NormalizedEvent {
  provider, provider_event_id, provider_payment_id, utr (nullable),
  amount_paise, status (SUCCESS|FAILED|PENDING|REFUNDED), job_ref (nullable),
  provider_ref (qr or order id), occurred_at, raw_hash
}
```

### 5.5 Error codes
Stable, namespaced strings, for example `PAY_SIG_INVALID`, `PAY_DUPLICATE`, `PAY_AMOUNT_MISMATCH`, `PRINT_JAM`, `PRINT_PAPER_OUT`, `LINK_DOWN`, `DOC_UNSUPPORTED`, `DOC_TOO_LARGE`, `DOC_CONVERT_TIMEOUT`.

### 5.6 Versioning
Every message has `v`. Backend must accept at least the previous version so deployed kiosks keep working during upgrades. Contract changes need an ADR and a changelog line.

---

## 6. Local sandbox environment (L1)

### 6.1 Compose services

| Service | Purpose |
|---|---|
| `postgres` | Backend database |
| `mosquitto` | MQTT broker (TLS and per-kiosk ACLs, with a dev CA) |
| `backend` | Payment service, gateway, sync, token, admin API |
| `publisher` | Worker that drains the outbox table to MQTT |
| `fake-provider` | Scriptable fake aggregator (create, status, webhook, refund) |
| `kiosk-sim` | Kiosk services running with a fake clock, fake printer, fake link |
| `dashboard` | Admin UI (later sprints) |
| `tunnel` | Cloudflare Tunnel/ngrok so real provider sandboxes can reach the local backend |

### 6.2 Fake provider behaviours
Scriptable per intent: success after N seconds, failure, pending then success, duplicate webhook (k times), out-of-order webhooks, delayed webhook, webhook with bad signature, QR expiry with later payment, amount mismatch, status API returning stale data, 5xx errors, timeouts.

### 6.3 Kiosk simulator
Replaces hardware with controllable fakes:
- `FakeClock` (advance on demand, supports RTC reset scenario).
- `FakePrinter` (per-page time, jam at page N, paper out, offline, toner low, counter mismatch).
- `FakeLink` (up, down, flapping, high latency).
- `FakeFileIntake` (feeds documents, including malformed ones).
- Can be driven by pytest, by a CLI, or by a scenario YAML file.

### 6.4 Configuration and secrets
- `.env.example` committed, `.env` ignored.
- Keys: `RAZORPAY_KEY_ID`, `RAZORPAY_KEY_SECRET`, `RAZORPAY_WEBHOOK_SECRET`, `CASHFREE_APP_ID`, `CASHFREE_SECRET_KEY`, `CASHFREE_ENV=sandbox`, `SIGNING_PRIVATE_KEY`, `DATABASE_URL`, `MQTT_URL`, `PROVIDER_ROUTING` (`fake|razorpay|cashfree|split`).
- Sandbox and live keys live in separate files and never share variable names that could be confused. CI uses secrets from the CI store, and live keys never enter the repo or CI.
- A startup check refuses to run with live keys when `ENV=dev`.

---

## 7. Module specifications

### 7.1 `core`: pricing
- Inputs: page count after range selection, copies, duplex, rates from signed config.
- Output: price in paise, with a breakdown.
- Rules: duplex counts sheets as well as pages **[PROPOSED]** (decide in config), minimum charge, rounding rule documented, per-job maximum cap.
- Property tests: price never negative, monotonic in pages and copies, duplex never costs more than the equivalent simplex job.

### 7.2 `core`: state machines
Implemented as pure transition tables. A transition function takes `(state, event, context)` and returns `(new_state, effects)` where effects are data (write ledger event, send message, start timer), not side effects.

Job transitions (abridged):

| From | Event | To | Effects |
|---|---|---|---|
| CREATED | file accepted | UPLOADED | ledger JOB_CREATED |
| UPLOADED | price computed | PRICED | ledger JOB_PRICED |
| PRICED | intent requested | AWAITING_PAYMENT | ledger INTENT_REQUESTED, start payment timer |
| AWAITING_PAYMENT | trusted evidence matches | PAID | ledger PAYMENT_ACCEPTED |
| AWAITING_PAYMENT | timer expires | EXPIRED | ledger JOB_EXPIRED, wipe |
| AWAITING_PAYMENT | cancel | CANCELLED | wipe |
| PAID | student confirms print | RELEASED | ledger JOB_RELEASED, release CUPS job |
| RELEASED | first page sent | PRINTING | |
| PRINTING | all pages done | COMPLETED | ledger JOB_COMPLETED, wipe, billing final |
| PRINTING | fault | FAILED | ledger JOB_FAILED with pages printed, credit remainder, wipe |
| EXPIRED/CANCELLED | late evidence | LATE_CREDIT | ledger LATE_CREDIT_STORED |

Invalid transitions raise a typed error and are logged, never silently ignored. Every transition test checks the ledger events produced.

### 7.3 `core`: ledger (interface and SQLite implementation)

Edge schema:

```sql
PRAGMA journal_mode=WAL;
PRAGMA synchronous=FULL;

CREATE TABLE ledger_events(
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT UNIQUE NOT NULL,
  type TEXT NOT NULL,
  job_id TEXT,
  payment_ref TEXT,
  amount_paise INTEGER,
  pages INTEGER,
  body_json TEXT NOT NULL,        -- never file names or content
  prev_hash TEXT NOT NULL,
  hash TEXT NOT NULL,             -- sha256(prev_hash || canonical row)
  created_at TEXT NOT NULL,
  synced_at TEXT
);
CREATE TABLE spent_refs(
  ref TEXT PRIMARY KEY, kind TEXT NOT NULL, first_seq INTEGER NOT NULL, job_id TEXT
);
CREATE TABLE credits(
  credit_id TEXT PRIMARY KEY, source_ref TEXT NOT NULL,
  remaining_paise INTEGER NOT NULL, expires_at TEXT NOT NULL, state TEXT NOT NULL
);
CREATE TABLE jobs(
  job_id TEXT PRIMARY KEY, state TEXT NOT NULL, price_paise INTEGER,
  pages INTEGER, copies INTEGER, duplex INTEGER, created_at TEXT, updated_at TEXT
);
```

Rules:
- Appending an event and updating `jobs`, `spent_refs` and `credits` happen in one transaction.
- Hash chain verified at startup and by a periodic job. A broken chain raises an alert and stops sales.
- Recovery on boot: replay events, find jobs not in a terminal state, then apply the policy: `AWAITING_PAYMENT` expires, `PAID` not released stays valid until its window ends, `RELEASED/PRINTING` is closed as FAILED with pages from the last PAGE_PRINTED event and the remainder credited.
- Test with a crash injector that kills the process between every pair of writes.

### 7.4 `core`: evidence matcher

Pseudocode:

```
def handle_evidence(ev):               # ev is verified and normalized
    if registry.contains(ev.payment_ref):
        ledger.append(EVIDENCE_RECEIVED, duplicate=True); return DUPLICATE
    job = jobs.find_awaiting(ev.job_ref) if ev.job_ref else None
    if job is None:
        credit = credits.store_late(ev); return LATE_CREDIT
    if ev.trust not in (CONFIRMED, LOCAL_VERIFIED): flag_for_operator(ev); return NO_RELEASE
    registry.add(ev.payment_ref)                      # same transaction as below
    if ev.amount >= job.price:
        ledger.append(PAYMENT_ACCEPTED, ...); credits.store_excess(ev.amount - job.price)
        job.transition(PAID)
    else:
        credits.store_partial(ev.amount); notify_top_up(job)
```

Property tests: any permutation or duplication of the same evidence produces the same final ledger totals; a payment reference can be accepted at most once; excess plus accepted always equals evidence amount.

### 7.5 `backend`: payment service

Adapter interface (as in the architecture) plus:
- `simulate_payment(intent, outcome)` test hook (sandbox only, disabled in live).
- `capabilities()` returning flags (supports_cancel, supports_status_poll, expiry_webhook).

Provider mapping details:

| Operation | Razorpay | Cashfree |
|---|---|---|
| Create | `POST /v1/payments/qr_codes`: `type=upi_qr`, `usage=single_use`, `fixed_amount=true`, `payment_amount` (paise), `close_by`, `notes={job_ref}` | Create Order (`order_id` from job ref, amount in rupees, expiry), then Order Pay with UPI channel `qrcode` |
| Job ref carried in | `notes` on the QR entity (confirm presence in webhook payload **[VERIFY]**) | `order_id` |
| Success signal | `qr_code.credited` webhook, payment entity | Payment success webhook with bank reference |
| UTR field | Check payment entity fields such as acquirer data **[VERIFY]** | `bank_reference` in sample payload |
| Expiry | `close_by`. No webhook on auto-expiry, so the kiosk and backend keep their own timers and check status | Expiry time on the pay request. Check failure/timeout events **[VERIFY]** |
| Status poll | Fetch QR and payments for QR | Get Payments for Order |
| Signature | HMAC-SHA256 of raw body using webhook secret, in `X-Razorpay-Signature` | HMAC-SHA256 over timestamp + raw body, base64, in `x-webhook-signature`, with `x-webhook-timestamp` |
| Refund | Refund API **[VERIFY]** applicability to QR payments | Create Refund API |

Webhook endpoint algorithm (identical for both providers):

```
1. read raw body bytes (do not parse first)
2. adapter.parse_webhook(headers, raw)    -> verifies signature (and timestamp window where provided)
   on failure: log PAY_SIG_INVALID, return 400, alert on repeats
3. begin transaction
4. insert payment_events (provider, provider_event_id) ON CONFLICT DO NOTHING
   if conflict: commit, return 200            # duplicate delivery
5. upsert payments by (provider, provider_payment_id)
6. find intent by provider_ref or job_ref; transition intent state
7. write outbox_messages row (signed payment.confirmed for the kiosk)
8. commit; return 200 fast
9. publisher worker drains outbox to MQTT (QoS 1), marks sent, retries on failure
```

The transactional outbox guarantees that a confirmed payment is never recorded without a message queued for the kiosk.

Other payment-service jobs:
- Intent expiry sweeper and status poller (for pending intents past a threshold).
- Refund service with idempotency keys.
- Probe recorder: timestamps for QR shown, webhook received, kiosk confirmed.

### 7.6 `backend`: signing, gateway, sync
- Signing service: Ed25519 key, key ID in each envelope for rotation, canonicalization shared with the kiosk.
- Kiosk gateway: topic ACLs so each kiosk can only publish and subscribe to its own topics; presence from Last Will; per-kiosk sequence counters stored in the database.
- Sync service: ingest batched kiosk events idempotently by `(kiosk_id, seq)`, verify the hash chain continuity, store replicas.

### 7.7 `backend`: token service (basic)
Token purchase endpoint creates a payment intent through the same adapters, issues an Ed25519-signed token on confirmation. Kiosk-bound scope for the pilot. **[VERIFY]** regulatory position before any live use.

### 7.8 `backend`: reconciliation v1
Daily job joining kiosk ledger replica, payment events, provider settlement report (CSV or API) and a bank statement import. Produces exceptions (paid not released, released not paid, duplicate, amount mismatch, orphan, settlement gap). First version works against fake settlement files, then real sandbox reports.

### 7.9 `edge`: kiosk API and job engine
Local endpoints (all bound to localhost or the hotspot interface only):
- `POST /session` (start), `DELETE /session` (cancel and wipe)
- `PUT /session/file` (stream upload to tmpfs, size and type enforced while streaming)
- `GET /session/preview`, `PUT /session/options`, `GET /session/price`
- `GET /session/payment` (QR payload, countdown), `GET /session/status` (server-sent events or WebSocket)
- `POST /session/release` (the "Print now" confirmation, must come from the touchscreen UI)

Job engine rules: one active session, session idle timeout, per-state timers, locks with expiry, startup recovery from the ledger.

### 7.10 `edge`: document pipeline
Stages, each timed and each able to fail with a typed error: ingest to tmpfs, magic-byte validation, PDF sanity (reject encrypted or malformed), conversion (Office and images through the warm sandboxed converter with time and memory limits, no network), page count, range extraction, preview rendering (first pages first), price input.
Safeguards: all paths under tmpfs, filenames never stored or logged (use random internal names), a CI test fails if any code path logs a path or filename.

### 7.11 `edge`: print manager
Interface with two implementations, `FakePrinter` and `CupsPrinter`:
- `submit_held(pdf_path, options) -> job_handle`
- `release(job_handle)`
- `progress(job_handle) -> pages_completed, state`
- `cancel(job_handle)`
- `health() -> status (paper, toner, jam, offline)`
Implementation notes: submit with `job-hold-until=indefinite`, release with `no-hold`, pass page range, copies and duplex as job options. Metering from IPP counters or a tmpfs page log **[VERIFY]** on the chosen printer. Pre-warm hook on payment start.

### 7.12 `edge`: sync agent
- Maintains MQTT connection with keepalive and Last Will.
- Outbox reader sends unsynced ledger events in order, marks `synced_at` on backend ack.
- Verifies signature, expiry and sequence of every downlink message before use. Rejects and logs invalid ones.
- Polling fallback: if MQTT is down but HTTPS works, poll for payment status.
- Degraded modes handled by publishing link state to the job engine.

### 7.13 `edge`: wipe, device monitor, updater
- Wipe service: deletes job temp files at every terminal state, at idle timeout and at boot; a verifier scans tmpfs and spool directories after each job and records pass/fail (no file names logged).
- Device monitor: printer health, temperature, RTC sanity, link quality, heartbeat publisher.
- Updater: signed manifest verification, staged apply, health check, rollback (build last, skeleton earlier).

### 7.14 Interfaces
- **Kiosk UI:** screens and state defined in the architecture (9.1). Driven entirely by the status stream from the kiosk API. Works with the simulator from day one.
- **Phone UI:** upload, preview, options, price, status, session reconnect with token. Hotspot mode first.
- **Dashboard:** kiosk status, jobs, payments by provider, exceptions queue, manual approve and credit, config editor, probe comparison view.

---

## 8. Test strategy

### 8.1 Layers and tools

| Layer | Tools | Examples |
|---|---|---|
| Unit and property | pytest, Hypothesis | Pricing, transitions, matcher permutations, canonical JSON, signature round-trips |
| Contract | respx with recorded sanitized fixtures | Adapter parsing, signature verification, amount conversion |
| Integration | testcontainers (Postgres, Mosquitto) | Webhook to outbox to MQTT to kiosk, sync idempotency |
| End to end (L1) | kiosk simulator and fake provider scenarios | Full job flows and failure cases |
| Provider sandbox (L2) | Real sandbox keys and a tunnel | Real payload shapes and webhooks |
| Chaos | Crash injector, fake link flapping, clock jumps | Power cut at every ledger step |

Targets **[PROPOSED]**: 90 percent or more line coverage on `core`, all state transitions covered, mypy strict on `core` and `contracts`.

### 8.2 Scenario matrix (must pass at L1, then L2 where possible)

| ID | Scenario | Expected result |
|---|---|---|
| P01 | Happy path, exact amount | Job PAID, released after tap, printed, wiped, ledger complete, reconciled |
| P02 | Webhook delivered twice | One acceptance, duplicate logged |
| P03 | Webhook delivered before kiosk polls | Kiosk accepts push, poll later returns same result, no double effect |
| P04 | Push lost, poll succeeds | Job PAID through poll |
| P05 | Bad webhook signature | Rejected, alert counter incremented |
| P06 | Replay of an old signed confirmation | Rejected (sequence, expiry, spent reference) |
| P07 | Overpayment | Job PAID, excess stored as credit |
| P08 | Underpayment | Partial credit, top-up prompt, no release |
| P09 | Payment after QR expiry | LATE_CREDIT, redeemable |
| P10 | Payment after job cancelled | LATE_CREDIT |
| P11 | Two students pay different QRs at once | Each matched to own job |
| P12 | Jam on page N of M | FAILED, N pages billed, remainder credited, wipe done |
| P13 | Paper out before first page | Full credit |
| P14 | Power cut at each ledger write | Recovery gives consistent state, no double release |
| P15 | Link down during payment | UPI hidden or job waits per policy, outbox syncs after |
| P16 | Link flapping | No duplicate effects, eventual consistency |
| P17 | Clock jump or RTC reset | Expiry-dependent features disabled, alert, resync |
| P18 | Provider status API says pending then success | Job waits then PAID |
| P19 | Provider 5xx on intent creation | Retry with same idempotency key, no duplicate QR |
| P20 | Out-of-order events (success before created) | Handled by provider payment ID, no loss |
| P21 | Token redemption valid | Credit used, spent reference stored |
| P22 | Token replayed | Rejected |
| P23 | Token with bad signature or expired | Rejected |
| P24 | Malformed, encrypted or oversize document | Rejected with typed error, no residue in tmpfs |
| P25 | Idle session | Timeout, wipe, state reset |
| P26 | Admin approves job from dashboard | Signed allow message accepted once |
| P27 | Refund via provider | Idempotent, ledger and reconciliation reflect it |
| P28 | Kill switch | Kiosk stops new sessions, in-flight job completes or fails cleanly |

### 8.3 Webhook replay tool (`wh_replay`)
CLI that builds provider-correct signed payloads from sanitized templates and posts them to a target URL.

```
wh_replay --provider razorpay --event qr_code.credited --job J-... --amount-paise 1000 \
          --duplicates 2 --delay 3s --shuffle --bad-signature
wh_replay --provider cashfree --event payment.success --order J-... --amount-rupees 10.00
```

Uses the sandbox webhook secrets from `.env`. Also supports scenario files for chaos runs. Templates are refreshed from real sandbox payloads captured during L2.

### 8.4 Provider sandbox test cases (L2)

| ID | Provider | Case | Pass condition |
|---|---|---|---|
| R01 | Razorpay | Create single-use fixed-amount QR in test mode | Response parsed, QR payload stored **[VERIFY]** allowed in test mode |
| R02 | Razorpay | Fetch and close QR | State matches, `qr_code.closed` only on manual close |
| R03 | Razorpay | Webhook signature check with real header | Valid accepted, tampered rejected |
| R04 | Razorpay | `qr_code.credited` via replay | Matcher accepts, kiosk sim receives push |
| R05 | Razorpay | Order plus test UPI `success@razorpay` and `failure@razorpay` | Real test webhooks processed, failure does not release |
| C01 | Cashfree | Create order and Order Pay with `qrcode` channel | QR payload returned **[VERIFY]** |
| C02 | Cashfree | Pay using `testsuccess@gocash` | SUCCESS webhook with bank reference received and verified |
| C03 | Cashfree | Pay using `testfailure@gocash` | FAILED webhook, no release |
| C04 | Cashfree | Webhook retry policy by returning 500 once | Retried, handled idempotently |
| C05 | Cashfree | Get Payments for Order polling | Status matches webhook state |
| C06 | Cashfree | Create refund | Idempotent, state updated |
| C07 | Cashfree | Raw body handling with decimals | Signature verifies, amount parsed with `Decimal` |
| X01 | Both | Webhooks through the tunnel with the backend restarted mid-flight | Provider retries, no loss, no duplicates |

---

## 9. Delivery plan

Estimates are **[PROPOSED]** sizes: S = up to half a day, M = 1 to 2 days, L = 3 to 5 days. They assume one developer with part-time hours, so calendar time is longer than ideal days. Cut scope before cutting tests on the core.

### Sprint 0: Foundation (week 1)

| ID | Task | Size | Depends | Acceptance |
|---|---|---|---|---|
| S0-01 | Create monorepo, uv workspace, ruff, mypy, pre-commit | S | | `make check` runs clean |
| S0-02 | CI pipeline (lint, types, tests, migration check, image build) | M | S0-01 | Green on first PR |
| S0-03 | Write ADR template and initial ADRs (money, state machines, outbox, canonical JSON) | S | | ADRs merged |
| S0-04 | `contracts` package: IDs, enums, envelope, normalized event, error codes | M | S0-01 | Schema export, round-trip tests |
| S0-05 | Canonical JSON and Ed25519 sign/verify in `contracts` | S | S0-04 | Test vectors pass on both sides |
| S0-06 | Compose stack: postgres, mosquitto (TLS, ACLs), backend stub | M | S0-02 | `make up` starts everything |
| S0-07 | `.env.example`, secrets rules, live-key guard | S | | Startup refuses live keys in dev |
| S0-08 | Open Razorpay test and Cashfree sandbox accounts, store keys, set up tunnel | S | | Keys work, tunnel reachable |
| S0-09 | Key generation tool and dev CA for MQTT | S | S0-06 | Kiosk sim connects with its own cert |

### Sprint 1: Domain core (weeks 2-3)

| ID | Task | Size | Depends | Acceptance |
|---|---|---|---|---|
| C-01 | Money and pricing with property tests | M | S0-04 | Properties hold |
| C-02 | Job and intent transition tables, typed errors | M | S0-04 | All transitions tested |
| C-03 | SQLite ledger with hash chain, single-transaction updates | L | C-02 | Chain verifies, tamper detected |
| C-04 | Recovery algorithm and crash injector | L | C-03 | Pass at every write boundary |
| C-05 | Evidence matcher and spent-reference registry | M | C-03 | Permutation properties hold |
| C-06 | Credits (late, partial, excess, kiosk-bound) | M | C-03 | Totals always balance |
| C-07 | Timers and injected clock | S | C-02 | Expiry tests deterministic |
| C-08 | Token verification (offline) | M | S0-05 | Valid, expired, replayed cases |
| C-09 | Spike S2: Razorpay QR creation in test mode | S | S0-08 | Written result |
| C-10 | Spike S3: Cashfree Order Pay QR in sandbox | S | S0-08 | Written result |

### Sprint 2: Backend and simulated end to end (weeks 3-5)

| ID | Task | Size | Depends | Acceptance |
|---|---|---|---|---|
| B-01 | Database schema and Alembic migrations | M | S0-06 | Up/down migrations tested |
| B-02 | Adapter interface and `FakeProvider` adapter | M | S0-04 | Contract test suite runs against it |
| B-03 | `fake_provider` server with scriptable behaviours | M | B-02 | Scenarios P02, P04, P09, P19, P20 scripted |
| B-04 | Payment intent API with idempotency keys | M | B-01, B-02 | Duplicate create returns same intent |
| B-05 | Webhook endpoint with transactional outbox | L | B-01, B-02 | Steps 1 to 9 in 7.5 tested |
| B-06 | Outbox publisher worker and MQTT gateway with ACLs | M | S0-09, B-05 | At-least-once delivery, retry on broker down |
| B-07 | Kiosk simulator: fake clock, printer, link, intake | L | C-04 | Scenario YAML runs |
| B-08 | Sync agent with outbox and signature verification | L | B-06, B-07 | Invalid, expired, replayed messages rejected |
| B-09 | Job engine wiring (state machines, timers, ledger, matcher) | L | C-05, B-08 | P01 to P04, P06 to P10 pass |
| B-10 | Status polling fallback | M | B-04 | P04 passes with push disabled |
| B-11 | Sync service: ingest ledger events idempotently | M | B-01, B-08 | Re-sent batches create no duplicates |
| B-12 | Walking skeleton demo: fake QR to fake print to reconciled | M | B-09 | Recorded demo |

### Sprint 3: Real provider sandboxes (weeks 5-7)

| ID | Task | Size | Depends | Acceptance |
|---|---|---|---|---|
| P-01 | Razorpay adapter: create, fetch, close, parse webhook, refund | L | B-02, C-09 | R01 to R03 pass |
| P-02 | Cashfree adapter: create order, Order Pay, parse webhook, status, refund | L | B-02, C-10 | C01 to C07 pass |
| P-03 | Signature verification on raw body (both), timestamp window for Cashfree | M | P-01, P-02 | Tamper tests pass |
| P-04 | `wh_replay` tool with templates from captured sandbox payloads | M | P-01, P-02 | R04 and X01 pass |
| P-05 | Provider routing config (`fake`, `razorpay`, `cashfree`, `split`) | S | P-01, P-02 | Per-kiosk routing works |
| P-06 | Probe metrics table and recorder | M | B-05 | Stage timestamps stored per payment |
| P-07 | Intent expiry sweeper and provider status reconciler | M | P-01, P-02 | P18 passes |
| P-08 | Refund service with idempotency | M | P-01, P-02 | P27 passes |
| P-09 | Reconciliation v1 against fake and sandbox data | L | B-11, P-06 | Exceptions produced correctly |
| P-10 | Admin API: exceptions, approve job, issue credit, kill switch | M | B-06, P-09 | P26 and P28 pass |
| P-11 | Sandbox report: webhook delay, failure and duplicate behaviour per provider | S | P-04 | Written findings |

**Sandbox milestone gate (end of Sprint 3):** all scenarios P01 to P28 pass at L1. Provider cases R and C pass or have documented workarounds. Webhook, outbox and kiosk handling survive restarts and duplicates.

### Sprint 4: Edge on the bench and interfaces (weeks 7-9)

| ID | Task | Size | Depends | Acceptance |
|---|---|---|---|---|
| E-01 | Pi image with tmpfs layout, systemd units, watchdog | L | gate | Boots clean, tmpfs verified |
| E-02 | CUPS and ipp-usb setup, `CupsPrinter` with held jobs | L | E-01 | Spike S1 results documented, held job released |
| E-03 | Page metering and fault detection on the real printer | M | E-02 | P12 and P13 with real printer |
| E-04 | Document pipeline with warm converter | L | E-01 | Spike S5 timings recorded |
| E-05 | Wipe service and tmpfs verifier | M | E-04 | No residue after any job |
| E-06 | Kiosk API and kiosk UI | L | B-09 | Full flow on the touchscreen with fake provider |
| E-07 | Hotspot intake and phone UI | L | E-06 | Spike S4 matrix results, upload works |
| E-08 | Device monitor and heartbeat | M | E-01 | Dashboard receives heartbeats |
| E-09 | Token purchase page and redemption flow | M | C-08, P-01 | P21 to P23 pass |

### Sprint 5: Operations and hardening (weeks 9-11)

| ID | Task | Size | Depends | Acceptance |
|---|---|---|---|---|
| O-01 | Admin dashboard | L | P-10 | Exceptions, approvals, kiosk status |
| O-02 | Alerts (Telegram or email) and runbooks | M | O-01 | Alerts fire on injected faults |
| O-03 | Backups and restore drill | M | B-01 | Restore tested |
| O-04 | OTA updater with signed manifests and rollback | L | E-01 | Bad update rolls back |
| O-05 | Security pass: dependency scan, log-content lint, key rotation drill | M | all | Checklist signed off |
| O-06 | Chaos suite on the bench | L | E-03 | P14 to P17 on real hardware |
| O-07 | Latency measurement and tuning | M | E-03, P-06 | Targets measured |
| O-08 | L4 plan: small live payments for both providers | S | P-11 | Written test protocol |

---

## 10. Engineering practices

### 10.1 Definition of done
- Tests added and passing, including failure paths.
- Every state change writes its ledger event.
- No document content or file names in logs, ledger or metrics (CI lint enforces).
- Contract changes carry an ADR and version bump.
- Runbook updated if operations change.
- Types clean in `core` and `contracts`.

### 10.2 Branching and review
Trunk-based with short-lived branches and pull requests, even when working alone (self-review checklist: idempotency, time injection, money type, logging, error codes).

### 10.3 Observability from day one
- Structured JSON logs with correlation IDs (job, intent, kiosk).
- Stage timers recorded as durations only.
- Counters: payments by provider and outcome, signature failures, duplicates, exceptions, printed pages.

### 10.4 Security tasks inside the code
- Signature verification before any parsing of webhook content.
- Constant-time comparisons for signatures.
- Strict input validation on all local and cloud endpoints, size limits while streaming.
- Secrets only from environment or a secret store, never logged.
- Per-kiosk MQTT ACLs, and downlink messages signed and expiring.

---

## 11. Risks specific to the software phase

| Risk | Impact | Mitigation |
|---|---|---|
| Razorpay test mode cannot simulate a UPI QR scan | QR flow untested until live | Replay tool, early small live test, keep adapter behind the interface |
| Cashfree QR channel behaves differently in sandbox | Wrong assumptions in adapter | Spike C-10 before building the adapter |
| Payload fields (UTR, job reference) differ from assumptions | Matching breaks | Capture real sandbox payloads early, build fixtures from them |
| Scope creep into hardware early | Delays core | Keep the simulator as the default target until the gate |
| Ledger recovery bugs | Money errors | Crash injector and property tests before anything else |
| Provider docs change | Adapter drift | Contract tests with recorded fixtures, re-run weekly |
| Solo bandwidth | Slips | Sprint gates, cut Sprint 5 items first, never core tests |

---

## 12. Exit criteria

**Sandbox milestone (end of Sprint 3):**
1. All P-scenarios pass on the simulator, with reproducible scripts.
2. Both adapters pass their sandbox cases or have documented, accepted workarounds.
3. Crash injection leaves the ledger consistent at every write boundary.
4. No duplicate effects from duplicated or reordered webhooks and messages.
5. Probe data exists for webhook delay, failures and duplicates per provider.
6. Written list of what the sandboxes could not test, feeding the L4 live-payment protocol.

**Software complete for pilot:** milestone gate plus bench results (E and O sprints), a security checklist sign-off and a tested restore.

---

## 13. First week checklist

1. Create the repo, CI and Compose stack (S0-01, S0-02, S0-06).
2. Open both sandbox accounts and set up the tunnel (S0-08).
3. Write the contracts and canonical signing (S0-04, S0-05).
4. Start the two provider spikes (C-09, C-10), because their results shape the adapters.
5. Start the money, pricing and state machine work (C-01, C-02).

---

## 14. Open questions

1. Can Razorpay UPI QR codes be created in test mode, and what does the credited webhook contain (job reference, UTR field)?
2. How does Cashfree's `qrcode` channel work in sandbox, and what events fire on expiry?
3. Final printer model, and whether it reports page counters over IPP-over-USB.
4. Is the encrypted relay needed, or does the hotspot pass the phone matrix?
5. Do duplex jobs bill by sheets or by pages?
6. Settlement report formats from each provider, for reconciliation.
7. Who operates the backend and on-call duties during the pilot?

*This plan describes an engineering approach. Regulatory, tax and banking questions need confirmation from qualified professionals.*
