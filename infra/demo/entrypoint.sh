#!/bin/sh
# Demo edge entrypoint: local CUPS daemon + driverless queue to the printer,
# then the kiosk binary in demo mode (real printer, simulated AP).
set -eu

PRINTER_IP="${PRINTER_IP:?PRINTER_IP env required}"
PRINTER_NAME="${PRINTER_NAME:-demo}"

# Permissive local-only CUPS config (demo container): root administers via
# the unix socket (peer-cred authenticated). Alpine's default config leaves
# root without an admin policy — hence "lpadmin: Forbidden".
mkdir -p /run/cups /var/log/cups
cat >/etc/cups/cupsd.conf <<'EOF'
SystemGroup root
Listen /run/cups/cups.sock
Listen localhost:631
LogLevel warn
DefaultAuthType Basic

<Policy default>
  <Limit All>
    Order allow,deny
    Allow all
  </Limit>
</Policy>
EOF

cupsd
sleep 1

# Driverless IPP Everywhere queue (T-BENCH validated command). The printer
# may be asleep (HP Auto-Off drops its NIC) - retry while it wakes.
attempt=1
until lpadmin -p "$PRINTER_NAME" -E -v "ipp://${PRINTER_IP}/ipp/print" -m everywhere 2>/dev/null; do
	if [ "$attempt" -ge 10 ]; then
		echo "[demo] ERROR: printer at ${PRINTER_IP} not reachable after ${attempt} attempts" >&2
		exit 1
	fi
	echo "[demo] waiting for printer ${PRINTER_IP} to wake up (attempt ${attempt})..."
	sleep 6
	attempt=$((attempt + 1))
done
echo "[demo] printer queue ready: ${PRINTER_NAME} -> ipp://${PRINTER_IP}/ipp/print"

exec /kiosk "$@"
