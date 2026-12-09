# Wave 2 — Complete the Edge Core: Implementation Plan

**Version:** 1.2 (Dec 09, 2026)
**Parent:** [`remediation-plan.md`](./remediation-plan.md) Wave 2 · **Decisions:** D3–D6, D12, D13, D16, W1-1…W1-6, W2-1…W2-9 apply
**Estimate:** ~3 sessions (~15 focused hours) · **Status:** ✅ COMPLETE in simulator (Dec 09, 2026 — verification log below). T-BENCH pending hardware arrival (blocks nothing)

## ✅ Verification log (live run, Dec 09)

| Check | Result |
|---|---|
| **Full journey (live, Docker edge)**: upload → `pdfinfo` counts **3 pages** → priced **600 paise (₹2/page)** → HTTP intent to cloud (`X-Kiosk-Key`) → **QR payload** (`upi://pay?…`) in `/api/state` → exact-amount payment → intent matched → signed envelope → MQTT → `PAID` → held job released → **3 sheets printed** → `COMPLETED` | ✅ end-to-end |
| Ledger event sequence (integration test) | ✅ exactly `JOB_CREATED, JOB_UPLOADED, JOB_PRICED, INTENT_CREATED, PAYMENT_ACCEPTED, JOB_RELEASED, PRINT_STARTED, PAGE_PRINTED ×3, JOB_COMPLETED`; chain verifies clean; tmpfs wiped |
| **W2-2 strict amount (live)**: paid 500 vs 600 → `PAY_AMOUNT_MISMATCH` logged, job stayed `AWAITING_PAYMENT`, no print; correct payment after → `COMPLETED` (intent stays open by design) | ✅ |
| **W2-9 duplicates (live)**: second payment for a confirmed intent → `PAY_DUPLICATE`, stored, **no new outbox row, no print**; `CloseIntent` fired seconds after confirm ("QR no longer payable") | ✅ |
| **P6 (integration)**: expiry → `EXPIRED` (QR cleared) → late payment → `LATE_CREDIT`, **never prints**; `payment.confirmed` for the late-credit job **rejected** (no resurrection); refund → `REFUNDED` | ✅ |
| Jam (P12, integration): `JamAtPage(1)` of 3 → `FAILED` with `PRINT_JAM`, ≤1 sheet recorded | ✅ |
| Cancel (P10), replay (`MSG_REPLAY`), `PAY_UNKNOWN`, boot recovery (in-flight → `EXPIRED`) | ✅ all integration-tested |
| Model check on the expanded 13-state machine | ✅ P1–P6 PROVEN, zero dead states, `PAGE_PRINTED` self-loop whitelisted |
| Full edge suite, cgo + `-race`, Docker runner | ✅ all green (incl. 8 `server` integration tests) |
| Cloud: providers + signing tests, build + vet | ✅ (intent/webhook money path proven live; unit suite for cloud is Wave 4.2) |
| phone-ui: job ref on success, theater removed, tsc clean · kiosk-ui: **QR canvas** (qrcode lib), price, countdown, jam empathy, TAMPERED banner, tsc clean | ✅ |

Deviations from plan (documented): T4's CUPS `Progress` reports sheets only on completion (true per-sheet needs IPP attributes — T-BENCH validates); the print-intent retry loop caps at 3 attempts then expires the job (plan said "retry briefly").

**Wave gate:** full journey green in simulator (upload → price → QR → pay → print → complete → wipe), all negative paths (mismatch, expiry, late payment, jam, cancel, tamper, replay) green, model check re-proven on the expanded machine, `verify-kiosk` updated.

## Decisions from plan review (settled — do not re-litigate silently)

| # | Decision |
|---|---|
| W2-1 | Intent request = kiosk→cloud **HTTP** with shared secret (`CLOUD_API_URL` + `KIOSK_API_KEY`, `X-Kiosk-Key` header). MQTT request/reply rejected. TLS lands in Wave 3 |
| W2-2 | **Strict exact amount match** (P07/P08): mismatched webhook → `PAY_AMOUNT_MISMATCH`, no print, admin refunds manually. Auto-refund is explicitly post-pilot (money path stays free of live refund calls) |
| W2-3 | Payment window **5 min** (env `PAYMENT_TTL_SECONDS`), matching envelope TTL |
| W2-4 | Page counting = **`pdfinfo`** CLI behind an injectable `PageCounter` interface — no new Go dependency |
| W2-5 | Razorpay this wave = **interface + FakeAdapter + `PROVIDER_NOT_CONFIGURED` stub**; real HTTP adapter only post-KYC with real payload shapes |
| W2-6 | CUPS **submit HELD at PRICED, release on PAID** (docs-faithful; print starts ~1s after payment; conversion happens pre-payment) |
| W2-7 | **One `PAGE_PRINTED` event per completed sheet** — mechanical refund evidence for jams |
| W2-8 | Cancel = **API endpoint only** this wave; touchscreen cancel button is a later UI-polish item |
| W2-9 | **Duplicate-payment prevention bundle**: one intent per job (repeat requests return the existing intent); QR closed/invalidated the moment payment confirms (Razorpay `qr_code.closed`, fake marks consumed); single-confirmation per intent — further webhooks log `PAY_DUPLICATE`, store the payment, send **no envelope**, never print; money handled by admin refund. Edge `PAID→PAID` rejection remains as defense in depth |

---

## Grounding corrections (found while planning)

1. `print.Printer` today is fire-and-forget (`PrintFile/Status/IsOnline`) — no hold, no release, no page progress. The docs' target interface (`SubmitHeld/Release/Progress` with `job-media-sheets-completed`) must be **built**, not wired.
2. `FakePrinter` cannot jam mid-job (only fail-next-job) — needs per-page progress + jam-at-page-N for P12/P13.
3. The upload handler has no ledger access at all — job creation needs a dependency injection seam.
4. The kiosk has **no channel to the cloud** today (MQTT subscribe only) — the payment-intent request path is new surface.

---

## Task order

```
T0 integration-test harness ──┬──→ T1 job creation ──→ T2 convert+price ──→ T3 intent+QR ──→ T4 print on PAID ──→ T5 timers/expiry ──→ T6 refund
                              └──→ T8 model-check expansion (runs after every machine change)
T7 UIs (parallel, after T3)
T9 full gate (last)
T-BENCH M403dn IPP gate (on hardware arrival — blocks NOTHING in simulator)
```

---

## T-BENCH — Hardware-arrival gate (2.1, not blocking)

When the Pi + M403dn arrive: `ippfind`, driverless print test, `ipptool` Get-Job-Attributes → confirm `job-media-sheets-completed`. If it fails: decision point (weaker refund evidence for pilot vs buy ₹15–20k printer, D5). Also bench hostapd `all_sta`/lease behavior. Until then all Wave 2 work runs on simulator.

## T0 — Server integration-test harness (1 h, pulled forward from 4.3)

**Problem:** Wave 2 wires upload → pricing → payment → print inside `server.App`. Unit tests per package won't catch wiring rot (the P0 lesson).

**Change:** `server` package test that boots a real `App` with FakeNetwork + FakePrinter + temp ledger + injectable clock, drives uploads and MQTT-injected envelopes, asserts `/api/state` and ledger rows. Needs `App` to accept injected dependencies (constructor options: ledger path, printer, page counter, clock, payment client).

**Done when:** one test drives upload→`JOB_CREATED` end-to-end through the real mux.

## T1 — Job creation on upload + PAY_UNKNOWN (1.5 h)

**Change:**
- `api` package: `JobCreator` interface (`CreateJob(sessionID string) (jobID string, err error)`); `UploadHandler` takes it; response gains `job_id`.
- `server` implements it: ledger `JOB_CREATED` event; job ID `J-<yyyymmdd>-<kiosk>-<seq>` (D16); seq = count of today's `JOB_CREATED` rows + 1 (append-only ledger → collision-safe, reboot-safe).
- State machine: `""`/CREATED → `UPLOADED` on `JOB_UPLOADED` (new event, emitted after the file lands in tmpfs).
- **Remove the unknown-job bootstrap hack** (D12): `handleCloudMessage` for an unseen `job_ref` → reject with `PAY_UNKNOWN` (new `contracts.ErrorCode`).
- phone-ui: shows the job ref on the success screen.

**Tests:** upload → `JOB_CREATED` + `UPLOADED` rows + `J-20261125-K001-001`; second upload → `-002`; reopen ledger → counter continues; payment for unknown job → `PAY_UNKNOWN` rejected, no row.

## T2 — Convert, count, price (2 h)

**Change:**
- `pipeline.PageCounter` interface; production impl shells `pdfinfo` (`Pages:` line); office docs convert first (existing `ConvertToPDF`), then count.
- `config`: `PricePerPagePaise` (env `PRICE_PER_PAGE_PAISE`, default `200` = ₹2, single B&W tier per D13).
- Async flow after upload: convert → count → `JOB_PRICED` event (amount in event) → `PRICED` state.
- Conversion/count failure → `JOB_FAILED` → `FAILED` with `DOC_CONVERT_TIMEOUT`/`DOC_MALFORMED` code (P24 bomb behavior already cgroup-limited in prod).

**Tests:** fake counter 3 pages × ₹2 → 600 paise event; PDF passthrough; failure → FAILED + code; model check updated (new events/states).

## T3 — Payment intent + QR (3 h) — biggest task

**Cloud:**
- `intents` table: `(intent_id, kiosk_id, job_ref, amount_paise, status, provider, provider_ref, expires_at, created_at)`.
- `POST /payments/intent` `{kiosk_id, job_ref, amount_paise}` — authenticated with `X-Kiosk-Key` (shared secret, env `KIOSK_API_KEY`; dev fallback + prod guard like every other secret).
- `PaymentProviderAdapter` interface (D3, switchable): `CreateIntent(jobRef, amountPaise, ttl) → {ProviderRef, QRPayload, ExpiresAt}`, `CloseIntent(providerRef)`, `Refund(providerRef)`. Implementations: `FakeAdapter` (QR payload = `upi://pay?pa=fake@kiosk&am=<rupees>&tn=<job>`) and `RazorpayAdapter` **stub** returning `PROVIDER_NOT_CONFIGURED` (account still in KYC — D3).
- **Single-confirmation per intent (W2-9):** webhook → look up intent by notes.job_ref; if the intent is already `CONFIRMED` → log `PAY_DUPLICATE`, store the payment row for reconciliation, send **no envelope**; if intent is `EXPIRED` → late-payment path (T5). On first confirmation, immediately `CloseIntent` at the provider so the QR dies within seconds.
- Webhook: match intent by notes.job_ref; **amount must equal intent amount exactly** (W2-2) else reject + log `PAY_AMOUNT_MISMATCH` (no envelope, no print). Success → existing signed-envelope path.

**Edge:**
- `PaymentClient` (HTTP): config `CLOUD_API_URL` + `KIOSK_API_KEY`; on `PRICED` → create intent → `INTENT_CREATED` ledger event → `AWAITING_PAYMENT`; QR payload + expiry held in the job view.
- `/api/state` exposes per-job `{state, amount_paise, qr_payload, expires_at}`.

**kiosk-ui:** renders the real QR (`qrcode` npm lib), price, expiry countdown.

**Tests:** cloud intent row + fake QR; repeat intent request for the same job returns the SAME intent (W2-9); kiosk `PRICED→AWAITING_PAYMENT`; amount-mismatch webhook rejected (`PAY_AMOUNT_MISMATCH`, no outbox row); **second webhook for a confirmed intent → `PAY_DUPLICATE`, stored but no envelope, no print**; adapter stub errors cleanly.

## T4 — Print pipeline on PAID (2.5 h)

**Change:**
- `print.Printer` v2: `SubmitHeld(ctx, pdf, opts) → handle`, `Release(handle)`, `Progress(handle) → {SheetsCompleted, State}`, `Cancel(handle)`, `IsOnline()`. CUPS impl: `lp -o job-hold-until=indefinite` / `lp release` / `lpstat` sheets parsing (bench-gated by T-BENCH). `FakePrinter`: pages tick with configurable delay, `JamAtPage(n)` for P12.
- Job supervisor (server goroutine): on `PAID` → `SubmitHeld` → `JOB_RELEASED`/`RELEASED` → `Release` → `PRINT_STARTED`/`PRINTING` → poll `Progress` → `PAGE_PRINTED` events (one per completed sheet — refund evidence) → `JOB_COMPLETED`/`COMPLETED` or `JOB_FAILED`/`FAILED` + code.
- **`WipeSession` finally wired**: tmpfs cleared on `COMPLETED`/`FAILED` (privacy promise closes).

**Tests:** happy path → `COMPLETED` + files wiped; jam at page 3/5 → `FAILED` + `PRINT_JAM` + partial sheets recorded; printer offline → `PRINT_OFFLINE`; cancel mid-print → job cancelled, held job cancelled.

## T5 — Timers & expiry (1.5 h)

**Change:**
- Injectable clock/timers (`simulator.FakeClock` for tests).
- Payment window: intent TTL (default **5 min**, env `PAYMENT_TTL_SECONDS`) → on expiry: `JOB_EXPIRED` → `EXPIRED` state; cloud intent marked expired.
- Late payment (P09): webhook for an expired intent → cloud sends `payment.late` envelope → edge `LATE_CREDIT_STORED` → `LATE_CREDIT` (never prints; refund via admin).
- Cancel (P10): `POST /api/jobs/<id>/cancel` → `JOB_CANCELLED` from any pre-payment state.

**Tests:** FakeClock advance → EXPIRED; late payment → LATE_CREDIT + no print; cancel transitions.

## T6 — Refund (1 h)

**Cloud:** `POST /admin/refund {intent_id}` (admin key) → `adapter.Refund` (fake marks refunded) → signed `REFUND_ISSUED` envelope. **Edge:** existing `PAID→REFUNDED` transition (machine already supports it).

**Tests:** full chain: pay → refund → `REFUNDED`, fake provider shows refund.

## T7 — UIs (1.5 h, parallel after T3)

- **phone-ui (2.9):** remove fake progress theater; real states (uploading → complete + job ref); existing 409/413/415 error states carry over.
- **kiosk-ui (2.10):** real price + QR + countdown from `/api/state`; all job states incl. jam empathy screen, `TAMPERED` warning banner (reads `ledger_status`).
- Both: `tsc --noEmit` clean; phone-ui bundle stays <200 KB gzipped.

## T8 — Model check expansion (1 h, after every machine change)

`modelStates`/`modelEvents` grow with all new events (`JOB_UPLOADED`, `INTENT_CREATED`, `JOB_RELEASED`, `PRINT_STARTED`, `PAGE_PRINTED`, `LATE_CREDIT_STORED`, `JOB_EXPIRED`, `REFUND_ISSUED`) and states (`UPLOADED`, `PRICED`, `AWAITING_PAYMENT`, `RELEASED`, `EXPIRED`, `LATE_CREDIT`). Properties: P1 (no print without payment) must survive the longer path; **new P6:** `EXPIRED` only ever transitions via `LATE_CREDIT_STORED`, never back to a payable state.

## T9 — Full gate (1 h)

Docker `-race` suite · cloud tests · model check · live `verify-kiosk` E2E: upload → `UPLOADED` → `PRICED` (₹X) → `AWAITING_PAYMENT` (QR in `/api/state`) → fake payment → `PAID` → `RELEASED` → `PRINTING` → `COMPLETED` (FakePrinter) + tmpfs wiped. Negatives: amount mismatch, expiry, late payment, jam, cancel, tamper lockdown, replay, forged sig. Update skills + plan docs.

---

## Open questions — RESOLVED (see decisions table above)

All eight review questions (intent channel, amount policy, TTL, page counting, Razorpay scope, CUPS timing, event granularity, cancel UX) plus the duplicate-payment requirement were settled in the Nov 25 review session: W2-1…W2-9.

## Out of scope

- Real Razorpay HTTP adapter (needs live keys — post-KYC, Wave 5.3 checkpoint)
- Cloud-managed pricing / config OTA (post-pilot)
- kiosk-screen admin actions (Wave 5.4)
- Bench/hardware validation (T-BENCH, on arrival)

## Risk notes

- T3 introduces the first kiosk→cloud HTTP path — a new attack surface (shared-secret auth, plaintext until Wave 3 TLS; mitigated by it being an *outbound request to a configured URL*, not an inbound listener).
- T4's CUPS hold/release/sheets parsing is written blind (no printer) — T-BENCH validates; FakePrinter carries the simulator burden.
- `active_jobs`/job view must be rebuilt from the ledger at boot (in-memory reset was acceptable in Wave 1, not once jobs span minutes of QR waiting) — folded into T1.
