#!/bin/bash
# Generates the MQTT PKI: one CA, one broker (server) cert, and client certs
# for the cloud backend and each kiosk. Client cert CN = MQTT username
# (mosquitto use_identity_as_username), so it must match the ACL users.
#
# Usage:
#   ./gen-pki.sh <public-domain>            # e.g. printkiosk.duckdns.org
#   ./gen-pki.sh <public-domain> K002 K003  # extra kiosk client certs
#
# Run ONCE on the VPS (or anywhere with openssl), then never commit pki/.
# The server cert's SAN covers both the docker hostname (mosquitto) and the
# public domain, so the same cert serves in-cluster and remote connections.
set -euo pipefail
cd "$(dirname "$0")"

if [ $# -lt 1 ]; then
	echo "usage: $0 <public-domain> [extra-kiosk-ids...]" >&2
	exit 1
fi
DOMAIN="$1"

mkdir -p certs
# 755, NOT 700: the mosquitto container process (uid 1888) must be able to
# TRAVERSE this directory to reach the certs, even though the files inside
# have their own permissions. A 700 dir owned by the deploy user reads as
# "Permission denied" on every file for the broker.
chmod 755 certs

# ── CA (10 years) ───────────────────────────────────────────────────────────
if [ ! -f certs/ca.crt ]; then
	openssl genrsa -out certs/ca.key 4096 2>/dev/null
	openssl req -x509 -new -nodes -key certs/ca.key -sha256 -days 3650 \
		-out certs/ca.crt -subj "/CN=Kiosk MQTT Root CA"
	echo "CA created (certs/ca.crt)"
else
	echo "CA exists — reusing"
fi

# ── Broker (server) cert ────────────────────────────────────────────────────
cat > certs/server.ext <<EOF
basicConstraints=CA:FALSE
keyUsage=digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=DNS:mosquitto,DNS:localhost,DNS:${DOMAIN},IP:127.0.0.1
EOF
openssl genrsa -out certs/server.key 2048 2>/dev/null
openssl req -new -key certs/server.key -out certs/server.csr -subj "/CN=${DOMAIN}"
openssl x509 -req -in certs/server.csr -CA certs/ca.crt -CAkey certs/ca.key \
	-CAcreateserial -out certs/server.crt -days 825 -sha256 -extfile certs/server.ext 2>/dev/null
rm -f certs/server.csr certs/server.ext certs/ca.srl
echo "Broker cert created (SAN: mosquitto, localhost, ${DOMAIN})"

# ── Client certs: cloud + kiosks ────────────────────────────────────────────
gen_client() {
	local cn="$1"
	openssl genrsa -out "certs/${cn}.key" 2048 2>/dev/null
	openssl req -new -key "certs/${cn}.key" -out "certs/${cn}.csr" -subj "/CN=${cn}"
	cat > "certs/${cn}.ext" <<EOF
basicConstraints=CA:FALSE
keyUsage=digitalSignature,keyEncipherment
extendedKeyUsage=clientAuth
EOF
	openssl x509 -req -in "certs/${cn}.csr" -CA certs/ca.crt -CAkey certs/ca.key \
		-CAcreateserial -out "certs/${cn}.crt" -days 825 -sha256 -extfile "certs/${cn}.ext" 2>/dev/null
	rm -f "certs/${cn}.csr" "certs/${cn}.ext"
	echo "Client cert created: ${cn} (CN=${cn} → MQTT user '${cn}')"
}

gen_client "cloud-backend"
gen_client "K001"
shift || true
for kiosk in "$@"; do
	gen_client "$kiosk"
done

chmod 600 certs/*.key

# Mosquitto inside the container runs as the image's "mosquitto" user, whose
# uid varies by image — resolve it from the image itself instead of guessing,
# then hand the broker key to its real reader.
MQTT_UID=$(docker run --rm eclipse-mosquitto:2 id -u mosquitto 2>/dev/null || echo "")
if [ -n "$MQTT_UID" ] && sudo chown "$MQTT_UID":"$MQTT_UID" certs/server.key 2>/dev/null; then
	echo "server.key owned by mosquitto uid $MQTT_UID"
else
	# Fallback: world-readable key (mount is container-scoped) — weaker but
	# functional; the broker key must at minimum be loadable by the daemon.
	chmod 644 certs/server.key
	echo "WARN: could not chown server.key to the mosquitto uid — made it world-readable (container-isolated)."
fi

echo ""
echo "Done. NEVER commit certs/ (gitignored). Distribute to kiosks:"
echo "  K001: ca.crt + K001.crt + K001.key"
echo "  cloud container mounts certs/ read-only already."
