# CLAUDE.md

Offline-first campus print kiosk. Go edge binary (Raspberry Pi) + Go cloud backend + React captive-portal UI. Money is always integer paise. The edge releases a print job only after an Ed25519-verified payment confirmation arrives over MQTT.

## Health Stack

- typecheck: `go build ./...` in `edge-go/` and `cloud-go/`; `npx tsc --noEmit -p tsconfig.app.json` in `ui-react/kiosk-ui/` and `ui-react/phone-ui/`
- lint: `go vet ./...` in `edge-go/` and `cloud-go/`
- test: `go test ./...` in `edge-go/` and `cloud-go/`. Caveat: ledger tests need a working cgo toolchain (`go-sqlite3`); with `CGO_ENABLED=0` they fail by design on hosts without one. The statemachine model check works fine with `CGO_ENABLED=0`.
- deadcode: manual review (no knip/staticcheck configured)
- shell: none (shellcheck unavailable on host)

## Commands

- Local stack: `docker compose -f infra/docker-compose.yml up -d postgres mosquitto` (generate `infra/mosquitto/passwd` first — Windows-safe one-liner is in the compose file comment)
- Cloud: `go run ./cmd/server` (from `cloud-go/`)
- Fake payments: `go run ./cmd/fake-provider` (port 8002, from `cloud-go/`)
- Edge on Linux/macOS: `go run ./cmd/kiosk --mode=simulator` (from `edge-go/`)
- Edge on Windows (no 64-bit gcc → cgo unavailable): `docker build -t kiosk-edge:dev edge-go` then run on the `infra_default` network with `MQTT_URL=tcp://mosquitto:1883` and `CLOUD_API_URL=http://host.docker.internal:8000` (so the kiosk reaches the host-run cloud for payment intents), port 8081 (see README Quick Start)
- Test document generator: `go run ./cmd/genpdf -pages 3 -o doc.pdf` (from `edge-go/`)
- Full edge test suite with cgo + `-race` on any host: `powershell -File infra/docker-test.ps1` (or `bash infra/docker-test.sh`) — uses Docker, so it works on cgo-less Windows too
- Long-running host services (cloud/fake-provider) survive shell-session flapping better when started with `Start-Process` (detached) instead of background shell mode
- E2E verification: use the `verify-kiosk` skill (PowerShell note: use `Invoke-RestMethod` for JSON POSTs — `curl.exe -d` mangles quotes)
- State machine proofs: use the `formal-verify-kiosk` skill
- Production deploy (Oracle E2.1.Micro, live at `https://printkiosk.duckdns.org`): runbook in `infra/production/README.md`; remote E2E check: `bash infra/production/verify-remote.sh` (on the VM)
- CI: `.github/workflows/ci.yml` runs on every push (Go `-race` suites, tsc, compose validation, <200 KB phone-ui gate, multi-arch images to GHCR)
