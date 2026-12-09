#!/bin/bash
# Generates infra/mosquitto/passwd with the dev credentials the code uses:
#   cloud-backend / cloud-secret-pass   (cloud backend)
#   K001, K002   / kiosk-secret-pass    (kiosk edges)
# Requires Docker (uses the mosquitto image's mosquitto_passwd binary).
set -e
cd "$(dirname "$0")"

docker run --rm -v "$PWD:/w" eclipse-mosquitto:2 sh -c '\
  mosquitto_passwd -b -c /w/passwd cloud-backend cloud-secret-pass && \
  mosquitto_passwd -b /w/passwd K001 kiosk-secret-pass && \
  mosquitto_passwd -b /w/passwd K002 kiosk-secret-pass'

echo "Wrote $(dirname "$0")/passwd (plain-text hashes, safe to commit for dev)."
