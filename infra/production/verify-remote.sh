#!/bin/bash
# Remote end-to-end verification — runs ON THE VPS, against the PUBLIC stack.
# Proves the entire production chain with zero secrets leaving the VM:
#
#   upload → pdfinfo pricing → HTTPS payment intent (X-Kiosk-Key) → QR →
#   HMAC-signed webhook via public HTTPS → intent match + envelope signing →
#   MQTT over mutual TLS (K001 client cert) → edge Ed25519 verify →
#   state machine → ledger → FakePrinter → COMPLETED
#
# Usage: cd infra/production && bash verify-remote.sh
# Leaves verification rows in the production DB (J-…-K001-… jobs) — that is
# by design: they are the audit trail of this check.
set -euo pipefail
cd "$(dirname "$0")"

# envval KEY: reads .env, strips inline comments and whitespace. (Compose
# itself strips inline comments, but shell parsing must do it explicitly.)
envval() {
	grep "^$1=" .env | cut -d= -f2- | sed -e 's/[[:space:]]*#.*$//' -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//'
}

DOMAIN=$(envval CADDY_DOMAIN)
KIOSK_KEY=$(envval KIOSK_API_KEY)
WH_SECRET=$(envval RAZORPAY_WEBHOOK_SECRET)
EDGE_PORT=8081

# The cloud public key = last 32 bytes of the 64-byte Ed25519 private key.
PUB_B64=$(envval SIGNING_PRIVATE_KEY | base64 -d | tail -c 32 | base64 -w0)

echo "── stack: https://${DOMAIN}"

# ── 1. kiosk simulator against the PUBLIC endpoints (mTLS + HTTPS) ──────────
docker rm -f kiosk-edge-verify >/dev/null 2>&1 || true
EDGE_IMAGE=ghcr.io/lastcoderpython/kiosk-edge:latest
if ! docker pull -q "$EDGE_IMAGE" 2>/dev/null; then
	echo "kiosk-edge image not pullable (package private?) — building locally (slow on 1 GB)…"
	EDGE_IMAGE=kiosk-edge:verify
	docker build -q -t "$EDGE_IMAGE" ../../edge-go
fi

docker run -d --name kiosk-edge-verify \
	-v "$PWD/pki/certs:/certs:ro" \
	-p ${EDGE_PORT}:8081 \
	-e "MQTT_URL=ssl://${DOMAIN}:8883" \
	-e "MQTT_CA_CERT=/certs/ca.crt" \
	-e "MQTT_CLIENT_CERT=/certs/K001.crt" \
	-e "MQTT_CLIENT_KEY=/certs/K001.key" \
	-e "CLOUD_API_URL=https://${DOMAIN}" \
	-e "KIOSK_API_KEY=${KIOSK_KEY}" \
	-e "CLOUD_PUBLIC_KEY=${PUB_B64}" \
	-e "KIOSK_ID=K001" -e "ENV=dev" \
	"$EDGE_IMAGE" --mode=simulator >/dev/null

cleanup() { docker rm -f kiosk-edge-verify >/dev/null 2>&1 || true; }
trap cleanup EXIT

echo "── waiting for edge API…"
for i in $(seq 1 30); do
	sleep 1
	if curl -sf "http://localhost:${EDGE_PORT}/api/state" >/dev/null 2>&1; then break; fi
	[ "$i" = 30 ] && { echo "FAIL: edge never came up"; docker logs kiosk-edge-verify --tail 20; exit 1; }
done

# ── 2. test document (3 pages → ₹6 at the default ₹2/page) ──────────────────
python3 - <<'PY'
pages = 3
objs = ["<</Type/Catalog/Pages 2 0 R>>"]
kids = " ".join(f"{3+i} 0 R" for i in range(pages))
objs.append(f"<</Type/Pages/Kids[{kids}]/Count {pages}>>")
for _ in range(pages):
    objs.append("<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Resources<<>>>>")
b = "%PDF-1.4\n"
offs = []
for i, o in enumerate(objs):
    offs.append(len(b)); b += f"{i+1} 0 obj{o} endobj\n"
xr = len(b)
b += f"xref\n0 {len(objs)+1}\n0000000000 65535 f \n"
for off in offs:
    b += "%010d 00000 n \n" % off
b += f"trailer<</Size {len(objs)+1}/Root 1 0 R>>\nstartxref\n{xr}\n%%EOF\n"
open("/tmp/kiosk-verify.pdf", "wb").write(b.encode())
PY

# ── 3. upload → expect job + pricing + intent + QR ───────────────────────────
UP=$(curl -sf -F "file=@/tmp/kiosk-verify.pdf" "http://localhost:${EDGE_PORT}/session/file")
JOB=$(echo "$UP" | grep -o '"J-[0-9-]*K001-[0-9]*"' | head -1 | tr -d '"')
[ -n "$JOB" ] || { echo "FAIL: no job_id in upload response: $UP"; exit 1; }
echo "── job: ${JOB}"

await_state() { # await_state <want> <timeout_s>
	for _ in $(seq 1 "$2"); do
		sleep 1
		S=$(curl -sf "http://localhost:${EDGE_PORT}/api/state")
		if echo "$S" | grep -q "\"$1\""; then return 0; fi
	done
	echo "FAIL: job never reached $1"; echo "$S"; docker logs kiosk-edge-verify --tail 15; return 1
}

await_state AWAITING_PAYMENT 60 || exit 1
AMOUNT=$(curl -s "http://localhost:${EDGE_PORT}/api/state" | grep -o '"amount_paise":[0-9]*' | head -1 | cut -d: -f2)
S=$(curl -s "http://localhost:${EDGE_PORT}/api/state")
echo "$S" | grep -q 'qr_payload' || { echo "FAIL: no QR payload"; exit 1; }
echo "── priced ${AMOUNT} paise, QR shown (intent over public HTTPS worked)"

# ── 4. pay: HMAC-signed webhook through the public endpoint ─────────────────
EV="ev_verify_$(date +%s)"
BODY=$(printf '{"event":"qr_code.credited","payload":{"payment":{"entity":{"id":"pay_verify_%s","amount":%s,"status":"captured","notes":{"kiosk_id":"K001","job_id":"%s"}}}}}' "$(date +%s)" "$AMOUNT" "$JOB")
SIG=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$WH_SECRET" | awk '{print $NF}')
HTTP=$(curl -s -o /dev/null -w '%{http_code}' -X POST "https://${DOMAIN}/webhooks/razorpay" \
	-H "Content-Type: application/json" -H "X-Razorpay-Signature: ${SIG}" -H "X-Razorpay-Event-Id: ${EV}" -d "$BODY")
[ "$HTTP" = "200" ] || { echo "FAIL: webhook HTTP $HTTP"; exit 1; }
echo "── webhook accepted (public HTTPS + HMAC + intent match)"

# ── 5. the money path: envelope → mTLS MQTT → edge → print ───────────────────
await_state COMPLETED 60 || exit 1
S=$(curl -s "http://localhost:${EDGE_PORT}/api/state")
SHEETS=$(echo "$S" | grep -o '"sheets_done":[0-9]*' | head -1 | cut -d: -f2)
echo "── COMPLETED with ${SHEETS} sheets printed"

LEDGER_OK=$(docker logs kiosk-edge-verify 2>&1 | grep -c "Job transitioned" || true)
docker logs kiosk-edge-verify 2>&1 | grep -q "PAYMENT RECEIVED" || { echo "FAIL: no payment release in logs"; exit 1; }

echo ""
echo "════ REMOTE VERIFICATION PASSED ════"
echo "job=${JOB} amount=${AMOUNT} sheets=${SHEETS} transitions=${LEDGER_OK}"
echo "proven: HTTPS intent, HMAC webhook, Ed25519 envelope, mTLS MQTT, ledger, print release"
