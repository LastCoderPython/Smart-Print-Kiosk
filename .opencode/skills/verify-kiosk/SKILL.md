---
name: Verify Kiosk
description: Drive the Smart Print Kiosk stack end-to-end the way a real user does (phone upload → UPI payment webhook → MQTT → job state transition on the edge) and prove changes work. Use when asked to verify, prove, demo, or regression-test the kiosk flow, or after any change to edge-go, cloud-go, or the UIs.
---

# Verify Kiosk — end-to-end verification

Prove the **real** stack works by driving it exactly like a user would. No mocks of our own code: real HTTP servers, real MQTT broker, real Postgres, real SQLite ledger. The only fake is the payment provider (by design — it emits a properly signed Razorpay-style webhook).

## Scope

What this proves, in user terms:

1. A phone can upload a document to the kiosk (`POST /session/file`).
2. A UPI payment webhook is accepted, verified, and stored by the cloud (`/webhooks/razorpay` → Postgres).
3. The payment confirmation travels cloud → outbox → MQTT → edge.
4. The edge verifies the envelope signature and transitions the job toward `PAID`, visible at `GET /api/state` (this is what the kiosk touchscreen polls).

## Prerequisites (preflight)

Abort with a clear message if any check fails:

- Docker Desktop **is running** (`docker info` — on Windows the daemon dies with the Desktop app; start `Docker Desktop.exe` if the pipe is missing).
- `go version` ≥ 1.22.
- Ports free: 5432, 1883, 8000, 8002, 8081 (`netstat -ano | findstr ":8081"` on Windows / `lsof -i :8081` on unix). Kill leftovers from a previous run first.

## 1. Bring up the stack

Run from the repo root (`D:\PRINT-KIOSK`). Start services in the background.

Infrastructure (only these two — the fake provider runs as a plain binary, see below):

```
docker compose -f infra/docker-compose.yml up -d postgres mosquitto
```

Mosquitto needs its passwd file first — on Windows hosts (no bash/WSL) run from `infra/`:

```
docker run --rm -v "${PWD}\mosquitto:/w" eclipse-mosquitto:2 sh -c "mosquitto_passwd -b -c /w/passwd cloud-backend cloud-secret-pass && mosquitto_passwd -b /w/passwd K001 kiosk-secret-pass && mosquitto_passwd -b /w/passwd K002 kiosk-secret-pass"
```

Fake payment provider (port 8002, host binary):

```
go run ./cmd/fake-provider
```

Cloud backend (port 8000, host binary):

```
go run ./cmd/server
```

Edge kiosk — **on Linux/macOS** (cgo works):

```
cd edge-go && go run ./cmd/kiosk --mode=simulator
```

Edge kiosk — **on Windows without a 64-bit gcc** (the ledger needs cgo; run it in Docker instead):

```
docker build -t kiosk-edge:dev edge-go
docker run -d --name kiosk-edge --network infra_default -e MQTT_URL=tcp://mosquitto:1883 -e KIOSK_ID=K001 -e ENV=dev -p 8081:8081 kiosk-edge:dev --mode=simulator
```

## 2. Health checks (all must pass before driving the flow)

| Check | Command | Expected |
|---|---|---|
| Cloud alive | `curl -s http://localhost:8000/health` | `{"status":"ok"}` |
| Postgres up | `docker ps --filter name=kiosk-postgres` | status `healthy` |
| Mosquitto up | `docker ps --filter name=kiosk-mosquitto` | status `healthy` |
| Edge alive | edge logs contain | `Kiosk UI API listening on :8081` |
| Edge ↔ MQTT | edge logs contain | `Subscribed to inbox` / `Connected to MQTT broker` |

## 3. Drive the user journey

**Step A — the phone uploads a document.** Create a minimal valid PDF, then POST it as multipart:

PowerShell:

```powershell
$pdf = [Text.Encoding]::ASCII.GetBytes("%PDF-1.4`n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj`n2 0 obj<</Type/Pages/Kids[]/Count 0>>endobj`ntrailer<</Root 1 0 R>>")
[IO.File]::WriteAllBytes("$env:TEMP\kiosk-test.pdf", $pdf)
curl.exe -s -w "`nHTTP %{http_code}" -F "file=@$env:TEMP\kiosk-test.pdf" -F "mac_address=AA:BB:CC:DD:EE:FF" http://localhost:8081/session/file
```

bash:

```bash
printf '%%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\ntrailer<</Root 1 0 R>>\n' > /tmp/kiosk-test.pdf
curl -s -w '\nHTTP %{http_code}' -F "file=@/tmp/kiosk-test.pdf" -F "mac_address=AA:BB:CC:DD:EE:FF" http://localhost:8081/session/file
```

PASS = `HTTP 202` + JSON body with a `session_id`. Note the `session_id` — it is the job reference for Step C.

**Step B — the student pays (UPI webhook fires).** The amount MUST match the priced amount from Step A (fetch `/api/state` first: `amount_paise`; strict matching is W2-2). On PowerShell use `Invoke-RestMethod` — `curl.exe -d` mangles JSON quotes:

PowerShell:

```powershell
$s = Invoke-RestMethod http://localhost:8081/api/state
$job = ($s.active_jobs.PSObject.Properties | Select-Object -Last 1)
$body = '{"target_url":"http://localhost:8000/webhooks/razorpay","kiosk_id":"K001","job_id":"' + $job.Name + '","amount_paise":' + $job.Value.amount_paise + '}'
Invoke-RestMethod -Uri http://localhost:8002/simulate/payment -Method Post -ContentType "application/json" -Body $body
```

bash:

```bash
curl -s -X POST http://localhost:8002/simulate/payment -H "Content-Type: application/json" \
  -d '{"target_url":"http://localhost:8000/webhooks/razorpay","kiosk_id":"K001","job_id":"<JOB_ID>","amount_paise":<AMOUNT>}'
```

PASS = `{"status":"success"}` and the job then walks `PAID → RELEASED → PRINTING → COMPLETED` with `sheets_done` matching `pages`. Negative variants: pay a wrong amount → job STAYS `AWAITING_PAYMENT` (cloud logs `PAY_AMOUNT_MISMATCH`); pay the same job twice → cloud logs `PAY_DUPLICATE`, no second print. Then confirm the cloud persisted it and queued the outbox message (also check envelope seqs are DB-allocated: two payments for the same kiosk must produce seqs differing by exactly 1 — `SELECT payload_json::json->>'seq' FROM outbox_messages ORDER BY id DESC LIMIT 2`):

```
docker exec kiosk-postgres psql -U kiosk -d kiosk -c "SELECT provider_event_id, kiosk_id, amount_paise, status FROM payment_events ORDER BY received_at DESC LIMIT 1;"
docker exec kiosk-postgres psql -U kiosk -d kiosk -c "SELECT id, topic, sent_at FROM outbox_messages ORDER BY id DESC LIMIT 1;"
```

PASS = one row with the correct amount, and an outbox row whose `sent_at` is non-NULL within ~3 s (the worker polls every 2 s).

**Step D — upload test document.** For a page-countable PDF, generate one with the edge tool: `cd edge-go && go run ./cmd/genpdf -pages 3 -o $env:TEMP\e2e-doc.pdf` (bash: `go run ./cmd/genpdf -pages 3 -o /tmp/e2e-doc.pdf`). Upload it in Step A; pricing must be 3 × `PRICE_PER_PAGE_PAISE`.

**Step C — the kiosk reacts.** Poll the edge state (this is exactly what the touchscreen UI does):

```
curl -s http://localhost:8081/api/state
```

Expected journey after upload: `UPLOADED` → `PRICED` (amount = pages × ₹2) → `AWAITING_PAYMENT` (with `qr_payload` + `expires_at`) → (payment) → `PAID` → `RELEASED` → `PRINTING` (`sheets_done` climbing) → `COMPLETED`. The full walk typically completes <5 s in simulator.

PASS = the job reaches `COMPLETED` with `sheets_done == pages`, `ledger_status` is `OK`, and edge logs contain `>>> PAYMENT RECEIVED. RELEASING PRINT <<<`.

**Advanced checks (when a ledger already exists):**

- **Replay after reboot**: `docker restart kiosk-edge`, wait for `Replay watermark restored`, then republish a fresh (<5 min old) envelope verbatim → edge logs `MSG_REPLAY: seq=N not greater than last accepted seq=N`. Stale (>5 min) envelopes log `MSG_EXPIRED`.
- **Tamper lockdown**: `docker exec kiosk-edge apk add --no-cache sqlite && docker exec kiosk-edge sqlite3 /tmp/kiosk-ledger.db "UPDATE ledger_events SET amount_paise=999999 WHERE seq=1;" && docker restart kiosk-edge` → `/api/state` shows `"ledger_status":"TAMPERED"`, upload returns `503 LEDGER_TAMPERED`, and a new payment is delivered but rejected (`Message rejected: kiosk is in LEDGER TAMPERED lockdown`). Clear by removing the container (fresh ledger).
- **Unknown device (strict mode)**: simulator mode auto-learns IPs (lenient), so 409 `DEV_UNIDENTIFIED` is covered by unit tests (`edge-go/internal/api/upload_test.go`), not the live flow.

**Step D — the ledger recorded it** (if `sqlite3` is on PATH; skip otherwise):

- Windows: `sqlite3 \tmp\kiosk-ledger.db "SELECT seq, type, amount_paise FROM ledger_events ORDER BY seq;"`
- unix: `sqlite3 /tmp/kiosk-ledger.db "SELECT seq, type, amount_paise FROM ledger_events ORDER BY seq;"`

PASS = latest event type `PAYMENT_ACCEPTED` with `amount_paise=1000`, and `jobs` shows the job in `PAID`.

## 4. Verdict rules — known gaps

Fixed and **verified live** (Nov 22, 2026 E2E run — do not re-diagnose):

| ID | Was | Status |
|---|---|---|
| GAP-A | Upload 404 on `/session/file` | ✅ FIXED — returns `202 + session_id` |
| GAP-B | `MOCK_SIG` — every payment envelope dropped | ✅ FIXED — real Ed25519, edge logs `Processing verified cloud message` |
| GAP-C | `payment_ref`/`job_ref` mismatch → empty job id | ✅ FIXED — job reaches `PAID` by id |
| GAP-D | compose builds missing `tools/fake_provider` | ✅ FIXED — builds from `cloud-go/` (`Dockerfile.fake`), port 8002 |

Still open:

| ID | Symptom | Root cause |
|---|---|---|
| GAP-E | `/api/state` reachable cross-origin by anything (`CORS: *`, port hardcoded) | fine for dev, flag for the real kiosk network |

Notes:
- Uploads need NO `mac_address` field — the kiosk identifies the phone from Wi-Fi lease truth (dnsmasq; the simulator auto-learns IPs).
- `active_jobs` is an in-memory view and resets when the edge restarts (the ledger is the durable record); a job paid before a restart won't reappear in `/api/state` until Wave 2 rebuilds the view from the ledger.

Expected edge log for a payment (Docker edge: `docker logs kiosk-edge`):
`Processing verified cloud message` → `Job transitioned` → `>>> PAYMENT RECEIVED. INITIATING PHYSICAL PRINT <<<`.
The first payment for an unseen job also logs `Payment for unknown job — bootstrapping as CREATED` (known Wave-2.3 TODO, by design for now).

If a symptom does not match any gap, investigate before guessing — capture the exact HTTP status, edge/cloud logs (`docker logs kiosk-edge`, host process stdout), and the DB rows as evidence.

## 5. Cleanup

Kill the background `go run` processes, then:

```
docker compose -f infra/docker-compose.yml down
```

## 6. Report format

End with a table: step, observed, expected, verdict (PASS/FAIL + gap ID). Attach evidence (command output snippets) for every FAIL. Never mark a run PASS with steps skipped — label them SKIP with the reason.

## Notes

- Ledger path in dev: `%TEMP%\kiosk-ledger.db` (Windows host) or `/tmp/kiosk-ledger.db` (Linux/Docker edge). Override with `DB_PATH`. Production uses `/var/lib/kiosk/ledger.db`. On a Docker edge, ledger state lives inside the container (`docker exec kiosk-edge cat /tmp/kiosk-ledger.db …` or check `/api/state`, which only updates after a successful ledger append).
- Replay check: republish a delivered envelope verbatim (`payload_json` from `outbox_messages` via `mosquitto_pub -f`) → edge must log `MSG_REPLAY` and stay healthy.
- On unix, `infra/test_e2e.sh` is a legacy happy-path script; this skill supersedes it.
