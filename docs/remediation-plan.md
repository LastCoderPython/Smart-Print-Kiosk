# Smart Print Kiosk — Remediation & Completion Implementation Plan

**Version:** 1.1 (Nov 22, 2026)
**Status:** Active
**Source:** Full codebase health audit + P0 integration fix session + design-review session (see `docs/README.md` for original phase plan)

This plan covers everything between the current state and a pilot-ready kiosk, in dependency order, with acceptance gates.

---

## Decisions Log (Nov 22 design review — settled, do not re-litigate silently)

| # | Decision |
|---|---|
| D1 | **Goal: live-money campus pilot.** No live money until P01–P28 pass at L1 (simulator) then L3 (bench) |
| D2 | No hard deadlines; waves run in dependency order |
| D3 | **Razorpay only**, behind a strict provider-adapter interface — switching providers must be a one-file port + env change. Switch decision **after** pilot, informed by pricing research (Wave 5.3) |
| D4 | **Kiosk screen is the single UX source of truth** after upload — the phone cannot poll the kiosk post-deauth. Phone-ui ends at "upload complete" |
| D5 | Hardware: user owns an **HP LaserJet Pro M403dn** — verify driverless IPP + `job-media-sheets-completed` on first bench contact (Wave 2.1 gate). Buy a ₹15–20k IPP printer only if it fails |
| D6 | Kiosk internet = **USB LTE dongle + data SIM** (no campus IT dependency) |
| D7 | Cloud = one cheap VPS, Docker Compose, Caddy TLS, MQTT on 8883 with per-kiosk certs |
| D8 | Repo: user runs `git init` + GitHub manually; agent authors the Actions workflow (Wave 4.1) |
| D9 | Keep **`go-sqlite3`** in production (battle-tested C engine); ledger tests run on Linux CI only |
| D10 | Ledger tamper at boot: **refuse payments + alarm** (never print against a lying ledger) |
| D11 | Envelope seq: ~~nanoseconds now, DB counter Wave 5~~ **superseded by W1-5** — cloud DB counter built in Wave 1 T3 (plan review: clock-step risk unacceptable) |
| D12 | Payments for unknown jobs: **rejected (`PAY_UNKNOWN`)** once job-creation lands (2.3) |
| D13 | Pricing: **flat ₹X/page B&W, single tier**, config file on the kiosk; cloud-managed pricing is post-pilot |
| D14 | Admin: minimal protected endpoints + one page in cloud-go; Next.js dashboard is post-pilot |
| D15 | Payment records (UTR/refs) kept permanently — the immutable ledger is the audit trail |
| D16 | Job IDs: `J-<yyyymmdd>-<kiosk>-<seq>`, seq = ledger-derived daily counter (crash-safe) |
| D17 | Pilot = exactly **one kiosk (K001)**; K002 stays a test fixture |
| D18 | Pilot location: supervised indoor spot, no enclosure until unattended placement |

## External Dependencies (user actions, parallel to all waves)

- **Register Razorpay account + start KYC this week** (no account exists; longest zero-code lead item)
- Order **Pi + USB LTE dongle + data SIM** before Wave 2 completes (D5/D6 — no printer purchase unless M403dn fails the IPP gate)

---

## Current State Snapshot

### Fixed (Nov 22 P0 session)
- ✅ Cloud signs envelopes with real Ed25519 (`cloud-go/internal/signing/`), edge compatibility **proven** via shared golden fixture (`testdata/golden.json`, byte-identical both modules)
- ✅ Envelope carries `exp` (5 min TTL), increasing `seq`, `job_ref`; edge rejects expired/replayed/malformed (`MSG_EXPIRED`/`MSG_REPLAY`/`MSG_MALFORMED`)
- ✅ Upload handler mounted at `/session/file`; kick wired to NetworkManager (Fake/hostapd by mode)
- ✅ `docker-compose.yml` repaired (fake-provider from cloud-go, port 8002; no phantom init.sql)
- ✅ Mosquitto `passwd` generation + file (3 users); perms fix via entrypoint chmod
- ✅ **E2E chain proven live (Wave 0 complete)**: upload 202 → webhook → atomic outbox → MQTT → Ed25519 verify → envelope validation → state machine → ledger → `PAID` in <2s; forged signature 401; duplicate webhook deduped; verbatim replay → `MSG_REPLAY`. Edge runs on Windows hosts via `edge-go/Dockerfile` (no 64-bit gcc → no cgo locally)
- ✅ **Wave 1 complete**: ledger `VerifyChain` (v1 hash covers all fields) + hybrid tamper recovery (PRE_V1 auto-archive / tamper → full lockdown incl. upload 503); DB-allocated envelope seqs both ends (`kiosk_seqs` cloud, `accepted_seqs` edge, restart-proof); MAC eviction from dnsmasq lease truth (`DEV_UNIDENTIFIED` 409 on unknown devices, form fields ignored); upload cap ordering fixed (`MaxBytesError`); boot wipe `WipeAll`; MQTT creds from env; `infra/docker-test.ps1|.sh` runs the full edge suite with cgo + `-race` in Docker
- ✅ **Wave 2 complete (simulator)**: real job flow end-to-end — upload creates `J-<date>-<kiosk>-<seq>` job, `pdfinfo` pricing (₹2/page), held-at-printer submission (W2-6), HTTP payment intents with fake-provider QR, exact-amount matching, `PAY_DUPLICATE`/`PAY_AMOUNT_MISMATCH`/late-payment→`LATE_CREDIT` handling, per-sheet print events, expiry + cancel + boot recovery, provider-adapter interface (Razorpay stubbed). 13-state machine model-checked (P1–P6). T-BENCH (M403dn IPP) pending hardware.
- ✅ `activeJobs` race fixed; racy upload test fixed; HTTP servers hardened (`ReadHeaderTimeout`, own muxes)
- ✅ Dev keypair fallback both sides, hard failures in `ENV=production`
- ✅ Tools: `cmd/keygen`, `cmd/goldenvector`; skills: `verify-kiosk`, `formal-verify-kiosk` (P1–P4 PROVEN)
- ✅ Test suite green except ledger (blocked by 32-bit cgo GCC on the dev laptop only)

---

## Wave 0 — Prove the E2E chain live ✅ COMPLETE (Nov 22, 2026)

**Goal:** full chain green on a fresh checkout with zero manual steps.

| # | Task | Status |
|---|---|---|
| 0.1 | Mosquitto passwd perms (entrypoint `chmod 644` + exec) + healthcheck authentication fix | ✅ |
| 0.2 | Full stack boot: postgres + mosquitto + cloud-server + fake-provider + kiosk (Docker edge, `infra_default` network) | ✅ |
| 0.3 | User journey | ✅ |
| 0.4 | Negative paths | ✅ |
| 0.5 | `verify-kiosk` SKILL.md gaps table updated (GAP-A/B/C/D → FIXED+VERIFIED) | ✅ |

**Verification log (Nov 22, live run):**

| Check | Result |
|---|---|
| Upload `POST /session/file` | `202` + `session_id` |
| Fake payment (K001 / J-E2E-001 / 1000 paise) | `{"status":"success"}` |
| Job state via `/api/state` | `"J-E2E-001":"PAID"` within 2s |
| Edge logs | `Processing verified cloud message` → `Job transitioned` → `>>> PAYMENT RECEIVED` |
| Postgres | 1 `payment_events` row (1000 paise, captured), outbox row `sent=t` |
| N1 forged webhook signature | HTTP **401**, nothing persisted |
| N2 duplicate webhook (same event id) | Both ACKed 200; exactly **1** payment row, **1** outbox row |
| N3 verbatim MQTT replay of signed envelope | `MSG_REPLAY: seq=… not greater than last accepted seq=…`; edge stayed healthy |

**Gate:** PASSED — Wave 1 may proceed.

---

## Wave 1 — Security & correctness hardening ✅ COMPLETE (Nov 22, 2026)

**Detailed plan + live verification log: [`wave-1-security-plan.md`](./wave-1-security-plan.md)** (T0–T7 all done: ledger `VerifyChain` + full tamper lockdown, DB-allocated envelope seqs on both ends, dnsmasq-based MAC truth with 409 on unknown devices, upload cap fix, boot wipe, MQTT creds from env, Docker test runner).

| # | Task | Files | Detail |
|---|---|---|---|
| 1.1 | **Upload cap bypass**: `r.FormValue` triggers implicit multipart parse BEFORE `MaxBytesReader` wraps the body → cap is decorative | `api/upload.go` | Wrap body first; parse after; use `errors.Is(err, http.MaxBytesError)` |
| 1.2 | **Unauthenticated MAC eviction**: MAC comes from a client form field | `api/upload.go`, `network/` | Derive uploader MAC from AP state (hostapd `all_sta`/dnsmasq leases by source IP); never trust the form; FakeNetwork covers simulator |
| 1.3 | **Wire `VerifyChain` at boot** + tamper response | `ledger/`, `server.go` | Verify chain at startup; on tamper: **refuse payments + alarm** (D10), surface on `/api/state` |
| 1.4 | **Wire `WipeAll` on boot** | `pipeline/wipe.go`, `server.go` | Wipe tmpfs before serving uploads; log count |
| 1.5 | **Edge MQTT creds from env** (`MQTT_PASSWORD`); hard fail in production | `mqtt/client.go`, `config.go` | Dev fallback matches passwd file |
| 1.6 | **Persist replay seq across reboots** (lastSeq → ledger, restored on boot) | `server.go`, `ledger/` | Closes the cross-boot replay gap beyond the 5-min exp window |
| 1.7 | **Ledger schema via `go:embed`**; drop CWD dependency + fallback copy | `ledger/ledger.go` | Also `os.MkdirAll(filepath.Dir(path))` |

**Estimate:** 1–2 sessions. **Gate:** `go test ./... -race` green on Linux CI + `verify-kiosk` green.

---

## Wave 2 — Complete the edge core ✅ COMPLETE in simulator (Dec 09, 2026)

**Detailed plan + verification log: [`wave-2-edge-core-plan.md`](./wave-2-edge-core-plan.md)** (T0–T9 done: job creation, pdfinfo pricing, held-jobs printing with per-sheet events, HTTP intents + QR, W2-2/W2-9 money safety, expiry/late/refund, cancel, boot recovery, 13-state model check P1–P6, both UIs). T-BENCH (2.1) pending hardware arrival.

| # | Task | Detail |
|---|---|---|
| 2.1 | **Bench gate — M403dn IPP verification (FIRST)**: `ippfind` + `ipptool` on the owned LaserJet Pro M403dn: (a) driverless print works, (b) `job-media-sheets-completed` reports. Fallback if failed: accept weaker refund evidence for pilot OR buy ₹15–20k IPP printer (D5) |
| 2.2 | **Hardware order**: Pi + USB LTE dongle + data SIM (D6) — placed before Wave 2 ends; no printer unless 2.1 fails |
| 2.3 | **Job creation on upload**: upload appends `JOB_CREATED` (ID per D16), returns job id; **remove the unknown-job bootstrap hack** — payments for unknown jobs → `PAY_UNKNOWN` (D12). Fake provider's default job created by the upload flow |
| 2.4 | **Pricing + PRICED state**: page count, flat ₹X/page B&W from kiosk config file (D13), ledger `JOB_PRICED` |
| 2.5 | **AWAITING_PAYMENT + QR**: `POST /payments/intent` on cloud → **Razorpay adapter** (strict interface per D3: intent create, webhook parse, status get, refund — swapping providers = one new file + env var; the fake provider implements the same interface and stays the dev default) → QR string → kiosk-ui renders real QR |
| 2.6 | **Print pipeline on PAID**: convert → `SubmitHeld` → release → progress → `PRINTING`/`COMPLETED`; jam/paper-out → `FAILED` + codes (P12/P13); page truth from `job-media-sheets-completed` (depends on 2.1) |
| 2.7 | **Idle/expiry timers**: session timeout (P25), QR expiry (P09), cancel (P10) — FakeClock-injectable |
| 2.8 | **Refund path** (P27): provider refund API + ledger `REFUND_ISSUED` |
| 2.9 | **phone-ui**: ends at "upload complete — look at the kiosk" (D4). Remove fake progress theater; no status polling |
| 2.10 | **kiosk-ui**: real price, real QR, payment result, jam empathy screen, completion screen |

**Estimate:** 3–5 sessions. **Gate:** `formal-verify-kiosk` green on the expanded machine; P01, P09, P10, P12, P13, P25 demoable via `verify-kiosk`.

---

## Wave 3A — Cloud standing up ✅ COMPLETE (Dec 16, 2026 — `REMOTE VERIFICATION PASSED`)

**Deployed on Oracle Always Free `VM.Standard.E2.1.Micro` (x86, 1 GB + 2 GB swap), `printkiosk.duckdns.org`, stack: Caddy (Let's Encrypt HTTPS) + Mosquitto (mTLS, identity = cert CN) + Postgres (tuned, mem-capped) + cloud (CI image from GHCR, `ENV=production`).**

| # | Task | Status |
|---|---|---|
| 3A.1 | git repo + push (D8) | ✅ github.com/LastCoderPython/Smart-Print-Kiosk |
| 3A.2 | CI: `-race` suites, tsc, compose validation, <200 KB gate, multi-arch images → GHCR | ✅ green |
| 3A.3 | Production stack + PKI + backups + hardening | ✅ `infra/production/` deployed |
| 3A.4 | mTLS in both MQTT clients | ✅ |
| 3A.5 | VPS + DNS (DuckDNS, free) | ✅ 80.225.253.175 / printkiosk.duckdns.org |
| 3A.6 | **Remote verification** (`bash infra/production/verify-remote.sh` on the VM) | ✅ PASSED Dec 16: job `J-20261216-K001-001`, 600 paise, 3 sheets — HTTPS intent, HMAC webhook, Ed25519 envelope (prod key), mTLS MQTT, ledger, print release all proven over the public internet |

Deployment lessons (all fixed in-repo): compose **interpolation** strips `.env` inline comments but **`env_file:` passes values literally** (caused an HMAC mismatch + empty-secret guard trip — keep `.env` comment-free); the mosquitto daemon uid is image-specific (1883 here — `gen-pki.sh` now resolves it from the image); broker key needs the certs dir traversable (755) and the key owned by the daemon uid; golang images pin `GOTOOLCHAIN=local` (Dockerfiles must match `go.mod`); GHCR tags must be lowercase.

**Remaining before live money:** Razorpay KYC (+ swap the fake adapter for the real one, W2-5). **Remaining before a physical kiosk:** Pi + LTE order → Wave 3 + T-BENCH (M403dn IPP gate).

## Wave 3 — Pi provisioning truth

| # | Task | Detail |
|---|---|---|
| 3.1 | hostapd + dnsmasq configs (all DNS → 192.168.4.1), install + enable | `infra/pi/` |
| 3.2 | Captive portal listener on `:8080` serving `CaptivePortalHandler` + phone-ui bundle; align `uploadAppURL` |
| 3.3 | iptables: allow 8080/8081 on wlan0 (currently only :80 → all phone traffic dropped) |
| 3.4 | Cross-build + deploy: `GOOS=linux GOARCH=arm64` → `/opt/kiosk/bin/` via `infra/pi/deploy.sh` |
| 3.5 | Env truth: unit files use `MQTT_URL`/`DB_PATH`/`CLOUD_PUBLIC_KEY`/`MQTT_PASSWORD`/`ENV=production` via `EnvironmentFile=/etc/kiosk/env` (0600) |
| 3.6 | MQTT TLS on 8883 + per-kiosk client certs; LTE dongle bring-up (D6) |
| 3.7 | CUPS hardening: drop `--remote-any`, drop `printer-driver-all` (IPP Everywhere is driverless) |
| 3.8 | VPS provisioning: compose stack + Caddy TLS + Postgres backups (D7) |

**Estimate:** 2–3 sessions + bench time. **Gate:** Phase-2 hardware checklist (captive popup on iOS+Android, <5s deauth).

---

## Wave 4 — Tests, CI, docs honesty

| # | Task | Detail |
|---|---|---|
| 4.1 | **CI now** (pulled forward): user does `git init` + GitHub (D8); agent writes Actions workflow — `go vet/build/test -race` (Linux, cgo), `tsc --noEmit` ×2, `docker compose config`, phone-ui bundle <200 KB |
| 4.2 | cloud-go tests: webhook sig accept/reject, duplicate dedup, event filtering, outbox worker retry, outbox transactionality (testcontainers-postgres) |
| 4.3 | Edge server integration test: boot `server.App` (FakeNetwork), inject MQTT message, assert state + ledger rows — stops wiring rot |
| 4.4 | Docs drift: README + docs index say Python cloud — rewrite for cloud-go; reconcile phase status markers |
| 4.5 | Scenario coverage map: P01–P28 → automated test or runbook step; gaps become Wave 2/5 tickets |

**Estimate:** 1–2 sessions. **Gate:** CI green on clean checkout; Quick Start actually works. (D9: no driver swap — ledger tests stay on Linux CI.)

---

## Wave 5 — Chaos bench & pilot readiness

| # | Task | Detail |
|---|---|---|
| 5.1 | Chaos drills on bench Pi: power-cut at each ledger write (P14), link flap (P16), clock jump (P17), PDF bomb (P24) |
| 5.2 | Reconciliation job: daily provider settlement vs `payment_events`; refund SOP (P27) |
| 5.3 | **Provider pricing research + switch decision checkpoint** (D3): current UPI QR MDR for Razorpay/Cashfree/PayU/others; switch only if savings justify a port |
| 5.4 | Admin: minimal endpoints + one page — kiosk health, approve stuck job (P26), kill switch (P28) (D14) |
| 5.5 | ~~DB-backed per-kiosk envelope seq counter~~ **pulled forward — built in Wave 1 T3 (W1-5)** |
| 5.6 | Pilot runbook: on-call, escalation, cash-out, enclosure decision for unattended placement (D18) |

**Gate:** all 28 scenarios at L1 then L3 before live money (D1).

---

## Dependency Order

```
Wave 0 (finish E2E proof)
  └─→ Wave 1 (security)   ← 1.1–1.5 can start during Wave 0 cleanup
        └─→ Wave 2 (edge core; 2.1 IPP gate + 2.2 order FIRST)
              └─→ Wave 3 (Pi)  ← 3.1–3.5 parallel with Wave 2 tail
Wave 4 (CI/tests/docs)   ← 4.1 immediately; gates everything
Wave 5 (chaos/pilot)     ← after 2+3
```

## Standing Rules

1. Every wave ends with `verify-kiosk` green — never unit tests alone.
2. Every state-machine change re-runs `formal-verify-kiosk` — the 4 properties are the money-safety contract.
3. No new hardcoded credentials — dev fallbacks only behind `ENV=dev` guards.
4. Money stays integer paise — `contracts.Paise`, no exceptions.
5. Decisions D1–D18 stand until explicitly reversed in this log.
