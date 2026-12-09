# Wave 1 — Security & Correctness Hardening: Implementation Plan

**Version:** 1.1 (Nov 22, 2026)
**Parent:** [`remediation-plan.md`](./remediation-plan.md) Wave 1 · **Decisions:** D9, D10, W1-1…W1-6 apply
**Estimate:** ~2 sessions (~8 focused hours) · **Status:** ✅ COMPLETE (Nov 22, 2026 — verification log below the decisions table)

**Wave gate:** all tasks done + `verify-kiosk` green + `formal-verify-kiosk` green + full test suite green under `-race` (Docker runner, T0).

## ✅ Verification log (live run, Nov 22)

| Check | Result |
|---|---|
| Full edge suite, cgo + `-race`, in Docker (T0 runner) | **all green** (api, contracts, ledger, network, pipeline, statemachine) |
| Ledger: nested-path creation, embedded schema (T1) | green (ledger opens from any CWD) |
| `VerifyChain` (T2): clean / tamper / middle-row delete / legacy / empty | 5 tests green: `LEDGER_TAMPERED`, `LEDGER_CHAIN_BREAK`, `LEDGER_FORMAT_PRE_V1` all classified |
| Live tamper drill: corrupt row → restart edge | `LEDGER TAMPERED — KIOSK LOCKED DOWN`; `/api/state` → `"ledger_status":"TAMPERED"`; upload → **503 LEDGER_TAMPERED**; payment delivered + signature-valid but **rejected**; no new ledger row |
| T3 cloud seq: two payments → outbox seqs **exactly 1, 2**; `kiosk_seqs: K001→2` | ✅ W1-5 live |
| T3 edge watermark: survives container restart | ✅ fresh envelope replayed post-restart → `MSG_REPLAY: seq=4 ≤ 4` |
| Stale envelope (>5 min TTL) | `MSG_EXPIRED` |
| N1 forged webhook signature / N2 duplicate event id | **401** / 200×2 with exactly **1** payment + **1** outbox row |
| Upload cap (T5): 51 MB body | **413 DOC_TOO_LARGE**, no job dir |
| MAC truth (T6): multi-phone isolation, spoofed form field ignored, unknown IP strict → **409 DEV_UNIDENTIFIED** | unit-proven; simulator auto-learns IPs (lenient mode) so E2E keeps working |
| Boot wipe (T4b) / MQTT creds env (T4) | unit-proven / code-proven with prod guard |
| `formal-verify-kiosk` | P1–P4 still PROVEN |
| phone-ui | `mac_address` removed; tsc clean |

Known residuals (accepted): tail-row truncation is locally undetectable (cloud reconciliation, Wave 5); alarm publish fires before MQTT connects at boot (best-effort by design — local CRITICAL log authoritative; cloud consumption Wave 5.4); `active_jobs` in-memory view resets on reboot (Wave 2 rebuilds from ledger).

## Decisions from plan review (settled — do not re-litigate silently)

| # | Decision |
|---|---|
| W1-1 | Tamper response is **full lockdown**: payments AND uploads refused (`503 LEDGER_TAMPERED`) — a tampered kiosk collects nothing it can't process |
| W1-2 | Recovery is **hybrid by failure class**: benign `LEDGER_FORMAT_PRE_V1` → auto-archive + fresh ledger, no human; true tamper (`LEDGER_TAMPERED`/`LEDGER_CHAIN_BREAK`) → DB preserved untouched, best-effort signed alarm published to `kiosk/<id>/alarm` (topic already permitted by broker ACL), cleared only by operator runbook. Cloud-side alert consumption lands with admin (Wave 5.4) |
| W1-3 | MAC resolution failure → **reject the upload** (`409 DEV_UNIDENTIFIED`, phone shows "reconnect and retry") — a fast clear failure beats a payment that can never work |
| W1-4 | MAC source of truth = **dnsmasq leases file** (`<expiry> <MAC> <IP> <host> <clientid>`, default `/var/lib/misc/dnsmasq.leases`, path configurable). hostapd `all_sta` does not reliably expose IPs (verified) and is dropped from the design. Each phone has a unique DHCP IP → per-IP lookup kicks only the requesting phone |
| W1-5 | Envelope seq = **cloud DB counter, built now in T3** (supersedes D11's deferral): `kiosk_seqs` table incremented inside the outbox transaction — immune to clock steps. UnixNano seq removed |
| W1-6 | Execution: **single pass T0→T7**, one verification gate at the end |

---

## Two corrections to the parent plan

The parent plan said "wire `VerifyChain`" and "wire `WipeAll`". Neither function exists — `chain.go` has only `ComputeHash`, `wipe.go` has only `WipeSession`. Tasks T2/T4 below **build** them.

---

## Task order (dependencies)

```
T0 Docker test runner ──┐
T1 ledger embed+mkdir ──┼─→ T2 VerifyChain + tamper mode ─→ T3 persisted replay seq
T4 MQTT creds env + T4b boot WipeAll (independent)
T5 upload cap (independent)
T6 MAC derivation (independent, largest)
T7 full verification (last)
```

---

## T0 — Docker test runner (15 min)

**Problem:** this Windows host has no 64-bit gcc → no cgo → ledger/server tests and `-race` cannot run locally. Wave 1 touches exactly those packages.

**Change:** add `infra/docker-test.ps1` (+ `.sh` twin) wrapping:

```
docker run --rm -v "<repo>:/app" -w /app/edge-go golang:1.24-alpine sh -c "apk add --no-cache gcc musl-dev && go test ./... -race"
```

Accepts a package arg (`docker-test.ps1 ./internal/ledger`) for fast loops. Note the command in `CLAUDE.md`.

**Done when:** `infra/docker-test.ps1` runs the full edge suite with `-race` green (ledger tests included).

---

## T1 — Ledger: embedded schema + directory safety (30 min)

**Files:** `edge-go/internal/ledger/ledger.go`, `schema.sql`, delete the inline fallback copy.

**Change:**
- `//go:embed schema.sql` + `embed.FS` → schema loads from the binary, not CWD. Delete the `os.ReadFile("internal/ledger/schema.sql")` branch and the duplicated fallback string.
- `NewLedger`: `os.MkdirAll(filepath.Dir(dbPath), 0o700)` before open.

**Tests:** open a ledger at `<tmp>/nested/deep/ledger.db` (dirs missing) from an arbitrary CWD → succeeds; append + jobs projection still green (existing test).

**Done when:** ledger works from any working directory; suite green via T0.

---

## T2 — Build `VerifyChain` + boot tamper mode (1–1.5 h)

**Files:** `ledger/chain.go` (+`chain_test.go`), `ledger.go`, `server.go`.

**Design — `VerifyChain() error`:**
1. `SELECT seq, event_id, type, job_id, payment_ref, amount_paise, pages, body_json, prev_hash, hash FROM ledger_events ORDER BY seq ASC`
2. Walk rows: running `prev` starts `"GENESIS"`. For each row: `row.prev_hash == prev` else fail; recompute hash; `hash == row.hash` else fail; `prev = row.hash`.
3. **Hash coverage fix (same change):** `Append` currently hashes only `{event_id, type, job_id, amount_paise, body_json}` — `payment_ref`, `pages` are stored but unprotected. New hash input = all seven fields. No production ledgers exist, so old dev DBs are simply invalid: verifier returns a typed error telling the operator to wipe (`LEDGER_FORMAT_PRE_V1`).
4. Errors carry a stable code (`LEDGER_TAMPERED`, `LEDGER_CHAIN_BREAK`, `LEDGER_FORMAT_PRE_V1`).

**Server tamper mode (D10 + W1-1/W1-2 — full lockdown, hybrid recovery):**
- `App.Run()`: after ledger init, run `VerifyChain()`:
  - `LEDGER_FORMAT_PRE_V1` (benign old dev format) → auto-archive (`os.Rename` to `ledger.db.pre-v1-<ts>`) and continue boot with a fresh ledger. No human, no alarm.
  - `LEDGER_TAMPERED` / `LEDGER_CHAIN_BREAK` → `a.ledgerTampered = true`, DB left untouched for forensics, `slog.Error("LEDGER TAMPERED — kiosk locked down", …)`, and a best-effort alarm published to MQTT topic `kiosk/<id>/alarm` (already permitted by the K001 ACL; cloud consumption = Wave 5.4).
- `handleCloudMessage`: first check — if `ledgerTampered`, log CRITICAL + return error. No transitions, no appends.
- Uploads **also refused** (W1-1): wrap the upload route in a gate that returns `503 {"error":"LEDGER_TAMPERED"}` when locked down.
- `/api/state` gains `"ledger_status": "OK" | "TAMPERED"`.
- Clearing a real tamper lockout: operator runbook only (stop service, archive DB, report, fresh ledger). Never automatic (W1-2).

**Tests:** legit chain passes; mutate any row's `body_json`/`amount_paise` → `LEDGER_TAMPERED`; swap two rows' `prev_hash` → `LEDGER_CHAIN_BREAK`; pre-v1 row shape → `LEDGER_FORMAT_PRE_V1` **and** boot continues with a fresh ledger (archive created); empty table → OK. Server-level: tampered app rejects a valid signed envelope **and** upload returns 503.

**Done when:** all tests green; corrupt a dev DB → boot alarm + `/api/state` `TAMPERED` + payment refused + upload refused; old-format DB → auto-archived, kiosk boots clean.

---

## T3 — Replay-proof sequence numbers, both ends (1–1.5 h, grew per W1-5)

**Cloud side (new, W1-5 — kills the clock-step risk at the source):**
- `cloud-go/internal/db/schema.sql`: `CREATE TABLE IF NOT EXISTS kiosk_seqs (kiosk_id TEXT PRIMARY KEY, seq BIGINT NOT NULL DEFAULT 0);`
- Inside `SavePaymentAndQueueMessage`'s existing transaction: `INSERT INTO kiosk_seqs (kiosk_id, seq) VALUES ($1, 1) ON CONFLICT (kiosk_id) DO UPDATE SET seq = kiosk_seqs.seq + 1 RETURNING seq;` → the returned value is the envelope's `Seq`.
- `webhooks.go`: drop `Seq: now.UnixNano()`, use the allocated counter. A DB counter can never step backward.

**Edge side (as planned):**
- Schema: `CREATE TABLE IF NOT EXISTS accepted_seqs (kiosk_id TEXT PRIMARY KEY, seq INTEGER NOT NULL);`
- `Ledger.AppendWithSeq(event, newState, kioskID, seq)`: the event insert, jobs upsert, and `INSERT INTO accepted_seqs ... ON CONFLICT(kiosk_id) DO UPDATE SET seq = excluded.seq` in **one transaction** — a seq is only recorded when its event is durably appended.
- Boot: `LoadAcceptedSeqs() (map[string]int64, error)` → seeds `a.lastSeq`.
- `handleCloudMessage` switches from `Append` to `AppendWithSeq`.

**Tests:** cloud — two payments for K001 allocate seq 1 then 2 (assert via returned envelopes / E2E); edge — append seq 10, 11; reopen ledger from disk; `LoadAcceptedSeqs` → `{K001: 11}`; replay of seq ≤ 11 after "reboot" rejected.

**Done when:** envelope seqs are DB-allocated and contiguous per kiosk; replay protection survives edge restarts; E2E green.

---

## T4 — Edge MQTT credentials from env (30 min)

**Files:** `edge-go/internal/config/config.go`, `mqtt/client.go`, `cmd/kiosk/main.go` (nothing), `server.go` (pass-through).

**Change:**
- `Config.MQTTPassword` from `MQTT_PASSWORD` env.
- `mqtt.NewClient(brokerURL, kioskID, password string, pubKey, handler)` — password is a parameter, not a constant.
- Dev fallback `"kiosk-secret-pass"` (matches `infra/mosquitto/passwd`) behind the established pattern; `ENV=production|staging` + empty → startup error, same guard shape as `cloudPublicKey()`.

**Tests:** config parse (env set / unset / prod guard). Client construction is integration-tested via verify-kiosk (broker accepts K001).

**Done when:** no password literal in `mqtt/`; prod without `MQTT_PASSWORD` refuses to boot; E2E green.

---

## T5 — Upload size-cap bypass (45 min)

**Files:** `edge-go/internal/api/upload.go`, `upload_test.go`.

**Problem:** `clientMAC := r.FormValue("mac_address")` runs before `r.Body = http.MaxBytesReader(...)` — `FormValue` triggers an implicit `ParseMultipartForm(32MB)` that consumes the entire body uncapped. The 50 MB limit never protects anything. (Note: T6 removes the form field; the ordering bug stays fixed regardless — a malicious client can still POST a giant body.)

**Change:**
1. First statements: `r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)`.
2. `err := r.ParseMultipartForm(10 << 20)` → on failure check `errors.Is(err, http.MaxBytesError)` (Go ≥1.19; drop the string-match `err.Error() == "http: request body too large"` and the timeout-string special case).
3. Reject → `413` + `{"error":"DOC_TOO_LARGE",...}` as today.

**Tests:** valid 10 KB PDF → 202; body > 50 MB (streamed `io.LimitReader`-generated multipart) → 413 `DOC_TOO_LARGE` and **no** job dir created; body 50 MB−1 → 202.

**Done when:** oversized uploads never create tmpfs directories; suite green.

---

## T6 — MAC eviction from AP truth (1.5–2 h) — largest task

**Files:** `network/hotspot.go`, `network/leases.go` (new: dnsmasq lease parser), `network/leases_test.go`, `simulator/fake_network.go`, `api/upload.go`, `api/upload_test.go`, `contracts/types.go` (error code), `ui-react/phone-ui/src/App.tsx`.

**Problem:** the phone posts `mac_address` as a form field; the kiosk kicks whatever MAC the client claims. Any connected client can deauth any other client (DoS) or dodge the kick (claim a wrong MAC → never evicted → payment broken).

**Design (W1-3/W1-4):**
- `NetworkManager` gains `MACForIP(ip string) (string, error)`.
- `HostapdManager.MACForIP`: read the **dnsmasq leases file** (path from config, default `/var/lib/misc/dnsmasq.leases`; format `<expiry> <MAC> <IP> <hostname> <clientid>`, whitespace-separated). One line per connected phone; each phone has a unique DHCP IP → return the MAC on the line whose IP matches. No match / unparseable → error (never a guess). Read per call (the file is tiny).
- `FakeNetwork`: `AddConnectedClientWithIP(mac, ip)`; `MACForIP` returns the registered MAC.
- `upload.go`: drop the `mac_address` form field entirely. `host, _, _ := net.SplitHostPort(r.RemoteAddr)` → `mac, err := h.net.MACForIP(host)`; on error → **`409 {"error":"DEV_UNIDENTIFIED","message":"Couldn't identify your device. Reconnect to the kiosk Wi-Fi and retry."}`** (W1-3: fast clear failure; reconnecting grants a fresh lease). On success, kick that MAC after the upload lands (unchanged async behavior).
- `contracts`: `ErrDevUnidentified ErrorCode = "DEV_UNIDENTIFIED"`.
- `phone-ui/App.tsx`: stop sending `mac_address`; add the 409 error state with the reconnect message.

**Tests:** FakeNetwork registers `AA:..:FF` at `192.168.4.50` and `11:..:22` at `.51`; request from `.51` → **only** `11:..:22` kicked (multi-phone isolation); unknown IP → `409 DEV_UNIDENTIFIED`, no job dir, no kick; dnsmasq lease-file parser fixture tests (normal line, malformed line → error, empty file → lookup error).

**Done when:** no code path reads a client-supplied MAC; lease parser fixture-tested; multi-phone isolation proven; E2E green (simulator FakeNetwork path).

---

## T7 — Full verification (45 min)

1. `infra/docker-test.ps1` — whole edge suite, `-race`, green (ledger + api + network + contracts + statemachine).
2. `cloud-go`: `go test ./...` green (signing suite unaffected).
3. `formal-verify-kiosk` — 4 properties still PROVEN.
4. `verify-kiosk` E2E — full journey + N1/N2/N3 negative paths green, **plus** two new assertions:
   - two sequential payments for K001 → envelope `seq` values differ by exactly 1 (DB counter, W1-5)
   - unknown-source-IP upload (no lease) → `409 DEV_UNIDENTIFIED`; registered-IP upload → only that phone's MAC kicked
5. Tamper drill (with a ledger present): corrupt a row → reboot edge → `/api/state` shows `TAMPERED`, payment refused, upload returns 503; old-format ledger → auto-archived and boots clean.
6. Update `docs/remediation-plan.md`: Wave 1 → ✅ with evidence table; move any carryovers to Wave 2.

---

## Out of scope (tracked elsewhere)

- `WipeSession` lifecycle after print/fail — Wave 2 (session lifecycle). Boot-time wipe (`WipeAll`) **is** in scope: small enough to ride along as T4b below.
- kiosk-ui tamper-warning screen — Wave 2 polish (`/api/state` already exposes `ledger_status` after T2).
- Per-kiosk DB-backed seq on the **cloud** side — Wave 5.3/5.5 (D11).

## T4b — Boot-time `WipeAll` (20 min, rides with T4)

**Files:** `pipeline/wipe.go`, `server.go`.

- Add `func (p *Pipeline) WipeAll() error`: `os.RemoveAll(p.tmpRoot)` then `os.MkdirAll(p.tmpRoot, 0o700)`; return file count wiped (walk before remove) for the log line.
- `App.Run()` (before serving uploads): construct pipeline with `cfg.TmpfsRoot` (fallback `/kiosk-tmp`) and wipe; log `wiped N stale files from tmpfs`.
- Test: create junk in a temp root → `WipeAll()` → empty dir exists.

---

## Risk notes

- **T2 hash-coverage change invalidates existing dev ledgers** — intentional (pre-pilot, no real data). The `LEDGER_FORMAT_PRE_V1` path auto-archives and reboots clean, so no operator action is needed (W1-2).
- **dnsmasq lease-file path varies by distro/config** — configurable via env with the RPi OS default; confirmed on the bench in Wave 3. Residual risk: a phone that manually sets a static IP colliding with another phone's lease could mis-target a kick — requires deliberate spoofing, and ARP conflicts make it self-limiting; accepted for pilot.
- **T3** changes the append path used by every payment AND the cloud's seq allocation — the E2E gate (T7.4) is the backstop.
- **W1-2 alarm publishing** is best-effort (broker may be down when tamper is detected); the alarm is also logged at CRITICAL locally. Cloud-side alerting lands with admin (Wave 5.4).
